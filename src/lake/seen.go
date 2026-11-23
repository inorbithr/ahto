package lake

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sort"
)

// The seen index is a sorted file of the object ids the lake holds, one per object kind
// and hash format, so a crawl skips what an earlier one wrote (atlas/rfc/0004, Seen
// index). Layout, little-endian:
//
//	0    8 bytes  magic "AHTOSEEN"
//	8    uint16   version, 1
//	10   uint8    hash length, 20 or 32
//	11   uint8    kind: 1 commit, 2 tree, 3 blob, 4 tag, 5 diffed commit, 6 file version
//	12   uint64   count
//	20   256 x uint64  fanout: fanout[b] is the number of ids whose first byte is <= b
//	2068 count x hash length  the ids, sorted, unique
const (
	seenMagic   = "AHTOSEEN"
	seenVersion = 1
	seenHeader  = 20 + 256*8
)

// SeenKind is the object kind a seen index holds.
type SeenKind uint8

// Seen kinds.
const (
	SeenCommit SeenKind = 1 + iota
	SeenTree
	SeenBlob
	SeenTag
	// SeenDiffed holds the commits whose changes the lake has.
	SeenDiffed
	// SeenFileVersion holds a hash of each file_versions key (path, blob, mode).
	SeenFileVersion
)

// Seen is an open seen index. It is read-only and safe for concurrent use.
type Seen struct {
	data    []byte
	release func() error
	hashLen int
	kind    SeenKind
	count   int
	fanout  [256]uint64
}

// OpenSeen opens the seen index name in root, mapping it into memory where the system
// allows.
func OpenSeen(root *os.Root, name string) (*Seen, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() < seenHeader {
		return nil, fmt.Errorf("lake: seen index %s: %d bytes is shorter than the header", name, info.Size())
	}
	data, release, err := mapFile(f, info.Size())
	if err != nil {
		return nil, fmt.Errorf("lake: seen index %s: %w", name, err)
	}
	s := &Seen{data: data, release: release}
	if err := s.parse(); err != nil {
		_ = release()
		return nil, fmt.Errorf("lake: seen index %s: %w", name, err)
	}
	return s, nil
}

func (s *Seen) parse() error {
	d := s.data
	if string(d[:8]) != seenMagic {
		return errors.New("not a seen index")
	}
	if v := binary.LittleEndian.Uint16(d[8:]); v != seenVersion {
		return fmt.Errorf("version %d is not %d", v, seenVersion)
	}
	s.hashLen, s.kind = int(d[10]), SeenKind(d[11])
	if s.hashLen != 20 && s.hashLen != 32 {
		return fmt.Errorf("hash length %d is not 20 or 32", s.hashLen)
	}
	if s.kind < SeenCommit || s.kind > SeenFileVersion {
		return fmt.Errorf("kind %d is unknown", s.kind)
	}
	count := binary.LittleEndian.Uint64(d[12:])
	body := len(d) - seenHeader                                 // not negative: OpenSeen checked the size
	if body%s.hashLen != 0 || count != uint64(body/s.hashLen) { //nolint:gosec // body is not negative
		return fmt.Errorf("count %d does not match the file size %d", count, len(d))
	}
	var prev uint64
	for i := range 256 {
		s.fanout[i] = binary.LittleEndian.Uint64(d[20+8*i:])
		if s.fanout[i] < prev {
			return errors.New("fanout is not monotonic")
		}
		prev = s.fanout[i]
	}
	if prev != count {
		return errors.New("fanout does not end at the count")
	}
	s.count = int(count) //nolint:gosec // bounded by the file size
	return nil
}

// Count is the number of ids.
func (s *Seen) Count() int { return s.count }

// HashLen is the length of each id in bytes.
func (s *Seen) HashLen() int { return s.hashLen }

// Kind is the object kind of the ids.
func (s *Seen) Kind() SeenKind { return s.kind }

func (s *Seen) id(i int) []byte {
	off := seenHeader + i*s.hashLen
	return s.data[off : off+s.hashLen]
}

// Has reports whether id is in the index: the fanout bounds the range, a binary search
// finds it.
func (s *Seen) Has(id []byte) bool {
	if s == nil || len(id) != s.hashLen || s.count == 0 {
		return false
	}
	lo := 0
	if id[0] > 0 {
		lo = int(s.fanout[id[0]-1]) //nolint:gosec // bounded by count
	}
	hi := int(s.fanout[id[0]]) //nolint:gosec // bounded by count
	i := lo + sort.Search(hi-lo, func(j int) bool { return bytes.Compare(s.id(lo+j), id) >= 0 })
	return i < hi && bytes.Equal(s.id(i), id)
}

// Close unmaps the file.
func (s *Seen) Close() error {
	if s == nil || s.release == nil {
		return nil
	}
	err := s.release()
	s.release, s.data = nil, nil
	return err
}

// MergeSeen writes out, the union of old (which may be nil) and added, which must be
// sorted, unique and of hashLen bytes each. It streams both inputs, so memory stays at
// the size of added. The file appears under out only when complete.
func MergeSeen(root *os.Root, old *Seen, kind SeenKind, hashLen int, added [][]byte, out string) error {
	if old != nil && (old.hashLen != hashLen || old.kind != kind) {
		return fmt.Errorf("lake: merging %d-byte kind %d ids into a %d-byte kind %d index", hashLen, kind, old.hashLen, old.kind)
	}
	if hashLen != 20 && hashLen != 32 {
		return fmt.Errorf("lake: hash length %d is not 20 or 32", hashLen)
	}
	for i, id := range added {
		if len(id) != hashLen {
			return fmt.Errorf("lake: added id %d has %d bytes, not %d", i, len(id), hashLen)
		}
		if i > 0 && bytes.Compare(added[i-1], id) >= 0 {
			return fmt.Errorf("lake: added ids are not sorted and unique at %d", i)
		}
	}
	tmp := out + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	fail := func(err error) error {
		_ = f.Close()
		_ = root.Remove(tmp)
		return fmt.Errorf("lake: writing %s: %w", out, err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	if _, err := w.Write(make([]byte, seenHeader)); err != nil {
		return fail(err)
	}
	var fanout [256]uint64
	var count uint64
	emit := func(id []byte) error {
		fanout[id[0]]++
		count++
		_, err := w.Write(id)
		return err
	}
	i, j, n := 0, 0, 0
	if old != nil {
		n = old.count
	}
	for i < n || j < len(added) {
		var next []byte
		switch {
		case j == len(added):
			next = old.id(i)
			i++
		case i == n:
			next = added[j]
			j++
		default:
			c := bytes.Compare(old.id(i), added[j])
			next = old.id(i)
			if c >= 0 {
				next = added[j]
				j++
			}
			if c <= 0 {
				i++
			}
		}
		if err := emit(next); err != nil {
			return fail(err)
		}
	}
	if err := w.Flush(); err != nil {
		return fail(err)
	}
	hdr := make([]byte, seenHeader)
	copy(hdr, seenMagic)
	binary.LittleEndian.PutUint16(hdr[8:], seenVersion)
	hdr[10], hdr[11] = byte(hashLen), byte(kind) //nolint:gosec // hashLen is 20 or 32, checked above
	binary.LittleEndian.PutUint64(hdr[12:], count)
	var sum uint64
	for b := range 256 {
		sum += fanout[b]
		binary.LittleEndian.PutUint64(hdr[20+8*b:], sum)
	}
	if _, err := f.WriteAt(hdr, 0); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmp)
		return fmt.Errorf("lake: %w", err)
	}
	if err := root.Rename(tmp, out); err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	return nil
}
