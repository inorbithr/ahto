package source

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/forge"
)

// pullsFake is GitHub for the reader: the listed and the older pull requests, and why a read
// fails.
type pullsFake struct {
	mu    sync.Mutex
	open  map[int]forge.PullStatus
	old   map[int]forge.PullStatus // answered only when named
	fail  error
	reads []string
	now   string // the name after a rename, owner/repo
}

func (f *pullsFake) PullStates(_ context.Context, owner, repo string, list bool, numbers []int, _ time.Time) (forge.PullList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	read := owner + "/" + repo
	if list {
		read += " list"
	}
	for _, n := range numbers {
		read += " " + strconv.Itoa(n)
	}
	f.reads = append(f.reads, read)
	out := forge.PullList{Repo: cmp.Or(f.now, owner+"/"+repo), Pulls: map[int]forge.PullStatus{}}
	if f.fail != nil {
		return out, f.fail
	}
	if list {
		for _, n := range slices.Sorted(maps.Keys(f.open)) {
			out.Listed, out.Pulls[n] = append(out.Listed, n), f.open[n]
		}
	}
	for _, n := range numbers {
		if p, ok := f.open[n]; ok {
			out.Pulls[n] = p
		} else if p, ok := f.old[n]; ok {
			out.Pulls[n] = p
		}
	}
	return out, nil
}

func (f *pullsFake) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *pullsFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reads)
}

func openPull(n int) forge.PullStatus {
	return forge.PullStatus{Number: n, State: forge.PullOpen, Checks: forge.Checks{State: forge.ChecksPending}}
}

// pullServer is a server with only what GetPulls and WatchPulls use.
func pullServer(t *testing.T, f *pullsFake, visible func(ctx context.Context, key, now string) bool) *Server {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{ctx: ctx, cancel: cancel}
	s.pulls.start(ctx)
	s.pulls.repos, s.pulls.client, s.pulls.visible = []string{"github.com/o/*"}, f, visible
	t.Cleanup(func() { s.pulls.close(cancel) })
	return s
}

type pullStream struct {
	grpc.ServerStream
	ctx context.Context
	out chan *sourcev1.WatchPullsResponse
}

func (p pullStream) Context() context.Context { return p.ctx }

func (p pullStream) Send(m *sourcev1.WatchPullsResponse) error { p.out <- m; return nil }

// watch starts a stream and answers its messages, its end and how to leave.
func watch(s *Server, repo string, numbers ...int32) (chan *sourcev1.WatchPullsResponse, chan error, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	out, done := make(chan *sourcev1.WatchPullsResponse, 100), make(chan error, 1)
	go func() {
		done <- s.WatchPulls(&sourcev1.WatchPullsRequest{Repo: repo, Numbers: numbers}, pullStream{ctx: ctx, out: out})
	}()
	return out, done, cancel
}

func got(t *testing.T, out chan *sourcev1.WatchPullsResponse) *sourcev1.WatchPullsResponse {
	t.Helper()
	synctest.Wait()
	select {
	case m := <-out:
		return m
	default:
		t.Fatal("no message")
		return nil
	}
}

func quiet(t *testing.T, out chan *sourcev1.WatchPullsResponse) {
	t.Helper()
	synctest.Wait()
	select {
	case m := <-out:
		t.Fatalf("a message was sent: %v", m)
	default:
	}
}

