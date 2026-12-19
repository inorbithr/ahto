package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
)

// runStatus runs `ahto identity status` with out as its writer, for the paths sd reads.
func runStatus(t *testing.T, sd *signinDoctor, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := identityStatusCommand()
	cmd.Action = func(_ context.Context, c *ucli.Command) error { return printSignInStatus(c, sd.statuses()) }
	root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: &bytes.Buffer{}, Commands: []*ucli.Command{{Name: "identity", Commands: []*ucli.Command{cmd}}}}
	err := root.Run(config.WithContext(t.Context(), sd.cfg), append([]string{"ahto", "identity", "status"}, args...))
	return out.String(), err
}

// The fixtures of TestDoctorListsEverySignInPath, through `identity status`: its text is the
// doctor's lines, its JSON the documented shape, and the two agree on every path.
func TestIdentityStatusAgreesWithDoctor(t *testing.T) {
	cfg, entries, ownerFile, claude := doctorFixture(t)
	revoked := func() *signinDoctor { return &signinDoctor{cfg: cfg, claudeJSON: claude, run: fixtureRunner(nil)} }
	cfgOwn := cfg
	cfgOwn.Identity.OwnerKeyFile = ownerFile
	cases := []struct {
		name    string
		sd      func() *signinDoctor
		log     string // "revoke" keeps the fixture's log, "empty" a log with no revoke, "none" no log here
		refused bool
		works   []string // works per path, in order: true, false or null
		reasons []string
	}{
		{"node key revoked", revoked, "revoke", true, []string{"false", "false", "false", "true", "true"}, []string{"revoked", "revoked", "revoked", "", ""}},
		{"owner key file, log has no revoke", func() *signinDoctor { return &signinDoctor{cfg: cfgOwn} }, "empty", false, []string{"true"}, []string{""}},
		{"node key, log has no revoke", func() *signinDoctor { return &signinDoctor{cfg: cfg} }, "empty", false, []string{"true"}, []string{""}},
		{"node key, log not on this machine", func() *signinDoctor { return &signinDoctor{cfg: cfg} }, "none", false, []string{"null"}, []string{"unverified"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			switch tc.log {
			case "empty":
				if err := os.WriteFile(entries, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			case "none":
				_ = os.Remove(entries)
			}
			// Text: the very lines of doctor's sign-in section.
			text, err := runStatus(t, tc.sd())
			if (err != nil) != tc.refused {
				t.Fatalf("exit %v, refused=%v\n%s", err, tc.refused, text)
			}
			for _, c := range tc.sd().checks() {
				if !strings.Contains(text, c.Name) || !strings.Contains(text, c.Message) {
					t.Errorf("the doctor line %q | %q is not in identity status:\n%s", c.Name, c.Message, text)
				}
			}
			// JSON: one record per path with the same name and message, and the works and reason.
			js, _ := runStatus(t, tc.sd(), "-o", "json")
			var got []map[string]any
			if err := json.Unmarshal([]byte(js), &got); err != nil {
				t.Fatalf("json: %v\n%s", err, js)
			}
			if len(got) != len(tc.works) {
				t.Fatalf("%d paths, want %d:\n%s", len(got), len(tc.works), js)
			}
			doc := tc.sd().checks()
			for i, g := range got {
				w, _ := json.Marshal(g["works"])
				reason, _ := g["reason"].(string)
				if string(w) != tc.works[i] || reason != tc.reasons[i] {
					t.Errorf("path %d %v: works %s reason %q, want %s %q", i, g["name"], w, reason, tc.works[i], tc.reasons[i])
				}
				if g["name"] != doc[i].Name || g["message"] != doc[i].Message {
					t.Errorf("path %d: JSON %v | %v differs from doctor's line %q | %q", i, g["name"], g["message"], doc[i].Name, doc[i].Message)
				}
			}
		})
	}
}

func mustNetwork(t *testing.T, cfg Settings) p2p.Network {
	t.Helper()
	n, err := cfg.P2P.Network("")
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Negative control: a revoked key reports refused, with the entry and the time of its revoke,
// and the way out; a live key does not.
func TestIdentityStatusRevokedKeyIsRefused(t *testing.T) {
	cfg, entries, _, _ := doctorFixture(t)
	sd := &signinDoctor{cfg: cfg}
	js, err := runStatus(t, sd, "-o", "json")
	if err == nil {
		t.Error("a revoked owner key must exit non-zero")
	}
	var got []pathStatus
	if err := json.Unmarshal([]byte(js), &got); err != nil || len(got) != 1 {
		t.Fatalf("%v: %s", err, js)
	}
	p := got[0]
	if p.Works == nil || *p.Works || p.Reason != "revoked" || p.Key.State != "revoked" || p.Key.Entry != 7 || p.Key.Time != "2025-12-17T00:00:00Z" ||
		!strings.Contains(p.Fix, "docs/identity.md#locked-out-of-the-cli") {
		t.Errorf("revoked key: %+v", p)
	}
	// The same key, with the revoke gone from the log: it works.
	if err := os.WriteFile(entries, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	js, err = runStatus(t, &signinDoctor{cfg: cfg}, "-o", "json") // a fresh doctor: the first one kept its answers
	if err != nil {
		t.Errorf("a live key exited non-zero: %v", err)
	}
	got = nil
	if err := json.Unmarshal([]byte(js), &got); err != nil || got[0].Works == nil || !*got[0].Works || got[0].Key.State != "live" || got[0].Fix != "" {
		t.Errorf("live key: %v %+v", err, got)
	}
}

// No owner key here is its own reason, and a path that cannot be read is a warning with its own
// reason, never a bare error.
func TestIdentityStatusReasons(t *testing.T) {
	var cfg Settings
	cfg.P2P.Dir, cfg.P2P.Networks = t.TempDir(), []p2p.Network{{ID: "acme"}}
	cfg.Identity.OwnerKeyFile = filepath.Join(t.TempDir(), "missing.key")
	sd := &signinDoctor{cfg: cfg, prefix: "docker exec ahto", run: func([]string) ([]byte, error) { return nil, errors.New("no such container") }}
	st := sd.statuses()
	if len(st) != 2 || st[0].Reason != "no_key" || st[0].Works == nil || *st[0].Works || st[1].Reason != "unreadable" || st[1].Works != nil {
		t.Errorf("%+v", st)
	}
}

// The golden JSON of the doctor fixture: the documented shape, field by field. The node key's
// fingerprint is random per run, so it is shown as <node>.
func TestIdentityStatusGoldenJSON(t *testing.T) {
	// The fix lines depend on whether an agent key is kept here: none, whatever this machine has.
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	cfg, _, _, claude := doctorFixture(t)
	sd := &signinDoctor{cfg: cfg, claudeJSON: claude, run: fixtureRunner(nil)}
	js, _ := runStatus(t, sd, "-o", "json")
	var node string
	for _, p := range sd.statuses() {
		if p.Name == "sign-in: host CLI" {
			node = p.Key.Fingerprint
		}
	}
	got := strings.ReplaceAll(js, node, "<node>")
	if strings.Contains(got, "\"-----") || strings.Contains(got, "SECRET") {
		t.Errorf("key material or a token in the answer:\n%s", got)
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, []byte(got), "", "  "); err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "identity_status.golden.json")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(golden, append(pretty.Bytes(), '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(want)) != strings.TrimSpace(pretty.String()) {
		t.Errorf("identity status JSON differs from %s (UPDATE_GOLDEN=1 rewrites it):\n%s", golden, pretty.String())
	}
}

// No answer holds the private key bytes: only fingerprints.
func TestIdentityStatusLeaksNoKey(t *testing.T) {
	cfg, _, _, claude := doctorFixture(t)
	n := mustNetwork(t, cfg)
	k, _, err := p2p.LoadEd25519(cfg.P2P.KeyPath(n), false)
	if err != nil {
		t.Fatal(err)
	}
	sd := &signinDoctor{cfg: cfg, claudeJSON: claude, run: fixtureRunner(nil)}
	for _, args := range [][]string{nil, {"-o", "json"}} {
		out, _ := runStatus(t, sd, args...)
		for _, secret := range [][]byte{k, k.Public().(ed25519.PublicKey), k.Seed()} {
			if strings.Contains(out, string(secret)) || strings.Contains(strings.ToLower(out), strings.ToLower(hexOf(secret))) {
				t.Errorf("key material in the answer:\n%s", out)
			}
		}
	}
}

func hexOf(b []byte) string {
	const d = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, c := range b {
		out = append(out, d[c>>4], d[c&15])
	}
	return string(out)
}
