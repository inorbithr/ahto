package agenttap

import (
	"bytes"
	"io"
)

// Decoder reads a reply as it streams past and keeps a Turn of what it said. It is an
// io.Writer, so the gateway tees the response body into it; it never fails a write and
// never holds more than one event. Write the stream, then Close. A reply that is not
// streamed is read whole with Body. Reset readies it for the next reply; it allocates
// only while its buffers grow, so a decoder reused across replies does not allocate.
type Decoder struct {
	Turn
	// Each, when set, is called with the data of every event that does not end the reply
	// (the "[DONE]" of a chat stream, the last event of the others), after the Turn has
	// read it. It returns false to stop Stream. The slice is the decoder's own and is valid
	// only during the call. The decoder still counts the event itself, so a caller that
	// needs the content (a text delta, a tool call's arguments) reads it here and takes
	// token counts from the Turn.
	Each    func(data []byte) bool
	format  Format
	part    []byte // a line not yet ended
	data    []byte // the event's data lines, joined with '\n'
	hasData bool   // the event has a data field, perhaps empty
	skipLF  bool   // the last write ended in '\r'; a '\n' that starts the next ends the same line
	over    bool   // the event passed MaxEvent
	long    bool   // the line passed MaxEvent; skip to its end
	stop    bool   // Each asked to stop, or the reply ended; Stream returns
	buf     []byte // Stream's read buffer
}

// NewDecoder returns a decoder for replies in format f.
func NewDecoder(f Format) *Decoder {
	return &Decoder{format: f}
}

// Reset readies the decoder for a new reply in format f.
func (d *Decoder) Reset(f Format) {
	d.reset()
	d.format = f
	d.part, d.data = keep(d.part), keep(d.data)
	d.hasData, d.skipLF, d.over, d.long, d.stop = false, false, false, false, false
	d.buf = keep(d.buf)
}

// keep empties b, letting go of it when it grew past keepCap.
func keep(b []byte) []byte {
	if cap(b) > keepCap {
		return nil
	}
	return b[:0]
}

// Write reads p as the next bytes of an event stream. It always takes all of p.
func (d *Decoder) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	d.Bytes += int64(n)
	if d.skipLF && len(p) > 0 && p[0] == '\n' {
		p = p[1:]
	}
	d.skipLF = false
	for len(p) > 0 {
		i := indexEOL(p)
		if i < 0 {
			d.hold(p)
			break
		}
		l := p[:i]
		switch {
		case d.long:
		case len(d.part) > 0 || len(l) > MaxEvent:
			if d.hold(l) {
				d.line(d.part)
			}
		default:
			d.line(l)
		}
		d.long, d.part = false, d.part[:0]
		if p[i] == '\r' {
			if i+1 == len(p) {
				d.skipLF = true
			} else if p[i+1] == '\n' {
				i++
			}
		}
		p = p[i+1:]
	}
	return n, nil
}

// indexEOL returns the index of the first '\n' or '\r' in p, or -1.
func indexEOL(p []byte) int {
	i := bytes.IndexByte(p, '\n')
	s := p
	if i >= 0 {
		s = p[:i]
	}
	if j := bytes.IndexByte(s, '\r'); j >= 0 {
		return j
	}
	return i
}

// hold keeps b as part of a line not yet ended; false when the line passed MaxEvent. A
// data line that long drops its event; any other line is skipped alone.
func (d *Decoder) hold(b []byte) bool {
	if d.long {
		return false
	}
	if len(d.part)+len(b) > MaxEvent {
		d.over = d.over || dataLine(d.part, b)
		d.long, d.part = true, d.part[:0]
		return false
	}
	d.part = append(d.part, b...)
	return true
}

var dataPrefix = []byte("data:")

// dataLine reports whether the line that a and then b start is a data field.
func dataLine(a, b []byte) bool {
	for i, c := range dataPrefix {
		switch {
		case i < len(a):
			if a[i] != c {
				return false
			}
		case i-len(a) < len(b):
			if b[i-len(a)] != c {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// line reads one line of the event stream.
func (d *Decoder) line(l []byte) {
	if len(l) == 0 {
		d.dispatch()
		return
	}
	if l[0] == ':' {
		return
	}
	field, value := l, l[:0]
	if i := bytes.IndexByte(l, ':'); i >= 0 {
		field, value = l[:i], l[i+1:]
		if len(value) > 0 && value[0] == ' ' {
			value = value[1:]
		}
	}
	if string(field) != "data" || d.over {
		return
	}
	extra := len(value)
	if d.hasData {
		extra++
	}
	if len(d.data)+extra > MaxEvent {
		d.over, d.data = true, d.data[:0]
		return
	}
	if d.hasData {
		d.data = append(d.data, '\n')
	}
	d.data = append(d.data, value...)
	d.hasData = true
}

// dispatch reads the event the lines so far made, then starts the next.
func (d *Decoder) dispatch() {
	switch {
	case d.over:
		d.Dropped++
	case d.stop:
	case d.hasData:
		d.Events++
		was := d.Done
		if !d.event(d.data) {
			d.Dropped++
		}
		if d.Each != nil {
			if d.Done && !was {
				d.stop = true
			} else if !d.Each(d.data) {
				d.stop = true
			}
		}
	}
	d.data, d.hasData, d.over = d.data[:0], false, false
}

// event reads one event's data; false when it could not.
func (d *Decoder) event(data []byte) bool {
	switch d.format {
	case FormatAnthropic:
		return d.anthropicEvent(data)
	case FormatResponses:
		return d.responsesEvent(data)
	case FormatChat:
		return d.chatEvent(data)
	}
	return false
}

// Close ends the stream: a last line and event that no blank line ended are read too,
// since a reply cut short still says something about the turn.
func (d *Decoder) Close() {
	if len(d.part) > 0 && !d.long {
		d.line(d.part)
	}
	d.part, d.long, d.skipLF = d.part[:0], false, false
	d.dispatch()
}

// Body reads a reply that was not streamed, whole; false when it could not.
func (d *Decoder) Body(b []byte) bool {
	d.Bytes += int64(len(b))
	var ok bool
	switch d.format {
	case FormatAnthropic:
		ok = d.anthropicMessage(b)
	case FormatResponses:
		ok = d.response(b, true, true)
	case FormatChat:
		ok = d.chatChunk(b)
	}
	if !ok {
		d.Dropped++
		return false
	}
	d.Done = true
	return true
}

// Stream reads r to its end, or until Each stops it or the reply ends, and then closes the
// decoder. It returns the error of the read, never io.EOF. Reading stops at the end of the
// reply, so a server that keeps the connection open after it does not hold the caller.
func (d *Decoder) Stream(r io.Reader) error {
	if cap(d.buf) == 0 {
		d.buf = make([]byte, 32<<10)
	}
	buf := d.buf[:cap(d.buf)]
	for !d.stop {
		n, err := r.Read(buf)
		if n > 0 {
			_, _ = d.Write(buf[:n])
		}
		if err != nil {
			if err == io.EOF {
				d.Close()
				return nil
			}
			return err
		}
	}
	return nil
}

// NotSSE reports that the reply had bytes but no event: not a server-sent event stream
// (NDJSON from a local server, say). The caller reads the body again with Body.
func (t *Turn) NotSSE() bool {
	return t.Events == 0 && t.Bytes > 0
}
