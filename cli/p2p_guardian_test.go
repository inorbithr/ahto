package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/authority"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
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
		if !strings.Contains(out, "threshold: 1 of 1") || !strings.Contains(out, "last rehearsal: never") || !strings.Contains(out, "01"+self) ||
			!strings.Contains(out, "recovery: 1 of 1 guardians: losing one") {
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

		// New guardians, 3 of 4: two as hex, one as a peer ID, two with a label.
		var privs []ed25519.PrivateKey
		var args []string
		for i := range 4 {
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
		set := append([]string{"set", "--k", "3"}, args...)
		cid := id(must(set...))
		if out := must("list"); !strings.Contains(out, cid) || !strings.Contains(out, "guardian_change") {
			t.Fatalf("open change not listed:\n%s", out)
		}
		// -o json carries each open request's payload (base64), the bytes `sign` signs.
		var doc struct {
			Open []struct {
				ID      string `json:"id"`
				Payload []byte `json:"payload"`
			} `json:"open_requests"`
		}
		if err := json.Unmarshal([]byte(must("list", "--output", "json")), &doc); err != nil {
			t.Fatalf("list --output json: %v", err)
		}
		found := false
		for _, r := range doc.Open {
			if r.ID != cid {
				continue
			}
			found = true
			q, _, err := p2p.ParseQuorum(r.Payload)
			if err != nil || hex.EncodeToString(q.ID[:]) != cid {
				t.Fatalf("json payload of %s does not parse back to it: %v", cid, err)
			}
		}
		if !found {
			t.Fatalf("request %s missing from json open_requests", cid)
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
		// signAs signs request id with p, as a guardian on a machine of its own would.
		signAs := func(id string, payload []byte, p ed25519.PrivateKey) string {
			t.Helper()
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			sig, err := authority.NewGuardian(root, "acme", p).SignQuorum(payload, time.Now())
			_ = root.Close()
			if err != nil {
				t.Fatal(err)
			}
			return must("sign", "--signature", hex.EncodeToString(sig), "--key", hex.EncodeToString(p[ed25519.SeedSize:]), id)
		}
		for _, p := range privs {
			if out := signAs(change, payload, p); !strings.Contains(out, "state: open") {
				t.Fatalf("a newcomer's signature:\n%s", out)
			}
		}
		// A payload for another request is refused before the key signs it.
		if out, err := ahto("sign", "--print", "--payload", hex.EncodeToString(payload), rid); err == nil || !strings.Contains(err.Error(), "not "+rid) {
			t.Fatalf("a payload for %s signed as %s: %v\n%s", change, rid, err, out)
		}
		// A guardian refuses to sign a change to a set recovery cannot use, as the log would
		// still apply it (#442).
		_, weakKeys := p2ptest.Guardians(3)
		weak := p2p.Quorum{Kind: p2p.KindGuardians, ID: [32]byte{7}, Expires: time.Now().Add(time.Hour).Unix(), K: 2, Keys: weakKeys}
		weakID := hex.EncodeToString(weak.ID[:])
		if out, err := ahto("sign", "--print", "--payload", hex.EncodeToString(weak.Payload("acme")), weakID); err == nil || !strings.Contains(err.Error(), "3 of 4") {
			t.Fatalf("a guardian signed a weak change: %v\n%s", err, out)
		}
		if out := must("sign", change); !strings.Contains(out, "state: done") {
			t.Fatalf("the node's signature:\n%s", out)
		}
		if !strings.Contains(stderr, "signing guardian change "+change) || !strings.Contains(stderr, "3 of 4 guardians") || !strings.Contains(stderr, `"Ana"`) {
			t.Fatalf("sign does not show the proposed set:\n%s", stderr)
		}
		out = must("list")
		if !strings.Contains(out, "threshold: 3 of 4") || !strings.Contains(out, "Ana") || !strings.Contains(out, "Ivo") ||
			!strings.Contains(out, "last rehearsal: never") || !strings.Contains(out, "recovery: 3 of 4 guardians: no rehearsal") {
			t.Fatalf("the new set, which no rehearsal has proved yet:\n%s", out)
		}

		// Waiting for recovery ends once a rehearsal passes under the new set.
		defer func(d time.Duration) { recoveryPoll = d }(recoveryPoll)
		recoveryPoll = 5 * time.Millisecond
		var waited bytes.Buffer
		done := make(chan error, 1)
		// The waiter runs beside the commands below. Run in ctx, urfave would make the
		// test's root its parent and run that root's Before, which sets up the global
		// logger, at the same time as theirs. So it gets the settings and nothing else.
		cfg, _ := config.FromContext[Settings](ctx)
		wctx, cancel := context.WithCancel(config.WithContext(t.Context(), cfg))
		defer cancel()
		go func() {
			wait := &ucli.Command{Name: "wait", Flags: []ucli.Flag{&ucli.StringFlag{Name: "listen"}}, Action: waitRecovery}
			root := &ucli.Command{Name: "ahto", Writer: &waited, ErrWriter: io.Discard, Commands: []*ucli.Command{wait}}
			done <- root.Run(wctx, []string{"ahto", "wait", "--listen", listen})
		}()
		rid = id(must("rehearse"))
		l, err = gwSession{srv.URL, session}.list(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range l.GetOpenRequests() {
			if q.GetId() == rid {
				payload = q.GetPayload()
			}
		}
		for i, p := range privs[:3] {
			if out := signAs(rid, payload, p); strings.Contains(out, "state: done") != (i == 2) {
				t.Fatalf("rehearsal signature %d:\n%s", i+1, out)
			}
		}
		select {
		case err := <-done:
			if err != nil || !strings.HasSuffix(waited.String(), "recovery: ready\n") {
				t.Fatalf("wait: %v %q", err, waited.String())
			}
		case <-time.After(10 * time.Second):
			t.Fatal("wait did not see the rehearsal")
		}
		if out := must("list", "--output", "json"); !strings.Contains(out, `"recovery":"ready"`) && !strings.Contains(out, `"recovery": "ready"`) {
			t.Fatalf("list json:\n%s", out)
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

// `ahto p2p ca checkpoint` asks the running gateway, which holds the CA key when the node
// is run with authority.checkpoint_every, for one CA-signed checkpoint; a node without the
// CA key refuses it.
func TestP2PCACheckpoint(t *testing.T) {
	run := func(t *testing.T, ctx context.Context, listen string, extra ...string) (string, error) {
		var out bytes.Buffer
		root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: io.Discard, Commands: []*ucli.Command{p2pCACommand(&ucli.StringFlag{Name: "network"})}}
		err := root.Run(ctx, append([]string{"ahto", "ca", "checkpoint", "--listen", listen}, extra...))
		return out.String(), err
	}
	t.Run("a node without the CA key refuses", func(t *testing.T) {
		serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
			srv := httptest.NewServer(h)
			defer srv.Close()
			if _, err := run(t, ctx, strings.TrimPrefix(srv.URL, "http://")); err == nil || !strings.Contains(err.Error(), "CA key") {
				t.Fatalf("err %v", err)
			}
		})
	})
	t.Run("the CA holder signs one", func(t *testing.T) {
		authorityConfig = "{member: true, checkpoint_every: 1000000}"
		t.Cleanup(func() { authorityConfig = "{member: true}" })
		serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
			srv := httptest.NewServer(h)
			defer srv.Close()
			before := m.log.Len()
			out, err := run(t, ctx, strings.TrimPrefix(srv.URL, "http://"))
			if err != nil || !strings.Contains(out, "checkpoint committed") {
				t.Fatalf("out %q err %v", out, err)
			}
			if m.log.Len() != before+1 || m.log.CheckpointAge() != 0 {
				t.Fatalf("log %d -> %d, age %d", before, m.log.Len(), m.log.CheckpointAge())
			}
		})
	})
	t.Run("a draft signed offline is committed on a node with no CA key", func(t *testing.T) {
		serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
			srv := httptest.NewServer(h)
			defer srv.Close()
			addr := strings.TrimPrefix(srv.URL, "http://")
			dir := t.TempDir()
			draft, err := run(t, ctx, addr, "--draft")
			if err != nil || strings.TrimSpace(draft) == "" {
				t.Fatalf("draft %q err %v", draft, err)
			}
			if err := os.WriteFile(filepath.Join(dir, "draft"), []byte(draft), 0o600); err != nil {
				t.Fatal(err)
			}
			signed, err := run(t, ctx, addr, "--sign", filepath.Join(dir, "draft")) // no gateway needed
			if err != nil || strings.TrimSpace(signed) == "" || signed == draft {
				t.Fatalf("signed %q err %v", signed, err)
			}
			if err := os.WriteFile(filepath.Join(dir, "signed"), []byte(signed), 0o600); err != nil {
				t.Fatal(err)
			}
			before := m.log.Len()
			out, err := run(t, ctx, addr, "--submit", filepath.Join(dir, "signed"))
			if err != nil || !strings.Contains(out, "checkpoint committed") || m.log.Len() != before+1 {
				t.Fatalf("out %q err %v, log %d -> %d", out, err, before, m.log.Len())
			}
			// Handing in the same entry again is harmless: the log holds it.
			if _, err := run(t, ctx, addr, "--submit", filepath.Join(dir, "signed")); err != nil || m.log.Len() != before+1 {
				t.Fatalf("resubmit: %v, log %d", err, m.log.Len())
			}
			if _, err := run(t, ctx, addr, "--draft", "--sign", "x"); err == nil {
				t.Fatal("two modes at once were accepted")
			}
		})
	})
}

