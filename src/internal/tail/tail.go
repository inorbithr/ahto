// Package tail keeps the last bytes a process wrote, to quote them in an error.
package tail

import (
	"strings"
	"sync"
)

// Buffer is an io.Writer that keeps the last Max bytes written to it. It is safe for
// concurrent use. The zero value keeps nothing.
type Buffer struct {
	Max int

	mu sync.Mutex
	b  []byte
}

// Write keeps the end of p. It never fails.
func (t *Buffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.Max {
		t.b = append(t.b[:0], t.b[len(t.b)-t.Max:]...)
	}
	return len(p), nil
}

// String is what is kept, trimmed of space.
func (t *Buffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.b))
}

// Suffix is ": " and String, or "" when nothing is kept: the end of an error message.
func (t *Buffer) Suffix() string {
	if s := t.String(); s != "" {
		return ": " + s
	}
	return ""
}
