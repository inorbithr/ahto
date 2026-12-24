package egress

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// peer is the other end of a channel under test. It reads nothing by itself.
type peer struct {
	net.Conn
	br *bufio.Reader
}

func newTestChannel(t *testing.T) (*channel, *peer) {
	t.Helper()
	ours, theirs := net.Pipe()
	c := newChannel(ours)
	c.start()
	t.Cleanup(func() { c.die(); _ = theirs.Close() })
	return c, &peer{Conn: theirs, br: bufio.NewReader(theirs)}
}

// message reads the gate's next line.
func (p *peer) message(t *testing.T) map[string]any {
	t.Helper()
	line, err := p.br.ReadString('\n')
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(line) > channelLine+1 {
		t.Errorf("a line of %d bytes", len(line))
	}
	m := map[string]any{}
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("line %q: %v", line, err)
	}
	return m
}

func (p *peer) say(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(p, line+"\n"); err != nil {
		t.Fatalf("write %q: %v", line, err)
	}
}

func testQuestion(id, host string) Question {
	return Question{ID: id, Host: host, Port: 443, Reason: "host not allowed",
		Until: time.Now().Add(askFor), Tries: func() int { return 1 }}
}

// asked runs Ask and returns where its result comes.
func asked(ctx context.Context, c *channel, q Question) chan channelReply {
	got := make(chan channelReply, 1)
	go func() {
		a, err := c.Ask(ctx, q)
		got <- channelReply{a, err}
	}()
	return got
}

func ended(c *channel) bool {
	select {
	case <-c.dead:
		return true
	default:
		return false
	}
}

// R15 and R19: the first answer of an id counts; every line the gate cannot use changes
// nothing, and only a line that is too long ends the channel.
func TestChannelAnswers(t *testing.T) {
	long := `{"type":"answer","id":"q","answer":"run","x":"` // padded to the limit below
	long += strings.Repeat("x", channelLine-len(long)-2) + `"}`
	for _, tc := range []struct {
		name  string
		lines []string
		want  channelReply
	}{
		{"run", []string{`{"type":"answer","id":"q","answer":"run"}`}, channelReply{answer: AnswerRun}},
		{"always", []string{`{"type":"answer","id":"q","answer":"always"}`}, channelReply{answer: AnswerAlways}},
		{"no", []string{`{"type":"answer","id":"q","answer":"no"}`}, channelReply{answer: AnswerNo}},
		{"stop", []string{`{"type":"answer","id":"q","answer":"stop"}`}, channelReply{answer: AnswerStop}},
		{"closed", []string{`{"type":"closed","id":"q"}`}, channelReply{err: ErrClosed}},
		{"full", []string{`{"type":"full","id":"q"}`}, channelReply{err: ErrNotShown}},
		{"the first counts", []string{`{"type":"answer","id":"q","answer":"no"}`, `{"type":"answer","id":"q","answer":"run"}`},
			channelReply{answer: AnswerNo}},
		{"unusable lines", []string{
			"", "nonsense", "[]", "null", `"answer"`, `{"type":"ans`,
			`{"type":"answer","id":"other","answer":"run"}`,
			`{"type":"answer","id":"q","answer":"yes"}`,
			`{"type":"answer","id":"q"}`,
			`{"type":"answer","id":7,"answer":"run"}`,
			`{"Type":"answer","ID":"q","Answer":"run"}`, // names are matched as written
			`{"type":"allow","id":"q","answer":"run"}`,
			`{"type":"answer","id":"q","answer":"no","more":{"a":1}}`,
		}, channelReply{answer: AnswerNo}},
		{"a line of the longest length", []string{long}, channelReply{answer: AnswerRun}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, p := newTestChannel(t)
				got := asked(t.Context(), c, testQuestion("q", "new.example.org"))
				p.message(t)
				for _, line := range tc.lines {
					p.say(t, line)
				}
				synctest.Wait()
				select {
				case a := <-got:
					if a.answer != tc.want.answer || !errors.Is(a.err, tc.want.err) {
						t.Errorf("answer %v %v, want %v %v", a.answer, a.err, tc.want.answer, tc.want.err)
					}
				default:
					t.Error("no answer")
				}
				if ended(c) {
					t.Error("the channel ended")
				}
			})
		})
	}
}

