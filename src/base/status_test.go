package base

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"

	basev1 "github.com/inorbithr/ahto/src/pb/ahto/base/v1"
)

// statusStream is the server side of a WatchStatus call: what it sends goes to sent.
type statusStream struct {
	grpc.ServerStream
	ctx  context.Context
	sent chan *basev1.WatchStatusResponse
}

func (s *statusStream) Context() context.Context { return s.ctx }

func (s *statusStream) Send(m *basev1.WatchStatusResponse) error {
	s.sent <- m
	return nil
}

// WatchStatus sends info and backends first, nothing while they stay the same, the whole
// status again when a backend changes, and ends without an error when the caller goes.
func TestWatchStatus(t *testing.T) {
	var ready atomic.Bool
	ready.Store(true)
	s := &Service{Version: "1.2.3", StatusEvery: 2 * time.Millisecond,
		Backends: func() []*basev1.Backend { return []*basev1.Backend{{Name: "source", Ready: ready.Load()}} }}
	ctx, cancel := context.WithCancel(t.Context())
	st := &statusStream{ctx: ctx, sent: make(chan *basev1.WatchStatusResponse, 10)}
	done := make(chan error, 1)
	go func() { done <- s.WatchStatus(&basev1.WatchStatusRequest{}, st) }()

	next := func() *basev1.WatchStatusResponse {
		t.Helper()
		select {
		case m := <-st.sent:
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("no status message")
			return nil
		}
	}
	if m := next(); m.GetInfo().GetVersion() != "1.2.3" || len(m.GetBackends()) != 1 || !m.GetBackends()[0].GetReady() {
		t.Fatalf("first message = %v", m)
	}
	time.Sleep(30 * time.Millisecond)
	if len(st.sent) != 0 {
		t.Fatalf("%d messages with nothing changed", len(st.sent))
	}
	ready.Store(false)
	if m := next(); m.GetInfo().GetVersion() != "1.2.3" || m.GetBackends()[0].GetReady() {
		t.Fatalf("after the backend failed = %v", m)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("end: %v", err)
	}
}
