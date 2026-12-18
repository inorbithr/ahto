package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
)

// A redirect is never followed: a 307 from the gateway to another host leaves that host with no
// request at all (no body with the invite token, no session header), over http and from https to http.
func TestCallJSONNoRedirect(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer other.Close()
	redirect := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/v1/identity/invites/accept", http.StatusTemporaryRedirect)
	})
	plain := httptest.NewServer(redirect)
	defer plain.Close()
	secure := httptest.NewTLSServer(redirect)
	defer secure.Close()
	for name, srv := range map[string]*httptest.Server{"http to http": plain, "https to http": secure} {
		old := noRedirect.Transport
		if srv.TLS != nil {
			noRedirect.Transport = srv.Client().Transport
		}
		_, err := CallJSON(context.Background(), http.MethodPost, srv.URL+"/v1/identity/invites/accept", "canary-session",
			&identityv1.AcceptInviteRequest{Token: "canary-token"}, &identityv1.AcceptInviteResponse{})
		noRedirect.Transport = old
		var se *StatusError
		if !errors.As(err, &se) || se.Status != http.StatusTemporaryRedirect {
			t.Errorf("%s: err = %v, want the 307 as a StatusError", name, err)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("the redirect target got %d requests, want none", n)
	}
}

// A wrong pin is refused before the key signs and before the invite is redeemed.
func TestJoinHTTPWrongPinSpendsNothing(t *testing.T) {
	var accepts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/identity/signin/challenge":
			_, _ = w.Write([]byte(`{"networkFingerprint":"00","nonce":"AAEC","audience":"12D3KooWreal"}`))
		case "/v1/identity/invites/accept":
			accepts.Add(1)
		}
	}))
	defer srv.Close()
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := JoinHTTP(context.Background(), srv.URL, k, "tok", "", "12D3KooWother"); !errors.Is(err, ErrOtherPeer) {
		t.Fatalf("err = %v, want ErrOtherPeer", err)
	}
	if accepts.Load() != 0 {
		t.Fatal("the invite was redeemed at a gateway that is not the pinned one")
	}
}

func TestGatewayBase(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://demo.example/": true, "http://127.0.0.1:8088": true, "http://localhost:1": true,
		"http://demo.example": false, "http://203.0.113.5": false, "demo.example": false, "ftp://x": false, "": false,
	} {
		if _, err := GatewayBase(raw, false); (err == nil) != ok {
			t.Errorf("GatewayBase(%q) = %v, want ok=%v", raw, err, ok)
		}
	}
	if b, err := GatewayBase("http://demo.example/", true); err != nil || b != "http://demo.example" {
		t.Errorf("with insecure: %q %v", b, err)
	}
}
