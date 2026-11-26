package p2p

import (
	"encoding/binary"
	"errors"
	"io"
)

// ErrShortFrame is a frame that runs past the end of its buffer: a torn tail when it is the
// last thing in a file that was being appended to.
var ErrShortFrame = errors.New("p2p: short frame")

// AppendFrame appends rec to b behind its u32 big-endian length, the framing of the v2 log
// file and of the authority group's files.
func AppendFrame(b, rec []byte) []byte {
	return append(binary.BigEndian.AppendUint32(b, uint32(len(rec))), rec...)
}

// NextFrame splits the first frame off b. A frame longer than limit is an error; one cut
// short by the end of b is ErrShortFrame. rec aliases b and has no spare capacity.
func NextFrame(b []byte, limit uint32) (rec, rest []byte, err error) {
	n, err := frameLen(b, limit)
	if err != nil {
		return nil, nil, err
	}
	if 4+n > len(b) {
		return nil, nil, ErrShortFrame
	}
	return b[4 : 4+n : 4+n], b[4+n:], nil
}

// ReadFrame reads one frame from r, for a frame that heads a stream.
func ReadFrame(r io.Reader, limit uint32) ([]byte, error) {
	var h [4]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	n, err := frameLen(h[:], limit)
	if err != nil {
		return nil, err
	}
	rec := make([]byte, n)
	_, err = io.ReadFull(r, rec)
	return rec, err
}

func frameLen(b []byte, limit uint32) (int, error) {
	if len(b) < 4 {
		return 0, ErrShortFrame
	}
	n := binary.BigEndian.Uint32(b) // bounded before int: on 32 bits it could go negative
	if n > limit {
		return 0, errors.New("p2p: frame too long")
	}
	return int(n), nil
}
