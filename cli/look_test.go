package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	lcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/ui"
	"github.com/inorbithr/ahto/src/upgrade"
)

func fancyBuf(b *bytes.Buffer) *ui.Renderer {
	return ui.New(b, ui.Options{Mode: ui.Fancy, Width: 100})
}

// A table to a buffer (a pipe, a file, a test) has no escape code, with a header style set
// on the table or not: the bytes are the bytes of writeTable.
func TestPrintRecordsOffTerminalIsPlain(t *testing.T) {
	var out bytes.Buffer
	cmd := &ucli.Command{Name: "x", Writer: &out, Flags: []ucli.Flag{outputFlag()}, Metadata: map[string]any{},
		Action: func(_ context.Context, c *ucli.Command) error {
			tb := newTable(1, "A", "BB")
			tb.Add("one", "two")
			return printRecords(c, []int{1}, nil, tb)
		}}
	if err := cmd.Run(t.Context(), []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "A    BB\none  two\n" {
		t.Fatalf("%q", got)
	}
}

func TestPrintChecks(t *testing.T) {
	var b bytes.Buffer
	printChecks(fancyBuf(&b), []check{{"git", git.CheckOK, "Git 2.5"}, {"lake", git.CheckWarn, "none"}, {"duckdb", git.CheckError, "no"}})
	got := b.String()
	for _, want := range []string{"✓", "⚠", "✗", "1 of 3 checks failed"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q in %q", want, got)
		}
	}
	b.Reset()
	printChecks(ui.New(&b, ui.Options{Mode: ui.Plain}), []check{{"git", git.CheckOK, "Git 2.5"}})
	if b.String() != "git  Git 2.5\n1 check passed\n" || strings.Contains(b.String(), "\x1b") {
		t.Errorf("plain %q", b.String())
	}
}

func TestPrintUpgrade(t *testing.T) {
	var b bytes.Buffer
	printUpgrade(fancyBuf(&b), upgradeResult{Current: "v0.1.0", Version: "v0.2.0", Path: "/bin/ahto", Upgraded: true, Note: "installed v0.2.0"})
	if got, want := stripANSI(b.String()), "✓ upgraded v0.1.0 to v0.2.0\n  /bin/ahto\n  installed v0.2.0\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	b.Reset()
	printUpgrade(fancyBuf(&b), upgradeResult{Current: "v0.2.0", Latest: "v0.2.0", Path: "/bin/ahto", Note: "up to date"})
	if got, want := b.String(), "\x1b[38;5;41m✓\x1b[0m ahto v0.2.0: up to date\n\x1b[38;5;245m  /bin/ahto\x1b[0m\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	// Text from outside is printed without control characters.
	b.Reset()
	printUpgrade(fancyBuf(&b), upgradeResult{Current: "v0.1\x1b[2J", Path: "/bin/a\nb", Note: "up to date"})
	if got := stripANSI(b.String()); got != "✓ ahto v0.1[2J: up to date\n  /bin/a b\n" {
		t.Errorf("%q", got)
	}
}

// `ahto upgrade --check` on a terminal says which release is the newest.
func TestUpgradeCheckPrintsLatest(t *testing.T) {
	name := upgrade.Asset(runtime.GOOS, runtime.GOARCH)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v0.2.0","published_at":"2026-12-01T12:00:00Z","assets":[{"name":"` + name + `"}]}`))
	}))
	defer srv.Close()
	res, err := runUpgrade(t.Context(), upgrade.Client{API: srv.URL}, t.TempDir(), "v0.1.9", "/bin/ahto", runtime.GOOS, runtime.GOARCH, upgradeOpts{Check: true})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	printUpgrade(fancyBuf(&b), res)
	want := "⚠ ahto v0.1.9 (latest v0.2.0): a newer release exists: run ahto upgrade\n  /bin/ahto\n"
	if got := stripANSI(b.String()); got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func stripANSI(s string) string { return ansi.ReplaceAllString(s, "") }

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

// onTerminal makes fancyOut and ui.For see a terminal with env for the test.
func onTerminal(t *testing.T, env map[string]string) {
	t.Helper()
	tty := true
	old := outOptions
	outOptions = ui.Options{TTY: &tty, Env: func(k string) string { return env[k] }}
	t.Cleanup(func() { outOptions = old })
}

