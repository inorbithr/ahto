package p2p

import (
	"errors"
	"fmt"
	"os"
)

// entries holds a LogV2's raw entries. In memory it is the slice of entries; once a log
// spills (LogV2.Spill) the bytes live in a file of u32-framed entries, the same form as a
// log file, and memory holds only where each frame starts (8 bytes an entry), so the heap
// no longer grows with the log (RFC 0014, "Raw entries on disk"). The file is this node's
// own cache: it is rewritten from the snapshot at every start and Restore, never read as
// a source of truth by the next process. Not safe for concurrent use; the log's lock
// covers it.
type entries struct {
	mem  [][]byte // memory mode
	f    *os.File // file mode when not nil
	offs offsets  // file mode: where each frame starts
	size int64    // file mode: the end of the last frame
}

// offsets is the start of each frame in the entry file, kept as 4 bytes an entry: every
// offsetBlock-th start is a full int64 and the rest are the distance from it. A block is
// at most offsetBlock * (4 + maxEntry) bytes, far under 4 GiB, so a distance always fits.
type offsets struct {
	base  []int64
	delta []uint32
}

const offsetBlock = 1024

func (o *offsets) len() int { return len(o.delta) }

func (o *offsets) at(i int) int64 { return o.base[i/offsetBlock] + int64(o.delta[i]) }

func (o *offsets) push(v int64) {
	i := len(o.delta)
	if i%offsetBlock == 0 {
		o.base = append(o.base, v)
	}
	o.delta = append(o.delta, uint32(v-o.base[i/offsetBlock]))
}

func (o *offsets) pop() {
	i := len(o.delta) - 1
	o.delta = o.delta[:i]
	if i%offsetBlock == 0 {
		o.base = o.base[:len(o.base)-1]
	}
}

var errSpillRead = errors.New("p2p: the entry file is unreadable")

func (s *entries) len() int {
	if s.f != nil {
		return s.offs.len()
	}
	return len(s.mem)
}

// end is where entry i's frame ends.
func (s *entries) end(i int) int64 {
	if i+1 < s.offs.len() {
		return s.offs.at(i + 1)
	}
	return s.size
}

// at is entry i. The bytes are the log's in memory mode and a fresh copy from the file in
// file mode; the caller must not change them.
func (s *entries) at(i int) ([]byte, error) {
	if s.f == nil {
		return s.mem[i], nil
	}
	o := s.offs.at(i)
	buf := make([]byte, s.end(i)-o)
	if _, err := s.f.ReadAt(buf, o); err != nil {
		return nil, fmt.Errorf("%w: entry %d: %w", errSpillRead, i, err)
	}
	return buf[4:len(buf):len(buf)], nil
}

// from is entries n on, in one read. In file mode they are slices of one buffer.
func (s *entries) from(n int) ([][]byte, error) {
	if n >= s.len() {
		return nil, nil
	}
	if s.f == nil {
		return append([][]byte(nil), s.mem[n:]...), nil
	}
	o := s.offs.at(n)
	buf := make([]byte, s.size-o)
	if _, err := s.f.ReadAt(buf, o); err != nil {
		return nil, fmt.Errorf("%w: %w", errSpillRead, err)
	}
	out := make([][]byte, 0, s.offs.len()-n)
	for len(buf) > 0 {
		rec, rest, err := NextFrame(buf, maxEntry)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errSpillRead, err)
		}
		out, buf = append(out, rec), rest
	}
	return out, nil
}

// add appends raw as the next entry.
func (s *entries) add(raw []byte) error {
	if s.f == nil {
		s.mem = append(s.mem, raw)
		return nil
	}
	fr := AppendFrame(nil, raw)
	if _, err := s.f.WriteAt(fr, s.size); err != nil {
		return err
	}
	s.offs.push(s.size)
	s.size += int64(len(fr))
	return nil
}

// pop drops the last entry, which add just took and the log then refused.
func (s *entries) pop() {
	if s.f == nil {
		s.mem = s.mem[:len(s.mem)-1]
		return
	}
	s.size = s.offs.at(s.offs.len() - 1)
	s.offs.pop()
}

// framed is every entry in the log file form.
func (s *entries) framed() ([]byte, error) {
	if s.f != nil {
		buf := make([]byte, s.size)
		if _, err := s.f.ReadAt(buf, 0); err != nil {
			return nil, fmt.Errorf("%w: %w", errSpillRead, err)
		}
		return buf, nil
	}
	size := 0
	for _, r := range s.mem {
		size += 4 + len(r)
	}
	buf := make([]byte, 0, size)
	for _, r := range s.mem {
		buf = AppendFrame(buf, r)
	}
	return buf, nil
}

// replace makes the entries raws, whose frames are b. In file mode b is written over the
// file; on a write error nothing has changed in memory.
func (s *entries) replace(raws [][]byte, b []byte) error {
	if s.f == nil {
		s.mem = raws
		return nil
	}
	if err := s.f.Truncate(0); err != nil {
		return err
	}
	if _, err := s.f.WriteAt(b, 0); err != nil {
		s.offs, s.size = offsets{}, 0
		return err
	}
	s.offs, s.size = offsets{base: make([]int64, 0, len(raws)/offsetBlock+1), delta: make([]uint32, 0, len(raws))}, int64(len(b))
	var o int64
	for _, r := range raws {
		s.offs.push(o)
		o += int64(4 + len(r))
	}
	return nil
}

// spill moves the entries into a new file at path, which an earlier one is replaced by.
func (s *entries) spill(path string) error {
	if s.f != nil {
		return errors.New("p2p: the log already spills")
	}
	b, _ := s.framed()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	n := s.mem
	s.f = f
	if err := s.replace(n, b); err != nil {
		s.f, s.mem = nil, n
		return errors.Join(err, f.Close())
	}
	s.mem = nil
	return nil
}

// unspill reads the entries back into memory and closes the file, so the log stays usable
// after its owner is gone. When the file cannot be read it stays open and the error says so.
func (s *entries) unspill() error {
	if s.f == nil {
		return nil
	}
	raws, err := s.from(0)
	if err != nil {
		return err
	}
	f := s.f
	s.mem, s.f, s.offs, s.size = raws, nil, offsets{}, 0
	return f.Close()
}
