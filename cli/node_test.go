package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/nodestats"
	"github.com/inorbithr/ahto/src/p2p"
)

// runNode runs `ahto node <args>` against the gateway at listen, with stdin as standard
// input.
func runNode(ctx context.Context, listen, stdin string, args ...string) (string, error) {
	var out, errOut bytes.Buffer
	root := &ucli.Command{Name: "ahto", Reader: strings.NewReader(stdin), Writer: &out, ErrWriter: &errOut,
		Commands: []*ucli.Command{NodeCommand()}}
	if listen != "" {
		args = append(args, "--listen", listen)
	}
	err := root.Run(ctx, append([]string{"ahto", "node"}, args...))
	return out.String(), err
}

// TestNodeStatsCommand: with sign-in on, the command signs in as the owner, prints the
// table, and --json writes a document that verify accepts; verify refuses a changed body,
// another network and another schema.
func TestNodeStatsCommand(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, _ *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		listen := strings.TrimPrefix(srv.URL, "http://")

		table, err := runNode(ctx, listen, "", "stats", "--window", "1s")
		if err != nil {
			t.Fatalf("stats: %v", err)
		}
		for _, want := range []string{"window", "1s", "disk lake", "fingerprint", "signature", "ok"} {
			if !strings.Contains(table, want) {
				t.Errorf("table has no %q:\n%s", want, table)
			}
		}

		raw, err := runNode(ctx, listen, "", "stats", "--window", "1s", "--json")
		if err != nil {
			t.Fatalf("stats --json: %v", err)
		}
		var d nodestats.Document
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			t.Fatalf("stats --json is not a document: %v\n%s", err, raw)
		}
		file := filepath.Join(t.TempDir(), "stats.json")
		write := func(d nodestats.Document) {
			t.Helper()
			b, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write(d)
		for _, args := range [][]string{{file}, {file, "--fingerprint", strings.ToUpper(d.Fingerprint)}} {
			out, err := runNode(ctx, "", "", append([]string{"stats", "verify"}, args...)...)
			if err != nil {
				t.Fatalf("verify %v: %v", args, err)
			}
			if !strings.Contains(out, "signature:   ok\nfingerprint: "+d.Fingerprint+"\npeer:        ") || strings.Contains(out, "peer:        none") {
				t.Errorf("verify %v printed:\n%s", args, out)
			}
		}
		if out, err := runNode(ctx, "", raw, "stats", "verify", "-"); err != nil || !strings.Contains(out, "signature:   ok") {
			t.Errorf("verify from standard input: %v\n%s", err, out)
		}

		changed := d
		changed.Body = strings.Replace(d.Body, `"window_seconds":1`, `"window_seconds":2`, 1)
		if changed.Body == d.Body {
			t.Fatalf("body has no window_seconds: %s", d.Body)
		}
		other := d
		other.Schema = "ahto.node.stats/v2"
		for _, tc := range []struct {
			name string
			doc  nodestats.Document
			args []string
			want string
		}{
			{"changed body", changed, nil, "does not match"},
			{"another network", d, []string{"--fingerprint", strings.Repeat("ab", 32)}, "not " + strings.Repeat("ab", 32)},
			{"another schema", other, nil, "not a " + nodestats.Schema},
		} {
			write(tc.doc)
			if _, err := runNode(ctx, "", "", append([]string{"stats", "verify", file}, tc.args...)...); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: verify answered %v, want %q", tc.name, err, tc.want)
			}
		}
		if _, err := runNode(ctx, "", "", "stats", "verify"); err == nil {
			t.Error("verify with no file passed")
		}
		for _, w := range []string{"1500ms", "61s", "0s"} {
			if _, err := runNode(ctx, listen, "", "stats", "--window", w); err == nil || !strings.Contains(err.Error(), "whole seconds") {
				t.Errorf("--window %s: %v", w, err)
			}
		}
	})
}

// TestNodeStatsCommandWithoutSignIn: with sign-in off, the command asks over loopback with
// no session and gets the handler's answer, not a sign-in attempt.
func TestNodeStatsCommandWithoutSignIn(t *testing.T) {
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.yaml"))
	t.Setenv(EnvPrefix+"ENV", "development")
	serveSettings(t, nil, func(h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		_, err := runNode(t.Context(), strings.TrimPrefix(srv.URL, "http://"), "", "stats", "--window", "1s")
		if err == nil || !strings.Contains(err.Error(), "this node has no key to sign stats with") {
			t.Fatalf("stats without a key answered %v", err)
		}
	})
}

