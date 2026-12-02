package cli

import (
	"regexp"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"
)

// TestHelp renders the help of every command and checks that it reads well: each
// top-level command sits in a category, every line fits in 100 columns (the width
// when stdout is not a terminal), and no line cites a design document or names an
// environment variable twice.
func TestHelp(t *testing.T) {
	root := New("dev")
	for _, c := range root.Commands {
		if c.Name != "help" && c.Category == "" {
			t.Errorf("%s: no Category", c.Name)
		}
	}
	twice := regexp.MustCompile(`\(or (AHTO_[A-Z_]+)\).*\[\$AHTO_`)
	reads := func(p []string, out string) {
		for _, line := range strings.Split(out, "\n") {
			if len(line) > 100 {
				t.Errorf("ahto %s: %d columns: %q", strings.Join(p, " "), len(line), line)
			}
			if strings.Contains(line, "atlas/") || twice.MatchString(line) {
				t.Errorf("ahto %s: %q", strings.Join(p, " "), line)
			}
		}
	}
	var walk func(path []string, cmds []*ucli.Command)
	walk = func(path []string, cmds []*ucli.Command) {
		for _, c := range cmds {
			if c.Name == "help" {
				continue
			}
			p := append(append([]string{}, path...), c.Name)
			reads(p, help(t, p...))
			walk(p, c.Commands)
		}
	}
	walk(nil, root.Commands)

	out := help(t)
	reads(nil, out)

	for _, want := range []string{"code intelligence engine", "First steps:", "  ahto setup "} {
		if !strings.Contains(out, want) {
			t.Errorf("root help lacks %q:\n%s", want, out)
		}
	}
	// The groups print in this order, and setup is the first command a reader meets:
	// without it no coding agent sees ahto.
	at := 0
	for _, group := range []string{"Start here:", "Ask the lake:", "Look after the lake:", "Gateway:",
		"Agents and peers:", "Look after ahto:", "Tools:"} {
		i := strings.Index(out[at:], "\n   "+group+"\n")
		if i < 0 {
			t.Fatalf("root help lacks group %q after offset %d:\n%s", group, at, out)
		}
		at += i + 1
	}
	if first := strings.Fields(out[strings.Index(out, "\n   Start here:\n")+len("\n   Start here:\n"):])[0]; first != "setup" {
		t.Errorf("the first command in Start here is %q, want setup", first)
	}
}

// help returns what `ahto <path> --help` prints.
func help(t *testing.T, path ...string) string {
	t.Helper()
	var b strings.Builder
	cmd := New("dev")
	cmd.Writer = &b
	cmd.ErrWriter = &b
	if err := cmd.Run(t.Context(), append(append([]string{"ahto"}, path...), "--help")); err != nil {
		t.Fatalf("%v: %v", path, err)
	}
	return b.String()
}

func TestWrapFlags(t *testing.T) {
	in := "   --name string  " + strings.Repeat("word ", 20) + "end"
	got := wrapFlags(in, 60)
	lines := strings.Split(got, "\n")
	if len(lines) < 2 {
		t.Fatalf("not wrapped: %q", got)
	}
	for _, l := range lines {
		if len(l) > 60 {
			t.Errorf("%d columns: %q", len(l), l)
		}
	}
	for _, l := range lines[1:] {
		if !strings.HasPrefix(l, strings.Repeat(" ", 18)+"word") && !strings.HasPrefix(l, strings.Repeat(" ", 18)+"end") {
			t.Errorf("not under the usage column: %q", l)
		}
	}
	if got := wrapText("  ahto query sql \"a long example that must stay whole\"", 3, 3, 20); strings.Contains(got, "\n") {
		t.Errorf("an indented example was wrapped: %q", got)
	}
}
