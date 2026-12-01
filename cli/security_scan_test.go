package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/secscan/secscantest"
)

// security scan --public over a published page: the real-shaped key, the unmasked email,
// the home path and a private pattern are HIT lines that fail the run; the "sk-ant-…"
// placeholder, the documentation address and the masked email are ok? lines with their
// reason that do not. Nothing private is printed: the key by its first characters, the
// email and home masked, the pattern by its label.
func TestSecurityScan(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	key := secscantest.Fake()["anthropic-key"]
	write("index-x.js", strings.Join([]string{
		`const k = "` + key + `";`,
		`placeholder: "sk-ant-…",`,
		`fetch("http://192.0.2.7:9090/api")`,
		`by: "j***@g***.com",`,
		`by: "jane.doe@acme-corp.io",`,
		`root: "/Users/jdoe/src",`,
		`team: "Zorblax Internal",`,
		`docs: "http://192.0.2.8/a",`,
	}, "\n"))
	write("clean.html", `<input placeholder="sk-ant-…"> see http://198.51.100.4 or ask ***@example.com`)
	patterns := filepath.Join(t.TempDir(), "patterns")
	if err := os.WriteFile(patterns, []byte("# private\nteam name\tZorblax\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The command's exit code goes to OsExiter; keep the test process alive.
	exited := -1
	defer func(f func(int)) { ucli.OsExiter = f }(ucli.OsExiter)
	ucli.OsExiter = func(code int) { exited = code }

	out, err := runCLI(t, "", "security", "scan", "--public", "--patterns", patterns, dir)
	var exit ucli.ExitCoder
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || exited != 1 {
		t.Fatalf("want exit 1, got %v (exited %d)\n%s", err, exited, out)
	}
	js := filepath.Join(dir, "index-x.js")
	for _, want := range []string{
		"HIT anthropic-key: " + js + ":1 sk-ant…\n",
		"ok? anthropic-key: " + js + `:2 sk-ant… (dismissed: placeholder "…")` + "\n",
		// The same dismissal again in the file is folded into its first line.
		"ok? ipv4: " + js + ":3 192.x.x.x (dismissed: a documentation address) and 1 more in this file\n",
		"ok? email: " + js + ":4 ***@g***.com (dismissed: already masked)\n",
		"HIT email: " + js + ":5 ***@***.io\n",
		"HIT home-path: " + js + ":6 /Users/***\n",
		"HIT team name: " + js + ":7\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	for _, leak := range []string{"jane", "acme", "jdoe", "Zorblax"} {
		if strings.Contains(out, leak) {
			t.Errorf("printed %q:\n%s", leak, out)
		}
	}
	if s := secscantest.Leaks(out); s != "" {
		t.Errorf("printed a secret: %s", s)
	}
	if got := strings.Count(out, "\n"); got != 7+3 {
		t.Errorf("%d lines, want 10 (7 in index-x.js, 3 in clean.html):\n%s", got, out)
	}

	// Dismissed findings alone pass, and csv carries the same columns.
	out, err = runCLI(t, "", "security", "scan", "--public", "-o", "csv", filepath.Join(dir, "clean.html"))
	if err != nil {
		t.Fatalf("a clean page failed: %v\n%s", err, out)
	}
	if !strings.HasPrefix(out, "VERDICT,CHECK,PATH,LINE,EXCERPT,REASON\n") || strings.Count(out, "\nok?,") != 3 {
		t.Errorf("csv:\n%s", out)
	}

	// A patterns file that cannot be read stops the scan instead of passing it.
	if _, err := runCLI(t, "", "security", "scan", "--patterns", filepath.Join(dir, "missing"), dir); err == nil {
		t.Error("a missing patterns file passed")
	}
}