// signStats makes a stats document of network fingerprint fp that key signed, measured at at.
func signStats(t *testing.T, key ed25519.PrivateKey, fp string, at time.Time) nodestats.Document {
	t.Helper()
	body, err := json.Marshal(nodestats.Body{MeasuredAt: at.UTC().Format(time.RFC3339), WindowSeconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	pub, err := p2p.KeyV2(key)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := p2p.SignDomain(key, nodestats.Domain, body)
	if err != nil {
		t.Fatal(err)
	}
	return nodestats.Document{Schema: nodestats.Schema, Body: string(body), Fingerprint: fp,
		Key: hex.EncodeToString(pub), Signature: base64.StdEncoding.EncodeToString(sig)}
}

// TestNodeStatsVerifyMembership: verify asks the membership log whether the key was a live
// member at measured_at (RFC 0037, issue 287). A key revoked before that time is refused, a
// key that was live then and revoked later still verifies, a key the log never named is
// refused, and with no node reachable verify keeps its answer and says it did not check.
func TestNodeStatsVerifyMembership(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		listen := strings.TrimPrefix(srv.URL, "http://")
		raw, err := runNode(ctx, listen, "", "stats", "--window", "1s", "--json")
		if err != nil {
			t.Fatalf("stats --json: %v", err)
		}
		var own nodestats.Document
		if err := json.Unmarshal([]byte(raw), &own); err != nil {
			t.Fatal(err)
		}

		base := uint64(time.Now().Unix()) + 1000 // entry times only move forward
		at := func(s uint64) time.Time { return time.Unix(int64(base+s), 0) }
		keys := map[string]ed25519.PrivateKey{}
		admit := func(name string, when uint64) []byte {
			_, k, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			keys[name] = k
			pub, _ := p2p.KeyV2(k)
			id := p2p.KeyID(pub[1:])
			rawEntry, err := m.log.Add(m.key, p2p.Draft{Kind: p2p.KindAdmit, Time: base + when, F: [][]byte{[]byte(id), []byte(name), nil}})
			if err != nil {
				t.Fatal(err)
			}
			h := sha256.Sum256(rawEntry)
			return h[:]
		}
		revoke := func(name string, hash []byte, when uint64) {
			pub, _ := p2p.KeyV2(keys[name])
			if _, err := m.log.Add(m.key, p2p.Draft{Kind: p2p.KindRevokeNode, Time: base + when, F: [][]byte{[]byte(p2p.KeyID(pub[1:])), hash}}); err != nil {
				t.Fatal(err)
			}
		}
		early := admit("early", 10)
		later := admit("later", 11)
		revoke("early", early, 20)
		revoke("later", later, 40)
		_, keys["stranger"], _ = ed25519.GenerateKey(nil)

		file := filepath.Join(t.TempDir(), "stats.json")
		verify := func(name string, when uint64, args ...string) (string, error) {
			t.Helper()
			b, err := json.Marshal(signStats(t, keys[name], own.Fingerprint, at(when)))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, b, 0o600); err != nil {
				t.Fatal(err)
			}
			return runNode(ctx, listen, "", append([]string{"stats", "verify", file}, args...)...)
		}

		if _, err := verify("early", 30); err == nil || !strings.Contains(err.Error(), "revoked") {
			t.Errorf("a key revoked before measured_at verified: %v", err)
		}
		out, err := verify("later", 30)
		if err != nil || !strings.Contains(out, "membership:  live member of acme at measured_at") {
			t.Errorf("a key live at measured_at and revoked later did not verify: %v\n%s", err, out)
		}
		if _, err := verify("later", 50); err == nil || !strings.Contains(err.Error(), "revoked") {
			t.Errorf("a key measured after its revoke verified: %v", err)
		}
		if _, err := verify("early", 5); err == nil || !strings.Contains(err.Error(), "not a member") {
			t.Errorf("a key measured before it was admitted verified: %v", err)
		}
		if _, err := verify("stranger", 30); err == nil || !strings.Contains(err.Error(), "not a member") {
			t.Errorf("a key the log never named verified: %v", err)
		}

		// No node reachable: the signature check stands and the line says membership was not checked.
		b, _ := json.Marshal(signStats(t, keys["early"], own.Fingerprint, at(30)))
		if err := os.WriteFile(file, b, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err = runNode(ctx, "127.0.0.1:1", "", "stats", "verify", file)
		if err != nil || !strings.Contains(out, "signature:   ok") || !strings.Contains(out, "membership:  not checked (no node reachable") {
			t.Errorf("verify with no node reachable: %v\n%s", err, out)
		}
		// A node of another network leaves the key unchecked too.
		b, _ = json.Marshal(signStats(t, keys["early"], strings.Repeat("ab", 32), at(30)))
		if err := os.WriteFile(file, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err = runNode(ctx, listen, "", "stats", "verify", file); err != nil || !strings.Contains(out, "not checked (the node") {
			t.Errorf("verify against another network: %v\n%s", err, out)
		}
	})
}
