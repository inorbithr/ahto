package egress

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/sandbox/launch"
	"github.com/inorbithr/ahto/src/testwait"
)

// echoHost is what a tunnel of a run reaches: it echoes, and says when a connection ended.
type echoHost struct {
	addr string
	ends chan string // what a connection had sent, once it ended
}

func newEchoHost(t *testing.T) *echoHost {
	t.Helper()
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	u := &echoHost{addr: l.Addr().String(), ends: make(chan string, 16)}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				var got bytes.Buffer
				_, _ = io.Copy(c, io.TeeReader(c, &got))
				u.ends <- got.String()
			}()
		}
	}()
	return u
}

// runOf is one ServeRun under test with the test peer on its channel.
type runOf struct {
	t      *testing.T
	peer   *peer
	hello  helloMessage
	gate   *Server // the gate's address and the program's password, as hello told them
	up     *echoHost
	logs   *testwait.Buffer
	cancel context.CancelFunc
	done   chan struct{} // closed when ServeRun returned err
	err    error

	mu    sync.Mutex
	onEnd func() // runs in the gate's writer, before its `end` is written
}

// endWatch is the gate's end of the channel: it runs the test's look before `end` leaves.
type endWatch struct {
	net.Conn
	r *runOf
}

func (w endWatch) Write(b []byte) (int, error) {
	if bytes.Equal(b, []byte(`{"type":"end"}`+"\n")) {
		w.r.mu.Lock()
		look := w.r.onEnd
		w.r.mu.Unlock()
		if look != nil {
			look()
		}
	}
	return w.Conn.Write(b)
}

func startRun(t *testing.T, change func(*Run)) *runOf {
	t.Helper()
	ours, theirs := net.Pipe()
	r := &runOf{t: t, up: newEchoHost(t), logs: &testwait.Buffer{}, done: make(chan struct{}),
		peer: &peer{Conn: theirs, br: bufio.NewReader(theirs)}}
	run := Run{Channel: endWatch{ours, r}, Gate: Gate{
		Hosts: []string{"listed.example.com"}, refuse: testRefuse,
		Resolver: &fakeDNS{answers: map[string][]netip.Addr{"listed.example.com": public, "new.example.org": public}},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, network, r.up.addr)
		},
	}}
	if change != nil {
		change(&run)
	}
	ctx, cancel := context.WithCancel(zerolog.New(r.logs).Level(zerolog.DebugLevel).WithContext(t.Context()))
	r.cancel = cancel
	go func() {
		defer close(r.done)
		r.err = ServeRun(ctx, run)
	}()
	t.Cleanup(func() {
		cancel()
		_ = theirs.Close()
		<-r.done
	})
	_ = theirs.SetDeadline(time.Now().Add(20 * time.Second))
	line, err := r.peer.br.ReadBytes('\n')
	if err != nil {
		t.Fatalf("no hello: %v", err)
	}
	if err := json.Unmarshal(line, &r.hello); err != nil || r.hello.Type != "hello" {
		t.Fatalf("hello %q: %v", line, err)
	}
	r.gate = &Server{url: "http://127.0.0.1:" + strconv.Itoa(r.hello.Port), token: r.hello.Password}
	return r
}

func (r *runOf) proxy() string { return r.gate.ProxyURL() }

func (r *runOf) hold() *launch.Hold {
	r.t.Helper()
	h, err := launch.DialHold(r.proxy(), r.hello.Hold, 10*time.Second)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(h.Close)
	return h
}

// tunnel is an open tunnel of the run that carried a byte both ways.
type tunnel struct {
	c  net.Conn
	br *bufio.Reader
}

func (r *runOf) tunnel(host string) tunnel {
	r.t.Helper()
	c, br, code := connect(r.t, r.gate, "CONNECT "+host+":443 HTTP/1.1\r\nHost: "+host)
	if code != 200 {
		r.t.Fatalf("CONNECT %s: %d", host, code)
	}
	tu := tunnel{c, br}
	tu.carries(r.t)
	return tu
}

func (tu tunnel) carries(t *testing.T) {
	t.Helper()
	_ = tu.c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(tu.c, "x"); err != nil {
		t.Fatalf("the tunnel: %v", err)
	}
	if b, err := tu.br.ReadByte(); err != nil || b != 'x' {
		t.Fatalf("the tunnel: %v", err)
	}
}

// closed reports an error unless the gate has closed the tunnel, within d.
func (tu tunnel) closed(t *testing.T, d time.Duration) {
	t.Helper()
	_ = tu.c.SetReadDeadline(time.Now().Add(d))
	var timeout net.Error
	if _, err := tu.br.ReadByte(); err == nil || errors.As(err, &timeout) && timeout.Timeout() {
		t.Errorf("the tunnel is still open: %v", err)
	}
}

