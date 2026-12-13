package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/ui"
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
	if b.String() != "git  Git 2.5\n1 checks passed\n" || strings.Contains(b.String(), "\x1b") {
		t.Errorf("plain %q", b.String())
	}
}

func TestPrintUpgrade(t *testing.T) {
	var b bytes.Buffer
	printUpgrade(fancyBuf(&b), upgradeResult{Current: "v0.1.0", Version: "v0.2.0", Path: "/bin/ahto", Upgraded: true, Note: "installed v0.2.0"})
	if got := b.String(); !strings.Contains(got, "upgraded v0.1.0 to v0.2.0") || !strings.Contains(got, "/bin/ahto") {
		t.Errorf("%q", got)
	}
	b.Reset()
	printUpgrade(fancyBuf(&b), upgradeResult{Current: "v0.2.0", Note: "up to date"})
	if got := b.String(); !strings.Contains(got, "\x1b[38;5;41m✓") {
		t.Errorf("up to date is ok: %q", got)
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
