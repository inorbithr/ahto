package protocol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// TestAuthorizeCaller proves the guard hands Options.Authorize the caller it saw (the
// session from the header, else the cookie, hashed; loopback) and that a refusal never
// reaches the backend.
func TestAuthorizeCaller(t *testing.T) {
	var (
		mu   sync.Mutex
		seen []Caller
	)
	_, url := serveWith(t, Settings{}, Options{Authorize: func(c *Caller, rpc *transcode.Rpc, _ proto.Message) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, *c)
		if rpc.Short == "base.GetInfo" {
			return "", status.Error(codes.PermissionDenied, "no")
		}
		return "p1", nil
	}})
	secret := strings.Repeat("ab", 32)
	hash := sha256.Sum256(must(hex.DecodeString(secret)))

	for _, tc := range []struct {
		name    string
		path    string
		header  []string
		code    int
		session bool
	}{
		{"header", "/v1/base/ping?message=hi", []string{SessionHeader, secret}, 200, true},
		{"cookie", "/v1/base/ping?message=hi", []string{"Cookie", SessionCookie + "=" + secret}, 200, true},
		{"header first", "/v1/base/ping?message=hi", []string{SessionHeader, secret, "Cookie", SessionCookie + "=00"}, 200, true},
		{"short secret", "/v1/base/ping?message=hi", []string{SessionHeader, "abcd"}, 200, false},
		{"none", "/v1/base/ping?message=hi", nil, 200, false},
		{"refused", "/v1/base/info", []string{SessionHeader, secret}, 403, true},
	} {
		mu.Lock()
		seen = seen[:0]
		mu.Unlock()
		code, body := do(t, "GET", url+tc.path, "", tc.header...)
		mu.Lock()
		if code != tc.code || len(seen) != 1 {
			t.Errorf("%s: %d %s, %d calls; want %d", tc.name, code, body, len(seen), tc.code)
		} else if c := seen[0]; c.HasSession != tc.session || (tc.session && c.Session != hash) || !c.Loopback {
			t.Errorf("%s: caller %+v", tc.name, c)
		}
		mu.Unlock()
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A remote caller's loopback Origin is dropped: it does not speak for this machine's pages,
// so a passkey ceremony cannot be bound to them. A loopback caller and a real origin keep it.
func TestCallerOrigin(t *testing.T) {
	for _, tc := range []struct {
		origin   string
		loopback bool
		want     string
	}{
		{"http://localhost:3000", false, ""},
		{"http://127.0.0.1:5173", false, ""},
		{"http://localhost:3000", true, "http://localhost:3000"},
		{"https://app.example", false, "https://app.example"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.Header.Set("Origin", tc.origin)
		if got := callerOf(httptest.NewRecorder(), r, tc.loopback).Origin; got != tc.want {
			t.Errorf("%s, loopback %v: origin %q; want %q", tc.origin, tc.loopback, got, tc.want)
		}
	}
}

// A backend learns a caller is on this machine from MDLoopback, which the gateway writes
// for a loopback caller only.
func TestCallerLoopbackMetadata(t *testing.T) {
	for _, loop := range []bool{true, false} {
		ctx := (&Caller{Loopback: loop}).outgoing(context.Background(), "p1", SurfaceMCP)
		md, _ := metadata.FromOutgoingContext(ctx)
		if got := md.Get(MDLoopback); (len(got) == 1 && got[0] == "1") != loop || len(got) > 1 {
			t.Errorf("loopback %t: %q", loop, got)
		}
		if got := md.Get(MDSurface); len(got) != 1 || got[0] != SurfaceMCP {
			t.Errorf("surface: %q", got)
		}
	}
}
