package identity

import (
	"context"
	"crypto/sha256"
	"net/http"
	"testing"
	"time"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// withRead adds a person whose one credential gets read from a grant entry of its own, and
// returns the device's session caller, the credential key and the grant's hash, so a test can take either away.
func (f *fixture) withRead(t *testing.T, id string) (c *protocol.Caller, cred, grantHash []byte) {
	t.Helper()
	dev := f.person(t, id, 0, "")
	key, _ := p2p.KeyV2(dev)
	e, err := f.log.Add(f.admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(RoleMember), F: [][]byte{[]byte(id), nil}})
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(e)
	return caller(t, f.session(t, dev)), key, h[:]
}

// An open stream is decided again from the log: Reauthorize says what Authorize says now,
// so a caller whose read grant is taken back is refused.
func TestReauthorizeFollowsTheLog(t *testing.T) {
	f := newFixture(t)
	c, _, grant := f.withRead(t, "p1")
	rpc := taskRpc(t, "WatchTasks")
	if err := f.svc.Reauthorize(c, rpc, nil); err != nil {
		t.Fatalf("before: %v", err)
	}
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindUngrant, F: [][]byte{[]byte("p1"), grant}})
	if err := f.svc.Reauthorize(c, rpc, nil); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted: %v", err)
	}
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(RoleMember), F: [][]byte{[]byte("p1"), nil}})
	if err := f.svc.Reauthorize(c, rpc, nil); err != nil {
		t.Fatalf("granted again: %v", err)
	}
}

// A stream the gateway holds open ends when its caller's grant is taken back: at once on
// the next message, and by the idle recheck when the stream sends nothing. Without a
// recheck it runs on (the bug).
func TestStreamEndsWhenTheGrantIsTakenBack(t *testing.T) {
	watch := &transcode.Rpc{Backend: protocol.BaseBackend, Method: basev1.File_ahto_base_v1_base_proto.Services().ByName("BaseService").Methods().ByName("WatchStatus"), Bindings: []transcode.Binding{{Verb: http.MethodGet}}}
	for _, recheck := range []bool{true, false} {
		f := newFixture(t)
		c, _, grant := f.withRead(t, "p1")
		opts := protocol.Options{Version: "test", Environment: "development", Logger: f.logger, Local: []protocol.Local{f.svc.Local()}, Identity: protocol.Identity{Authorize: f.svc.Authorize}, RecheckEvery: 20 * time.Millisecond}
		if recheck {
			opts.Identity.Recheck = f.svc.Reauthorize
		}
		ctx, cancel := context.WithCancel(t.Context())
		g, err := protocol.New(t.Context(), protocol.Settings{}, opts)
		if err != nil {
			t.Fatal(err)
		}
		s, err := g.Invoke(protocol.WithCaller(ctx, c), "test", watch, &basev1.WatchStatusRequest{})
		if err != nil {
			t.Fatalf("recheck=%v open: %v", recheck, err)
		}
		if _, err := s.Recv(); err != nil {
			t.Fatalf("recheck=%v first message: %v", recheck, err)
		}
		f.add(t, f.admin, p2p.Draft{Kind: p2p.KindUngrant, F: [][]byte{[]byte("p1"), grant}})
		got := make(chan error, 1)
		go func() { _, err := s.Recv(); got <- err }()
		select {
		case err := <-got:
			if !recheck || status.Code(err) != codes.PermissionDenied {
				t.Fatalf("recheck=%v: the stream ended with %v", recheck, err)
			}
		case <-time.After(time.Second):
			if recheck {
				t.Fatal("the idle stream was not ended by the recheck")
			}
		}
		// End the idle Recv and wait for it before Close reads the stream's error.
		cancel()
		if !recheck {
			t.Logf("idle recv ended: %v", <-got)
		}
		s.Close()
		g.Close()
	}
}