// ended waits for a stream that was left.
func ended(t *testing.T, done chan error) {
	t.Helper()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func numbersOf(pulls []*sourcev1.Pull) string {
	var s []string
	for _, p := range pulls {
		s = append(s, strconv.Itoa(int(p.Number))+":"+strings.TrimPrefix(p.State.String(), "PULL_STATE_"))
	}
	return strings.Join(s, " ")
}

// How many checks still run is said, zero too, except where the checks may not be read.
func TestPullMessageRunning(t *testing.T) {
	p := openPull(7)
	p.Checks = forge.Checks{State: forge.ChecksFailed, Total: 3, Running: 2}
	if c := pullMessage(p).GetChecks(); c.Running == nil || c.GetRunning() != 2 {
		t.Errorf("two running: %v", c)
	}
	p.Checks.Running = 0
	if c := pullMessage(p).GetChecks(); c.Running == nil || c.GetRunning() != 0 {
		t.Errorf("none running: %v", c)
	}
	p.Checks = forge.Checks{State: forge.ChecksUnknown}
	if c := pullMessage(p).GetChecks(); c.Running != nil {
		t.Errorf("checks not read: %v", c)
	}
}

// synctest.Test fails when a goroutine of its bubble never ends, so each test below also
// shows that the reader and the streams leave none behind.
func TestWatchPulls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &pullsFake{open: map[int]forge.PullStatus{1: openPull(1), 2: openPull(2)}}
		s := pullServer(t, f, nil)
		out, done, leave := watch(s, "github.com/o/r")
		first := got(t, out)
		if !first.All || numbersOf(first.Pulls) != "1:OPEN 2:OPEN" || first.Repo != "github.com/o/r" || first.ReadAt == nil {
			t.Fatalf("first = %v", first)
		}

		time.Sleep(pullsEvery) // nothing changed
		same := got(t, out)
		if same.All || len(same.Pulls) != 0 || !same.ReadAt.AsTime().After(first.ReadAt.AsTime()) {
			t.Fatalf("a read without change = %v", same)
		}

		f.set(func() { // merged between two reads
			p := openPull(1)
			p.State, p.MergeCommit = forge.PullMerged, "abc"
			f.open[1] = p
		})
		time.Sleep(pullsEvery)
		if m := got(t, out); numbersOf(m.Pulls) != "1:MERGED" || m.Pulls[0].MergeCommit != "abc" {
			t.Fatalf("after the merge = %v", m)
		}
		for _, state := range []string{forge.PullClosed, forge.PullOpen} { // closed, then reopened
			f.set(func() {
				p := openPull(2)
				p.State = state
				f.open[2] = p
			})
			time.Sleep(pullsEvery)
			if m := got(t, out); numbersOf(m.Pulls) != "2:"+strings.ToUpper(state) {
				t.Fatalf("after %s = %v", state, m)
			}
		}

		time.Sleep(pullsEvery)
		last := got(t, out).ReadAt.AsTime()
		f.set(func() { f.fail = errors.New("GitHub is away") })
		for range 2 {
			time.Sleep(pullsEvery)
			if m := got(t, out); m.Problem != "GitHub is away" || len(m.Pulls) != 0 || !m.ReadAt.AsTime().Equal(last) {
				t.Fatalf("a failed read = %v, want read_at %s", m, last)
			}
		}

		leave()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		n := f.count()
		time.Sleep(time.Hour)
		synctest.Wait()
		if f.count() != n {
			t.Fatalf("%d reads after the last listener left", f.count()-n)
		}

		// Merged while nobody listened: the next stream says so at once.
		f.set(func() {
			p := openPull(1)
			p.State = forge.PullMerged
			f.fail, f.open = nil, map[int]forge.PullStatus{1: p}
		})
		out, done, leave = watch(s, "github.com/o/r")
		if m := got(t, out); !m.All || numbersOf(m.Pulls) != "1:MERGED" {
			t.Fatalf("after a pause = %v", m)
		}
		leave()
		ended(t, done)
	})
}

func TestWatchPullsShareOneRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &pullsFake{open: map[int]forge.PullStatus{1: openPull(1)}, old: map[int]forge.PullStatus{4: openPull(4)}}
		s := pullServer(t, f, nil)
		a, aDone, leaveA := watch(s, "github.com/o/r")
		got(t, a)
		b, bDone, leaveB := watch(s, "github.com/O/R") // the same repository
		if m := got(t, b); !m.All || numbersOf(m.Pulls) != "1:OPEN" || f.count() != 1 {
			t.Fatalf("a second stream = %v after %d reads", m, f.count())
		}
		quiet(t, a)
		time.Sleep(pullsEvery)
		got(t, a)
		got(t, b)
		if f.count() != 2 {
			t.Fatalf("%d reads for two listeners, want 2", f.count())
		}
		// A number the last read did not hold is read at once, with the others.
		c, cDone, leaveC := watch(s, "github.com/o/r", 4, 9)
		m := got(t, c)
		if numbersOf(m.Pulls) != "4:OPEN" || !slices.Equal(m.Missing, []int32{9}) || f.count() != 3 || f.reads[2] != "o/r list 4 9" {
			t.Fatalf("by number = %v, reads %q", m, f.reads)
		}
		got(t, a)
		got(t, b)
		res, err := s.GetPulls(t.Context(), &sourcev1.GetPullsRequest{Repo: "github.com/o/r", Numbers: []int32{4}})
		if err != nil || numbersOf(res.Pulls) != "4:OPEN" || f.count() != 3 {
			t.Fatalf("GetPulls just after a read = %v, %v, %d reads", res, err, f.count())
		}
		time.Sleep(pullsFresh)
		if res, err = s.GetPulls(t.Context(), &sourcev1.GetPullsRequest{Repo: "github.com/o/r"}); err != nil || numbersOf(res.Pulls) != "1:OPEN" || f.count() != 4 {
			t.Fatalf("GetPulls later = %v, %v, %d reads", res, err, f.count())
		}
		leaveA()
		leaveB()
		leaveC()
		ended(t, aDone)
		ended(t, bDone)
		ended(t, cDone)
	})
}

func TestGetPullsKeepsTheLastRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &pullsFake{open: map[int]forge.PullStatus{1: openPull(1)}}
		s := pullServer(t, f, nil)
		req := &sourcev1.GetPullsRequest{Repo: "github.com/o/r"}
		for range 3 {
			if res, err := s.GetPulls(t.Context(), req); err != nil || numbersOf(res.Pulls) != "1:OPEN" {
				t.Fatal(res, err)
			}
			time.Sleep(time.Second)
		}
		if f.count() != 1 {
			t.Fatalf("%d reads within %s, want 1", f.count(), pullsFresh)
		}
	})
}

// A read that failed says why, and nothing about what no read has answered yet.
func TestPullsNotReadYet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &pullsFake{open: map[int]forge.PullStatus{1: openPull(1), 2: openPull(2), 9: openPull(9)}}
		s := pullServer(t, f, nil)
		one, _, leave := watch(s, "github.com/o/r", 1)
		defer leave()
		got(t, one)
		f.set(func() { f.fail = errors.New("502") })
		time.Sleep(10 * time.Second)

		list, _, leave2 := watch(s, "github.com/o/r")
		defer leave2()
		if m := got(t, list); m.ReadAt != nil || m.All || len(m.Pulls) != 0 || m.Problem != "502" {
			t.Fatalf("the list before any read of it = %v", m)
		}
		for _, numbers := range [][]int32{nil, {9}, {1, 9}} {
			m, err := s.GetPulls(t.Context(), &sourcev1.GetPullsRequest{Repo: "github.com/o/r", Numbers: numbers})
			if err != nil || m.ReadAt != nil || len(m.Pulls)+len(m.Missing) != 0 || m.Problem != "502" {
				t.Fatalf("numbers %v before any read of them = %v, %v", numbers, m, err)
			}
		}
		// What the good read answered stays, with its time and the problem since.
		if m, err := s.GetPulls(t.Context(), &sourcev1.GetPullsRequest{Repo: "github.com/o/r", Numbers: []int32{1}}); err != nil || m.ReadAt == nil || numbersOf(m.Pulls) != "1:OPEN" || m.Problem != "502" {
			t.Fatalf("number 1 = %v, %v", m, err)
		}

		f.set(func() { f.fail = nil })
		time.Sleep(pullsEvery)
		synctest.Wait()
		var last *sourcev1.WatchPullsResponse
		for len(list) > 0 {
			last = <-list
		}
		if last == nil || !last.All || last.ReadAt == nil || numbersOf(last.Pulls) != "1:OPEN 2:OPEN 9:OPEN" || last.Problem != "" {
			t.Fatalf("the first read of the list = %v", last)
		}
	})
}

func TestPullsWaitsForGitHubsLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &pullsFake{fail: fmt.Errorf("GitHub: %w", &forge.LimitError{Wait: 10 * time.Minute})}
		s := pullServer(t, f, nil)
		out, done, leave := watch(s, "github.com/o/r")
		synctest.Wait()
		if m := <-out; m.ReadAt != nil || m.All || len(m.Pulls) != 0 {
			t.Fatalf("limited = %v", m)
		}
		// Another repository waits too: the limit is the token's.
		if _, err := s.GetPulls(t.Context(), &sourcev1.GetPullsRequest{Repo: "github.com/o/other"}); err != nil || f.count() != 1 {
			t.Fatal(err, f.count())
		}
		time.Sleep(10*time.Minute - time.Second)
		synctest.Wait()
		if f.count() != 1 {
			t.Fatalf("%d reads during the wait, want 1", f.count())
		}
		f.set(func() { f.fail, f.open = nil, map[int]forge.PullStatus{1: openPull(1)} })
		time.Sleep(2 * time.Second)
		synctest.Wait()
		var last *sourcev1.WatchPullsResponse
		for len(out) > 0 {
			last = <-out
		}
		if f.count() != 2 || last == nil || !last.All || numbersOf(last.Pulls) != "1:OPEN" || last.Problem != "" {
			t.Fatalf("after the wait: %d reads, %v", f.count(), last)
		}
		leave()
		ended(t, done)
	})
}

