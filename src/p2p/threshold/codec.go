//go:build threshold_spike

package threshold

import (
	"encoding/binary"
	"errors"
)

// maxChunk is how much of a record's body one log field holds. The real log refuses a field
// over maxFieldV2 (1024) until KindMinReader 3; the chunks stay under it, so the spike runs
// on the real log with no reader change (sizes are measured in the tests).
const (
	maxChunk  = 1000
	maxFields = 7 // the most fields a log entry carries (logv2.go)
)

var errShort = errors.New("threshold: short or trailing bytes")

// w builds a canonical encoding: big endian integers, length-prefixed byte strings.
type w struct{ b []byte }

func (x *w) u8(v uint8) *w     { x.b = append(x.b, v); return x }
func (x *w) u16(v uint16) *w   { x.b = binary.BigEndian.AppendUint16(x.b, v); return x }
func (x *w) u64(v uint64) *w   { x.b = binary.BigEndian.AppendUint64(x.b, v); return x }
func (x *w) raw(v []byte) *w   { x.b = append(x.b, v...); return x }
func (x *w) bytes(v []byte) *w { return x.u16(uint16(len(v))).raw(v) } //nolint:gosec // a field is at most 4 KiB
func (x *w) str(v string) *w   { return x.bytes([]byte(v)) }
func (x *w) i64(v int64) *w    { return x.u64(uint64(v)) } //nolint:gosec // unix seconds
func (x *w) out() []byte       { return x.b }

// r reads what w wrote; the first short read sets err and every later read answers zero.
type r struct {
	b   []byte
	err error
}

func (x *r) take(n int) []byte {
	if x.err != nil || n < 0 || len(x.b) < n {
		x.err = errShort
		return nil
	}
	v := x.b[:n]
	x.b = x.b[n:]
	return v
}

func (x *r) u8() uint8 {
	if v := x.take(1); v != nil {
		return v[0]
	}
	return 0
}

func (x *r) u16() uint16 {
	if v := x.take(2); v != nil {
		return binary.BigEndian.Uint16(v)
	}
	return 0
}

func (x *r) u64() uint64 {
	if v := x.take(8); v != nil {
		return binary.BigEndian.Uint64(v)
	}
	return 0
}

func (x *r) i64() int64       { return int64(x.u64()) } //nolint:gosec // unix seconds
func (x *r) raw(n int) []byte { return x.take(n) }
func (x *r) bytes() []byte    { return x.take(int(x.u16())) }
func (x *r) str() string      { return string(x.bytes()) }

// done reports whether everything was read and nothing was left over.
func (x *r) done() error {
	if x.err == nil && len(x.b) != 0 {
		return errShort
	}
	return x.err
}

// fields splits a record into log fields: F0 the header, then the body in chunks.
func fields(hdr, body []byte) ([][]byte, error) {
	if len(hdr) > maxChunk {
		return nil, errors.New("threshold: header too long for a field")
	}
	f := [][]byte{hdr}
	for len(body) > 0 {
		n := min(len(body), maxChunk)
		f, body = append(f, body[:n]), body[n:]
	}
	if len(f) > maxFields {
		return nil, errors.New("threshold: record needs more than 7 fields")
	}
	return f, nil
}

// joinFields is the body of a record's fields after the header. The split is canonical:
// every chunk but the last is exactly maxChunk bytes and the last is not empty, so one body
// has one encoding and one request id.
func joinFields(f [][]byte) (hdr, body []byte, err error) {
	if len(f) == 0 {
		return nil, nil, errShort
	}
	for i, c := range f[1:] {
		last := i == len(f)-2
		if (!last && len(c) != maxChunk) || len(c) == 0 || len(c) > maxChunk {
			return nil, nil, errors.New("threshold: the body is not split into canonical chunks")
		}
		body = append(body, c...)
	}
	return f[0], body, nil
}
