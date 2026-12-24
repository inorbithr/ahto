package egress

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
)

// One run's gate by itself (`ahto sandbox gate`): it asks over its channel and ends with
// the run, which the launcher's one connection to it, the hold, stands for (RFC 0061 R25).

const (
	holdPath    = "/ahto/hold"
	holdWithin  = 30 * time.Second // how long a gate waits for its hold
	flushWithin = time.Second      // how long the last message may take to be written
)

// errNothingMore is why nothing is asked once the channel has ended (R18).
var errNothingMore = &refused{status: http.StatusForbidden, reason: "host not allowed, no one to ask",
	say: "ahto has no way to ask a person any more in this run"}

// ErrNoHold is ServeRun's error for a gate that no launcher took hold of.
var ErrNoHold = errors.New("egress: the gate got no hold and ended")

// Run is the gate of one run.
type Run struct {
	// Gate is the run's lists and limits. Its Ask and Route are ServeRun's.
	Gate Gate
	// Channel is the gate's end of the connected pair; its other end is the starter's.
	// ServeRun closes it. Closing it must unblock a read in flight.
	Channel io.ReadWriteCloser
	// HoldWithin is how long the gate waits for its hold. Zero means 30 seconds.
	HoldWithin time.Duration
}

// hold is the gate's side of the launcher's connection. It serves every request of the
// gate that is not a CONNECT.
type hold struct {
	value string // the second secret of the run; never logged, never in a message of an error
	log   zerolog.Logger
	on    atomic.Bool // a hold was taken; the gate serves no CONNECT before

	mu    sync.Mutex
	taken bool // one hold was accepted
	shut  bool // none is accepted any more
	conn  net.Conn
	done  bool // the gate ends: a connection that comes now is closed

	held     chan struct{} // closed when the hold was taken
	released chan bool     // holds one: whether the hold ended with "clear"
}

// refuseHolds ends the taking of holds and reports whether one was taken before.
func (h *hold) refuseHolds() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.shut = true
	return h.taken
}

// take claims the one hold.
func (h *hold) take() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.taken || h.shut {
		return false
	}
	h.taken = true
	h.on.Store(true)
	return true
}

// close ends the connection of the hold, now or when it comes.
func (h *hold) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.done = true
	if h.conn != nil {
		_ = h.conn.Close()
	}
}

func (h *hold) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	no := func(status int, why string) {
		h.log.Warn().Str("decision", "refuse").Str("reason", why).Msg("egress: gate refused")
		http.Error(w, "egress: "+http.StatusText(status), status)
	}
	if r.Method != http.MethodGet || r.URL.Host != "" || r.URL.Path != holdPath {
		no(http.StatusMethodNotAllowed, "not CONNECT")
		return
	}
	value, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !tokenOK(value, h.value) {
		no(http.StatusUnauthorized, "no valid hold value")
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		no(http.StatusInternalServerError, "cannot hijack")
		return
	}
	if !h.take() {
		no(http.StatusConflict, "no hold is taken any more")
		return
	}
	// From here the hold is taken: whatever goes wrong ends it without a report.
	clear := false
	defer func() { h.released <- clear }()
	close(h.held)
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	h.mu.Lock()
	h.conn = conn
	done := h.done
	h.mu.Unlock()
	defer func() { _ = conn.Close() }()
	if done {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	_ = conn.SetWriteDeadline(time.Now().Add(flushWithin))
	if _, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
		return
	}
	_ = conn.SetWriteDeadline(time.Time{})
	line, err := bufio.NewReader(io.LimitReader(rw, 64)).ReadString('\n')
	clear = err == nil && line == "clear\n"
}

// ServeRun serves r's gate until the run ends, and tells the other side of the channel
// where it is with `hello`. It returns nil when the launcher reported that no process of
// the run is left, or when ctx ended; ErrNoHold when no launcher took hold.
//
// The port is given up only then, or when no hold ever came. A hold that ends without the
// report leaves the gate refusing everything on its port, until ctx ends or the other
// side closes the channel after that: a process left behind must not find another listener
// there.
func ServeRun(ctx context.Context, r Run) error {
	if r.HoldWithin <= 0 {
		r.HoldWithin = holdWithin
	}
	c := newChannel(r.Channel)
	h := &hold{value: newToken(), log: zerolog.Ctx(ctx).With().Str("egress", "gate").Logger(),
		held: make(chan struct{}), released: make(chan bool, 1)}
	g := r.Gate
	g.Ask, g.Route = &Asking{Asker: c, Run: rand.Text()}, h
	gt, err := newGate(ctx, g)
	if err != nil {
		_ = r.Channel.Close()
		return err
	}
	gt.held = &h.on
	// `end`, sent or received: every request is refused and every tunnel closed at once,
	// whatever the hold does. Losing the channel only ends the asking.
	c.onEnd = func() {
		h.refuseHolds()
		gt.shut()
	}
	c.onStop = func() { gt.hush(errStopped) }
	c.onGone = func() { gt.hush(errNothingMore) }
	srv, err := serve(context.WithoutCancel(ctx), gt.Listen, gt.token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gt.serveHTTP(gt.log, w, r)
	}), gt.stop)
	if err != nil {
		_ = r.Channel.Close()
		return err
	}
	defer srv.Close()
	defer h.close()
	// ends is the gate's own end of the run: refuse first, then say so.
	ends := func() {
		c.onEnd()
		c.finish(flushWithin)
	}
	defer ends()

	u, err := url.Parse(srv.URL())
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return err
	}
	c.start()
	c.send(encode(helloMessage{Type: "hello", Version: channelVersion, Port: port, Password: gt.token, Hold: h.value}))

	timer := time.NewTimer(r.HoldWithin)
	defer timer.Stop()
	late, held, gone := timer.C, h.held, c.dead
	kept := false // the hold ended without a report
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-held:
			held, late = nil, nil
		case <-late:
			if !h.refuseHolds() {
				return ErrNoHold
			}
			late = nil
		case <-gone:
			gone = nil
			if kept {
				return nil
			}
			if !h.refuseHolds() {
				return ErrNoHold
			}
		case clear := <-h.released:
			if clear {
				return nil
			}
			kept, held, late = true, nil, nil
			c.onEnd()
			// The channel stays, to learn of the tab's end. One that was lost before the
			// report was does not end the gate: nothing says the run's processes are gone.
			select {
			case <-c.dead:
				gone = nil
			default:
				c.send(encode(endMessage{Type: "end"}))
				gone = c.dead
			}
		}
	}
}
