package identity

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/internal/tick"
)

const (
	// mirrorPos is the mirror's watermark: the last network position and node sequence
	// it copied.
	mirrorPos = "mirror.pos"
	// mirrorFlush is the bytes a mirror pass buffers before it writes them.
	mirrorFlush = 1 << 20
)

// mirrorEvery is how often the mirror copies new events and retention runs its check.
var mirrorEvery = time.Second

// mirror copies the network's audit events and this node's to one <day>.jsonl a UTC day,
// for a SIEM shipper, and removes audit files past retention. Only its loop touches it
// once Keep returns, and Close after the loop stopped.
type mirror struct {
	root       *os.Root // the copy's folder; nil when there is no copy
	keep       time.Duration
	net, node  uint64 // the watermark
	day        string // the newest day file written; a later event never goes in an earlier file
	trimmed    string // the UTC day retention last ran
	failing    bool   // the last pass failed, and the journal has the error
	stop, done chan struct{}
}

// Keep copies audit events to dir, when it is not "", and keeps audit files for
// retention: the copy's and the node journal's, never the newest of either. The log is
// never trimmed. It runs one pass at once, so a bad folder fails the start, then one a
// mirrorEvery until Close.
func (s *Service) Keep(dir string, retention time.Duration) error {
	if !s.on() || s.mirror != nil {
		return nil
	}
	m := &mirror{keep: retention, stop: make(chan struct{}), done: make(chan struct{})}
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		m.root = root
		if err := m.open(); err != nil {
			_ = root.Close()
			return fmt.Errorf("identity: audit mirror: %w", err)
		}
	}
	if err := s.keep(m); err != nil {
		if m.root != nil {
			_ = m.root.Close()
		}
		return fmt.Errorf("identity: audit mirror: %w", err)
	}
	s.mirror = m
	go s.loop(m)
	return nil
}

// loop runs a pass every mirrorEvery until stop, journaling the first error of a run of
// failures.
func (s *Service) loop(m *mirror) {
	defer close(m.done)
	tick.Until(context.Background(), mirrorEvery, m.stop, func(context.Context) bool {
		err := s.keep(m)
		if err != nil && !m.failing {
			s.note("audit.mirror", "", "", "", err)
		}
		m.failing = err != nil
		return true
	})
}

// keep is one pass: retention once a UTC day, then the events since the watermark.
func (s *Service) keep(m *mirror) error {
	now := s.now().UTC()
	cut := now.Add(-m.keep)
	if day := now.Format(time.DateOnly); day != m.trimmed {
		if err := errors.Join(s.journal.trim(cut), trim(m.root, ".jsonl", cut)); err != nil {
			return err
		}
		m.trimmed = day
	}
	if m.root == nil {
		return nil
	}
	return s.copyEvents(m, cut.Unix())
}

// copyEvents appends the events after the watermark and since cut, oldest first, then
// moves the watermark. A crash between the two copies a few events twice; a shipper
// tells them apart by entry_hash.
func (s *Service) copyEvents(m *mirror, cut int64) error {
	net, node, rd, err := s.rows(cut, 0)
	if err != nil {
		return err
	}
	defer rd.close()
	net, node = after(net, &m.net), after(node, &m.node)
	var buf []byte
	day := m.day
	wn, wd := m.net, m.node
	flush := func() error {
		if len(buf) == 0 {
			return nil
		}
		if err := m.write(day, buf, wn, wd); err != nil {
			return err
		}
		buf = buf[:0]
		return nil
	}
	opts := protojson.MarshalOptions{UseProtoNames: true}
	for r := range walk(net, node, false) {
		ev, err := rd.event(r)
		if err != nil {
			return err
		}
		if d := time.Unix(r.t, 0).UTC().Format(time.DateOnly); d > day {
			if err := flush(); err != nil {
				return err
			}
			day = d
		}
		if buf, err = opts.MarshalAppend(buf, ev); err != nil {
			return err
		}
		buf = append(buf, '\n')
		if r.raw != nil {
			wn = r.seq
		} else {
			wd = r.seq
		}
		if len(buf) >= mirrorFlush {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// after is the rows past the watermark *seq. A watermark past the newest row means the
// source started over, so it starts over too.
func after(rows []auditRow, seq *uint64) []auditRow {
	if k := len(rows); k > 0 && rows[k-1].seq < *seq {
		*seq = 0
	}
	i, _ := slices.BinarySearchFunc(rows, *seq+1, func(r auditRow, s uint64) int { return cmp.Compare(r.seq, s) })
	return rows[i:]
}

// write appends b to day's file, syncs it, then moves the watermark to net and node.
func (m *mirror) write(day string, b []byte, net, node uint64) error {
	f, err := m.root.OpenFile(day+".jsonl", os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	m.day = day
	if err := atomicfile.WriteIn(m.root, mirrorPos, fmt.Appendf(nil, "%d %d\n", net, node)); err != nil {
		return err
	}
	m.net, m.node = net, node
	return nil
}

// open reads the watermark and the newest day file.
func (m *mirror) open() error {
	b, err := m.root.ReadFile(mirrorPos)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		if _, err := fmt.Sscanf(string(b), "%d %d\n", &m.net, &m.node); err != nil {
			return fmt.Errorf("%s: %w", mirrorPos, err)
		}
	}
	days, err := dayFiles(m.root, ".jsonl")
	if err != nil {
		return err
	}
	if len(days) > 0 {
		m.day = strings.TrimSuffix(days[len(days)-1], ".jsonl")
	}
	return nil
}

// close stops the loop, copies what came since its last pass and lets go of the folder.
func (m *mirror) close(s *Service) error {
	if m == nil {
		return nil
	}
	close(m.stop)
	<-m.done
	if m.root == nil {
		return nil
	}
	return errors.Join(s.copyEvents(m, s.now().Add(-m.keep).Unix()), m.root.Close())
}

// dayFiles is root's <YYYY-MM-DD><ext> files, oldest first.
func dayFiles(root *os.Root, ext string) ([]string, error) {
	ents, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if day, ok := strings.CutSuffix(e.Name(), ext); ok && !e.IsDir() {
			if _, err := time.Parse(time.DateOnly, day); err == nil {
				out = append(out, e.Name())
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// trim removes root's day files whose whole day is before cut, never the newest. A nil
// root has none.
func trim(root *os.Root, ext string, cut time.Time) error {
	if root == nil {
		return nil
	}
	days, err := dayFiles(root, ext)
	if err != nil {
		return err
	}
	for _, name := range days[:max(len(days)-1, 0)] {
		d, err := time.Parse(time.DateOnly, strings.TrimSuffix(name, ext))
		if err == nil && !d.Add(24*time.Hour).After(cut) {
			if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}
