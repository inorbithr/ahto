package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/0x19/ahto/src/p2p"
	"github.com/0x19/ahto/src/p2p/authority"
)

// The owner's round with the guardians against a running gateway: list the founding set,
// rehearse and sign with the node's key (printing the signature, then submitting it as
// another machine would), open and cancel a change, then change the set, the new guardians
// signing with keys the CLI never sees, and the node signing with its own.
func TestP2PGuardianCommands(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		listen := strings.TrimPrefix(srv.URL, "http://")
		network := &ucli.StringFlag{Name: "network"}
		var stderr string // what the last command wrote there
		ahto := func(args ...string) (string, error) {
			var out, errOut bytes.Buffer
			root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: &errOut, Commands: []*ucli.Command{p2pGuardianCommand(network)}}
			err := root.Run(ctx, append([]string{"ahto", "guardian", args[0], "--listen", listen}, args[1:]...))
			stderr = errOut.String()
			return out.String(), err
		}
		must := func(args ...string) string {
			t.Helper()
			out, err := ahto(args...)
			if err != nil {
				t.Fatalf("guardian %v: %v\n%s", args, err, out)
			}
			return out
		}
		id := func(out string) string {
			t.Helper()
			m := regexp.MustCompile(`(?m)^request: ([0-9a-f]{64})$`).FindStringSubmatch(out)
			if m == nil {
				t.Fatalf("no request in %q", out)
			}
			return m[1]
		}
		self := hex.EncodeToString(m.key[ed25519.SeedSize:])

		out := must("list")
		if !strings.Contains(out, "threshold: 1 of 1") || !strings.Contains(out, "last rehearsal: never") || !strings.Contains(out, "01"+self) {
			t.Fatalf("list of the founding set (%q):\n%s", self, out)
		}

		// A rehearsal: the signature is made apart from the submission.
		rid := id(must("rehearse"))
		printed := strings.TrimSpace(must("sign", "--print", rid))
		if len(printed) != 2*ed25519.SignatureSize || strings.Contains(printed, "\n") {
			t.Fatalf("sign --print: %q", printed)
		}
		if !strings.Contains(stderr, "signing rehearsal "+rid) || !strings.Contains(stderr, "1 of 1 guardians") {
			t.Fatalf("sign does not show what it signs:\n%s", stderr)
		}
		if out := must("sign", "--signature", printed, "--key", self, rid); !strings.Contains(out, "state: done") {
			t.Fatalf("the rehearsal after its signature:\n%s", out)
		}
		if out := must("list"); strings.Contains(out, "last rehearsal: never") {
			t.Fatalf("the rehearsal is not recorded:\n%s", out)
		}

		// New guardians: two as hex, one as a peer ID with a label.
		var privs []ed25519.PrivateKey
		var args []string
		for i := range 3 {
			pub, priv, _ := ed25519.GenerateKey(rand.Reader)
			privs = append(privs, priv)
			switch i {
			case 0:
				args = append(args, hex.EncodeToString(pub)+"=Ana")
			case 1:
				args = append(args, p2p.KeyID(pub).String()+"=Ivo")
			default:
				args = append(args, hex.EncodeToString(pub))
			}
		}
		set := append([]string{"set", "--k", "2"}, args...)
		cid := id(must(set...))
		if out := must("list"); !strings.Contains(out, cid) || !strings.Contains(out, "guardian_change") {
			t.Fatalf("open change not listed:\n%s", out)
		}
		if out := must("cancel", cid); !strings.Contains(out, "state: cancelled") {
			t.Fatalf("cancel:\n%s", out)
		}
		if out := must("list"); strings.Contains(out, cid) {
			t.Fatalf("cancelled request still listed:\n%s", out)
		}

		// The change for real: each newcomer signs (a machine of its own would use `sign
		// --print --payload`), then the node's own key, which is the current guardian.
		change := id(must(set...))
		session, err := ownerSession(ctx, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		l, err := gwSession{srv.URL, session}.list(ctx)
		if err != nil || len(l.GetOpenRequests()) != 1 {
			t.Fatalf("open requests %v: %v", l, err)
		}
		payload := l.GetOpenRequests()[0].GetPayload()
		for _, p := range privs {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			sig, err := authority.NewGuardian(root, "acme", p).SignQuorum(payload, time.Now())
			_ = root.Close()
			if err != nil {
				t.Fatal(err)
			}
			out := must("sign", "--signature", hex.EncodeToString(sig), "--key", hex.EncodeToString(p[ed25519.SeedSize:]), change)
			if !strings.Contains(out, "state: open") {
				t.Fatalf("a newcomer's signature:\n%s", out)
			}
		}
		// A payload for another request is refused before the key signs it.
		if out, err := ahto("sign", "--print", "--payload", hex.EncodeToString(payload), rid); err == nil || !strings.Contains(err.Error(), "not "+rid) {
			t.Fatalf("a payload for %s signed as %s: %v\n%s", change, rid, err, out)
		}
		if out := must("sign", change); !strings.Contains(out, "state: done") {
			t.Fatalf("the node's signature:\n%s", out)
		}
		if !strings.Contains(stderr, "signing guardian change "+change) || !strings.Contains(stderr, "2 of 3 guardians") || !strings.Contains(stderr, `"Ana"`) {
			t.Fatalf("sign does not show the proposed set:\n%s", stderr)
		}
		out = must("list")
		if !strings.Contains(out, "threshold: 2 of 3") || !strings.Contains(out, "Ana") || !strings.Contains(out, "Ivo") {
			t.Fatalf("the new set:\n%s", out)
		}

		// Refusals: a bad id, a bad key, a request that is not open.
		for _, bad := range [][]string{
			{"cancel", "nope"}, {"sign", "nope"}, {"set", "--k", "1", "not-a-key"}, {"set", "--k", "1"},
			{"sign", change}, {"sign", "--signature", "00", "--key", self, change},
		} {
			if out, err := ahto(bad...); err == nil {
				t.Errorf("guardian %v was accepted:\n%s", bad, out)
			}
		}
	})
}