func (r *runOf) upstreamEnded(want string) {
	r.t.Helper()
	select {
	case got := <-r.up.ends:
		if got != want {
			r.t.Errorf("upstream got %q, want %q", got, want)
		}
	case <-time.After(10 * time.Second):
		r.t.Error("the connection to the host is still open")
	}
}

func (r *runOf) returned() error {
	r.t.Helper()
	select {
	case <-r.done:
		return r.err
	case <-time.After(10 * time.Second):
		r.t.Fatal("the gate did not end")
		return nil
	}
}

func (r *runOf) running() {
	r.t.Helper()
	select {
	case <-r.done:
		r.t.Fatalf("the gate ended: %v", r.err)
	default:
	}
}

// portTaken reports whether the gate's port cannot be listened on.
func (r *runOf) portTaken() bool {
	l, err := new(net.ListenConfig).Listen(r.t.Context(), "tcp", "127.0.0.1:"+strconv.Itoa(r.hello.Port))
	if err != nil {
		return true
	}
	_ = l.Close()
	return false
}

// refusesAll reports an error for every kind of request the gate lets through.
func (r *runOf) refusesAll() {
	r.t.Helper()
	for _, target := range []string{"listed.example.com:443", "new.example.org:443", "listed.example.com:80"} {
		if code := status(r.t, r.gate, target); code == 200 {
			r.t.Errorf("CONNECT %s went through", target)
		}
	}
}

// sawEnd reads the gate's messages up to its `end`.
func (r *runOf) sawEnd() {
	r.t.Helper()
	for r.peer.message(r.t)["type"] != "end" {
	}
}

// The hold ends with "clear": open tunnels are closed, the gate ends and frees its port.
func TestRunHoldClear(t *testing.T) {
	r := startRun(t, nil)
	h := r.hold()
	tu := r.tunnel("listed.example.com")
	h.End(true)
	r.sawEnd()
	if err := r.returned(); err != nil {
		t.Errorf("ServeRun: %v", err)
	}
	tu.closed(t, 10*time.Second)
	r.upstreamEnded("x")
	if r.portTaken() {
		t.Error("the port is still taken")
	}
}

// The hold ends without a report: open tunnels are closed, the port stays and refuses
// everything, until the other side ends the channel.
func TestRunHoldLost(t *testing.T) {
	r := startRun(t, nil)
	h := r.hold()
	tu := r.tunnel("listed.example.com")
	h.Close()
	r.sawEnd()
	tu.closed(t, 10*time.Second)
	r.upstreamEnded("x")
	r.refusesAll()
	r.running()
	if !r.portTaken() {
		t.Error("the port is free")
	}
	_ = r.peer.Close()
	if err := r.returned(); err != nil {
		t.Errorf("ServeRun: %v", err)
	}
	if r.portTaken() {
		t.Error("the port is still taken")
	}
}

// R25: after an `end` from the other side, open tunnels are closed and everything is
// refused, while the launcher still holds. The port goes only with "clear".
func TestRunEndReceived(t *testing.T) {
	r := startRun(t, nil)
	h := r.hold()
	tu := r.tunnel("listed.example.com")
	r.peer.say(t, `{"type":"end"}`)
	tu.closed(t, 10*time.Second)
	r.upstreamEnded("x")
	r.refusesAll()
	r.running()
	if !r.portTaken() {
		t.Error("the port is free")
	}
	h.End(true)
	r.sawEnd()
	if err := r.returned(); err != nil {
		t.Errorf("ServeRun: %v", err)
	}
}

// R25: when the gate sends `end`, the tunnels are closed already, so nothing leaves while
// the launcher still holds and has not stopped the processes.
func TestRunEndSent(t *testing.T) {
	r := startRun(t, nil)
	r.hold()
	tu := r.tunnel("listed.example.com")
	var looked sync.Once
	r.mu.Lock()
	// Well under flushWithin, after which the gate stops waiting for this write.
	r.onEnd = func() { looked.Do(func() { tu.closed(t, flushWithin/2) }) }
	r.mu.Unlock()
	r.cancel()
	r.sawEnd()
	if err := r.returned(); err != nil {
		t.Errorf("ServeRun: %v", err)
	}
	r.upstreamEnded("x")
}

