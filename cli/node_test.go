package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/nodestats"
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
