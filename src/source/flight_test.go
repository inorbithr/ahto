package source

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Callers of one key share one run; a caller whose deadline comes first gets Unavailable
// while the work goes on and is kept; a follower sees the items found before it joined.
func TestFlights(t *testing.T) {
	s := &Server{ctx: context.Background()}
	var runs atomic.Int32
	release := make(chan struct{})
	kept := make(chan any, 1)
	work := func(_ context.Context, f *flight) (any, error) {
		runs.Add(1)
		_ = f.emit(1)
		<-release
		_ = f.emit(2)
		return "done", nil
	}
	f1, started := s.do("k", work, func(v any) { kept <- v })
	f2, again := s.do("k", work, nil)
	if !started || again || f1 != f2 {
		t.Fatalf("started=%v again=%v same=%v", started, again, f1 == f2)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	if _, err := f1.wait(ctx, "repo at abc", nil); status.Code(err) != codes.Unavailable {
		t.Fatalf("early wait: %v, want Unavailable", err)
	}

	var seen []any
	got := make(chan error, 1)
	go func() {
		_, err := f2.wait(context.Background(), "repo", func(v any) error { seen = append(seen, v); return nil })
		got <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	if err := <-got; err != nil {
		t.Fatal(err)
	}
	if v, err := f1.wait(context.Background(), "repo", nil); v != "done" || err != nil {
		t.Fatalf("result %v %v", v, err)
	}
	if len(seen) != 2 || seen[0] != 1 || seen[1] != 2 || runs.Load() != 1 || <-kept != "done" {
		t.Fatalf("seen %v runs %d", seen, runs.Load())
	}
	if _, again := s.do("k", work, nil); !again {
		t.Fatal("a finished flight is not started again")
	}
}