// R25: a CONNECT that is being dialled when `end` comes ends closed, also when its dial
// succeeds after that.
func TestRunEndWhileDialling(t *testing.T) {
	dialling := make(chan struct{})
	var r *runOf
	r = startRun(t, func(run *Run) {
		run.Gate.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
			close(dialling)
			<-ctx.Done()
			return new(net.Dialer).DialContext(context.WithoutCancel(ctx), network, r.up.addr)
		}
	})
	r.hold()
	c, err := new(net.Dialer).DialContext(t.Context(), "tcp", strings.TrimPrefix(r.gate.URL(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	// The bytes after the request are what would leave if the tunnel opened.
	_, _ = io.WriteString(c, "CONNECT listed.example.com:443 HTTP/1.1\r\nHost: x\r\nProxy-Authorization: "+
		basic("ahto", r.hello.Password)+"\r\n\r\nsecret")
	<-dialling
	r.peer.say(t, `{"type":"end"}`)
	got, _ := io.ReadAll(c)
	if strings.Contains(string(got), " 200 ") {
		t.Errorf("the tunnel opened: %q", got)
	}
	r.upstreamEnded("")
}

// R18: a channel that ends without `end` only ends the asking while the launcher holds:
// tunnels, listed hosts and a yes already given go on.
func TestRunChannelLostWithAHold(t *testing.T) {
	r := startRun(t, nil)
	h := r.hold()
	got := make(chan tunnel, 1)
	go func() { got <- r.tunnel("new.example.org") }()
	m := r.peer.message(t)
	r.peer.say(t, `{"type":"answer","id":"`+m["id"].(string)+`","answer":"run"}`)
	allowed := <-got
	listed := r.tunnel("listed.example.com")
	refused := make(chan int, 1)
	go func() { refused <- status(t, r.gate, "open.example.org:443") }()
	r.peer.message(t)
	_ = r.peer.Close()
	if code := <-refused; code != 403 {
		t.Errorf("the open question: %d", code)
	}
	listed.carries(t)
	allowed.carries(t)
	r.tunnel("listed.example.com")
	r.tunnel("new.example.org")
	if code := status(t, r.gate, "later.example.org:443"); code != 403 {
		t.Errorf("a new question: %d", code)
	}
	r.running()
	// Without the report the port stays, with no channel to say more.
	h.Close()
	listed.closed(t, 10*time.Second)
	allowed.closed(t, 10*time.Second)
	r.running()
	r.refusesAll()
	r.cancel()
	if err := r.returned(); err != nil {
		t.Errorf("ServeRun: %v", err)
	}
}

// R18: without a hold, the end of the channel ends the gate.
func TestRunChannelLostWithoutAHold(t *testing.T) {
	r := startRun(t, nil)
	_ = r.peer.Close()
	if err := r.returned(); !errors.Is(err, ErrNoHold) {
		t.Errorf("ServeRun: %v", err)
	}
	if r.portTaken() {
		t.Error("the port is still taken")
	}
}

// R25: before the hold no host is reached and no question is asked, with the right password too.
func TestRunNothingBeforeTheHold(t *testing.T) {
	r := startRun(t, nil)
	for _, host := range []string{"listed.example.com", "new.example.org"} {
		c, _, code := connect(t, r.gate, "CONNECT "+host+":443 HTTP/1.1\r\nHost: x")
		_ = c.Close()
		if code != 503 {
			t.Errorf("CONNECT %s before the hold: %d, want 503", host, code)
		}
	}
	r.peer.say(t, `{"type":"sync"}`)
	if m := r.peer.message(t); m["type"] != "open" || len(m["open"].([]any)) != 0 {
		t.Errorf("the gate asked before the hold: %v", m)
	}
	r.hold()
	r.tunnel("listed.example.com")
}

// R25: what a process left behind knows of an ended run opens nothing at the next gate on its port.
func TestRunPortUsedAgain(t *testing.T) {
	old := startRun(t, nil)
	h := old.hold()
	old.tunnel("listed.example.com")
	h.End(true)
	old.sawEnd()
	if err := old.returned(); err != nil {
		t.Fatal(err)
	}
	next := startRun(t, func(run *Run) { run.Gate.Listen = strings.TrimPrefix(old.gate.URL(), "http://") })
	if next.hello.Port != old.hello.Port {
		t.Fatalf("port %d, want %d", next.hello.Port, old.hello.Port)
	}
	if _, err := launch.DialHold(old.proxy(), old.hello.Hold, 10*time.Second); err == nil {
		t.Error("the old hold value was accepted")
	}
	next.hold() // the old value did not take it
	c, _, code := connect(t, old.gate, "CONNECT listed.example.com:443 HTTP/1.1\r\nHost: x")
	_ = c.Close()
	if code != 407 {
		t.Errorf("CONNECT with the old password: %d, want 407", code)
	}
	next.tunnel("listed.example.com")
}

// R25: a gate that gets no hold within its short time ends.
func TestRunWithoutAHold(t *testing.T) {
	r := startRun(t, func(run *Run) { run.HoldWithin = time.Millisecond })
	r.sawEnd()
	if err := r.returned(); !errors.Is(err, ErrNoHold) {
		t.Errorf("ServeRun: %v", err)
	}
	if r.portTaken() {
		t.Error("the port is still taken")
	}
}

// R25: the hold has its own value, which the gate's port accepts once and nothing shows.
func TestRunHoldValue(t *testing.T) {
	r := startRun(t, nil)
	other := startRun(t, nil)
	// 32 random bytes as 43 characters, and never the program's password.
	if len(r.hello.Hold) != 43 || r.hello.Hold == r.hello.Password || r.hello.Hold == other.hello.Hold {
		t.Error("the hold value is short, the password or not fresh")
	}
	var shown strings.Builder
	try := func(line string) int {
		c, br, code, header := send(t, r.gate, line)
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		rest, _ := io.ReadAll(io.LimitReader(br, 1024))
		for k, v := range header {
			shown.WriteString(k + strings.Join(v, " "))
		}
		shown.Write(rest)
		_ = c.Close()
		return code
	}
	get := "GET /ahto/hold HTTP/1.1\r\nHost: x"
	for _, tc := range []struct {
		name, line string
		want       int
	}{
		{"no value", get, 401},
		{"the proxy password", get + "\r\nAuthorization: Bearer " + r.hello.Password, 401},
		{"the proxy password as proxy credentials", get + "\r\nProxy-Authorization: " + basic("ahto", r.hello.Password), 401},
		{"a part of the value", get + "\r\nAuthorization: Bearer " + r.hello.Hold[:42], 401},
		{"another run's", get + "\r\nAuthorization: Bearer " + other.hello.Hold, 401},
		{"not a bearer", get + "\r\nAuthorization: " + r.hello.Hold, 401},
		{"another path", "GET /ahto/holds HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer " + r.hello.Hold, 405},
		{"another method", "POST /ahto/hold HTTP/1.1\r\nHost: x\r\nContent-Length: 0\r\nAuthorization: Bearer " + r.hello.Hold, 405},
		{"a proxy request", "GET http://listed.example.com/ahto/hold HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer " + r.hello.Hold, 405},
	} {
		if code := try(tc.line); code != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, code, tc.want)
		}
	}
	h := r.hold() // none of the above took it
	if code := try(get + "\r\nAuthorization: Bearer " + r.hello.Hold); code != 409 {
		t.Errorf("a second hold: %d", code)
	}
	if _, err := launch.DialHold(r.proxy(), r.hello.Hold, 10*time.Second); err == nil {
		t.Error("a second hold was accepted")
	} else {
		shown.WriteString(err.Error())
	}
	h.End(true)
	r.sawEnd()
	if err := r.returned(); err != nil {
		shown.WriteString(err.Error())
	}
	for _, secret := range []string{r.hello.Hold, r.hello.Password} {
		if strings.Contains(r.logs.String(), secret) || strings.Contains(shown.String(), secret) {
			t.Error("a secret of the run is in a log line, an error or an answer")
		}
	}
	if !strings.Contains(r.logs.String(), "gate refused") {
		t.Error("nothing was logged, so the look at the log proves nothing")
	}
}

