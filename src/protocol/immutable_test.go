package protocol

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// With sign-in on, a browser keeps an answer per everything that carries a session, also one it has to ask for again.
func TestImmutableVariesByTheSession(t *testing.T) {
	on, off := &Gateway{}, &Gateway{}
	on.setIdentity(Identity{Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }})
	off.setIdentity(Identity{})
	for g, want := range map[*Gateway][]string{on: {"Cookie", "Authorization", SessionHeader, PageHeader}, off: nil} {
		for name, set := range map[string]func(context.Context, http.Header){"immutable": g.SetImmutable, "no-cache": g.SetRevalidate} {
			h := http.Header{}
			set(t.Context(), h)
			if got := h.Values("Vary"); !slices.Equal(got, want) {
				t.Errorf("%s: Vary %v, want %v", name, got, want)
			}
			if got := h.Get("Cache-Control"); !strings.HasSuffix(got, name) || strings.HasPrefix(got, "private") != (g == on) {
				t.Errorf("Cache-Control %q, want one of %s, private with sign-in on", got, name)
			}
		}
	}
}

// An answer is cached by the sign-in that let its request in, also when another is in force by the time
// it is written: one that was authorized for a caller is never public, and one from before sign-in may be.
func TestImmutableFollowsTheSignInOfTheRequest(t *testing.T) {
	allow := func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "p1", nil }
	for name, tc := range map[string]struct {
		first, then Identity
		public      bool
	}{
		"sign-in on, then off": {Identity{Authorize: allow}, Identity{}, false},
		"sign-in off, then on": {Identity{}, Identity{Authorize: allow}, true},
	} {
		t.Run(name, func(t *testing.T) {
			routed := NewRoutedSurface("kept", "/kept", func(*http.Request) (string, proto.Message, error) {
				return "base.Ping", &basev1.PingRequest{}, nil
			}, func(g *Gateway) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					g.setIdentity(tc.then)
					g.SetImmutable(r.Context(), w.Header())
				})
			})
			_, url := serveWith(t, Settings{}, Options{Surfaces: []Surface{routed}, Identity: tc.first})
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url+"/kept", nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if cc := res.Header.Get("Cache-Control"); res.StatusCode != http.StatusOK || cc == "" || strings.Contains(cc, "public") != tc.public {
				t.Errorf("%d, Cache-Control %q; public should be %v", res.StatusCode, cc, tc.public)
			}
		})
	}
}
