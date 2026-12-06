package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/agent"
)

const tapAt = "127.0.0.1:4319"

func TestTapURL(t *testing.T) {
	for _, c := range []struct{ name, auth, want string }{
		{"claude", "", "http://" + tapAt + "/tap/anthropic"},
		{"grok", "", "http://" + tapAt + "/tap/xai"},
		{"codex", agent.AuthSubscription, "http://" + tapAt + "/tap/codex/codex"},
		{"codex", agent.AuthAPIKey, "http://" + tapAt + "/tap/openai/v1"},
		{"gemini", "", ""},
	} {
		if got := tapURL(tapAt, c.name, c.auth); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.name, c.auth, got, c.want)
		}
	}
	for v, want := range map[string]bool{
		"http://" + tapAt + "/tap/anthropic":  true,
		"http://[::1]:4319/tap/xai":           true,
		"http://localhost:4319/tap/openai/v1": true,
		"x":                                   false,
		"https://127.0.0.1:4319/tap/x":        false,
		"http://x/tap/anthropic":              false, // a proxy of the person's own
		"http://10.0.0.1:80/tap/anthropic":    false,
		"http://127.0.0.1:4319/v1/tap/x":      false,
		"http://u@127.0.0.1:4319/tap/x":       false,
	} {
		if isTapURL(v) != want {
			t.Errorf("isTapURL(%q) = %v", v, !want)
		}
	}
}

