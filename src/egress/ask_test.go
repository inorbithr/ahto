package egress

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// fakeAsker records the questions. Each waits for say or for its context.
type fakeAsker struct {
	say chan bool

	mu        sync.Mutex
	asked     []Question
	withdrawn int
}

func (f *fakeAsker) Ask(ctx context.Context, q Question) (bool, error) {
	f.mu.Lock()
	f.asked = append(f.asked, q)
	f.mu.Unlock()
	select {
	case yes := <-f.say:
		return yes, nil
	case <-ctx.Done():
		f.mu.Lock()
		f.withdrawn++
		f.mu.Unlock()
		return false, ctx.Err()
	}
}

func (f *fakeAsker) got() ([]Question, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked), f.withdrawn
}

// answerAfter gives yes to one open question after d of the test's clock.
func (f *fakeAsker) answerAfter(d time.Duration, yes bool) {
	time.AfterFunc(d, func() { f.say <- yes })
}

// askRig is a gate that serves nothing: the tests call open, inside a synctest bubble.
type askRig struct {
	gt    *gate
	dns   *fakeDNS
	asker *fakeAsker

	mu     sync.Mutex
	dialed []string
}

func newAskRig(t *testing.T, g Gate) *askRig {
	t.Helper()
	r := &askRig{asker: &fakeAsker{say: make(chan bool)}, dns: &fakeDNS{answers: map[string][]netip.Addr{
		"new.example.org": public, "listed.example.com": public,
	}}}
	if g.Ask == nil {
		g.Ask = &Asking{}
	}
	g.Ask.Asker = r.asker
	g.Hosts = []string{"listed.example.com"}
	g.Resolver, g.refuse = r.dns, testRefuse
	g.Dial = func(_ context.Context, _, address string) (net.Conn, error) {
		r.mu.Lock()
		r.dialed = append(r.dialed, address)
		r.mu.Unlock()
		c, _ := net.Pipe()
		return c, nil
	}
	gt, err := newGate(t.Context(), g)
	if err != nil {
		t.Fatal(err)
	}
	r.gt = gt
	return r
}

// set changes what the fake resolver answers for host.
func (r *askRig) set(host string, addrs ...netip.Addr) {
	r.dns.mu.Lock()
	r.dns.answers[host] = addrs
	r.dns.mu.Unlock()
}

// try is one request for host:port: "" when it went through, else the refusal's reason.
func (r *askRig) try(t *testing.T, host string, port uint16) string {
	c, _, err := r.gt.open(t.Context(), host, port)
	if err != nil {
		var no *refused
		if !errors.As(err, &no) {
			t.Errorf("not a refusal: %v", err)
		}
		return no.reason
	}
	_ = c.Close()
	r.gt.leave()
	return ""
}

func want(t *testing.T, got, wanted string) {
	t.Helper()
	if got != wanted {
		t.Errorf("got %q, want %q", got, wanted)
	}
}

const waiting = "waiting for the owner"

func TestAskYesWithinTheWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{Ask: &Asking{Run: "run-1", Program: "agent", Pane: "tab-2", Project: "/home/x/shop"}})
		defer r.gt.stop()
		start := time.Now()
		r.asker.answerAfter(3*time.Second, true)
		want(t, r.try(t, "new.example.org", 443), "")
		if d := time.Since(start); d != 3*time.Second {
			t.Errorf("held %v", d)
		}
		asked, _ := r.asker.got()
		if len(asked) != 1 {
			t.Fatalf("questions %d", len(asked))
		}
		q := asked[0]
		if q.ID == "" || q.Run != "run-1" || q.Program != "agent" || q.Pane != "tab-2" || q.Project != "shop" ||
			q.Host != "new.example.org" || q.Port != 443 || q.Reason != "host not allowed" ||
			!q.Since.Equal(start) || q.Until.Sub(q.Since) != 10*time.Minute || q.Tries() != 1 {
			t.Errorf("question %+v", q)
		}
		// The yes lasts for the run: no second question and no second lookup.
		time.Sleep(time.Hour)
		want(t, r.try(t, "new.example.org", 443), "")
		if asked, _ := r.asker.got(); len(asked) != 1 || r.dns.count() != 1 {
			t.Errorf("questions %d, lookups %d", len(asked), r.dns.count())
		}
		// A listed host on a port that is not listed is its own question.
		r.asker.answerAfter(time.Second, true)
		want(t, r.try(t, "listed.example.com", 22), "")
		if asked, _ := r.asker.got(); len(asked) != 2 || asked[1].Reason != "port not allowed" {
			t.Errorf("questions %+v", asked)
		}
	})
}

