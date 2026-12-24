package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
)

// numberWords are the counts docs/gateway.md spells out.
var numberWords = []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen"}

// ordinalWords are the places docs/gateway.md spells out, from first.
var ordinalWords = []string{"zeroth", "first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth", "tenth", "eleventh", "twelfth", "thirteenth", "fourteenth", "fifteenth", "sixteenth"}

// The gateway page says how many backends and rpcs a gateway with no configuration has
// and which backend sign-in adds. Count them on a gateway built as `ahto serve` builds it
// and fail when the page says something else, so the page cannot go stale.
func TestGatewayDocCounts(t *testing.T) {
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.yaml"))
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"PUBLIC", "")
	t.Setenv(EnvPrefix+"LOG_LEVEL", "")
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)

	var backends, rpcs int
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			g, _, closeAll, err := gateway(ctx, cmd, nil, nil)
			if err != nil {
				return err
			}
			defer closeAll()
			backends, rpcs = len(g.Backends()), len(g.Rpcs())
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--lake", t.TempDir(), "--listen", "127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join("..", "docs", "gateway.md"))
	if err != nil {
		t.Fatal(err)
	}
	page := strings.Join(strings.Fields(string(raw)), " ")
	m := regexp.MustCompile(`there are (\w+) backends, all inside the process, and (\d+) rpcs`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("docs/gateway.md no longer says \"there are N backends, all inside the process, and N rpcs\"; update this test with it")
	}
	if got := strconv.Itoa(rpcs); m[2] != got {
		t.Errorf("docs/gateway.md says %s rpcs, the default gateway has %s", m[2], got)
	}
	if backends >= len(numberWords) || m[1] != numberWords[backends] {
		t.Errorf("docs/gateway.md says %s backends, the default gateway has %d", m[1], backends)
	}
	// Sign-in adds one more backend, and the page names its place.
	if want := "adds a " + ordinalWords[min(backends+1, len(ordinalWords)-1)] + " backend"; backends+1 >= len(ordinalWords) || !strings.Contains(page, want) {
		t.Errorf("docs/gateway.md does not say %q", want)
	}
}

// The GetActivity row of the gateway page lists every bucket the code accepts.
func TestGatewayDocBuckets(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "docs", "gateway.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "| `GetActivity` |") {
			continue
		}
		for _, b := range query.Buckets {
			if !strings.Contains(line, "`"+b+"`") {
				t.Errorf("the GetActivity row of docs/gateway.md does not list the bucket %q: %s", b, line)
			}
		}
		return
	}
	t.Error("docs/gateway.md has no GetActivity row")
}

// mcpSection is the text of docs/mcp.md between the heading "## <name>" and the next "## ".
func mcpSection(t *testing.T, page, name string) string {
	t.Helper()
	_, rest, ok := strings.Cut(page, "\n## "+name+"\n")
	if !ok {
		t.Fatalf("docs/mcp.md has no section %q", name)
	}
	body, _, _ := strings.Cut(rest, "\n## ")
	return body
}

// firstCells are the backticked first cells of a section's table rows.
func firstCells(section string) []string {
	var out []string
	for _, l := range strings.Split(section, "\n") {
		if m := regexp.MustCompile("^\\| `([a-z0-9_]+)` \\|").FindStringSubmatch(l); m != nil {
			out = append(out, m[1])
		}
	}
	return out
}

// The MCP page lists the core tools, the tool groups and every tool it names as the registry
// has them, so a renamed or removed tool, or a new group, fails here instead of going stale.
func TestMCPDocMatchesRegistry(t *testing.T) {
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.yaml"))
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"PUBLIC", "")
	t.Setenv(EnvPrefix+"LOG_LEVEL", "")
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)

	var names []string
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			g, _, closeAll, err := gateway(ctx, cmd, nil, nil)
			if err != nil {
				return err
			}
			defer closeAll()
			for _, tool := range g.Tools() {
				names = append(names, tool.Name)
			}
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--lake", t.TempDir(), "--listen", "127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	core := protocol.CoreToolNames()
	groups := map[string]bool{"function": true} // the built-ins are in function, as function_call is
	for _, n := range names {
		groups[strings.SplitN(n, "_", 2)[0]] = true
	}

	raw, err := os.ReadFile(filepath.Join("..", "docs", "mcp.md"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(raw)

	docCore := firstCells(mcpSection(t, page, "The core tools"))
	slices.Sort(docCore)
	wantCore := slices.Sorted(slices.Values(core))
	if !slices.Equal(docCore, wantCore) {
		t.Errorf("the core tools of docs/mcp.md are %v, the gateway's are %v", docCore, wantCore)
	}
	if want := strconv.Itoa(len(core)) + " core tools"; !strings.Contains(page, want) {
		t.Errorf("docs/mcp.md does not say %q", want)
	}

	docGroups := firstCells(mcpSection(t, page, "The tools"))
	slices.Sort(docGroups)
	var wantGroups []string
	for g := range groups {
		wantGroups = append(wantGroups, g)
	}
	slices.Sort(wantGroups)
	if !slices.Equal(docGroups, wantGroups) {
		t.Errorf("the tool groups of docs/mcp.md are %v, the gateway's are %v", docGroups, wantGroups)
	}

	// Every tool the page names as code exists.
	known := map[string]bool{}
	for _, n := range append(slices.Clone(names), core...) {
		known[n] = true
	}
	for _, m := range regexp.MustCompile("`([a-z0-9]+_[a-z0-9_]+)`").FindAllStringSubmatch(page, -1) {
		if groups[strings.SplitN(m[1], "_", 2)[0]] && !known[m[1]] && !docNotTools[m[1]] {
			t.Errorf("docs/mcp.md names %s, which is not a tool of the gateway", m[1])
		}
	}
}

// docNotTools are names in docs/mcp.md that begin with a group word but are not tools.
var docNotTools = map[string]bool{}
