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
	var walk func(path []string, cmds []*ucli.Command)
	walk = func(path []string, cmds []*ucli.Command) {
		for _, c := range cmds {
			if c.Name == "help" {
				continue
			}
			p := append(append([]string{}, path...), c.Name)
			out := help(t, p...)
			for _, line := range strings.Split(out, "\n") {
				if len(line) > 100 {
					t.Errorf("%s: %d columns: %q", strings.Join(p, " "), len(line), line)
				}
				if strings.Contains(line, "atlas/") || twice.MatchString(line) {
					t.Errorf("%s: %q", strings.Join(p, " "), line)
				}
			}
			walk(p, c.Commands)
		}
	}
	walk(nil, root.Commands)

	out := help(t)
	for _, want := range []string{"code intelligence engine", "Start here:", "Lake:", "Query:", "Serve:", "Setup:", "Tools:"} {
		if !strings.Contains(out, want) {
			t.Errorf("root help lacks %q:\n%s", want, out)
		}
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
