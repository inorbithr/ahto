package egress

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The gate asks the owner before a program reaches a host or port that is not listed
// (RFC 0061, "Asking the owner"). No name that is not listed reaches the DNS before a yes:
// a program chooses the name, so the lookup alone could carry data out. An address the
// gate never dials, and a name that can only be local, are refused without a question.

const (
	askWait   = 12 * time.Second // how long a request waits for the answer
	askFor    = 10 * time.Minute // how long a question stays open
	askPerRun = 3                // questions open at once for one gate
	askTotal  = 10               // questions open at once for all gates of the process
	askNew    = 20               // different host and port pairs one gate asks about
)

// Asker puts a question to the owner. It lives in the gate's own process, outside any
// sandbox: nothing of it, no address, key or descriptor, is ever given to a sandboxed
// program, and the gate's port offers no way to ask in another name or to answer.
type Asker interface {
	// Ask blocks until the owner answers or ctx ends, which it must honour: ctx ends at
	// q.Until or when the gate closes, and withdraws the question. true lets the program
	// reach q.Host and q.Port for as long as this gate runs. An error means that nobody
	// answered or nobody could be asked; a later try may ask again. The owner must be
	// shown q.Host in full, its end included: the program chose it.
	Ask(ctx context.Context, q Question) (bool, error)
}

// Question is all the owner is told. It never holds a path, a query, a header or a body.
type Question struct {
	ID      string
	Run     string
	Program string
	Pane    string // the terminal tab's id, when given
	Project string // the project folder's name, not its path
	Host    string
	Port    uint16
	Reason  string     // "host not allowed" or "port not allowed"
	Since   time.Time  // the first try
	Until   time.Time  // the answer counts until then
	Tries   func() int // the tries so far; safe to call at any time
}

// Asking turns asking on for a Gate. Run, Program, Pane and Project go into each Question.
type Asking struct {
	Asker                       Asker
	Run, Program, Pane, Project string
	// Wait is how long a request waits for the answer before it is refused; the question
	// stays open. Zero means 12 seconds.
	Wait time.Duration
}

func (a Asking) withDefaults() (*Asking, error) {
	if a.Asker == nil {
		return nil, errors.New("egress: asking needs an Asker")
	}
	if a.Wait <= 0 {
		a.Wait = askWait
	}
	if a.Project != "" {
		a.Project = filepath.Base(a.Project)
	}
	return &a, nil
}

// openQuestions counts the questions open in this process.
var openQuestions atomic.Int32

type target struct {
	host string
	port uint16
}

// lookup answers the addresses of a host the owner said yes to. It runs once, however
// many requests call it.
type lookup func() ([]netip.AddrPort, error)

// question is one asking about one host and port, shared by every try while it is open.
type question struct {
	done  chan struct{} // closed when it ended; err and look are set before
	err   error         // nil after a yes
	look  *lookup       // after a yes; under gate.mu once done is closed
	until time.Time
	tries atomic.Int32
}

// errSaidNo is the owner's no. It stays for as long as the gate runs.
var errSaidNo = &refused{status: http.StatusForbidden, reason: "the owner said no", say: "ahto asked a person, who said no"}

// spent reports whether q ended without the owner's answer, so a next try asks again.
func (q *question) spent() bool {
	select {
	case <-q.done:
		return q.err != nil && q.err != errSaidNo //nolint:errorlint // the value itself, never wrapped
	default:
		return false
	}
}

// localSuffixes end the names that only a local resolver answers.
var localSuffixes = [...]string{".localhost", ".local", ".internal", ".lan", ".home.arpa"}

// localName reports whether h, a lowercase name without a trailing dot, can only be
// local: a single label, or under one of localSuffixes.
func localName(h string) bool {
	return !strings.Contains(h, ".") ||
		slices.ContainsFunc(localSuffixes[:], func(s string) bool { return strings.HasSuffix("."+h, s) })
}

