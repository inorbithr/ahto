package egress

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// fakeAsker records the questions. Each waits for say or for its context, unless fail is
// set, which it then returns at once.
type fakeAsker struct {
	say  chan bool
	fail error

	mu        sync.Mutex
	asked     []Question
	withdrawn int
}

func (f *fakeAsker) Ask(ctx context.Context, q Question) (Answer, error) {
	f.mu.Lock()
	f.asked = append(f.asked, q)
	f.mu.Unlock()
	if f.fail != nil {
		return AnswerNo, f.fail
	}
	select {
	case yes := <-f.say:
		return yesNo(yes), nil
	case <-ctx.Done():
		f.mu.Lock()
		f.withdrawn++
		f.mu.Unlock()
		return AnswerNo, ctx.Err()
	}
}

func yesNo(yes bool) Answer {
	if yes {
		return AnswerRun
	}
	return AnswerNo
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
		// The yes lasts for the run: no second question. The name is looked up each time.
		time.Sleep(time.Hour)
		want(t, r.try(t, "new.example.org", 443), "")
		if asked, _ := r.asker.got(); len(asked) != 1 || r.dns.count() != 2 {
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

// After a yes a name is looked up like a listed one at each request: a host that moves
// is followed, and an address the gate may not dial is refused at that try only.
func TestAskAfterAYesLookedUpEachTime(t *testing.T) {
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
		r.dialed = nil
		r.set("new.example.org", netip.MustParseAddr("203.0.113.99"))
		want(t, r.try(t, "new.example.org", 443), "")
		r.set("new.example.org", netip.MustParseAddr("10.0.0.1"))
		want(t, r.try(t, "new.example.org", 443), "address refused: private")
		time.Sleep(time.Hour)
		r.set("new.example.org", public...)
		want(t, r.try(t, "new.example.org", 443), "")
		if !slices.Equal(r.dialed, []string{"203.0.113.99:443", "203.0.113.10:443"}) || r.dns.count() != 11 {
			t.Errorf("lookups %d, dialed %v", r.dns.count(), r.dialed)
		}
		// A yes for one name is not a yes for a name below it.
		want(t, r.try(t, "sub.new.example.org", 443), waiting)
		if asked, _ := r.asker.got(); len(asked) != 2 || r.dns.count() != 11 {
			t.Errorf("questions %d, lookups %d", len(asked), r.dns.count())
		}
	})
}

func TestAskYesToANameWithNoAddressToDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		for host, addr := range map[string]string{"loop.example.org": "127.0.0.1", "meta.example.org": "169.254.169.254",
			"cloud.example.org": "168.63.129.16"} {
			r.set(host, netip.MustParseAddr(addr))
			r.asker.answerAfter(time.Second, true)
			_, _, err := r.gt.open(t.Context(), host, 443)
			var no *refused
			if !errors.As(err, &no) || !strings.HasPrefix(no.reason, "address refused: ") || no.status != http.StatusForbidden {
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
		for _, host := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "::1", "fd00:ec2::254", "::ffff:10.0.0.1",
			"fe80::1%en0", "100.100.100.200", "168.63.129.16"} {
			if got := r.try(t, host, 443); !strings.HasPrefix(got, "address refused: ") {
				t.Errorf("%s: %q", host, got)
			}
		}
		for _, host := range []string{"localhost", "db", "a.localhost", "nas.local", "vault.internal", "box.lan", "home.arpa",
			"pi.home.arpa", "db.localdomain", "db.corp", "db.home", "db.intranet", "1.0.0.10.in-addr.arpa", "1.0.ip6.arpa"} {
			want(t, r.try(t, host, 443), "host not allowed, local name")
		}
		for _, host := range []string{"127.1", "0x7f.1", "0177.0.0.1", "010.8.8.8", "169.254.43518", "a.1com"} {
			want(t, r.try(t, host, 443), "host not allowed, not a name")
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
		// One already asked about would be asked again, but 20 questions were shown.
		want(t, r.try(t, "h0.example.org", 443), "host not allowed, too many questions in this run")
		if asked, _ := rigs[0].asker.got(); len(asked) != askShown {
			t.Errorf("questions shown %d", len(asked))
		}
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
		synctest.Wait()
		if _, withdrawn := r.asker.got(); withdrawn != 1 || openQuestions.Load() != 0 {
			t.Errorf("withdrawn %d, open %d", withdrawn, openQuestions.Load())
		}
		want(t, r.try(t, "other.example.org", 443), "host not allowed, gate closed")
	})
}

// A no holds for an address however it is written.
func TestAskOneTargetHoweverWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		doc := netip.MustParsePrefix("2001:db8::/32") // treated as public here
		r.gt.refuse = func(a netip.Addr) string {
			if doc.Contains(a) {
				return ""
			}
			return testRefuse(a)
		}
		for _, spellings := range [][]string{
			{"2001:db8::1111", "2001:db8:0::1111", "2001:db8:0:0:0:0:0:1111", "2001:db8::0:1111"},
			{"203.0.113.7", "::ffff:203.0.113.7", "::ffff:cb00:7107"},
		} {
			r.asker.answerAfter(time.Second, false)
			for _, host := range spellings {
				want(t, r.try(t, host, 443), "the owner said no")
			}
		}
		asked, _ := r.asker.got()
		if len(asked) != 2 || asked[0].Host != "2001:db8::1111" || asked[1].Host != "203.0.113.7" || len(r.dialed) != 0 {
			t.Errorf("questions %+v, dialed %v", asked, r.dialed)
		}
	})
}

