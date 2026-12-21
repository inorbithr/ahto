package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ucli "github.com/urfave/cli/v3"
)

// `ahto identity admit-workload` against a running gateway: several --role flags admit one
// node with all of them, a repeat is refused, --replace changes the roles, and client beside
// another role or an unknown role is refused.
func TestIdentityAdmitWorkload(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		listen := strings.TrimPrefix(srv.URL, "http://")
		run := func(args ...string) (string, error) {
			var out bytes.Buffer
			root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: &bytes.Buffer{}, Commands: []*ucli.Command{IdentityCommand()}}
			err := root.Run(ctx, append([]string{"ahto", "identity", "admit-workload", "--listen", listen}, args...))
			return out.String(), err
		}
		_, priv, _ := ed25519.GenerateKey(rand.Reader)
		lk, _ := crypto.UnmarshalEd25519PrivateKey(priv)
		pid, _ := peer.IDFromPrivateKey(lk)

		out, err := run(pid.String(), "--name", "edge", "--role", "bootstrap", "--role", "relay", "--role", "member")
		if err != nil || !strings.Contains(out, "roles member,bootstrap,relay") {
			t.Fatalf("admit: %v\n%s", err, out)
		}
		if _, err := run(pid.String(), "--name", "edge"); err == nil {
			t.Fatal("a second admit of the live node was taken")
		}
		out, err = run(pid.String(), "--role", "relay", "--replace")
		if err != nil || !strings.Contains(out, "(edge): roles relay") {
			t.Fatalf("replace: %v\n%s", err, out)
		}
		for _, args := range [][]string{{pid.String(), "--role", "client", "--role", "member", "--replace"}, {pid.String(), "--role", "root"}, {}} {
			if out, err := run(args...); err == nil {
				t.Errorf("%v was taken: %s", args, out)
			}
		}
	})
}