// runOn runs a command that prints one table through printRecords, with -o format.
func runOn(t *testing.T, format string) string {
	t.Helper()
	var out bytes.Buffer
	cmd := &ucli.Command{Name: "x", Writer: &out, Flags: []ucli.Flag{outputFlag()}, Metadata: map[string]any{},
		Action: func(_ context.Context, c *ucli.Command) error {
			tb := newTable(1, "A", "BB")
			tb.Add("one", "two")
			return printRecords(c, []map[string]string{{"A": "one", "BB": "two"}}, nil, tb)
		}}
	if err := cmd.Run(t.Context(), []string{"x", "-o", format}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// With a terminal on stdout, json, jsonl and csv are the bytes they are off one; text takes
// colour only when NO_COLOR is unset or empty and TERM is not dumb.
func TestTerminalKeepsDataFormatsAndHonoursNoColor(t *testing.T) {
	plain := map[string]string{}
	for _, f := range []string{"json", "jsonl", "csv", "text"} {
		plain[f] = runOn(t, f)
	}
	onTerminal(t, map[string]string{"TERM": "xterm"})
	for _, f := range []string{"json", "jsonl", "csv"} {
		if got := runOn(t, f); got != plain[f] {
			t.Errorf("-o %s on a terminal %q, off one %q", f, got, plain[f])
		}
	}
	if got := runOn(t, "text"); !strings.Contains(got, "\x1b[") || stripANSI(got) != plain["text"] {
		t.Errorf("text on a terminal %q", got)
	}
	for name, env := range map[string]map[string]string{
		"NO_COLOR set":   {"TERM": "xterm", "NO_COLOR": "1"},
		"TERM dumb":      {"TERM": "dumb"},
		"TERM not set":   {},
		"NO_COLOR empty": nil, // colour stays: an empty NO_COLOR is not set (no-color.org)
	} {
		onTerminal(t, env)
		if env == nil {
			onTerminal(t, map[string]string{"TERM": "xterm", "NO_COLOR": ""})
			if !strings.Contains(runOn(t, "text"), "\x1b[") {
				t.Errorf("%s: no colour", name)
			}
			continue
		}
		if got := runOn(t, "text"); got != plain["text"] {
			t.Errorf("%s: %q, want plain %q", name, got, plain["text"])
		}
	}
}

// upgradeClientOn is upgradeClient on a command with -o format and stderr on a terminal
// (a renderer on a buffer) with env.
func upgradeClientOn(t *testing.T, format string, env map[string]string) (upgrade.Client, func(error), *bytes.Buffer) {
	t.Helper()
	tty := true
	var errOut bytes.Buffer
	root := &ucli.Command{Name: "x", ErrWriter: ui.New(&errOut, ui.Options{TTY: &tty, Env: func(k string) string { return env[k] }, Width: 100}),
		Flags: []ucli.Flag{outputFlag()}}
	var c upgrade.Client
	var done func(error)
	root.Action = func(_ context.Context, cmd *ucli.Command) error { c, done = upgradeClient(cmd); return nil }
	if err := root.Run(t.Context(), []string{"x", "-o", format}); err != nil {
		t.Fatal(err)
	}
	return c, done, &errOut
}

func TestUpgradeClientTerminalRules(t *testing.T) {
	for _, k := range []struct {
		what, format string
		env          map[string]string
		bar          bool
	}{
		{"terminal, text", "text", map[string]string{"TERM": "xterm"}, true},
		{"NO_COLOR empty", "text", map[string]string{"TERM": "xterm", "NO_COLOR": ""}, true},
		{"NO_COLOR set", "text", map[string]string{"TERM": "xterm", "NO_COLOR": "1"}, false},
		{"TERM dumb", "text", map[string]string{"TERM": "dumb"}, false},
		{"-o json", "json", map[string]string{"TERM": "xterm"}, false},
		{"-o csv", "csv", map[string]string{"TERM": "xterm"}, false},
	} {
		t.Run(k.what, func(t *testing.T) {
			c, done, errOut := upgradeClientOn(t, k.format, k.env)
			done(nil)
			if (c.Report != nil) != k.bar {
				t.Errorf("Report set = %v, want %v", c.Report != nil, k.bar)
			}
			if !k.bar && errOut.Len() != 0 {
				t.Errorf("stderr %q", errOut.String())
			}
		})
	}
}

// A download that fails mid-way ends its line with a fail mark and a newline: the next
// thing on the terminal starts on a line of its own.
func TestUpgradeClientErrorMidDownload(t *testing.T) {
	c, done, errOut := upgradeClientOn(t, "text", map[string]string{"TERM": "xterm"})
	c.Report("download", 0, 0)
	c.Report("download", 3<<20, 10<<20)
	done(errors.New("connection reset"))
	got := stripANSI(errOut.String())
	if !strings.Contains(got, "✗ download") || !strings.Contains(got, "3.0 MiB/10.0 MiB") || !strings.HasSuffix(got, "\n") {
		t.Errorf("%q", got)
	}
	if strings.Contains(got, "✓ download") {
		t.Errorf("a failed download is marked ok: %q", got)
	}
}

// The members table of `ahto p2p network`: aligned columns, and a name cannot add a column or a row.
func TestMembersTable(t *testing.T) {
	_, pub, err := lcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := peer.IDFromPublicKey(pub)
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	tb := membersTable([]p2p.Member{
		{ID: id, Name: "build-1", Roles: []string{"relay", "ci"}},
		{ID: id, Name: "a\tb\nc", Revoked: true},
		{ID: id, Name: "old", Expires: now.Add(-time.Hour)},
	}, now)
	var b bytes.Buffer
	if err := writeTable(&b, tb); err != nil {
		t.Fatal(err)
	}
	pid := id.String()
	want := "NAME     PEER" + strings.Repeat(" ", len(pid)-4) + "  ROLES     EXPIRES               STATE\n" +
		"build-1  " + pid + "  relay,ci  never                 live\n" +
		"a b c    " + pid + "            never                 revoked\n" +
		"old      " + pid + "            2026-12-12T23:00:00Z  expired\n"
	if b.String() != want {
		t.Errorf("%q, want %q", b.String(), want)
	}
}

// NO_COLOR and TERM=dumb never make a Fancy renderer, even on a terminal.
func TestNoColorKeepsPlain(t *testing.T) {
	tty := true
	for _, env := range []map[string]string{{"TERM": "xterm", "NO_COLOR": "1"}, {"TERM": "dumb"}} {
		r := ui.New(&bytes.Buffer{}, ui.Options{TTY: &tty, Env: func(k string) string { return env[k] }})
		if r.Mode() == ui.Fancy {
			t.Errorf("%v is fancy", env)
		}
	}
}
