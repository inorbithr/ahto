package monitor

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// The ring file: a 32-byte header, then capacity samples of 8 bytes (atlas/rfc/0057
// section 4). Header: magic "AHMR", version u16, sample size u16, capacity u32, 4 spare,
// count u64 (samples ever written; the next slot is count % capacity). A sample: time as
// unix seconds u32, latency in ms u16 (saturating), class byte (error class in the low 4
// bits, HTTP status class in the high 4), flags byte (bit 0 is a pass).
const (
	sampleSize  = 8
	headerSize  = 32
	ringVersion = 1
	flushEvery  = 64 // the header is rewritten every this many samples, and at close
)

const ringMagic = "AHMR"

var errClosed = errors.New("monitor: ring closed")

// Sample is one run as the ring keeps it.
type Sample struct {
	At        uint32
	LatencyMS uint16
	Class     byte // error class (low 4 bits), status class (high 4 bits)
	Flags     byte // bit 0: pass
}

// OK reports a pass.
func (s Sample) OK() bool { return s.Flags&1 != 0 }

// ErrClass is the error class of the sample.
func (s Sample) ErrClass() uint8 { return s.Class & 0x0f }

// StatusClass is the hundreds digit of the HTTP status, 0 when there was none.
func (s Sample) StatusClass() uint8 { return s.Class >> 4 }

func (s Sample) put(b []byte) {
	binary.LittleEndian.PutUint32(b, s.At)
	binary.LittleEndian.PutUint16(b[4:], s.LatencyMS)
	b[6], b[7] = s.Class, s.Flags
}

func getSample(b []byte) Sample {
	return Sample{At: binary.LittleEndian.Uint32(b), LatencyMS: binary.LittleEndian.Uint16(b[4:]), Class: b[6], Flags: b[7]}
}

// Ring is one monitor's history file.
type Ring struct {
	mu     sync.Mutex
	f      *os.File
	cap    uint32
	count  uint64
	unsent uint32
	closed bool
	buf    [sampleSize]byte // reused by Record: no allocation per sample
	hdr    [headerSize]byte
}

// OpenRing opens the ring at path with room for capacity samples, making it when it is
// missing, and recovers the samples a crash left past the last header write. A file with
// another capacity, size or a bad header starts again empty.
func OpenRing(path string, capacity uint32) (*Ring, error) {
	if capacity == 0 {
		return nil, errors.New("monitor: a ring needs room for a sample")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	r := &Ring{f: f, cap: capacity}
	size := int64(headerSize) + int64(capacity)*sampleSize
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	fresh := st.Size() != size
	if !fresh {
		if _, err := f.ReadAt(r.hdr[:], 0); err != nil || string(r.hdr[:4]) != ringMagic ||
			binary.LittleEndian.Uint16(r.hdr[4:]) != ringVersion || binary.LittleEndian.Uint16(r.hdr[6:]) != sampleSize ||
			binary.LittleEndian.Uint32(r.hdr[8:]) != capacity {
			fresh = true
		}
	}
	if fresh {
		if err := f.Truncate(0); err != nil {
			_ = f.Close()
			return nil, err
		}
		if err := f.Truncate(size); err != nil {
			_ = f.Close()
			return nil, err
		}
		r.count = 0
	} else {
		r.count = binary.LittleEndian.Uint64(r.hdr[16:])
		if err := r.recover(); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	if err := r.writeHeader(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return r, nil
}

// recover counts the samples written after the last header write: each sits in the slot
// after the newest one and is newer than the one before it. At most flushEvery of them.
func (r *Ring) recover() error {
	var prev, cur [sampleSize]byte
	for range flushEvery {
		if r.count == 0 {
			if _, err := r.f.ReadAt(cur[:], r.off(0)); err != nil {
				return err
			}
			if getSample(cur[:]).At == 0 {
				return nil
			}
		} else {
			if _, err := r.f.ReadAt(prev[:], r.off(r.count-1)); err != nil {
				return err
			}
			if _, err := r.f.ReadAt(cur[:], r.off(r.count)); err != nil {
				return err
			}
			if getSample(cur[:]).At <= getSample(prev[:]).At {
				return nil
			}
		}
		r.count++
	}
	return nil
}

func (r *Ring) off(n uint64) int64 { return headerSize + int64(n%uint64(r.cap))*sampleSize }

func (r *Ring) writeHeader() error {
	copy(r.hdr[:4], ringMagic)
	binary.LittleEndian.PutUint16(r.hdr[4:], ringVersion)
	binary.LittleEndian.PutUint16(r.hdr[6:], sampleSize)
	binary.LittleEndian.PutUint32(r.hdr[8:], r.cap)
	binary.LittleEndian.PutUint64(r.hdr[16:], r.count)
	r.unsent = 0
	_, err := r.f.WriteAt(r.hdr[:], 0)
	return err
}

// Record writes one sample at the head. It allocates nothing: the 8 bytes go through a
// buffer the ring owns. The lock is for a reader walking the file while a run records.
func (r *Ring) Record(s Sample) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errClosed
	}
	s.put(r.buf[:])
	if _, err := r.f.WriteAt(r.buf[:], r.off(r.count)); err != nil {
		return err
	}
	r.count++
	if r.unsent++; r.unsent >= flushEvery {
		return r.writeHeader()
	}
	return nil
}

// Count is the number of samples ever written.
func (r *Ring) Count() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}

// Latest is the newest sample kept; false when there is none. It reads one slot.
func (r *Ring) Latest() (Sample, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.count == 0 {
		return Sample{}, false
	}
	var b [sampleSize]byte
	if _, err := r.f.ReadAt(b[:], r.off(r.count-1)); err != nil {
		return Sample{}, false
	}
	return getSample(b[:]), true
}

// Samples appends the samples kept, oldest first, to dst.
func (r *Ring) Samples(dst []Sample) ([]Sample, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return dst, errClosed
	}
	n := min(r.count, uint64(r.cap))
	if n == 0 {
		return dst, nil
	}
	body := make([]byte, int(r.cap)*sampleSize)
	if _, err := r.f.ReadAt(body, headerSize); err != nil && !errors.Is(err, io.EOF) {
		return dst, fmt.Errorf("monitor: read history: %w", err)
	}
	for i := r.count - n; i < r.count; i++ {
		slot := int(i%uint64(r.cap)) * sampleSize
		dst = append(dst, getSample(body[slot:slot+sampleSize]))
	}
	return dst, nil
}

// Close writes the header and closes the file. A second Close does nothing.
func (r *Ring) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	err := r.writeHeader()
	return errors.Join(err, r.f.Close())
}
