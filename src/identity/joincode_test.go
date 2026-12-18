package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The invite's 6-digit code goes in the accept body as "code" and only when one is given; a
// refusal's error never holds it (a fake gateway, 2026-12-18).
func TestJoinHTTPCode(t *testing.T) {
	var accepted []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/identity/signin/challenge":
			_, _ = io.WriteString(w, `{"nonce":"AAAAAAAAAAAAAAAAAAAAAA==","networkFingerprint":"fp","audience":"12D3KooWaud"}`)
		case "/v1/identity/invites/accept":
			var m map[string]any
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &m)
			accepted = append(accepted, m)
			if m["code"] == "000000" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"code":"unauthenticated","message":"the code is wrong"}`)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if aud, err := JoinHTTP(t.Context(), srv.URL, k, "tok", "123456", ""); err != nil || aud != "12D3KooWaud" {
		t.Fatalf("join with a code: %q %v", aud, err)
	}
	if _, err := JoinHTTP(t.Context(), srv.URL, k, "tok", "", ""); err != nil {
		t.Fatal(err)
	}
	_, err = JoinHTTP(t.Context(), srv.URL, k, "tok", "000000", "")
	if err == nil || strings.Contains(err.Error(), "000000") {
		t.Fatalf("a wrong code: %v", err)
	}
	if len(accepted) != 3 || accepted[0]["code"] != "123456" || accepted[0]["token"] != "tok" || accepted[0]["credential"] == nil {
		t.Fatalf("accept bodies %v", accepted)
	}
	if _, has := accepted[1]["code"]; has {
		t.Fatalf("an empty code was sent: %v", accepted[1])
	}
}