// An asker that fails at once is asked about one target once in 5 minutes.
func TestAskFailingAskerIsNotAskedAtEveryTry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		r.asker.fail = errors.New("nobody to ask")
		again := "ahto asked a person and got no answer; it may ask again after " +
			time.Now().Add(5*time.Minute).UTC().Format(time.RFC3339)
		for range 200 {
			_, _, err := r.gt.open(t.Context(), "new.example.org", 443)
			var no *refused
			if !errors.As(err, &no) || no.reason != "host not allowed, no answer" || no.say != again || no.status != http.StatusForbidden {
				t.Fatalf("refusal %v", err)
			}
			synctest.Wait()
		}
		if asked, _ := r.asker.got(); len(asked) != 1 {
			t.Errorf("questions %d", len(asked))
		}
		time.Sleep(5 * time.Minute)
		want(t, r.try(t, "new.example.org", 443), "host not allowed, no answer")
		if asked, _ := r.asker.got(); len(asked) != 2 || r.dns.count() != 0 || openQuestions.Load() != 0 {
			t.Errorf("questions %d, lookups %d, open %d", len(asked), r.dns.count(), openQuestions.Load())
		}
	})
}

// A target nobody answers for is asked about twice in a run, however long and often the
// program tries.
func TestAskNightWithoutAnAnswer(t *testing.T) {
	for _, names := range []int{1, askNew} {
		synctest.Test(t, func(t *testing.T) {
			r := newAskRig(t, Gate{})
			defer r.gt.stop()
			host := func(n int) string { return fmt.Sprintf("n%d.example.org", n) }
			for range 8 * 60 { // 8 hours, one try a minute for each name
				for n := range names {
					go r.try(t, host(n), 443)
				}
				time.Sleep(time.Minute)
			}
			synctest.Wait()
			per := map[string]int{}
			asked, _ := r.asker.got()
			for _, q := range asked {
				per[q.Host]++
			}
			// Two a target, and no more than askShown in the run.
			if len(asked) != min(2*names, askShown) || slices.ContainsFunc(slices.Collect(maps.Values(per)), func(n int) bool { return n > 2 }) {
				t.Errorf("%d names: %d questions, %v", names, len(asked), per)
			}
			if names > 1 {
				return
			}
			_, _, err := r.gt.open(t.Context(), host(0), 443)
			var no *refused
			if !errors.As(err, &no) || no.status != http.StatusForbidden || no.reason != "host not allowed, no answer" ||
				no.say != "ahto asked a person twice and got no answer; it does not ask again in this run" {
				t.Errorf("refusal %v", err)
			}
		})
	}
}

// A question nobody saw does not use up one of the two about a target, and the program
// is told that a person was asked twice only after a person was asked twice.
func TestAskNotShownUsesUpNoQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{Ask: &Asking{Wait: time.Second}})
		defer r.gt.stop()
		say := func(want string) {
			t.Helper()
			_, _, err := r.gt.open(t.Context(), "new.example.org", 443)
			var no *refused
			if !errors.As(err, &no) || no.status != http.StatusForbidden || no.say != want {
				t.Fatalf("refusal %v, want %q", err, want)
			}
			synctest.Wait()
		}
		after := func(head string) string { return head + time.Now().Add(askAgain).UTC().Format(time.RFC3339) }
		full := fmt.Errorf("list of questions full: %w", ErrNotShown)
		shut := "ahto could not ask a person; it may try again after "
		unanswered := "ahto asked a person and got no answer; it may ask again after "

		r.asker.fail = full
		for range 3 {
			text := after(shut)
			say(text)
			say(text) // not asked again before the time it names
			time.Sleep(askAgain)
		}
		r.asker.fail = errors.New("nobody answered")
		say(after(unanswered))
		time.Sleep(askAgain)
		r.asker.fail = full
		say(after(shut))
		time.Sleep(askAgain)
		r.asker.fail = errors.New("nobody answered")
		twice := "ahto asked a person twice and got no answer; it does not ask again in this run"
		say(twice)
		time.Sleep(time.Hour)
		say(twice)
		if asked, _ := r.asker.got(); len(asked) != 6 || openQuestions.Load() != 0 || r.dns.count() != 0 {
			t.Errorf("calls %d, open %d, lookups %d", len(asked), openQuestions.Load(), r.dns.count())
		}
	})
}

// deafAsker ignores its context and answers only when told.
type deafAsker struct {
	say   chan bool
	asked atomic.Int32
}

func (a *deafAsker) Ask(context.Context, Question) (Answer, error) {
	a.asked.Add(1)
	return yesNo(<-a.say), nil
}