func TestSetTopTOML(t *testing.T) {
	const k = "openai_base_url"
	for _, c := range []struct{ name, doc, v, want string }{
		{"empty", "", "u", "openai_base_url = \"u\"\n"},
		{"before tables", "model = \"m\"\n[mcp_servers.ahto]\nurl = \"x\"\n", "u", "openai_base_url = \"u\"\nmodel = \"m\"\n[mcp_servers.ahto]\nurl = \"x\"\n"},
		{"replace", "# keep\n  openai_base_url=\"old\"\nmodel = \"m\"\n", "u", "# keep\nopenai_base_url = \"u\"\nmodel = \"m\"\n"},
		{"remove", "model = \"m\"\nopenai_base_url = \"u\"\n", "", "model = \"m\"\n"},
		{"remove absent", "model = \"m\"\n", "", "model = \"m\"\n"},
		{"comment is not the key", "# openai_base_url = \"c\"\n", "u", "openai_base_url = \"u\"\n# openai_base_url = \"c\"\n"},
		{"a table's key is not the top one", "[profiles.p]\nopenai_base_url = \"x\"\n", "u", "openai_base_url = \"u\"\n[profiles.p]\nopenai_base_url = \"x\"\n"},
		{"quotes", "", `a"b\`, "openai_base_url = \"a\\\"b\\\\\"\n"},
	} {
		if got := setTopTOML(c.doc, k, c.v); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// tapSetup is fakeSetup with --tap as on says, the tap at tapAt.
func tapSetup(t *testing.T, on bool, onPath ...string) (*agentSetup, *bytes.Buffer, *[]string) {
	t.Helper()
	s, out, calls := fakeSetup(t, onPath...)
	s.tap, s.tapAddr, s.codexAuth = &on, tapAt, agent.AuthSubscription
	return s, out, calls
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// TestSetupTapOnAndOff: --tap points Claude Code and Codex at the tap keeping the rest of
// their files, says so once it already does, and --tap=false takes exactly that out.
func TestSetupTapOnAndOff(t *testing.T) {
	s, out, _ := tapSetup(t, true, "claude", "codex")
	claude := filepath.Join(s.home, ".claude", "settings.json")
	codex := filepath.Join(s.home, ".codex", "config.toml")
	writeFile(t, claude, `{"model":"m","env":{"FOO":"1"}}`)
	writeFile(t, codex, "# mine\nmodel = \"m\"\n")

	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	var m struct {
		Model string            `json:"model"`
		Env   map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(readFile(t, claude)), &m); err != nil {
		t.Fatal(err)
	}
	if m.Model != "m" || m.Env["FOO"] != "1" || m.Env["ANTHROPIC_BASE_URL"] != "http://"+tapAt+"/tap/anthropic" {
		t.Errorf("claude settings %+v", m)
	}
	got := readFile(t, codex)
	if !strings.HasPrefix(got, "openai_base_url = \"http://"+tapAt+"/tap/codex/codex\"\n# mine\nmodel = \"m\"\n") || !strings.Contains(got, "[mcp_servers.ahto]") {
		t.Errorf("codex config:\n%s", got)
	}
	if n := strings.Count(out.String(), "sends its model calls through the agent tap at "+tapAt); n != 2 {
		t.Errorf("%d agents sent through the tap:\n%s", n, out)
	}

	out.Reset()
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "already sends its model calls through the agent tap"); n != 2 {
		t.Errorf("second run:\n%s", out)
	}

	off := false
	s.tap = &off
	out.Reset()
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "no longer sends its model calls through the agent tap"); n != 2 {
		t.Errorf("off:\n%s", out)
	}
	if got := readFile(t, claude); strings.Contains(got, "ANTHROPIC_BASE_URL") || !strings.Contains(got, `"FOO": "1"`) {
		t.Errorf("claude settings after off:\n%s", got)
	}
	if got := readFile(t, codex); strings.Contains(got, "openai_base_url") || !strings.HasPrefix(got, "# mine\nmodel = \"m\"\n") {
		t.Errorf("codex config after off:\n%s", got)
	}

	out.Reset()
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "does not send its model calls through the agent tap"); n != 2 {
		t.Errorf("off again:\n%s", out)
	}
}

// TestSetupTapKeepsNumbersExact: the rest of Claude Code's settings keeps its values, a
// number past float64's exact range and a 1.50 included.
func TestSetupTapKeepsNumbersExact(t *testing.T) {
	s, _, _ := tapSetup(t, true, "claude")
	claude := filepath.Join(s.home, ".claude", "settings.json")
	writeFile(t, claude, `{"big":12345678901234567891,"f":1.50,"html":"<a&b>"}`)
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, claude)
	for _, w := range []string{`"big": 12345678901234567891`, `"f": 1.50`, `"html": "<a&b>"`} {
		if !strings.Contains(got, w) {
			t.Errorf("no %s in:\n%s", w, got)
		}
	}
}

// TestSetupTapLeavesABaseURLOfTheirOwn: a proxy or gateway of the person's own stays,
// whether --tap is on or off.
func TestSetupTapLeavesABaseURLOfTheirOwn(t *testing.T) {
	for _, on := range []bool{true, false} {
		s, out, _ := tapSetup(t, on, "claude", "codex")
		claude := filepath.Join(s.home, ".claude", "settings.json")
		codex := filepath.Join(s.home, ".codex", "config.toml")
		writeFile(t, claude, `{"env":{"ANTHROPIC_BASE_URL":"x"}}`)
		writeFile(t, codex, "openai_base_url = \"http://x/tap/codex/codex\"\n")
		if err := s.setup(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(out.String(), "has a base URL of its own; left it as it is"); n != 2 {
			t.Errorf("on=%v:\n%s", on, out)
		}
		// The tool hooks need no base URL: they are added beside a gateway of the person's own.
		if got := readFile(t, claude); !on && got != `{"env":{"ANTHROPIC_BASE_URL":"x"}}` ||
			on && (!strings.Contains(got, `"ANTHROPIC_BASE_URL": "x"`) || !strings.Contains(got, tapHookURL(tapAt))) {
			t.Errorf("on=%v: claude settings:\n%s", on, got)
		}
		if got := readFile(t, codex); !strings.HasPrefix(got, "openai_base_url = \"http://x/tap/codex/codex\"\n") {
			t.Errorf("on=%v: codex config changed:\n%s", on, got)
		}
	}
}

func TestSetupTapDryRunWritesNothing(t *testing.T) {
	s, out, _ := tapSetup(t, true, "claude", "codex")
	s.dry = true
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "would send its model calls through the agent tap at "+tapAt); n != 2 ||
		!strings.Contains(out.String(), "claude: would post its tool runs to the agent tap") {
		t.Errorf("dry run:\n%s", out)
	}
	for _, p := range []string{".claude/settings.json", ".codex/config.toml"} {
		if _, err := os.Stat(filepath.Join(s.home, p)); !os.IsNotExist(err) {
			t.Errorf("%s written on a dry run", p)
		}
	}
}

// TestSetupTapRefusesWhatItCannotRead: a file ahto cannot read safely is never rewritten.
func TestSetupTapRefusesWhatItCannotRead(t *testing.T) {
	s, _, _ := tapSetup(t, true, "claude", "codex")
	claude := filepath.Join(s.home, ".claude", "settings.json")
	codex := filepath.Join(s.home, ".codex", "config.toml")
	writeFile(t, claude, `{"env":"x"}`)
	writeFile(t, codex, "[mcp_servers.ahto]\nurl = \"x\"\nopenai_base_url = [\n")
	err := s.setup(t.Context(), nil)
	if err == nil || !strings.Contains(err.Error(), "set ANTHROPIC_BASE_URL there by hand") || !strings.Contains(err.Error(), "set openai_base_url there by hand") {
		t.Fatalf("err %v", err)
	}
	if got := readFile(t, claude); got != `{"env":"x"}` {
		t.Errorf("claude settings changed:\n%s", got)
	}
}

// claudeHookList is every hook in Claude Code's settings at path, by event: an http hook
// as its URL, any other as its type.
func claudeHookList(t *testing.T, path string) map[string][]string {
	t.Helper()
	var m struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Type string `json:"type"`
				URL  string `json:"url"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(readFile(t, path)), &m); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for e, gs := range m.Hooks {
		out[e] = []string{}
		for _, g := range gs {
			for _, h := range g.Hooks {
				if h.Type == "http" {
					out[e] = append(out[e], h.URL)
				} else {
					out[e] = append(out[e], h.Type)
				}
			}
		}
	}
	return out
}

// TestSetupTapClaudeHooks: --tap adds one hook posting to the tap under each event it
// records and keeps the person's own hooks, a new tap address replaces it, and
// --tap=false takes out only the tap's hooks and what they alone filled.
func TestSetupTapClaudeHooks(t *testing.T) {
	s, out, _ := tapSetup(t, true, "claude")
	claude := filepath.Join(s.home, ".claude", "settings.json")
	const mine = `{"hooks":{"PostToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"x"}]}],` +
		`"PreToolUse":[{"matcher":"*","hooks":[{"type":"http","url":"http://x/mine"}]}],"Stop":[]}}`
	writeFile(t, claude, mine)
	run := func() string {
		t.Helper()
		out.Reset()
		if err := s.setup(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	check := func(at string) {
		t.Helper()
		want := map[string][]string{"PostToolUse": {"command", at}, "PostToolUseFailure": {at}, "PreToolUse": {"http://x/mine"}, "Stop": {}}
		if got := claudeHookList(t, claude); !reflect.DeepEqual(got, want) {
			t.Errorf("hooks %v, want %v", got, want)
		}
	}

	if o := run(); !strings.Contains(o, "claude: posts its tool runs to the agent tap") {
		t.Errorf("on:\n%s", o)
	}
	check(tapHookURL(tapAt))
	if got := readFile(t, claude); strings.Count(got, `"timeout": 2`) != 2 || strings.Count(got, `"matcher": "*"`) != 3 {
		t.Errorf("tap hooks without their matcher or timeout:\n%s", got)
	}
	if o := run(); !strings.Contains(o, "claude: already posts its tool runs to the agent tap") {
		t.Errorf("second run:\n%s", o)
	}

	s.tapAddr = "127.0.0.1:4320"
	if o := run(); !strings.Contains(o, "claude: posts its tool runs to the agent tap") {
		t.Errorf("new address:\n%s", o)
	}
	check(tapHookURL(s.tapAddr))

	off := false
	s.tap = &off
	if o := run(); !strings.Contains(o, "claude: no longer posts its tool runs to the agent tap") {
		t.Errorf("off:\n%s", o)
	}
	var want, got any
	if err := json.Unmarshal([]byte(mine), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(readFile(t, claude)), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("after off %v, want the person's settings %v", got, want)
	}
	if o := run(); strings.Contains(o, "tool runs") {
		t.Errorf("off again:\n%s", o)
	}
}

// TestSetupTapClaudeHooksRepaired: tap hooks twice over or under an event the tap does not
// record are put right, and a tap hook in a group of the person's leaves theirs.
func TestSetupTapClaudeHooksRepaired(t *testing.T) {
	at := tapHookURL(tapAt)
	tap := `{"type":"http","url":"` + at + `"}`
	other := "http://" + tapAt + "/tap/anthropic" // a tap URL, not the hooks route: not ahto's hook
	for _, c := range []struct {
		name, hooks string
		on          bool
		want        map[string][]string
	}{
		{"twice under one event, none under the other", `{"PostToolUse":[{"hooks":[` + tap + `]},{"hooks":[` + tap + `]}]}`, true,
			map[string][]string{"PostToolUse": {at}, "PostToolUseFailure": {at}}},
		{"under another event", `{"PostToolUse":[{"hooks":[` + tap + `]}],"PostToolUseFailure":[{"hooks":[` + tap + `]}],` +
			`"Notification":[{"hooks":[` + tap + `,{"type":"http","url":"` + other + `"}]}]}`, true,
			map[string][]string{"PostToolUse": {at}, "PostToolUseFailure": {at}, "Notification": {other}}},
		{"beside the person's, on", `{"PostToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"x"},` + tap + `]}]}`, true,
			map[string][]string{"PostToolUse": {"command", at}, "PostToolUseFailure": {at}}},
		{"beside the person's, off", `{"PostToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"x"},` + tap + `]}],` +
			`"PostToolUseFailure":[{"hooks":[` + tap + `]}]}`, false,
			map[string][]string{"PostToolUse": {"command"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _, _ := tapSetup(t, c.on, "claude")
			claude := filepath.Join(s.home, ".claude", "settings.json")
			writeFile(t, claude, `{"hooks":`+c.hooks+`}`)
			if err := s.setup(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			if got := claudeHookList(t, claude); !reflect.DeepEqual(got, c.want) {
				t.Errorf("hooks %v, want %v", got, c.want)
			}
		})
	}
}

// TestSetupTapRefusesHooksItCannotRead: hooks of a shape Claude Code does not read are
// refused before anything is written, the base URL included.
func TestSetupTapRefusesHooksItCannotRead(t *testing.T) {
	for _, body := range []string{`{"hooks":[]}`, `{"hooks":{"PostToolUse":{}}}`, `{"hooks":{"PostToolUseFailure":"x"}}`} {
		for _, on := range []bool{true, false} {
			s, _, _ := tapSetup(t, on, "claude")
			claude := filepath.Join(s.home, ".claude", "settings.json")
			writeFile(t, claude, body)
			if err := s.setup(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "add the agent tap's hooks there by hand") {
				t.Errorf("%s on=%v: err %v", body, on, err)
			}
			if got := readFile(t, claude); got != body {
				t.Errorf("%s on=%v: settings changed:\n%s", body, on, got)
			}
		}
	}
}

// TestSetupGrok: Grok Build gets the MCP server and the skill; the tap is wrap mode only,
// and an agent without a route says so.
func TestSetupGrok(t *testing.T) {
	s, out, calls := tapSetup(t, true, "grok", "gemini")
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"grok mcp add --transport http ahto http://127.0.0.1:8080/mcp --header Ahto-Write: " + setupToken,
		"gemini mcp add --scope user --transport http ahto http://127.0.0.1:8080/mcp --header Ahto-Write: " + setupToken,
	}
	if strings.Join(*calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(*calls, "\n"), strings.Join(want, "\n"))
	}
	if _, err := os.Stat(filepath.Join(s.home, ".grok", "skills", "ahto-mcp", "SKILL.md")); err != nil {
		t.Errorf("grok skill: %v", err)
	}
	for _, w := range []string{"grok: Grok Build reads its API address from its environment only; run it as `ahto agent tap -- grok`", "gemini: the agent tap has no route for it; left it as it is"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("no %q in:\n%s", w, out)
		}
	}

	// A grok that already has a server named ahto keeps it.
	writeFile(t, filepath.Join(s.home, ".grok", "config.toml"), "[mcp_servers.ahto]\nurl = \"x\"\n")
	*calls = nil
	if err := s.setup(t.Context(), []string{"grok"}); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 0 {
		t.Errorf("grok registered again: %v", *calls)
	}
}

func TestSetupTapNeedsTheTapOn(t *testing.T) {
	_, err := runCLI(t, "", "setup", "--tap", "--tap-listen", "off")
	if err == nil || !strings.Contains(err.Error(), "--tap-listen is off") {
		t.Fatalf("err %v", err)
	}
}
