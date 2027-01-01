package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/skills"
	"github.com/inorbithr/ahto/src/identity"
)

// removeSetup is fakeSetup with a record and with claude, gemini and code that keep their config.
func removeSetup(t *testing.T, onPath ...string) (*agentSetup, *bytes.Buffer) {
	t.Helper()
	s, out, _ := fakeSetup(t, onPath...)
	s.recordPath = filepath.Join(s.home, ".config", "ahto", "setup.json")
	s.cwd = filepath.Join(s.home, "project")
	s.run = func(name string, args ...string) error {
		line := strings.Join(args, " ")
		if name == "claude" && strings.HasPrefix(line, "mcp remove ahto --scope user") {
			return dropJSON(claudeJSONPath(s.home), "mcpServers")
		}
		if name == "grok" { // it keeps TOML
			_, token, _ := strings.Cut(args[len(args)-1], ": ")
			return setTOMLServer(s.tomlPath("grok"), fmt.Sprintf("url = %q\n\n[mcp_servers.ahto.headers]\nAhto-Write = %q\n", s.endpoint(), token))
		}
		srv := map[string]any{}
		if name == "code" || args[1] == "add-json" {
			if err := json.Unmarshal([]byte(args[len(args)-1]), &srv); err != nil {
				return err
			}
			delete(srv, "name")
		} else {
			srv["type"], srv["url"] = "http", s.endpoint()
			if h, ok := strings.CutPrefix(args[len(args)-1], "Ahto-Write: "); ok {
				srv["headers"] = map[string]any{"Ahto-Write": h}
			}
		}
		if name == "claude" {
			return editJSON(claudeJSONPath(s.home), "mcpServers", srv)
		}
		path, key := s.jsonAgent(map[string]string{"code": "vscode", "gemini": "gemini"}[name])
		return editJSON(path, key, srv)
	}
	return s, out
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// under is every file under dir by path; a JSON file without the layout ahto gives it.
func under(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		var v any
		if json.Unmarshal(b, &v) == nil {
			b, _ = json.Marshal(v)
		}
		rel, _ := filepath.Rel(dir, p)
		files[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// --remove brings the home folder back to what it was, signed in or not, and a dry run changes nothing.
func TestSetupRemoveTakesBackWhatSetupWrote(t *testing.T) {
	for _, signedIn := range []bool{false, true} {
		s, out := removeSetup(t, "claude", "codex", "grok", "gemini", "code")
		if signedIn {
			s.identity, s.agent = true, &identity.AgentGrants{Key: "member"}
			s.listen, s.helper = "127.0.0.1:8080", "ahto mcp-headers --listen 127.0.0.1:8080 --member"
			s.proxy = []string{"ahto", "mcp-proxy", "--url", s.url, "--member"}
		}
		on := true
		s.tap, s.tapAddr = &on, "127.0.0.1:7071"
		put(t, claudeJSONPath(s.home), `{"mcpServers":{"other":{"url":"x"}},"theme":"dark"}`)
		put(t, filepath.Join(s.home, ".claude", "settings.json"), `{"model":"m"}`)
		put(t, filepath.Join(s.home, ".claude", "skills", "mine", "SKILL.md"), "mine")
		put(t, filepath.Join(s.home, ".codex", "config.toml"), "model = \"m\"\n\n[mcp_servers.other]\nurl = \"x\"\n")
		put(t, filepath.Join(s.home, ".grok", "config.toml"), "theme = \"dark\"\n")
		put(t, filepath.Join(s.home, ".gemini", "settings.json"), `{"mcpServers":{"other":{"url":"x"}}}`)
		put(t, filepath.Join(s.home, ".cursor", "mcp.json"), `{"mcpServers":{"other":{"url":"x"}}}`)
		put(t, filepath.Join(s.configDir, "Code", "User", "mcp.json"), `{"servers":{"other":{"url":"x"}}}`)
		before := under(t, s.home)

		if err := s.setup(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		written := under(t, s.home)
		for _, a := range []string{"claude", "codex", "grok", "gemini", "cursor", "vscode"} {
			if e, err := s.entry(a, "user"); err != nil || len(e) == 0 {
				t.Fatalf("%s has no ahto server after setup: %v\n%s", a, err, out)
			}
		}
		if strings.Contains(written[".config/ahto/setup.json"], setupToken) {
			t.Error("the record holds the write token")
		}

		s.dry = true
		out.Reset()
		if err := s.remove(nil); err != nil {
			t.Fatal(err)
		}
		if got := under(t, s.home); !reflect.DeepEqual(got, written) || strings.Count(out.String(), "would") < 10 {
			t.Errorf("a dry run changed something or says too little:\n%s", out)
		}
		s.dry = false
		if err := s.remove(nil); err != nil {
			t.Fatal(err)
		}
		if got := under(t, s.home); !reflect.DeepEqual(got, before) {
			t.Errorf("signed in %v: after --remove\n%q\nwant\n%q\n%s", signedIn, got, before, out)
		}
		if _, err := os.Stat(filepath.Join(s.home, ".agents", "skills", "ahto-mcp")); err == nil {
			t.Error("an empty skill folder stays")
		}
		out.Reset()
		if err := s.remove(nil); err != nil || out.Len() > 0 {
			t.Errorf("a second --remove: %v\n%s", err, out)
		}
	}
}

// --remove --skills=false takes out the servers and nothing else; a later --remove takes the rest.
func TestSetupRemoveServersOnly(t *testing.T) {
	s, out := removeSetup(t, "claude", "codex")
	on := true
	s.tap, s.tapAddr = &on, "127.0.0.1:7071"
	before := under(t, s.home)
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	rest := func() map[string]string { // what is no agent's list of servers and not setup's record
		files := under(t, s.home)
		for p := range files {
			if !strings.Contains(p, "skills") && p != filepath.Join(".claude", "settings.json") {
				delete(files, p)
			}
		}
		return files
	}
	written := rest()
	s.noSkills = true
	if err := s.remove(nil); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"claude", "codex"} {
		if e, err := s.entry(a, "user"); err != nil || len(e) > 0 {
			t.Errorf("%s keeps its ahto server: %v, %v\n%s", a, e, err, out)
		}
	}
	if got := rest(); len(written) < 3 || !reflect.DeepEqual(got, written) {
		t.Errorf("the skills or the tap's address changed: %d files, want %d\n%s", len(got), len(written), out)
	}
	b, err := os.ReadFile(filepath.Join(s.home, ".codex", "config.toml"))
	if err != nil || !strings.Contains(string(b), s.tapAddr) {
		t.Errorf("Codex lost the tap's address: %v\n%s", err, b)
	}
	s.noSkills = false
	if err := s.remove(nil); err != nil {
		t.Fatal(err)
	}
	for p := range under(t, s.home) {
		if _, ok := before[p]; !ok && strings.Contains(p, "skills") {
			t.Errorf("%s stays after a whole --remove", p)
		}
	}
}

func TestSetupRemoveLeavesWhatWasChanged(t *testing.T) {
	s, out := removeSetup(t, "claude", "codex")
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := editJSON(claudeJSONPath(s.home), "mcpServers", map[string]any{"type": "http", "url": s.url, "headers": map[string]any{"Ahto-Write": "another"}}); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(s.home, ".claude", "skills", "ahto-mcp")
	put(t, filepath.Join(skill, "SKILL.md"), "my own words")
	put(t, filepath.Join(s.home, ".agents", "skills", "ahto-mcp", "notes.md"), "my notes")
	out.Reset()
	if err := s.remove(nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"claude: the MCP server ahto in the user scope was changed since", "codex: took out", "~/.claude/skills/ahto-mcp/SKILL.md is not as ahto setup wrote it"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output does not say %q:\n%s", want, out)
		}
	}
	got := under(t, s.home)
	if e, _ := s.entry("claude", "user"); len(e) == 0 || got[".claude/skills/ahto-mcp/SKILL.md"] != "my own words" ||
		got[".agents/skills/ahto-mcp/notes.md"] != "my notes" || got[".agents/skills/ahto-mcp/SKILL.md"] != "" {
		t.Errorf("after --remove: %v", slices.Sorted(maps.Keys(got)))
	}
}

// Without a record (v0.2.18 and older) only what has exactly setup's form goes.
func TestSetupRemoveWithoutARecord(t *testing.T) {
	http := func(u string, h map[string]any) map[string]any {
		return map[string]any{"type": "http", "url": u, "headers": h}
	}
	run := func(cmd string, args ...any) map[string]any { return map[string]any{"command": cmd, "args": args} }
	const at = "http://127.0.0.1:8088/mcp"
	for _, c := range []struct {
		name string
		e    map[string]any
		own  bool
	}{
		{"token", http(at, map[string]any{"Ahto-Write": "t"}), true},
		{"tools", http(at+"?tools=core+task", map[string]any{"Ahto-Write": "t"}), true},
		{"another header", http(at, map[string]any{"Ahto-Write": "t", "X-Mine": "1"}), false},
		{"another machine", http("https://ahto.example/mcp", nil), false},
		{"another path", http("http://127.0.0.1:8088/other", nil), false},
		{"more keys", map[string]any{"type": "http", "url": at, "timeout": 5}, false},
		{"helper", map[string]any{"type": "http", "url": at, "headersHelper": "docker exec ahto ahto mcp-headers --listen 127.0.0.1:8080 --grants tasks"}, true},
		{"helper by name", map[string]any{"type": "http", "url": at, "headersHelper": "ahto mcp-headers --listen 127.0.0.1:8088 --grants tasks"}, true},
		{"a helper of their own", map[string]any{"type": "http", "url": at, "headersHelper": "my-script"}, false},
		{"proxy", run("/Applications/An App/bin/ahto", "mcp-proxy", "--url", at, "--grants", "tasks"), true},
		{"proxy in a container", run("docker", "exec", "-i", "ahto", "ahto", "mcp-proxy", "--url", at, "--member"), true},
		{"proxy with more", run("ahto", "mcp-proxy", "--url", at, "--headers-helper", "x"), false},
		{"another program", run("node", "server.js"), false},
	} {
		if got := ownForm(c.e); got != c.own {
			t.Errorf("%s: own form %v, want %v", c.name, got, c.own)
		}
	}

	s, out := removeSetup(t)
	put(t, filepath.Join(s.home, ".cursor", "mcp.json"), `{"mcpServers":{"ahto":{"command":"ahto","args":["mcp-proxy","--url","`+at+`"]}}}`)
	put(t, filepath.Join(s.home, ".gemini", "settings.json"), `{"mcpServers":{"ahto":{"command":"mine"}}}`)
	put(t, filepath.Join(s.configDir, "Code", "User", "mcp.json"), "{ // no ahto here\n}")
	all, err := skills.All()
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(s.home, ".cursor", "skills", all[0].Name, "SKILL.md"), string(all[0].Files[0].Data))
	if err := s.remove(nil); err != nil {
		t.Fatal(err)
	}
	got := under(t, s.home)
	if got[".cursor/mcp.json"] != "{}" || got[".cursor/skills/"+all[0].Name+"/SKILL.md"] != "" || !strings.Contains(got[".gemini/settings.json"], "mine") ||
		!strings.Contains(out.String(), "gemini: the MCP server ahto is not one ahto setup wrote; left it as it is") {
		t.Errorf("after --remove: %v\n%s", got, out)
	}
}

// One agent's removal leaves the skill folder another agent with an ahto server reads too.
func TestSetupRemoveOneAgent(t *testing.T) {
	s, out := removeSetup(t, "codex", "gemini")
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(s.home, ".agents", "skills", "ahto-mcp", "SKILL.md")
	if err := s.remove([]string{"codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(skill); err != nil || !strings.Contains(out.String(), "gemini reads them too") {
		t.Errorf("the skill gemini reads: %v\n%s", err, out)
	}
	if err := s.remove([]string{"gemini"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(skill); err == nil {
		t.Error("the skill stays after the last agent that reads it")
	}
	if err := s.remove([]string{"nobody"}); err == nil {
		t.Error("an unknown agent is no error")
	}
}

func TestSetupSkillsFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("PATH", t.TempDir())
	put(t, filepath.Join(home, ".cursor", "x"), "")
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: &out, Commands: []*ucli.Command{SetupCommand()}}
		err := root.Run(t.Context(), append([]string{"ahto", "setup"}, args...))
		return out.String(), err
	}
	skill := filepath.Join(home, ".cursor", "skills", "ahto-mcp", "SKILL.md")
	if out, err := run("--identity", "off", "--agent", "cursor", "--skills=false"); err != nil || !strings.Contains(out, "cursor: added") {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if _, err := os.Stat(skill); err == nil {
		t.Error("--skills=false copied a skill")
	}
	if out, err := run("--identity", "off", "--agent", "cursor"); err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if _, err := os.Stat(skill); err != nil {
		t.Error("without --skills=false no skill was copied")
	}
	if _, err := run("--remove", "--tap"); err == nil {
		t.Error("--remove with --tap is no error")
	}
	if out, err := run("--remove", "--agent", "cursor"); err != nil || !strings.Contains(out, "cursor: took out") {
		t.Errorf("--remove: %v\n%s", err, out)
	}
	if got := under(t, home); got[".cursor/mcp.json"] != "{}" || len(got) != 2 {
		t.Errorf("after --remove: %v", got)
	}
}
