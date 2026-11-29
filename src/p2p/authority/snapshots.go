package authority

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/hashicorp/raft"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/p2p"
)

const (
	keepSnapshots = 2
	maxMeta       = 1 << 20
)

// Snapshots is Raft's snapshot store: one file per snapshot, named by its index and term,
// that holds a framed JSON raft.SnapshotMeta and then the FSM's bytes. A snapshot appears
// only when its sink closes; the newest two are kept.
type Snapshots struct{ root *os.Root }

// OpenSnapshots opens the store in root, which it does not own, and removes the temporary
// files of snapshots a crash left unfinished.
func OpenSnapshots(root *os.Root) (*Snapshots, error) {
	s := &Snapshots{root: root}
	names, err := fs.Glob(root.FS(), "*.tmp")
	for _, n := range names {
		err = errors.Join(err, root.Remove(n))
	}
	return s, err
}

type sink struct {
	*adapters.AtomicFile
	meta   raft.SnapshotMeta
	snaps  *Snapshots
	closed bool
}

func (k *sink) ID() string { return k.meta.ID }

// Cancel removes the unfinished snapshot; a Close after it does nothing.
func (k *sink) Cancel() error {
	k.closed = true
	return k.Abort()
}

// Close makes the snapshot appear and removes all but the newest. Persist closes the sink
// and Raft closes it again, so a second Close, or one after Cancel, does nothing.
func (k *sink) Close() error {
	if k.closed {
		return nil
	}
	k.closed = true
	if err := k.Commit(); err != nil {
		return err
	}
	return k.snaps.prune()
}

// Create starts a snapshot at index and term of configuration cfg.
func (s *Snapshots) Create(version raft.SnapshotVersion, index, term uint64, cfg raft.Configuration,
	cfgIndex uint64, _ raft.Transport) (raft.SnapshotSink, error) {
	meta := raft.SnapshotMeta{Version: version, ID: fmt.Sprintf("%020d-%020d.snap", index, term),
		Index: index, Term: term, Configuration: cfg, ConfigurationIndex: cfgIndex}
	hdr, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	f, err := adapters.CreateAtomic(s.root, meta.ID)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(p2p.AppendFrame(nil, hdr)); err != nil {
		_ = f.Abort()
		return nil, err
	}
	return &sink{AtomicFile: f, meta: meta, snaps: s}, nil
}

// List is the snapshots, newest first. One that does not open is skipped, as Raft's
// FileSnapshotStore does, so Raft restores from an older one.
func (s *Snapshots) List() ([]*raft.SnapshotMeta, error) {
	ids, err := s.ids()
	var out []*raft.SnapshotMeta
	for _, id := range ids {
		meta, rc, err := s.Open(id)
		if err != nil {
			continue
		}
		_ = rc.Close()
		out = append(out, meta)
	}
	return out, err
}

// Open is a snapshot's meta and its FSM bytes.
func (s *Snapshots) Open(id string) (*raft.SnapshotMeta, io.ReadCloser, error) {
	f, err := s.root.Open(id)
	if err != nil {
		return nil, nil, err
	}
	meta, err := readMeta(f)
	if err != nil {
		_ = f.Close()
		return nil, nil, fmt.Errorf("authority: snapshot %s: %w", id, err)
	}
	return meta, f, nil
}

func readMeta(f *os.File) (*raft.SnapshotMeta, error) {
	hdr, err := p2p.ReadFrame(f, maxMeta)
	if err != nil {
		return nil, err
	}
	meta := &raft.SnapshotMeta{}
	if err := json.Unmarshal(hdr, meta); err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	meta.Size = st.Size() - 4 - int64(len(hdr))
	return meta, nil
}

// ids is the snapshot file names, newest first.
func (s *Snapshots) ids() ([]string, error) {
	names, err := fs.Glob(s.root.FS(), "*.snap")
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(b, a) })
	return names, err
}

func (s *Snapshots) prune() error {
	ids, err := s.ids()
	for _, id := range ids[min(keepSnapshots, len(ids)):] {
		err = errors.Join(err, s.root.Remove(id))
	}
	return err
}