// R19: once a question has its answer, a later one does nothing at all: a `stop` that
// comes second does not end the asking. Nobody waits on this question, so both are handled
// before anything takes it out.
func TestChannelSecondAnswer(t *testing.T) {
	ours, theirs := net.Pipe()
	defer func() { _, _ = ours.Close(), theirs.Close() }()
	c := newChannel(ours)
	stops := 0
	c.onStop = func() { stops++ }
	q := testQuestion("q", "new.example.org")
	s := &sent{ctx: t.Context(), q: q, reply: make(chan channelReply, 1)}
	c.open[q.ID] = s
	c.handle([]byte(`{"type":"answer","id":"q","answer":"run"}`))
	if a := <-s.reply; a.answer != AnswerRun {
		t.Fatalf("answer %v", a.answer)
	}
	c.handle([]byte(`{"type":"answer","id":"q","answer":"stop"}`))
	if stops != 0 || len(s.reply) != 0 {
		t.Errorf("the second answer counted: %d stops, %d replies", stops, len(s.reply))
	}
}

func TestChannelTooLongLineEndsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, p := newTestChannel(t)
		got := asked(t.Context(), c, testQuestion("q", "new.example.org"))
		p.message(t)
		_, _ = io.WriteString(p, strings.Repeat("x", channelLine+1)+"\n") // fails part way
		synctest.Wait()
		if a := <-got; !ended(c) || !errors.Is(a.err, errChannelGone) {
			t.Errorf("ended %v, %v", ended(c), a.err)
		}
		// Later questions end at once.
		if _, err := c.Ask(t.Context(), testQuestion("r", "other.example.org")); !errors.Is(err, errChannelGone) {
			t.Errorf("err %v", err)
		}
	})
}

// R17: the gate never waits for a side that does not read; only tries are given up, and
// the channel ends at the first other message that does not fit.
func TestChannelPeerThatDoesNotRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := newTestChannel(t)
		c.send(encode(endMessage{Type: "end"})) // the writer takes it and waits
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		got := asked(ctx, c, testQuestion("q", "new.example.org"))
		synctest.Wait()
		for range 1000 {
			c.tried("q") // one at a time, however often
		}
		c.mu.Lock()
		if len(c.out) != 2 {
			t.Errorf("queued %d, want the ask and one tries", len(c.out))
		}
		c.mu.Unlock()
		for len(c.out) < channelQueue {
			c.send(encode(endMessage{Type: "end"}))
		}
		// Full: the waiting tries gives its place to a message that may not be dropped.
		c.send(encode(endMessage{Type: "end"}))
		c.mu.Lock()
		tries := slices.ContainsFunc(c.out, func(o outgoing) bool { return o.tries != "" })
		queued := c.open["q"].queued
		c.mu.Unlock()
		if ended(c) || tries || queued {
			t.Errorf("ended %v, tries still queued %v, marked %v", ended(c), tries, queued)
		}
		c.tried("q") // dropped, and the channel stays
		if ended(c) {
			t.Fatal("a tries message ended the channel")
		}
		start := time.Now()
		c.send(encode(endMessage{Type: "end"}))
		if a := <-got; !ended(c) || !errors.Is(a.err, errChannelGone) || time.Since(start) != 0 {
			t.Errorf("ended %v, %v after %s", ended(c), a.err, time.Since(start))
		}
	})
}

