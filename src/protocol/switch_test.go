package protocol

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// needsSession is sign-in for a test: it lets nobody in without a session, and leaves base.Ping out.
func needsSession() Identity {
	return Identity{Deny: []string{"base.Ping"}, Authorize: func(c *Caller, _ *transcode.Rpc, _ proto.Message) (string, error) {
		if c == nil || !c.HasSession {
			return "", status.Error(codes.Unauthenticated, "no session")
		}
		return "p", nil
	}}
}

// within fails the test when f takes longer than the time every open connection has to end in.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Errorf("%s is still open after the switch", what)
	}
}

// Turning sign-in on ends what callers without a session hold open, on every surface that keeps a
// connection, and serves the identity service that was mounted and not in the catalog before.
func TestSwitchIdentityEndsWhatIsOpen(t *testing.T) {
	late := echo(t, "late")
	late.WithSignIn = true
	g, url := serveWith(t, Settings{}, Options{Local: []Local{late}})
	if _, ok := g.Lookup("late.EchoService.Say"); ok {
		t.Error("a service that comes with sign-in is served without it")
	}
	if code, _ := do(t, "GET", url+"/v1/base/ping", ""); code != http.StatusOK {
		t.Errorf("before: ping %d", code)
	}

	get := func(path string) io.Reader {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", "text/event-stream")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = res.Body.Close() })
		if n, err := io.ReadAtLeast(res.Body, make([]byte, 1), 1); n == 0 || res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d, %v", path, res.StatusCode, err)
		}
		return res.Body
	}
	watch, events := get("/v1/base/status/watch"), get("/sse")
	ws, broker := dial(t.Context(), t, url+"/ws", ""), dial(t.Context(), t, url+"/mqtt", "mqtt")

	g.SwitchIdentity(t.Context(), needsSession())

	within(t, "a stream over REST", func() {
		if rest, _ := io.ReadAll(watch); !strings.Contains(string(rest), ReasonIdentitySwitched) {
			t.Errorf("the stream does not say why it ended: %s", rest)
		}
	})
	within(t, "an event stream of MCP", func() { _, _ = io.Copy(io.Discard, events) })
	within(t, "a WebSocket", func() { _, _, _ = ws.Read(context.Background()) })
	within(t, "an MQTT connection", func() { _, _, _ = broker.Read(context.Background()) })

	if _, ok := g.Lookup("late.EchoService.Say"); !ok {
		t.Error("the service that comes with sign-in is not served with it")
	}
	if _, ok := g.Lookup("base.Ping"); ok {
		t.Error("an rpc the new value denies is still served")
	}
	if code, _ := do(t, "GET", url+"/v1/base/info", ""); code != http.StatusUnauthorized {
		t.Errorf("after: a call without a session answers %d", code)
	}
}

// A stream that opens while sign-in is turned on ends too, whichever side of the switch it read: none
// that began without sign-in is left, and none gives an answer after the switch returned.
func TestSwitchIdentityMissesNoStream(t *testing.T) {
	g, _ := serveWith(t, Settings{}, Options{})
	rpc, ok := g.Lookup("base.WatchStatus")
	if !ok {
		t.Fatal("no base.WatchStatus")
	}
	ctx := WithCaller(t.Context(), &Caller{Loopback: true})
	var open sync.WaitGroup
	start := make(chan struct{})
	for range 64 {
		open.Go(func() {
			<-start
			for {
				s, err := g.Invoke(ctx, SurfaceREST, rpc, &basev1.WatchStatusRequest{})
				if err != nil {
					if status.Code(err) != codes.Unauthenticated {
						t.Errorf("open: %v", err)
					}
					return // sign-in is on: no more streams for this caller
				}
				for err == nil {
					_, err = s.Recv()
				}
				s.Close()
				if Reason(err) != ReasonIdentitySwitched {
					t.Errorf("a stream ended with %v", err)
					return
				}
			}
		})
	}
	held, err := g.Invoke(ctx, SurfaceREST, rpc, &basev1.WatchStatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	close(start)
	time.Sleep(20 * time.Millisecond)
	g.SwitchIdentity(t.Context(), needsSession())
	if _, err := held.Recv(); err == nil || errors.Is(err, io.EOF) {
		t.Errorf("a stream gave an answer after the switch: %v", err)
	}
	held.Close()
	within(t, "a stream", open.Wait)
}
