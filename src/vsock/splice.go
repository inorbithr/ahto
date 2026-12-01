package vsock

import (
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Splice copies a to b and b to a until both directions end, then closes both. A
// direction that ends cleanly half-closes its writer, so the other direction can still
// finish; one that fails closes both. When no byte moves either way for idle, both are
// closed, which also frees a write blocked on a peer that stopped reading; an idle of
// zero sets no such bound, for a stream whose ends bound it. It returns the
// bytes read from a (ab) and from b (ba).
func Splice(a, b net.Conn, idle time.Duration) (ab, ba int64) {
	var last atomic.Int64 // unix nanos of the last read that moved a byte
	last.Store(time.Now().UnixNano())
	var closeBoth sync.Once
	shut := func() {
		closeBoth.Do(func() {
			_ = a.Close()
			_ = b.Close()
		})
	}
	if idle > 0 {
		// Only the timer's own callback re-arms it, so no two goroutines Reset it at once.
		var t *time.Timer
		check := func() {
			if quiet := time.Since(time.Unix(0, last.Load())); quiet < idle {
				t.Reset(idle - quiet)
				return
			}
			shut()
		}
		t = time.AfterFunc(time.Hour, check)
		t.Reset(idle) // after t is set, so check never sees it nil
		defer t.Stop()
	}

	half := func(dst, src net.Conn) int64 {
		n, err := io.Copy(dst, activity{src, &last})
		cw, ok := dst.(interface{ CloseWrite() error })
		if err != nil || !ok || cw.CloseWrite() != nil {
			shut()
		}
		return n
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ba = half(a, b)
	}()
	ab = half(b, a)
	<-done
	shut()
	return ab, ba
}

// activity is a reader that records when it last moved a byte.
type activity struct {
	r    io.Reader
	last *atomic.Int64
}

func (a activity) Read(p []byte) (int, error) {
	n, err := a.r.Read(p)
	if n > 0 {
		a.last.Store(time.Now().UnixNano())
	}
	return n, err
}
