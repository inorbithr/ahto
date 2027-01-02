package protocol

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// marks edits the message of an answer of Ping to say, so a test sees whose Redact ran.
func marks(say string) func(*Caller, *transcode.Rpc) func(proto.Message) error {
	return func(*Caller, *transcode.Rpc) func(proto.Message) error {
		return func(m proto.Message) error {
			r := m.ProtoReflect()
			if fd := r.Descriptor().Fields().ByName("message"); fd != nil {
				r.Set(fd, protoreflect.ValueOfString(say))
			}
			return nil
		}
	}
}

// A call is judged by one Identity from its start to its end: one that takes its place while the
// call is being decided counts for the next call.
func TestACallKeepsItsIdentity(t *testing.T) {
	var g *Gateway
	second := &Identity{Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "p2", nil }, Redact: marks("second")}
	g, url := serveWith(t, Settings{}, Options{Identity: Identity{
		Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) {
			g.setIdentity(*second)
			return "p1", nil
		},
		Redact: marks("first"),
	}})
	for _, want := range []string{"first", "second"} {
		if code, body := do(t, "GET", url+"/v1/base/ping?message=hi", ""); code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("%d %s, want the answer edited by the %s", code, body, want)
		}
	}
}

// Nothing keeps an answer about sign-in from the start of the gateway: each part asks the Identity
// in force, so all of them say the same after another took its place.
func TestEveryPartReadsTheIdentityInForce(t *testing.T) {
	app := fstest.MapFS{"index.html": {Data: []byte("<!doctype html><html><head></head><body></body></html>")}}
	plain := NewSurface("plain", "/plain", func(*Gateway) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	})
	g, url := serveWith(t, Settings{WriteToken: "the-token"}, Options{UI: app, Surfaces: []Surface{plain}})
	check := func(on bool) {
		t.Helper()
		if g.Authorizing() != on {
			t.Errorf("Authorizing %v, want %v", !on, on)
		}
		if _, page := do(t, "GET", url+"/", "", "Accept", "text/html"); strings.Contains(page, "the-token") == on {
			t.Errorf("sign-in %v: the page has the write token: %v", on, !on)
		}
		want, refused := http.StatusOK, http.StatusOK
		if on {
			want, refused = http.StatusForbidden, http.StatusUnauthorized
		}
		if code, _ := do(t, "GET", url+"/plain", ""); code != want {
			t.Errorf("sign-in %v: a surface that does not authorize answers %d, want %d", on, code, want)
		}
		if code, _ := do(t, "GET", url+"/v1/base/ping", ""); code != refused {
			t.Errorf("sign-in %v: a call without a session answers %d, want %d", on, code, refused)
		}
		listed := false
		for _, n := range toolNames(t, connectTo(t, url+"/mcp?tools=full")) {
			listed = listed || n == "base_ping"
		}
		if listed == on {
			t.Errorf("sign-in %v: the tool list has a tool the caller may not call: %v", on, listed)
		}
	}
	check(false)
	g.setIdentity(Identity{
		Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) {
			return "", status.Error(codes.Unauthenticated, "sign in first")
		},
		Hide: func(_ *Caller, rpc *transcode.Rpc) bool { return rpc.Tool == "base_ping" },
	})
	check(true)
	g.setIdentity(Identity{})
	check(false)
}
