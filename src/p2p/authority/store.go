// Package authority runs a network's membership log as a Raft group: the FSM appends
// committed v2 entries to a p2p.LogV2, and the group's log, keys and snapshots live in
// small files written through atomicfile.File (RFC 0014, chunk c).
package authority

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"maps"
	"os"
	"slices"
	"sync"

	"github.com/hashicorp/raft"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/p2p"
)

const (
	logFile    = "raft.log"
	stableFile = "raft.stable"
	maxRecord  = 1 << 24 // a v2 entry, a cluster configuration: far less
	recHdr     = 4 + 8 + 8 + 1 + 4
)

var (
	// errNotFound is the missing-key error Raft matches by its text.
	errNotFound = errors.New("not found")
	crcTable    = crc32.MakeTable(crc32.Castagnoli)
)

// syncLog makes an appended batch durable. It is a variable only so the tests of lease and
// Raft timing can take the disk out of the commit path: on a loaded laptop one fsync of the
// log takes up to 1.6 s, longer than a lease round (#1094).
var syncLog = func(f *os.File) error { return f.Sync() }

// Store is Raft's log and stable store. The log is a file of framed, checksummed records,
// appended and synced once per batch, and held in memory as a contiguous run; a torn tail
// is cut on open. The stable keys are one file, rewritten whole on each Set. Deleting logs, which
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

// loadLog reads the log up to the first bad record. A power loss mid-batch leaves a torn
// tail, cut short or zero-filled, with no good record after it: that tail is truncated
// away. A good record after a bad one is damage, and the store refuses to open.
func (s *Store) loadLog() error {
	b, err := s.root.ReadFile(logFile)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return err
	}
	rest := b
	for len(rest) > 0 {
		l, r, err := nextRecord(rest)
		if err != nil {
			break
		}
		if len(s.logs) > 0 && l.Index != s.logs[len(s.logs)-1].Index+1 {
			return fmt.Errorf("log %d follows %d", l.Index, s.logs[len(s.logs)-1].Index)
		}
		s.logs, rest = append(s.logs, l), r
	}
	good := int64(len(b) - len(rest))
	for i := range rest {
		if _, _, err := nextRecord(rest[i:]); err == nil {
			return fmt.Errorf("bad record at byte %d is followed by a good one at byte %d", good, good+int64(i))
		}
	}
	if s.f, err = s.root.OpenFile(logFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err != nil {
		return err
	}
	switch {
	case len(rest) > 0:
		err = errors.Join(s.f.Truncate(good), s.f.Sync())
	case missing:
		err = atomicfile.SyncDir(s.root, ".")
	}
	if err != nil {
		_ = s.f.Close()
	}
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

// appendRecord encodes l as the CRC-32C of the rest, then index, term, type, data length,
// data, extensions.
func appendRecord(b []byte, l *raft.Log) []byte {
	at := len(b)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = binary.BigEndian.AppendUint64(b, l.Index)
	b = binary.BigEndian.AppendUint64(b, l.Term)
	b = append(b, byte(l.Type))
	b = binary.BigEndian.AppendUint32(b, uint32(len(l.Data)))
	b = append(append(b, l.Data...), l.Extensions...)
	binary.BigEndian.PutUint32(b[at:], crc32.Checksum(b[at+4:], crcTable))
	return b
}

// nextRecord splits the first record off b; any frame that is not a whole record whose
// checksum matches is an error.
func nextRecord(b []byte) (raft.Log, []byte, error) {
	rec, rest, err := p2p.NextFrame(b, maxRecord)
	if err != nil {
		return raft.Log{}, nil, err
	}
	if len(rec) < recHdr || binary.BigEndian.Uint32(rec) != crc32.Checksum(rec[4:], crcTable) ||
		uint64(binary.BigEndian.Uint32(rec[21:])) > uint64(len(rec)-recHdr) {
		return raft.Log{}, nil, errors.New("bad record")
	}
	l := raft.Log{Index: binary.BigEndian.Uint64(rec[4:]), Term: binary.BigEndian.Uint64(rec[12:]), Type: raft.LogType(rec[20])}
	end := recHdr + int(binary.BigEndian.Uint32(rec[21:]))
	if end > recHdr {
		l.Data = rec[recHdr:end:end]
	}
	if end < len(rec) {
		l.Extensions = rec[end:]
	}
	return l, rest, nil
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
	if err := syncLog(s.f); err != nil {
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
	if err := atomicfile.WriteIn(s.root, logFile, s.buf); err != nil {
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

// Set stores a stable key: it rewrites the stable file, then, if that worked, memory.
func (s *Store) Set(key, val []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.stable)
	next[string(key)] = slices.Clone(val)
	var b []byte
	for _, k := range slices.Sorted(maps.Keys(next)) {
		b = p2p.AppendFrame(p2p.AppendFrame(b, []byte(k)), next[k])
	}
	if err := atomicfile.WriteIn(s.root, stableFile, b); err != nil {
		return err
	}
	s.stable = next
	return nil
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