// R25: of many holds at once with the right value, one is taken.
func TestRunOneHoldOfMany(t *testing.T) {
	r := startRun(t, nil)
	var taken atomic.Int32
	var wg sync.WaitGroup
	for range 60 {
		wg.Go(func() {
			if h, err := launch.DialHold(r.proxy(), r.hello.Hold, 10*time.Second); err == nil {
				taken.Add(1)
				t.Cleanup(h.Close)
			}
		})
	}
	wg.Wait()
	if n := taken.Load(); n != 1 {
		t.Errorf("%d holds were taken, want 1", n)
	}
}

// R25: only the exact report frees the port.
func TestRunOnlyClearFreesThePort(t *testing.T) {
	for _, report := range []string{"clear", "clear\r\n", "CLEAR\n", " clear\n", "clear \n", "\nclear\n", strings.Repeat("a", 70) + "\nclear\n"} {
		r := startRun(t, nil)
		c, _, code, _ := send(t, r.gate, "GET /ahto/hold HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer "+r.hello.Hold)
		if code != 200 {
			t.Fatalf("hold: %d", code)
		}
		_, _ = io.WriteString(c, report)
		_ = c.Close()
		r.sawEnd()
		r.peer.say(t, `{"type":"sync"}`) // a gate that ends does not answer any more
		if m := r.peer.message(t); m["type"] != "open" || !r.portTaken() {
			t.Errorf("%q freed the port", report)
		}
	}
}

// After an `end` no hold is taken any more.
func TestRunNoHoldAfterEnd(t *testing.T) {
	r := startRun(t, nil)
	r.peer.say(t, `{"type":"end"}`)
	r.peer.say(t, `{"type":"sync"}`) // answered only after the `end` was handled
	r.peer.message(t)
	if _, err := launch.DialHold(r.proxy(), r.hello.Hold, 10*time.Second); err == nil {
		t.Error("a hold was accepted")
	}
}