func TestAskLateYesLetsTheNextTryThrough(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		start := time.Now()
		want(t, r.try(t, "new.example.org", 443), waiting)
		if d := time.Since(start); d != 12*time.Second {
			t.Errorf("held %v", d)
		}
		r.asker.answerAfter(2*time.Minute, true)
		time.Sleep(3 * time.Minute)
		want(t, r.try(t, "new.example.org", 443), "")
		if asked, _ := r.asker.got(); len(asked) != 1 || asked[0].Tries() != 2 {
			t.Errorf("questions %+v", asked)
		}
	})
}

func TestAskNoAnswerAndNo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		want(t, r.try(t, "new.example.org", 443), waiting)
		want(t, r.try(t, "new.example.org", 443), waiting)
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if asked, withdrawn := r.asker.got(); len(asked) != 1 || withdrawn != 1 || len(r.dialed) != 0 {
			t.Errorf("questions %d, withdrawn %d, dialed %v", len(asked), withdrawn, r.dialed)
		}
		// After the question ran out a next try asks again; a no then stays.
		r.asker.answerAfter(time.Second, false)
		want(t, r.try(t, "new.example.org", 443), "the owner said no")
		time.Sleep(time.Hour)
		want(t, r.try(t, "new.example.org", 443), "the owner said no")
		if asked, _ := r.asker.got(); len(asked) != 2 || len(r.dialed) != 0 {
			t.Errorf("questions %d, dialed %v", len(asked), r.dialed)
		}
	})
}

func TestAskTwoTriesShareOneQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() { want(t, r.try(t, "new.example.org", 443), "") })
		}
		synctest.Wait()
		asked, _ := r.asker.got()
		if len(asked) != 1 || asked[0].Tries() != 2 {
			t.Fatalf("questions %+v", asked)
		}
		r.asker.say <- true
		wg.Wait()
	})
}

// A program chooses the name, so no name may reach the DNS before the owner's yes.
func TestAskNoLookupBeforeAYes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{MaxTunnels: 1})
		defer r.gt.stop()
		var wg sync.WaitGroup
		wg.Go(func() { want(t, r.try(t, "secret.example.org", 443), waiting) })
		synctest.Wait()
		want(t, r.try(t, "other.example.org", 443), "host not allowed, too many requests waiting")
		wg.Wait()
		if r.dns.count() != 0 {
			t.Errorf("open question: %d lookups", r.dns.count())
		}
		time.Sleep(10 * time.Minute) // no answer
		r.asker.answerAfter(time.Second, false)
		want(t, r.try(t, "secret.example.org", 443), "the owner said no")
		for _, host := range []string{"a", "b", "c"} {
			want(t, r.try(t, host+".example.org", 443), waiting)
		}
		want(t, r.try(t, "d.example.org", 443), "host not allowed, too many open questions in this run")
		if r.dns.count() != 0 || len(r.dialed) != 0 {
			t.Errorf("lookups %d, dialed %v", r.dns.count(), r.dialed)
		}
	})
}

func TestAskOneLookupAfterAYesThenKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() { want(t, r.try(t, "new.example.org", 443), "") })
		}
		synctest.Wait()
		r.asker.say <- true
		wg.Wait()
		r.set("new.example.org", netip.MustParseAddr("203.0.113.99"))
		want(t, r.try(t, "new.example.org", 443), "")
		if r.dns.count() != 1 || slices.ContainsFunc(r.dialed, func(a string) bool { return a != "203.0.113.10:443" }) {
			t.Errorf("lookups %d, dialed %v", r.dns.count(), r.dialed)
		}
		// A yes for one name is not a yes for a name below it.
		want(t, r.try(t, "sub.new.example.org", 443), waiting)
		if asked, _ := r.asker.got(); len(asked) != 2 || r.dns.count() != 1 {
			t.Errorf("questions %d, lookups %d", len(asked), r.dns.count())
		}
	})
}

func TestAskYesToANameWithNoAddressToDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		for host, addr := range map[string]string{"loop.example.org": "127.0.0.1", "meta.example.org": "169.254.169.254"} {
			r.set(host, netip.MustParseAddr(addr))
			r.asker.answerAfter(time.Second, true)
			_, _, err := r.gt.open(t.Context(), host, 443)
			var no *refused
			if !errors.As(err, &no) || !strings.HasPrefix(no.reason, "address refused: ") || no.status != http.StatusForbidden ||
				no.say != "ahto asked a person, who said yes, but the name has no address the gate may dial" {
				t.Errorf("%s: %v", host, err)
			}
		}
		if len(r.dialed) != 0 {
			t.Errorf("dialed %v", r.dialed)
		}
	})
}

func TestAskFailedLookupKeepsTheYes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		r.asker.answerAfter(time.Second, true)
		want(t, r.try(t, "later.example.org", 443), "lookup failed")
		r.set("later.example.org", public...)
		want(t, r.try(t, "later.example.org", 443), "")
		if asked, _ := r.asker.got(); len(asked) != 1 || r.dns.count() != 2 {
			t.Errorf("questions %d, lookups %d", len(asked), r.dns.count())
		}
	})
}

func TestAskNeverAboutWhatTheGateDoesNotDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		for _, host := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "::1", "fd00:ec2::254"} {
			if got := r.try(t, host, 443); !strings.HasPrefix(got, "address refused: ") {
				t.Errorf("%s: %q", host, got)
			}
		}
		for _, host := range []string{"localhost", "db", "a.localhost", "nas.local", "vault.internal", "box.lan", "home.arpa", "pi.home.arpa"} {
			want(t, r.try(t, host, 443), "host not allowed, local name")
		}
		want(t, r.try(t, "not a name", 443), "host not allowed")
		if asked, _ := r.asker.got(); len(asked) != 0 || len(r.dialed) != 0 || r.dns.count() != 0 {
			t.Errorf("questions %+v, dialed %v, lookups %d", asked, r.dialed, r.dns.count())
		}
	})
}

func TestAskLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var rigs []*askRig
		for range 4 {
			r := newAskRig(t, Gate{Ask: &Asking{Wait: time.Second}})
			defer r.gt.stop()
			rigs = append(rigs, r)
		}
		for i, r := range rigs {
			for j := range askPerRun {
				wanted := waiting
				if i*askPerRun+j >= askTotal {
					wanted = "host not allowed, too many open questions"
				}
				want(t, r.try(t, fmt.Sprintf("h%d.example.org", j), 443), wanted)
			}
		}
		r := rigs[0]
		want(t, r.try(t, "new.example.org", 443), "host not allowed, too many open questions in this run")
		if asked, _ := r.asker.got(); len(asked) != askPerRun {
			t.Errorf("questions %d", len(asked))
		}
		// New host and port pairs are bounded for the whole run, open or not.
		for n := askPerRun; n < askNew; n++ {
			if n%askPerRun == 0 {
				time.Sleep(10 * time.Minute)
			}
			want(t, r.try(t, fmt.Sprintf("h%d.example.org", n), 443), waiting)
		}
		time.Sleep(10 * time.Minute)
		want(t, r.try(t, "new.example.org", 443), "host not allowed, too many new addresses in this run")
		// One already asked about may be asked again.
		want(t, r.try(t, "h0.example.org", 443), waiting)
		if r.dns.count() != 0 {
			t.Errorf("lookups %d", r.dns.count())
		}
	})
}

func TestAskLimitsWaitingRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{MaxTunnels: 2})
		defer r.gt.stop()
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() { want(t, r.try(t, "new.example.org", 443), waiting) })
		}
		synctest.Wait()
		want(t, r.try(t, "new.example.org", 443), "host not allowed, too many requests waiting")
		// A request that waits holds no tunnel slot.
		want(t, r.try(t, "listed.example.com", 443), "")
		wg.Wait()
	})
}