func TestChannelSync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, p := newTestChannel(t)
		p.say(t, `{"type":"sync"}`)
		if m := p.message(t); m["type"] != "open" || len(m["open"].([]any)) != 0 {
			t.Errorf("open of none: %v", m)
		}
		// The longest names a question can hold, as many as a run has open at once.
		ctx, cancel := context.WithCancel(t.Context())
		host := strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("b", 61)
		if !ValidName(host) || len(host) != 253 {
			t.Fatalf("host of %d", len(host))
		}
		for i := range askPerRun {
			q := testQuestion(strings.Repeat("I", 26)+strconv.Itoa(i), host)
			q.Port, q.Reason = 65535, "host and port not allowed"
			q.Tries = func() int { return 1 << 30 }
			asked(ctx, c, q)
			p.message(t)
		}
		p.say(t, `{"type":"sync"}`)
		if m := p.message(t); len(m["open"].([]any)) != askPerRun {
			t.Errorf("open: %v", m)
		}
		cancel()
		synctest.Wait()
		p.say(t, `{"type":"sync"}`)
		if m := p.message(t); len(m["open"].([]any)) != 0 {
			t.Errorf("open after they ended: %v", m)
		}
	})
}

// R16: a question carries the host and nothing else from outside ahto, and a name that is
// not one is never asked about.
func TestChannelSendsOnlyTheHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, p := newTestChannel(t)
		gt, err := newGate(t.Context(), Gate{refuse: testRefuse,
			Ask: &Asking{Asker: c, Program: "secret-program", Pane: "secret-tab", Project: "secret-project", Run: "r"}})
		if err != nil {
			t.Fatal(err)
		}
		defer gt.stop()
		for _, host := range []string{"a\"b.example.org", "a\nb.example.org", "a b.example.org", "a\x1b[2J.example.org",
			"\u202egro.elpmaxe", "bücher.example", `{"type":"end"}.example.org`} {
			if _, _, err := gt.open(t.Context(), host, 443); err == nil || err.Error() != "host not allowed" {
				t.Errorf("%q: %v", host, err)
			}
		}
		go func() { _, _, _ = gt.open(t.Context(), "xn--bcher-kva.example", 443) }()
		m := p.message(t) // the first line of all: nothing was sent for the names above
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if want := []string{"host", "id", "port", "reason", "seconds", "tries", "type"}; !slices.Equal(keys, want) ||
			m["host"] != "xn--bcher-kva.example" {
			t.Errorf("message %v", m)
		}
		p.say(t, `{"type":"answer","id":"`+m["id"].(string)+`","answer":"no"}`)
		synctest.Wait()
	})
}

// A stop ends the other open questions and every later one; what was allowed stays.
func TestChannelStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, p := newTestChannel(t)
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		r.gt.Ask.Asker = c
		c.onStop = func() { r.gt.hush(errStopped) }
		ask := func(host string) (chan string, string) {
			got := make(chan string, 1)
			go func() { got <- r.try(t, host, 443) }()
			return got, p.message(t)["id"].(string)
		}
		yes, id := ask("new.example.org")
		p.say(t, `{"type":"answer","id":"`+id+`","answer":"run"}`)
		want(t, <-yes, "")
		a, idA := ask("a.example.org")
		b, _ := ask("b.example.org")
		p.say(t, `{"type":"answer","id":"`+idA+`","answer":"stop"}`)
		want(t, <-a, "the owner said stop")
		want(t, <-b, "the owner said stop")
		want(t, r.try(t, "c.example.org", 443), "the owner said stop")
		want(t, r.try(t, "new.example.org", 443), "")
		want(t, r.try(t, "listed.example.com", 443), "")
	})
}

func FuzzChannelLine(f *testing.F) {
	for _, s := range []string{"", "{}", "null", `{"type":"answer","id":"q","answer":"run"}`, `{"type":"end"}`,
		`{"type":"sync","type":"closed","id":null}`, "{\"type\":\"\\u0000\"", strings.Repeat("[", 4000)} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, line []byte) {
		ours, theirs := net.Pipe()
		defer func() { _ = theirs.Close() }()
		c := newChannel(ours) // not started: handle alone
		s := &sent{ctx: t.Context(), q: testQuestion("q", "new.example.org"), reply: make(chan channelReply, 1)}
		c.open["q"] = s
		c.handle(line)
		if m, ok := readMessage(line); len(s.reply) == 1 && (!ok || m.ID != "q") {
			t.Errorf("an answer from %q", line)
		}
	})
}