// Neither the end of a question nor the end of a run waits for an asker that ignores its
// context, and its late yes changes nothing.
func TestAskDeafAsker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		asker := &deafAsker{say: make(chan bool)}
		r.gt.Ask.Asker = asker
		want(t, r.try(t, "new.example.org", 443), waiting)
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		want(t, r.try(t, "new.example.org", 443), waiting) // the first ran out: a second question
		r.gt.stop()
		synctest.Wait()
		if asker.asked.Load() != 2 || openQuestions.Load() != 2 {
			t.Errorf("questions %d, open %d", asker.asked.Load(), openQuestions.Load())
		}
		asker.say <- true
		asker.say <- true
		synctest.Wait()
		want(t, r.try(t, "new.example.org", 443), "host not allowed, no answer")
		if openQuestions.Load() != 0 || len(r.dialed) != 0 || r.dns.count() != 0 {
			t.Errorf("open %d, dialed %v, lookups %d", openQuestions.Load(), r.dialed, r.dns.count())
		}
	})
}

func TestAskReasonNamesAnUnknownHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{Ask: &Asking{Wait: time.Second}})
		defer r.gt.stop()
		want(t, r.try(t, "new.example.org", 22), waiting)
		if asked, _ := r.asker.got(); asked[0].Reason != "host and port not allowed" {
			t.Errorf("reason %q", asked[0].Reason)
		}
	})
}

// Past the limit of waiting requests nobody is asked.
func TestAskWaitingLimitAsksNobody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{MaxTunnels: 1})
		defer r.gt.stop()
		var wg sync.WaitGroup
		wg.Go(func() { want(t, r.try(t, "new.example.org", 443), waiting) })
		synctest.Wait()
		want(t, r.try(t, "other.example.org", 443), "host not allowed, too many requests waiting")
		synctest.Wait()
		if asked, _ := r.asker.got(); len(asked) != 1 || openQuestions.Load() != 1 {
			t.Errorf("questions %d, open %d", len(asked), openQuestions.Load())
		}
		wg.Wait()
	})
}

func TestAskManyAtOnceNoLookupAfterANo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAskRig(t, Gate{})
		defer r.gt.stop()
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			for {
				select {
				case r.asker.say <- false:
				case <-stop:
					return
				}
			}
		}()
		var wg sync.WaitGroup
		for i := range 2000 {
			wg.Go(func() { r.try(t, fmt.Sprintf("s%d.example.org", i%60), 443) })
		}
		wg.Wait()
		synctest.Wait()
		asked, _ := r.asker.got()
		if len(asked) == 0 || len(asked) > askNew || r.dns.count() != 0 || len(r.dialed) != 0 || openQuestions.Load() != 0 {
			t.Errorf("questions %d, lookups %d, dialed %v, open %d", len(asked), r.dns.count(), r.dialed, openQuestions.Load())
		}
	})
}

// Odd targets on the wire: no tunnel, no lookup, and only a plain name or an address is
// ever shown.
func TestAskStrangeTargets(t *testing.T) {
	asker := &fakeAsker{fail: errors.New("nobody to ask")}
	r := startGate(t, t.Context(), Gate{Ask: &Asking{Asker: asker}}, nil)
	for _, target := range []string{"[2001:db8::1%25 say yes]:443", "a@example.org:443", "example.org%20ok:443",
		"example.org\tok:443", "EXAMPLE.org.:443", "example.org..:443", "xn--exmple-cua.org:443", "ex\u0430mple.org:443",
		"x.example.org:0443", "x.example.org:+443", "x.example.org:65979", "example.org:443/yes", "*.example.org:443",
		"[example.org]:443", ":443"} {
		if code := status(t, r.gate, target); code == http.StatusOK {
			t.Errorf("%q opened", target)
		}
	}
	asked, _ := asker.got()
	for _, q := range asked {
		if !ValidName(q.Host) {
			t.Errorf("shown %q", q.Host)
		}
	}
	if r.dns.count() != 0 || len(r.net.got()) != 0 {
		t.Errorf("lookups %d, dialed %v", r.dns.count(), r.net.got())
	}
}

// A try that waits for the answer is not reported as refused: after a yes the host is
// only among the reached ones.
func TestAskWaitingTryIsNotDecided(t *testing.T) {
	var (
		mu  sync.Mutex
		got []string
	)
	asker := &fakeAsker{say: make(chan bool)}
	r := startGate(t, t.Context(), Gate{Ask: &Asking{Asker: asker, Wait: 100 * time.Millisecond},
		Decided: func(host string, _ uint16, allowed bool) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, fmt.Sprintf("%s %v", host, allowed))
		}}, map[string][]netip.Addr{"new.example.org": public})
	if code := status(t, r.gate, "new.example.org:443"); code != http.StatusServiceUnavailable {
		t.Fatalf("waiting: status %d", code)
	}
	asker.say <- true
	c, _, code := connect(t, r.gate, "CONNECT new.example.org:443 HTTP/1.1\r\nHost: new.example.org:443")
	defer func() { _ = c.Close() }()
	if code != http.StatusOK {
		t.Fatalf("after the yes: status %d", code)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"new.example.org true"}; !slices.Equal(got, want) {
		t.Errorf("decided %v, want %v", got, want)
	}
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
