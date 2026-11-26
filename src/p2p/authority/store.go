// Package authority runs a network's membership log as a Raft group: the FSM appends
// committed v2 entries to a p2p.LogV2, and the group's log, keys and snapshots live in
// small files written through adapters.AtomicFile (RFC 0014, chunk c).
package authority

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"sync"

	"github.com/hashicorp/raft"

	"github.com/0x19/ahto/src/adapters"
	"github.com/0x19/ahto/src/p2p"
)

const (
	logFile    = "raft.log"
	stableFile = "raft.stable"
	maxRecord  = 1 << 24 // a v2 entry, a cluster configuration: far less
	recHdr     = 8 + 8 + 1 + 4
)

// errNotFound is the missing-key error Raft matches by its text.
var errNotFound = errors.New("not found")

// Store is Raft's log and stable store. The log is a file of framed records, appended and
// synced once per batch, and held in memory as a contiguous run; a torn tail is cut on
// open. The stable keys are one file, rewritten whole on each Set. Deleting logs, which
// Raft does after a snapshot or on a conflict, rewrites the log file.
type Store struct {
	mu       sync.Mutex
	root     *os.Root
	f        *os.File // the log file, open for appending
	logs     []raft.Log
	rec, buf []byte // reused encode buffers
	stable   map[string][]byte
	err      error // a failed append; the file may hold half a batch, so nothing more is written
}

// OpenStore opens the store in root, which it does not own.
func OpenStore(root *os.Root) (*Store, error) {
	s := &Store{root: root, stable: map[string][]byte{}}
	if err := s.loadStable(); err != nil {
		return nil, fmt.Errorf("authority: %s: %w", stableFile, err)
	}
	if err := s.loadLog(); err != nil {
		return nil, fmt.Errorf("authority: %s: %w", logFile, err)
	}
	return s, nil
}

func (s *Store) loadLog() error {
	b, err := s.root.ReadFile(logFile)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return err
	}
	rest := b
	for len(rest) > 0 {
		rec, r, err := p2p.NextFrame(rest, maxRecord)
		if errors.Is(err, p2p.ErrShortFrame) {
			break // a torn tail: the batch was never acknowledged
		}
		if err != nil {
			return err
		}
		l, err := parseRecord(rec)
		if err != nil {
			return err
		}
		if len(s.logs) > 0 && l.Index != s.logs[len(s.logs)-1].Index+1 {
			return fmt.Errorf("log %d follows %d", l.Index, s.logs[len(s.logs)-1].Index)
		}
		s.logs, rest = append(s.logs, l), r
	}
	if missing || len(rest) > 0 {
		if err := adapters.WriteAtomic(s.root, logFile, b[:len(b)-len(rest)]); err != nil {
			return err
		}
	}
	s.f, err = s.root.OpenFile(logFile, os.O_WRONLY|os.O_APPEND, 0)
	return err
}

func (s *Store) loadStable() error {
	b, err := s.root.ReadFile(stableFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for err == nil && len(b) > 0 {
		var k, v []byte
		if k, b, err = p2p.NextFrame(b, maxRecord); err == nil {
			v, b, err = p2p.NextFrame(b, maxRecord)
		}
		s.stable[string(k)] = v
	}
	return err
}

// appendRecord encodes l as index, term, type, data length, data, extensions.
func appendRecord(b []byte, l *raft.Log) []byte {
	b = binary.BigEndian.AppendUint64(b, l.Index)
	b = binary.BigEndian.AppendUint64(b, l.Term)
	b = append(b, byte(l.Type))
	b = binary.BigEndian.AppendUint32(b, uint32(len(l.Data)))
	return append(append(b, l.Data...), l.Extensions...)
}

func parseRecord(b []byte) (raft.Log, error) {
	if len(b) < recHdr || uint64(binary.BigEndian.Uint32(b[17:])) > uint64(len(b)-recHdr) {
		return raft.Log{}, errors.New("bad record")
	}
	l := raft.Log{Index: binary.BigEndian.Uint64(b), Term: binary.BigEndian.Uint64(b[8:]), Type: raft.LogType(b[16])}
	end := recHdr + int(binary.BigEndian.Uint32(b[17:]))
	if end > recHdr {
		l.Data = b[recHdr:end:end]
	}
	if end < len(b) {
		l.Extensions = b[end:]
	}
	return l, nil
}

// FirstIndex is the index of the first log, 0 when there is none.
func (s *Store) FirstIndex() (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.logs) == 0 {
		return 0, nil
	}
	return s.logs[0].Index, nil
}