func TestPullsRefuses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &pullsFake{}
		var shown atomic.Bool
		shown.Store(true)
		s := pullServer(t, f, func(_ context.Context, key, now string) bool {
			return shown.Load() && key != "github.com/o/hidden" && now != "github.com/o/hidden"
		})
		var words []string
		refused := func(repo string) {
			t.Helper()
			_, err := s.GetPulls(t.Context(), &sourcev1.GetPullsRequest{Repo: repo})
			if status.Code(err) != codes.NotFound {
				t.Fatalf("%s: %v", repo, err)
			}
			words = append(words, err.Error())
		}
		refused("github.com/other/r") // not listed
		refused("github.com/o/hidden")
		if f.count() != 0 {
			t.Fatalf("GitHub was asked %q", f.reads)
		}
		f.set(func() { f.fail = forge.ErrNotFound })
		refused("github.com/o/none") // listed, and GitHub has none
		if len(slices.Compact(words)) != 1 {
			t.Fatalf("the answers differ: %q", words)
		}
		f.set(func() { f.fail = nil })

		f.set(func() { f.now = "o/hidden" }) // renamed to a name the caller may not be shown
		refused("github.com/o/renamed")
		moved, movedDone, leaveMoved := watch(s, "github.com/o/renamed")
		defer leaveMoved()
		if err := <-movedDone; err == nil || err.Error() != words[0] || len(moved) != 0 {
			t.Fatalf("a stream of a renamed repository = %v, %d messages", err, len(moved))
		}
		f.set(func() { f.now = "" })

		out, done, leave := watch(s, "github.com/o/r")
		defer leave()
		got(t, out)
		shown.Store(false) // never_share lists it while the stream is open
		time.Sleep(pullsEvery)
		synctest.Wait()
		if err := <-done; status.Code(err) != codes.NotFound || len(out) != 0 {
			t.Fatalf("end = %v, %d messages", err, len(out))
		}

		shown.Store(true)
		for _, req := range []*sourcev1.GetPullsRequest{{}, {Repo: "github.com/o/r", Numbers: []int32{0}}, {Repo: "github.com/o/r", Numbers: make([]int32, maxPullNumbers+1)}} {
			if _, err := s.GetPulls(t.Context(), req); status.Code(err) != codes.InvalidArgument {
				t.Errorf("%v: %v", req, err)
			}
		}
	})
}

func TestPullsLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := pullServer(t, &pullsFake{}, nil)
		var ends []chan error
		var leave []context.CancelFunc
		for range maxPullListeners {
			_, done, l := watch(s, "github.com/o/r")
			ends, leave = append(ends, done), append(leave, l)
		}
		synctest.Wait()
		if _, err := s.GetPulls(t.Context(), &sourcev1.GetPullsRequest{Repo: "github.com/o/r"}); status.Code(err) != codes.ResourceExhausted {
			t.Errorf("one over the listeners: %v", err)
		}
		for i, l := range leave {
			l()
			ended(t, ends[i])
		}
		ends = nil
		n := int32(0)
		for range maxPullAsked/maxPullNumbers + 1 {
			numbers := make([]int32, maxPullNumbers)
			for i := range numbers {
				n++
				numbers[i] = n
			}
			_, done, l := watch(s, "github.com/o/r", numbers...)
			defer l()
			ends = append(ends, done)
			synctest.Wait()
		}
		if err := <-ends[len(ends)-1]; status.Code(err) != codes.ResourceExhausted {
			t.Errorf("one over the named numbers: %v", err)
		}
		// Closing the server ends the streams that are left.
		s.pulls.close(s.cancel)
		for _, done := range ends[:len(ends)-1] {
			if err := <-done; err != nil {
				t.Errorf("a stream ended with %v as the server closed", err)
			}
		}
	})
}