// `ahto p2p ca rekey` replaces the CA by quorum: it opens the request for a new key, the
// guardian signs it, --prove has the new key sign its own proof, and --redelegate has it
// delegate this node's key again, offline. Each step is read back from the status.
func TestRekeyCLI(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		listen := strings.TrimPrefix(srv.URL, "http://")
		network := &ucli.StringFlag{Name: "network"}
		run := func(args ...string) (string, error) {
			var out bytes.Buffer
			root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: io.Discard,
				Commands: []*ucli.Command{p2pCACommand(network), p2pGuardianCommand(network)}}
			err := root.Run(ctx, append([]string{"ahto"}, append(args, "--listen", listen)...))
			return out.String(), err
		}
		must := func(args ...string) string {
			t.Helper()
			out, err := run(args...)
			if err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
			return out
		}
		keyFile := filepath.Join(t.TempDir(), "new-ca.key")
		for _, bad := range [][]string{
			{"ca", "rekey", "--prove"},
			{"ca", "rekey", "--new-key", keyFile, "--prove", "--redelegate"},
			{"ca", "rekey", "--new-key", keyFile, "--admin", "x"},
		} {
			if out, err := run(bad...); err == nil {
				t.Fatalf("%v was accepted:\n%s", bad, out)
			}
		}
		if out := must("ca", "rekey"); strings.Contains(out, "rekey request") || strings.Contains(out, "ended admin") {
			t.Fatalf("status before:\n%s", out)
		}

		out := must("ca", "rekey", "--new-key", keyFile)
		id := regexp.MustCompile(`rekey request ([0-9a-f]{64}): open, 0 of 1 guardians signed, new key proved: false`).FindStringSubmatch(out)
		if id == nil {
			t.Fatalf("open request:\n%s", out)
		}
		if out := must("guardian", "list"); !strings.Contains(out, id[1]) || !strings.Contains(out, "ca_rekey") {
			t.Fatalf("list:\n%s", out)
		}
		if out := must("guardian", "sign", id[1]); !strings.Contains(out, "state: done") && !strings.Contains(out, "state: open") {
			t.Fatalf("sign:\n%s", out)
		}
		if out := must("ca", "rekey"); !strings.Contains(out, "1 of 1 guardians signed") {
			t.Fatalf("after the guardian signed:\n%s", out)
		}

		out = must("ca", "rekey", "--new-key", keyFile, "--prove")
		if strings.Contains(out, "rekey request") || !strings.Contains(out, "rekeyed at entry") || !strings.Contains(out, "ended admin key") {
			t.Fatalf("prove:\n%s", out)
		}
		_, want, _ := loadSigner(keyFile, false)
		if got := m.log.Snapshot().Rotation(); !bytes.Equal(got.CA, want) || got.At == 0 {
			t.Fatalf("rotation %+v, want CA %x", got, want)
		}

		before := m.log.Len()
		out = must("ca", "rekey", "--new-key", keyFile, "--redelegate")
		if m.log.Len() != before+1 || !strings.Contains(out, "log: ") {
			t.Fatalf("redelegate: log %d -> %d\n%s", before, m.log.Len(), out)
		}
		if _, err := run("ca", "rekey", "--new-key", filepath.Join(t.TempDir(), "other.key"), "--prove"); err == nil {
			t.Fatal("a proof by a key the request does not name was accepted")
		}

		// A guardian opens, signs and has the new key prove a second rekey with no admin
		// session: only the guardian's own key and the new key's proof, each a signed entry.
		lk, err := crypto.UnmarshalEd25519PrivateKey(m.key)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := crypto.MarshalPrivateKey(lk)
		if err != nil {
			t.Fatal(err)
		}
		gkey := filepath.Join(t.TempDir(), "guardian.key")
		if err := os.WriteFile(gkey, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		next := filepath.Join(t.TempDir(), "next-ca.key")
		out = must("ca", "rekey", "--guardian-key", gkey, "--new-key", next)
		if !strings.Contains(out, "rekey request") {
			t.Fatalf("guardian open:\n%s", out)
		}
		out = must("ca", "rekey", "--guardian-key", gkey)
		if !strings.Contains(out, "1 of 1 guardians signed") {
			t.Fatalf("guardian sign:\n%s", out)
		}
		out = must("ca", "rekey", "--new-key", next, "--prove")
		_, want, _ = loadSigner(next, false)
		if got := m.log.Snapshot().Rotation(); !bytes.Equal(got.CA, want) || !strings.Contains(out, "rekeyed at entry") {
			t.Fatalf("guardian rekey: CA %x, want %x\n%s", got.CA, want, out)
		}
	})
}