// LastIndex is the index of the last log, 0 when there is none.
func (s *Store) LastIndex() (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last(), nil
}

// GetLog fills log with the log at index, or is raft.ErrLogNotFound.
func (s *Store) GetLog(index uint64, log *raft.Log) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.logs) == 0 || index < s.logs[0].Index || index-s.logs[0].Index >= uint64(len(s.logs)) {
		return raft.ErrLogNotFound
	}
	*log = s.logs[index-s.logs[0].Index]
	return nil
}

// StoreLog is StoreLogs of one log.
func (s *Store) StoreLog(log *raft.Log) error { return s.StoreLogs([]*raft.Log{log}) }

// StoreLogs appends logs, which must continue the last index, and syncs once. The store
// keeps the logs' data; the caller must not change it.
func (s *Store) StoreLogs(logs []*raft.Log) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.buf = s.buf[:0]
	next := s.last() + 1
	for i, l := range logs {
		if (i > 0 || len(s.logs) > 0) && l.Index != next {
			return fmt.Errorf("authority: log %d does not follow %d", l.Index, next-1)
		}
		next = l.Index + 1
		s.rec = appendRecord(s.rec[:0], l)
		s.buf = p2p.AppendFrame(s.buf, s.rec)
	}
	if _, err := s.f.Write(s.buf); err != nil {
		s.err = err
		return err
	}
	if err := s.f.Sync(); err != nil {
		s.err = err
		return err
	}
	for _, l := range logs {
		s.logs = append(s.logs, *l)
	}
	return nil
}

// last is the last index, 0 when there is none. The caller holds the lock.
func (s *Store) last() uint64 {
	if len(s.logs) == 0 {
		return 0
	}
	return s.logs[len(s.logs)-1].Index
}

// DeleteRange deletes the logs from lo to hi, inclusive: a prefix after a snapshot, a
// suffix on a conflict, or all of them. Raft deletes nothing else.
func (s *Store) DeleteRange(lo, hi uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if len(s.logs) == 0 {
		return nil
	}
	first, last := s.logs[0].Index, s.last()
	switch {
	case hi < first || lo > last:
		return nil
	case lo <= first && hi >= last:
		s.logs = nil
	case lo <= first:
		s.logs = slices.Clone(s.logs[hi-first+1:])
	case hi >= last:
		s.logs = s.logs[: lo-first : lo-first]
	default:
		return fmt.Errorf("authority: delete %d-%d is inside the log", lo, hi)
	}
	s.buf = s.buf[:0]
	for i := range s.logs {
		s.rec = appendRecord(s.rec[:0], &s.logs[i])
		s.buf = p2p.AppendFrame(s.buf, s.rec)
	}
	if err := adapters.WriteAtomic(s.root, logFile, s.buf); err != nil {
		s.err = err
		return err
	}
	_ = s.f.Close() // the old file is replaced
	f, err := s.root.OpenFile(logFile, os.O_WRONLY|os.O_APPEND, 0)
	s.f, s.err = f, err
	return err
}

// IsMonotonic tells Raft the log has no gaps, so it deletes every log after restoring a
// snapshot instead of leaving one.
func (s *Store) IsMonotonic() bool { return true }

// Set stores a stable key and rewrites the stable file.
func (s *Store) Set(key, val []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stable[string(key)] = slices.Clone(val)
	var b []byte
	for _, k := range slices.Sorted(maps.Keys(s.stable)) {
		b = p2p.AppendFrame(p2p.AppendFrame(b, []byte(k)), s.stable[k])
	}
	return adapters.WriteAtomic(s.root, stableFile, b)
}

// Get is a stable key's value; a missing key is an error whose text is "not found".
func (s *Store) Get(key []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.stable[string(key)]
	if !ok {
		return nil, errNotFound
	}
	return v, nil
}

// SetUint64 is Set of v as 8 big-endian bytes.
func (s *Store) SetUint64(key []byte, v uint64) error {
	return s.Set(key, binary.BigEndian.AppendUint64(nil, v))
}

// GetUint64 is Get of a value SetUint64 stored.
func (s *Store) GetUint64(key []byte) (uint64, error) {
	v, err := s.Get(key)
	if err != nil {
		return 0, err
	}
	if len(v) != 8 {
		return 0, fmt.Errorf("authority: %q is not a uint64", key)
	}
	return binary.BigEndian.Uint64(v), nil
}

// Close closes the log file.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.f.Close()
}
