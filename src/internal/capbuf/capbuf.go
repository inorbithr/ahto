// Package capbuf keeps the first bytes written to it, up to a cap. Its counterpart that
// keeps the last bytes is package tail.
package capbuf

import "errors"

// ErrFull is the error of a write past Max on a Buffer with Fail set.
var ErrFull = errors.New("capbuf: over the size limit")

// Buffer is an io.Writer that keeps the first Max bytes written to it. A write past Max
// sets Over; it keeps what still fits and drops the rest, or, with Fail set, keeps none of
// that write and fails it with ErrFull, which stops an io.Copy or a command's output. The
// zero value keeps nothing. It is not safe for concurrent use.
type Buffer struct {
	Max  int
	Fail bool

	b    []byte
	over bool
}

// Write keeps p, or as much of it as fits.
func (c *Buffer) Write(p []byte) (int, error) {
	room := c.Max - len(c.b)
	if len(p) <= room {
		c.b = append(c.b, p...)
		return len(p), nil
	}
	c.over = true
	if c.Fail {
		return 0, ErrFull
	}
	if room > 0 {
		c.b = append(c.b, p[:room]...)
	}
	return len(p), nil
}

// Bytes is what is kept. It is not a copy.
func (c *Buffer) Bytes() []byte { return c.b }

// String is what is kept, as text.
func (c *Buffer) String() string { return string(c.b) }

// Over reports whether a write went past Max.
func (c *Buffer) Over() bool { return c.over }
