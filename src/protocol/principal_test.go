package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/0x19/ahto/src/protocol/transcode"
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
