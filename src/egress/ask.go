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
	askAgain  = 5 * time.Minute  // the least between a question nobody answered and the one more
	askPerRun = 3                // questions open at once for one gate
	askTotal  = 10               // questions open at once for all gates of the process
	askNew    = 20               // different host and port pairs one gate asks about
	askMissed = 2                // questions a person leaves unanswered before a target is closed
)

// ErrNotShown is an Asker's error, plain or wrapped, for a question it could not put in
// front of anybody, such as when its list is full. It does not count as one of the two
// questions about a target: the gate may ask again 5 minutes after the first try.
var ErrNotShown = errors.New("egress: the question was not shown")

// Asker puts a question to the owner. It lives in the gate's own process, outside any
// sandbox: nothing of it, no address, key or descriptor, is ever given to a sandboxed
// program, and the gate's port offers no way to ask in another name or to answer.
type Asker interface {
	// Ask blocks until the owner answers or ctx ends, which it must honour: ctx ends at
	// q.Until or when the gate closes, and withdraws the question. true lets the program
	// reach q.Host and q.Port for as long as this gate runs. A question the owner
	// dismissed is a no (false, nil). An error means that nobody answered: the gate then
	// asks about that target once more, no sooner than 5 minutes after the first time,
	// and after that never again. ErrNotShown means that nobody saw the question, and it
	// is not counted; any other error is.
	//
	// The program chose q.Host, so the owner must be shown it in full, its end included,
	// and as it is: an xn-- label is shown as written, never decoded into letters. Mark a
	// name with a very long or random-looking label: it may carry data.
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
	Reason  string     // "host not allowed", "port not allowed" or "host and port not allowed"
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

// question is one asking about one host and port, shared by every try while it is open.
type question struct {
	done   chan struct{} // closed when it ended; err, again and missed are set before
	err    error         // nil after a yes
	again  time.Time     // after no answer: when the next question may be asked
	missed int           // questions about the target a person was asked and left unanswered
	until  time.Time
	tries  atomic.Int32
}

// errSaidNo is the owner's no. It stays for as long as the gate runs.
var errSaidNo = &refused{status: http.StatusForbidden, reason: "the owner said no", say: "ahto asked a person, who said no"}

// ended reports whether q is over; err, again and missed are then safe to read.
func (q *question) ended() bool {
	select {
	case <-q.done:
		return true
	default:
		return false
	}
}

// spent reports whether q ended without the owner's answer and a next try asks again.
// After askMissed unanswered ones a question is never spent.
func (q *question) spent() bool {
	return q.ended() && q.missed < askMissed && q.err != nil && q.err != errSaidNo //nolint:errorlint // the value itself, never wrapped
}

// localSuffixes end the names that only a local resolver answers, and the names of
// addresses (reverse lookups).
var localSuffixes = [...]string{".localhost", ".local", ".localdomain", ".internal", ".intranet", ".corp", ".home", ".lan",
	".home.arpa", ".in-addr.arpa", ".ip6.arpa"}

// localName reports whether h, a lowercase name without a trailing dot, can only be
// local: a single label, or under one of localSuffixes.
func localName(h string) bool {
	return !strings.Contains(h, ".") ||
		slices.ContainsFunc(localSuffixes[:], func(s string) bool { return strings.HasSuffix("."+h, s) })
}

// numeric reports whether the last label of h starts with a digit. No top level domain
// does, and a resolver may read such a name as an address (127.1, 0x7f.1).
func numeric(h string) bool {
	last := h[strings.LastIndexByte(h, '.')+1:]
	return last != "" && last[0] >= '0' && last[0] <= '9'
}

// ask answers nil when the owner allows host and port, or why the request is refused.
// The first try raises the question; it and every other wait Asking.Wait for the end.
func (gt *gate) ask(ctx context.Context, host string, port uint16, ip netip.Addr, literal bool, why string) error {
	no := func(more string) error { return &refused{status: http.StatusForbidden, reason: why + more} }
	switch {
	case literal:
		if r := gt.addrRefusal(ip); r != "" {
			return &refused{status: http.StatusForbidden, reason: "address refused: " + r}
		}
		host = ip.Unmap().String() // one address is one target however it is written
	case !ValidName(host):
		return no("") // the owner is only shown a name or an address
	case localName(host):
		return no(", local name")
	case numeric(host):
		return no(", not a name")
	}
	key := target{host, port}
	gt.mu.Lock()
	q := gt.asked[key]
	fresh := q == nil || q.spent()
	switch {
	case !fresh && q.ended():
		q.tries.Add(1)
		gt.mu.Unlock()
		return q.err
	case fresh && q != nil && time.Now().Before(q.again):
		gt.mu.Unlock()
		return q.err
	}
	// Every limit comes before a question is raised: past one, nobody is asked.
	full := ""
	switch {
	case gt.waiting >= gt.MaxTunnels:
		full = ", too many requests waiting"
	case !fresh:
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
		return no(full)
	}
	if fresh {
		next := &question{done: make(chan struct{}), until: time.Now().Add(askFor)}
		if q != nil {
			next.missed = q.missed
		}
		q = next
		gt.asked[key] = q
		gt.pending++
		go gt.raise(q, key, why)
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
		return q.err
	case <-ctx.Done():
	case <-gt.ctx.Done():
	case <-t.C:
	}
	return &refused{status: http.StatusServiceUnavailable, reason: "waiting for the owner", undecided: true,
		say: "ahto asked a person; try again before " + q.until.UTC().Format(time.RFC3339)}
}

// raise asks the owner about key, by name, and ends q with the answer, or with none when
// q.until passes or the gate closes. The end of a run does not wait for it, and an Asker
// that ignores its context holds only its place among openQuestions, until it returns.
func (gt *gate) raise(q *question, key target, why string) {
	defer func() {
		gt.mu.Lock()
		gt.pending--
		gt.mu.Unlock()
		close(q.done)
	}()
	ask := Question{ID: rand.Text(), Run: gt.Ask.Run, Program: gt.Ask.Program, Pane: gt.Ask.Pane, Project: gt.Ask.Project,
		Host: key.host, Port: key.port, Reason: why, Since: q.until.Add(-askFor), Until: q.until,
		Tries: func() int { return int(q.tries.Load()) }}
	ev := gt.log.With().Str("ask", ask.ID).Str("host", key.host).Uint16("port", key.port).Logger()
	ev.Info().Str("reason", why).Msg("egress: gate asks the owner")
	ctx, cancel := context.WithDeadline(gt.ctx, q.until)
	defer cancel()
	type answer struct {
		yes bool
		err error
	}
	got := make(chan answer, 1)
	go func() {
		yes, err := gt.Ask.Asker.Ask(ctx, ask)
		openQuestions.Add(-1)
		got <- answer{yes, err}
	}()
	var a answer
	select {
	case a = <-got:
	case <-ctx.Done():
	}
	switch {
	case a.err != nil || ctx.Err() != nil: // an answer after the end changes nothing
		ev.Info().AnErr("error", a.err).Msg("egress: gate question ended without an answer")
		no := &refused{status: http.StatusForbidden, reason: why + ", no answer"}
		shown := !errors.Is(a.err, ErrNotShown)
		if shown {
			q.missed++
		}
		again := ask.Since.Add(askAgain)
		switch {
		case q.missed >= askMissed:
			no.say = "ahto asked a person twice and got no answer; it does not ask again in this run"
		case time.Now().Before(again):
			q.again = again
			after := again.UTC().Format(time.RFC3339)
			no.say = "ahto asked a person and got no answer; it may ask again after " + after
			if !shown {
				no.say = "ahto could not ask a person; it may try again after " + after
			}
		case !shown:
			no.say = "ahto could not ask a person"
		}
		q.err = no
	case !a.yes:
		ev.Info().Str("answer", "no").Msg("egress: gate question answered")
		q.err = errSaidNo
	default:
		ev.Info().Str("answer", "yes").Msg("egress: gate question answered")
	}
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