// ask answers the addresses the owner allowed for host and port, or why there are none.
// The first try raises the question; it and every other wait Asking.Wait for the end.
func (gt *gate) ask(ctx context.Context, host string, port uint16, ip netip.Addr, literal bool, why string) ([]netip.AddrPort, error) {
	no := func(more string) error { return &refused{status: http.StatusForbidden, reason: why + more} }
	switch {
	case literal:
		if r := gt.addrRefusal(ip); r != "" {
			return nil, &refused{status: http.StatusForbidden, reason: "address refused: " + r}
		}
	case !ValidName(host):
		return nil, no("") // the owner is only shown a name or an address
	case localName(host):
		return nil, no(", local name")
	}
	key := target{host, port}
	gt.mu.Lock()
	q := gt.asked[key]
	if q == nil || q.spent() {
		full := ""
		switch {
		case gt.closed:
			full = ", gate closed"
		case q == nil && len(gt.asked) >= askNew:
			full = ", too many new addresses in this run"
		case gt.pending >= askPerRun:
			full = ", too many open questions in this run"
		case openQuestions.Add(1) > askTotal:
			openQuestions.Add(-1)
			full = ", too many open questions"
		}
		if full != "" {
			gt.mu.Unlock()
			return nil, no(full)
		}
		q = &question{done: make(chan struct{}), until: time.Now().Add(askFor)}
		gt.asked[key] = q
		gt.pending++
		gt.running.Add(1)
		go gt.raise(q, key, ip, literal, why)
	}
	if gt.waiting >= gt.MaxTunnels {
		gt.mu.Unlock()
		return nil, no(", too many requests waiting")
	}
	gt.waiting++
	q.tries.Add(1)
	gt.mu.Unlock()
	defer func() {
		gt.mu.Lock()
		gt.waiting--
		gt.mu.Unlock()
	}()
	t := time.NewTimer(gt.Ask.Wait)
	defer t.Stop()
	select {
	case <-q.done:
		if q.err != nil {
			return nil, q.err
		}
		return gt.pinned(q, key, ip, literal)
	case <-ctx.Done():
	case <-gt.ctx.Done():
	case <-t.C:
	}
	return nil, &refused{status: http.StatusServiceUnavailable, reason: "waiting for the owner",
		say: "ahto asked a person; try again before " + q.until.UTC().Format(time.RFC3339)}
}

// raise asks the owner about key, by name, and ends q with the answer.
func (gt *gate) raise(q *question, key target, ip netip.Addr, literal bool, why string) {
	defer gt.running.Done()
	defer func() {
		gt.mu.Lock()
		gt.pending--
		gt.mu.Unlock()
		openQuestions.Add(-1)
		close(q.done)
	}()
	ask := Question{ID: rand.Text(), Run: gt.Ask.Run, Program: gt.Ask.Program, Pane: gt.Ask.Pane, Project: gt.Ask.Project,
		Host: key.host, Port: key.port, Reason: why, Since: q.until.Add(-askFor), Until: q.until,
		Tries: func() int { return int(q.tries.Load()) }}
	ev := gt.log.With().Str("ask", ask.ID).Str("host", key.host).Uint16("port", key.port).Logger()
	ev.Info().Str("reason", why).Msg("egress: gate asks the owner")
	ctx, cancel := context.WithDeadline(gt.ctx, q.until)
	defer cancel()
	yes, err := gt.Ask.Asker.Ask(ctx, ask)
	switch {
	case err != nil || ctx.Err() != nil:
		ev.Info().AnErr("error", err).Msg("egress: gate question ended without an answer")
		q.err = &refused{status: http.StatusForbidden, reason: why + ", no answer"}
	case !yes:
		ev.Info().Str("answer", "no").Msg("egress: gate question answered")
		q.err = errSaidNo
	default:
		ev.Info().Str("answer", "yes").Msg("egress: gate question answered")
		q.look = gt.lookUp(key, ip, literal)
	}
}

// lookUp makes the one lookup of a host the owner allowed. It is bounded by the gate, not
// by the request that happens to run it, since every try shares its answer.
func (gt *gate) lookUp(key target, ip netip.Addr, literal bool) *lookup {
	l := lookup(sync.OnceValues(func() ([]netip.AddrPort, error) {
		ctx, cancel := context.WithTimeout(gt.ctx, gt.DialTimeout)
		defer cancel()
		return gt.resolve(ctx, key.host, key.port, ip, literal)
	}))
	return &l
}

// pinned answers the addresses of a host the owner said yes to: looked up by the first
// request after the yes and kept for the run, so a later DNS answer changes nothing. A
// failed lookup is not kept: the yes stays and the next request looks again.
func (gt *gate) pinned(q *question, key target, ip netip.Addr, literal bool) ([]netip.AddrPort, error) {
	gt.mu.Lock()
	l := q.look
	gt.mu.Unlock()
	addrs, err := (*l)()
	var no *refused
	switch {
	case errors.Is(err, errLookup):
		gt.mu.Lock()
		if q.look == l {
			q.look = gt.lookUp(key, ip, literal)
		}
		gt.mu.Unlock()
		return nil, &refused{status: errLookup.status, reason: errLookup.reason,
			say: "ahto asked a person, who said yes, but the lookup failed; try again"}
	case errors.As(err, &no):
		return nil, &refused{status: no.status, reason: no.reason,
			say: "ahto asked a person, who said yes, but the name has no address the gate may dial"}
	}
	return addrs, err
}

// tell refuses a CONNECT with say as the status line's reason and as the body: most
// clients report a proxy's refusal by its status line alone. say is the gate's own text.
func tell(w http.ResponseWriter, status int, say string) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, say, status)
		return
	}
	c, _, err := hj.Hijack()
	if err != nil {
		return
	}
	defer func() { _ = c.Close() }()
	_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	retry := ""
	if status == http.StatusServiceUnavailable {
		retry = "\r\nRetry-After: 30"
	}
	_, _ = io.WriteString(c, "HTTP/1.1 "+strconv.Itoa(status)+" "+say+
		"\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: "+strconv.Itoa(len(say)+1)+
		retry+"\r\nConnection: close\r\n\r\n"+say+"\n")
}