func TestAskCloseWithdraws(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		var wg sync.WaitGroup
		wg.Go(func() { want(t, r.try(t, "new.example.org", 443), waiting) })
		synctest.Wait()
		r.gt.stop()
		wg.Wait()
		if _, withdrawn := r.asker.got(); withdrawn != 1 || openQuestions.Load() != 0 {
			t.Errorf("withdrawn %d, open %d", withdrawn, openQuestions.Load())
		}
		want(t, r.try(t, "other.example.org", 443), "host not allowed, gate closed")
	})
}

func TestAskOffChangesNothing(t *testing.T) {
	dns := &fakeDNS{}
	gt, err := newGate(t.Context(), Gate{Hosts: []string{"listed.example.com"}, Resolver: dns})
	if err != nil {
		t.Fatal(err)
	}
	defer gt.stop()
	for host, wanted := range map[string]string{"new.example.org": "host not allowed", "127.0.0.1": "host not allowed"} {
		_, _, err := gt.open(t.Context(), host, 443)
		want(t, fmt.Sprint(err), wanted)
	}
	_, _, err = gt.open(t.Context(), "listed.example.com", 22)
	want(t, fmt.Sprint(err), "port not allowed")
	if dns.count() != 0 || gt.asked != nil {
		t.Errorf("lookups %d", dns.count())
	}
	if _, err := newGate(t.Context(), Gate{}); err == nil {
		t.Error("a gate with no host, route or asker started")
	}
	if _, err := newGate(t.Context(), Gate{Ask: &Asking{}}); err == nil {
		t.Error("asking with no Asker started")
	}
}

// What runs behind the proxy port can ask only by trying, and can neither give nor read
// an answer there.
func TestAskProxyPortCannotAnswer(t *testing.T) {
	asker := &fakeAsker{say: make(chan bool)}
	r := startGate(t, t.Context(), Gate{Ask: &Asking{Asker: asker, Run: "run-marker", Pane: "pane-marker", Wait: time.Millisecond}},
		map[string][]netip.Addr{"new.example.org": public})
	const line = "CONNECT new.example.org:443 HTTP/1.1\r\nHost: new.example.org:443\r\nProxy-Authorization: "
	refusedPending := func() {
		t.Helper()
		c, err := net.Dial("tcp", strings.TrimPrefix(r.gate.URL(), "http://")) //nolint:noctx // a test
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_, _ = fmt.Fprint(c, line+basic("ahto", r.gate.Token())+"\r\n\r\n")
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		body := string(b)
		if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") != "30" ||
			!strings.HasPrefix(resp.Status, "503 ahto asked a person; try again before 2") ||
			!strings.HasPrefix(body, "ahto asked a person; try again before 2") {
			t.Errorf("%q %q", resp.Status, body)
		}
		for _, leak := range []string{"new.example.org", "203.0.113", "marker"} {
			if strings.Contains(resp.Status+body, leak) {
				t.Errorf("refusal says %q", leak)
			}
		}
	}
	refusedPending()
	auth := "\r\nProxy-Authorization: " + basic("ahto", r.gate.Token()) + "\r\nContent-Length: 0"
	for _, req := range []string{"GET /", "GET /questions", "POST /answer?yes=1", "PUT /ask", "POST http://new.example.org/answer"} {
		c, _, code, _ := send(t, r.gate, req+" HTTP/1.1\r\nHost: gate"+auth)
		_ = c.Close()
		if code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", req, code)
		}
	}
	refusedPending()
	asked, _ := asker.got()
	if len(asked) != 1 || asked[0].Tries() != 2 {
		t.Errorf("questions %+v", asked)
	}
	// The environment a sandbox gets for the gate is the proxy address and its token.
	if u := r.gate.ProxyURL(); strings.Contains(u, "marker") || strings.Contains(u, asked[0].ID) {
		t.Errorf("proxy URL %q holds something of the asker", u)
	}
}
