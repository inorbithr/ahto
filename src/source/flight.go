package source

import (
	"context"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// readingRetry is how long a caller is asked to wait after a stillReading answer.
const readingRetry = 10 * time.Second

// workTimeout bounds one shared computation (an analysis or a code scan of a commit). It
// runs past the call that started it, so a visitor who leaves or times out does not throw
// the work away: the next call finds it done or joins it.
const workTimeout = 15 * time.Minute

// flights runs one computation per key at a time. Later callers join the running one and
// see what it has found so far, then what it finds next.
type flights struct {
	mu sync.Mutex
	m  map[string]*flight
}

// flight is one running or finished computation.
type flight struct {
	done chan struct{}
	val  any
	err  error

	mu    sync.Mutex
	items []any
	more  chan struct{} // closed and replaced on every item
}

// emit adds one item found on the way; the callers that follow the flight get it.
func (f *flight) emit(item any) error {
	f.mu.Lock()
	f.items = append(f.items, item)
	close(f.more)
	f.more = make(chan struct{})
	f.mu.Unlock()
	return nil
}

// do joins the flight for key or starts it; started says which. work runs on the server's context, not the
// caller's, and the result is passed to keep before any caller sees the flight done.
func (s *Server) do(key string, work func(ctx context.Context, f *flight) (any, error), keep func(any)) (f *flight, started bool) {
	s.flights.mu.Lock()
	defer s.flights.mu.Unlock()
	if s.flights.m == nil {
		s.flights.m = map[string]*flight{}
	}
	if f, ok := s.flights.m[key]; ok {
		return f, false
	}
	f = &flight{done: make(chan struct{}), more: make(chan struct{})}
	s.flights.m[key] = f
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, workTimeout)
		defer cancel()
		f.val, f.err = work(ctx, f)
		if f.err == nil && keep != nil {
			keep(f.val)
		}
		s.flights.mu.Lock()
		delete(s.flights.m, key)
		s.flights.mu.Unlock()
		close(f.done)
	}()
	return f, true
}

// wait is the flight's result. follow, when not nil, gets every item in order, those found
// before the call first. A caller with a deadline gives up a second before it with
// Unavailable, which says the work goes on, rather than a bare deadline error.
func (f *flight) wait(ctx context.Context, what string, follow func(any) error) (any, error) {
	stop := ctx.Done()
	if dl, ok := ctx.Deadline(); ok && follow == nil {
		t := time.NewTimer(time.Until(dl) - time.Second)
		defer t.Stop()
		early := make(chan struct{})
		go func() {
			select {
			case <-t.C:
				close(early)
			case <-ctx.Done():
				close(early)
			case <-f.done:
			}
		}()
		stop = early
	}
	sent := 0
	for {
		f.mu.Lock()
		todo, more := f.items[sent:], f.more
		f.mu.Unlock()
		if follow != nil {
			for _, it := range todo {
				if err := follow(it); err != nil {
					return nil, err
				}
			}
		}
		sent += len(todo)
		select {
		case <-f.done:
			if follow != nil {
				f.mu.Lock()
				rest := f.items[sent:]
				f.mu.Unlock()
				for _, it := range rest {
					if err := follow(it); err != nil {
						return nil, err
					}
				}
			}
			return f.val, f.err
		case <-more:
		case <-stop:
			if ctx.Err() != nil && follow != nil {
				return nil, ctx.Err()
			}
			return nil, stillReading(what)
		}
	}
}

// stillReading is the Unavailable a call gets while ahto reads what it asked for: the work
// goes on and is kept, so the caller asks again. It carries a RetryInfo detail, which the
// HTTP surfaces turn into Retry-After: no Unavailable answer but askAgain's does (a refusal that
// will not change is not a wait).
func stillReading(what string) error {
	return askAgain("ahto is still reading " + what + "; the work goes on and is kept, ask again in a minute")
}

// askAgain is an Unavailable answer with msg that a later call may not get, as stillReading's.
func askAgain(msg string) error {
	st := status.New(codes.Unavailable, msg)
	if d, err := st.WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(readingRetry)}); err == nil {
		st = d
	}
	return st.Err()
}

// isStillReading says whether err is a stillReading answer, or another one of askAgain.
func isStillReading(err error) bool {
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.Unavailable {
		return false
	}
	for _, d := range st.Details() {
		if _, ok := d.(*errdetails.RetryInfo); ok {
			return true
		}
	}
	return false
}
