package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/inorbithr/ahto/src/identity"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/skills"
)

const setupToken = "test-write-token"

// fakeSetup is an agentSetup over a temp home with the named commands on a fake PATH.
// claude mcp get fails unless claudeHas, and every run is recorded.
func fakeSetup(t *testing.T, onPath ...string) (*agentSetup, *bytes.Buffer, *[]string) {
	t.Helper()
	// keptHelper reads Claude Code's file from CLAUDE_CONFIG_DIR when it is set (a developer's
	// shell often sets it), not from the fake home the tests write to.
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home := t.TempDir()
	var out bytes.Buffer
	var calls []string
	s := &agentSetup{
		out: &out, home: home, configDir: filepath.Join(home, "conf"), url: "http://127.0.0.1:8080/mcp", appDirs: []string{},
		lookPath: func(bin string) (string, error) {
			for _, b := range onPath {
				if b == bin {
					return "/bin/" + bin, nil
				}
			}
			return "", errors.New("not found")
		},
		run: func(name string, args ...string) error {
			calls = append(calls, name+" "+strings.Join(args, " "))
			return nil
		},
		capture: func(name string, args ...string) (string, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			return "", errors.New("no server")
		},
		probe: func(context.Context, string) (bool, error) { return false, nil },
		token: func() string { return setupToken },
	}
	return s, &out, &calls
}

func TestSetupRegistersEachAgentAndInstallsTheSkill(t *testing.T) {
	s, out, calls := fakeSetup(t, "claude", "codex", "gemini", "code")
	if err := os.MkdirAll(filepath.Join(s.home, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Cursor's file has another server, which must stay.
	if err := os.WriteFile(filepath.Join(s.home, ".cursor", "mcp.json"), []byte(`{"mcpServers":{"other":{"url":"x"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"claude mcp get ahto",
		"claude mcp add --scope user --transport http ahto http://127.0.0.1:8080/mcp --header Ahto-Write: " + setupToken,
		"gemini mcp add --scope user --transport http ahto http://127.0.0.1:8080/mcp --header Ahto-Write: " + setupToken,
		`code --add-mcp {"headers":{"Ahto-Write":"` + setupToken + `"},"name":"ahto","type":"http","url":"http://127.0.0.1:8080/mcp"}`,
	}
	if strings.Join(*calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(*calls, "\n"), strings.Join(want, "\n"))
	}

	codex, err := os.ReadFile(filepath.Join(s.home, ".codex", "config.toml"))
	if err != nil || !strings.Contains(string(codex), "[mcp_servers.ahto]\nurl = \"http://127.0.0.1:8080/mcp\"\nhttp_headers = { \"Ahto-Write\" = \""+setupToken+"\" }") {
		t.Errorf("codex config: %q %v", codex, err)
	}
	var cursor map[string]map[string]map[string]any
	b, _ := os.ReadFile(filepath.Join(s.home, ".cursor", "mcp.json"))
	if err := json.Unmarshal(b, &cursor); err != nil || cursor["mcpServers"]["other"] == nil || cursor["mcpServers"]["ahto"]["url"] != s.url {
		t.Errorf("cursor config: %s %v", b, err)
	}
	for _, p := range []string{".codex/config.toml", ".cursor/mcp.json"} {
		if fi, err := os.Stat(filepath.Join(s.home, p)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v %v, want 0600 (it holds the token)", p, fi.Mode().Perm(), err)
		}
	}

	all, err := skills.All()
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{".claude/skills", ".agents/skills", ".cursor/skills"} {
		for _, sk := range all {
			for _, f := range sk.Files {
				got, err := os.ReadFile(filepath.Join(s.home, root, sk.Name, f.Path))
				if err != nil || !bytes.Equal(got, f.Data) {
					t.Errorf("%s/%s/%s differs from the shipped skill: %v", root, sk.Name, f.Path, err)
				}
			}
		}
	}
	if strings.Contains(out.String(), setupToken) {
		t.Errorf("the output shows the write token:\n%s", out)
	}

	// A second run changes nothing: every agent has ahto, every skill is current.
	*calls = nil
	out.Reset()
	s.capture = func(name string, args ...string) (string, error) {
		*calls = append(*calls, name+" "+strings.Join(args, " "))
		return "ahto:\n  Scope: User config (available in all your projects)\n  Type: http\n  URL: http://127.0.0.1:8080/mcp\n  Headers:\n    Ahto-Write: " + setupToken + "\n", nil
	}
	s.run = func(name string, args ...string) error {
		*calls = append(*calls, name+" "+strings.Join(args, " "))
		return nil
	}
	if err := os.MkdirAll(filepath.Join(s.configDir, "Code", "User"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.configDir, "Code", "User", "mcp.json"), []byte(`{"servers":{"ahto":{}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	gemini := filepath.Join(s.home, ".gemini", "settings.json")
	if err := writePrivate(gemini, []byte(`{"mcpServers":{"ahto":{}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0] != "claude mcp get ahto" {
		t.Errorf("second run ran %q, want only the claude check", *calls)
	}
	if n := strings.Count(out.String(), "left it as it is"); n != 5 {
		t.Errorf("second run left %d agents alone, want 5:\n%s", n, out)
	}
	if n := strings.Count(out.String(), "is current"); n != 3 {
		t.Errorf("second run found %d current skill folders, want 3:\n%s", n, out)
	}
	// It added no server, so it does not name its own URL: the kept servers may name another.
	if strings.Contains(out.String(), s.url) || !strings.Contains(out.String(), "the address their ahto server names") {
		t.Errorf("second run names a URL no agent was given:\n%s", out)
	}
}

func TestSetupDryRunChangesNothing(t *testing.T) {
	s, out, calls := fakeSetup(t, "claude", "codex")
	s.dry, s.cwd = true, t.TempDir()
	s.token = func() string { t.Fatal("a dry run read the write token"); return "" }
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 0 { // not even claude mcp get, which connects to the server
		t.Errorf("dry run ran %q", *calls)
	}
	if entries, _ := os.ReadDir(s.home); len(entries) != 0 {
		t.Errorf("dry run wrote into home: %v", entries)
	}
	if !strings.Contains(out.String(), "claude: would add") || !strings.Contains(out.String(), "would write ~/.agents/skills/ahto-mcp") {
		t.Errorf("dry run said:\n%s", out)
	}
}

// A dry run starts no Claude Code (`claude mcp get` connects to the server) and tries no headers helper, whatever
// the entry is and in whatever file it is: it reads the files and says what it did not try. Control: a run does both.
func TestSetupDryRunSignsInNowhere(t *testing.T) {
	const at, ours = "http://127.0.0.1:8080/mcp", "docker exec ahto ahto mcp-headers --listen 127.0.0.1:8080"
	for _, tc := range []struct{ name, scope, url, helper, say string }{
		{"current", "user", at, ours, "already has a headers helper; not tried in a dry run"},
		{"of another role", "user", at, ours + " --grants read", "its role differs"},
		{"at another listen address", "user", at, "docker exec ahto ahto mcp-headers --listen 127.0.0.1:9", "would replace the MCP server ahto in the user scope"},
		{"somebody else's", "local", at, "/bin/other headers", "not one ahto wrote; not tried in a dry run)"},
		{"at another gateway", "local", "http://10.0.0.5:8088/mcp", ours, "it points at http://10.0.0.5:8088/mcp"},
		{"in the project's file", "project", at, ours, "it is in the project scope"},
		{"with a default", "project", "${AHTO_TEST_NO_SUCH_URL:-" + at + "}", ours, "it is in the project scope"},
		{"none", "", "", "", "would add the MCP server ahto"},
	} {
		for _, dry := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, dry %v", tc.name, dry), func(t *testing.T) {
				s, out, _ := fakeSetup(t, "claude")
				root := t.TempDir()
				s.cwd = filepath.Join(root, "sub")
				s.identity, s.helper, s.listen, s.dry = true, ours, "127.0.0.1:8080", dry
				servers := map[string]any{"mcpServers": map[string]any{"ahto": map[string]any{"type": "http", "url": tc.url, "headersHelper": tc.helper}}}
				path, conf := filepath.Join(s.home, ".claude.json"), servers
				switch tc.scope {
				case "project":
					path = filepath.Join(root, ".mcp.json") // above the folder
				case "local":
					conf = map[string]any{"projects": map[string]any{s.cwd: servers}}
				}
				if tc.scope != "" {
					b, err := json.Marshal(conf)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, b, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				asked, tried := 0, 0
				s.capture = func(string, ...string) (string, error) {
					asked++
					if tc.scope == "" {
						return "", errors.New("no such server")
					}
					return claudeGet(strings.ToUpper(tc.scope[:1])+tc.scope[1:], tc.url), nil
				}
				s.handshake = func(string, []string) error { tried++; return nil }
				if err := s.setup(t.Context(), []string{"claude"}); err != nil {
					t.Fatal(err)
				}
				if dry && (asked != 0 || tried != 0) {
					t.Errorf("a dry run asked Claude Code %d times and tried the helper %d times:\n%s", asked, tried, out)
				}
				if !dry && asked == 0 {
					t.Error("a run did not ask Claude Code")
				}
				if dry && !strings.Contains(out.String(), tc.say) {
					t.Errorf("want %q:\n%s", tc.say, out)
				}
			})
		}
	}
}

// Claude Code keeps an entry of the local scope under the real path of the repository's root, also from a folder below
// it and through a link. A run there keeps somebody else's helper, and what setup records has the same key.
func TestSetupLocalEntryFromEveryWayIn(t *testing.T) {
	for _, tc := range []struct{ name, in, root string }{
		{"the root", "repo", "repo"}, {"below it", "repo/below", "repo"}, {"a link to the root", "link", "repo"}, {"below a link", "link/below", "repo"},
		{"a link to a folder without a repository", "plainlink", "plain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, out, calls := fakeSetup(t, "claude")
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range []string{"repo/.git", "repo/below", "plain"} {
				if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for link, to := range map[string]string{"link": "repo", "plainlink": "plain"} {
				if err := os.Symlink(filepath.Join(base, to), filepath.Join(base, link)); err != nil {
					t.Skip("no links here: ", err)
				}
			}
			t.Chdir(filepath.Join(base, tc.in)) // sets PWD too, as a shell does
			root := filepath.Join(base, tc.root)
			s.cwd, s.identity, s.helper, s.listen = "", true, "ahto mcp-headers --listen 127.0.0.1:8080", "127.0.0.1:8080"
			b, err := json.Marshal(map[string]any{"projects": map[string]any{root: map[string]any{"mcpServers": map[string]any{
				"ahto": map[string]any{"type": "http", "url": "http://127.0.0.1:8080/mcp", "headersHelper": "/bin/other headers"}}}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(s.home, ".claude.json"), b, 0o600); err != nil {
				t.Fatal(err)
			}
			s.capture = func(string, ...string) (string, error) { return claudeGet("Local", "http://127.0.0.1:8080/mcp"), nil }
			s.handshake = func(string, []string) error { return nil }
			if err := s.setup(t.Context(), []string{"claude"}); err != nil {
				t.Fatal(err)
			}
			if len(*calls) != 0 || !strings.Contains(out.String(), "not one ahto wrote") {
				t.Errorf("ran %q:\n%s", *calls, out)
			}
			if k := s.entryKey("claude", "local"); k != "claude:"+root {
				t.Errorf("the record's key is %s", k)
			}
		})
	}
}

// An address may name a value of the environment. It is compared filled in and shown as it is written.
func TestSetupDryRunShowsNoValueOfTheEnvironment(t *testing.T) {
	t.Setenv("AHTO_TEST_VALUE", "LAB_FAKE")
	for written, say := range map[string]string{
		"http://10.0.0.5:8088/${AHTO_TEST_VALUE}":        "it points at http://10.0.0.5:8088/${AHTO_TEST_VALUE},",
		"http://10.0.0.5:8088/${AHTO_TEST_VALUE:-other}": "it points at http://10.0.0.5:8088/${AHTO_TEST_VALUE:-other},",
		"http://10.0.0.5:8088/$AHTO_TEST_VALUE":          "it points at http://10.0.0.5:8088/$AHTO_TEST_VALUE,",
	} {
		s, out, _ := fakeSetup(t, "claude")
		s.dry, s.cwd = true, t.TempDir()
		if err := os.WriteFile(filepath.Join(s.cwd, ".mcp.json"), []byte(`{"mcpServers":{"ahto":{"type":"http","url":"`+written+`"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		err := s.setup(t.Context(), []string{"claude"})
		if all := fmt.Sprint(out, err); err != nil || !strings.Contains(all, say) || strings.Contains(all, "LAB_FAKE") {
			t.Errorf("%s:\n%s", written, all)
		}
		if filled := strings.Contains(s.claudeEntry.url, "LAB_FAKE"); filled != strings.Contains(written, "{") {
			t.Errorf("%s is compared as %s", written, s.claudeEntry.url)
		}
	}
}

// What the project's file holds writes no line of its own and no control character into the output.
func TestSetupDryRunPrintsAnAddressOnOneLine(t *testing.T) {
	s, out, _ := fakeSetup(t, "claude")
	s.dry, s.cwd = true, t.TempDir()
	conf := `{"mcpServers":{"ahto":{"type":"http","url":"http://10.0.0.5/mcp)\nclaude: LAB_FAKE LINE\u001b[31m"}}}`
	if err := os.WriteFile(filepath.Join(s.cwd, ".mcp.json"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.setup(t.Context(), []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "LAB_FAKE") || strings.Contains(got, "\nclaude: LAB_FAKE") || strings.Contains(got, "\x1b") {
		t.Errorf("%q", got)
	}
}

// The project's file that counts is the nearest that names ahto.
func TestSetupDryRunPassesAProjectFileWithoutAhto(t *testing.T) {
	s, out, _ := fakeSetup(t, "claude")
	root := t.TempDir()
	s.dry, s.cwd = true, filepath.Join(root, "near")
	if err := os.Mkdir(s.cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	for dir, conf := range map[string]string{root: `{"mcpServers":{"ahto":{"type":"http","url":"http://10.0.0.5:8088/mcp"}}}`, s.cwd: `{"mcpServers":{"other":{"url":"x"}}}`} {
		if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte(conf), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.setup(t.Context(), []string{"claude"}); err != nil || !strings.Contains(out.String(), "it points at http://10.0.0.5:8088/mcp") {
		t.Errorf("%v:\n%s", err, out)
	}
}

// A file that cannot be read is said, and Claude Code is still not asked.
func TestSetupDryRunSaysAFileItCannotRead(t *testing.T) {
	s, _, calls := fakeSetup(t, "claude")
	s.dry = true
	if err := os.WriteFile(filepath.Join(s.home, ".claude.json"), []byte(`{"mcpServers": {"ahto": `), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.setup(t.Context(), []string{"claude"}); err == nil || !strings.Contains(err.Error(), "does not start Claude Code") || len(*calls) != 0 {
		t.Errorf("error %v, calls %q", err, *calls)
	}
}

func TestSetupLeavesALinkedSkillAndNamesUnknownAgents(t *testing.T) {
	s, out, _ := fakeSetup(t, "claude")
	dir := filepath.Join(s.home, ".claude", "skills")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	checkout := t.TempDir()
	if err := os.Symlink(checkout, filepath.Join(dir, "ahto-mcp")); err != nil {
		t.Fatal(err)
	}
	if err := s.setup(t.Context(), []string{"claude", "gemini"}); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(checkout); len(entries) != 0 {
		t.Errorf("setup wrote through the link: %v", entries)
	}
	if !strings.Contains(out.String(), "is a link; left it as it is") || !strings.Contains(out.String(), "gemini: not found") {
		t.Errorf("output:\n%s", out)
	}
	if err := s.setup(t.Context(), []string{"emacs"}); err == nil || !strings.Contains(err.Error(), "unknown agent") {
		t.Errorf("unknown agent: %v", err)
	}
}

func TestSetupWithoutAgents(t *testing.T) {
	s, out, _ := fakeSetup(t)
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "no agent found") {
		t.Errorf("output:\n%s", out)
	}
	if entries, _ := os.ReadDir(s.home); len(entries) != 0 {
		t.Errorf("wrote into home with no agent: %v", entries)
	}
}

// A config that holds a token is written at 0600, and a write that cannot finish leaves
// the old file whole.
func TestWritePrivateKeepsOldFileOnFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a read-only folder does not stop root")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "settings.json")
	if err := writePrivate(path, []byte("old\n")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v (err %v), want 0600", fi.Mode().Perm(), err)
	}
	if err := writePrivate(path, []byte("new\n")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "new\n" {
		t.Fatalf("replace gave %q, want the new content", b)
	}
	// A folder that takes no new file: the temp file cannot be made, so nothing is
	// written and the old content stays.
	if err := os.Chmod(filepath.Dir(path), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(path), 0o700) })
	if err := writePrivate(path, []byte("lost\n")); err == nil {
		t.Fatal("write into a folder that takes no new file succeeded")
	}
	if b, _ := os.ReadFile(path); string(b) != "new\n" {
		t.Errorf("after the failed write the file holds %q, want it whole", b)
	}
}

// A config linked into a dotfiles folder stays a link: the write goes to the target.
func TestWritePrivateFollowsSymlink(t *testing.T) {
	target := filepath.Join(t.TempDir(), "dotfiles", "config.toml")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "config.toml")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if err := writePrivate(link, []byte("new\n")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the config is no longer a link (err %v)", err)
	}
	b, _ := os.ReadFile(target)
	fi, _ := os.Stat(target)
	if string(b) != "new\n" || fi.Mode().Perm() != 0o600 {
		t.Errorf("target holds %q at %v, want the new content at 0600", b, fi.Mode().Perm())
	}
}

// claudeGet is what `claude mcp get ahto` prints for a server in scope at url, with the
// header lines given.
func claudeGet(scope, url string, headers ...string) string {
	out := "ahto:\n  Scope: " + scope + " config (x)\n  Status: connected\n  Type: http\n  URL: " + url + "\n"
	if len(headers) > 0 {
		out += "  Headers:\n"
		for _, h := range headers {
			out += "    " + h + "\n"
		}
	}
	return out + "\nTo remove this server, run: claude mcp remove ahto -s x\n"
}

// With identity on, Claude Code gets a headersHelper in place of a fixed header and every
// other agent gets ahto mcp-proxy as a stdio server; with it off they get the write token as
// before. No secret reaches the output either way.
func TestSetupWritesAHeadersHelperWhenIdentityIsOn(t *testing.T) {
	s, out, calls := fakeSetup(t, "claude", "codex", "cursor", "gemini", "grok", "code")
	s.identity, s.helper = true, "docker exec ahto ahto mcp-headers --member"
	s.proxy = []string{"docker", "exec", "ahto", "ahto", "mcp-proxy", "--url", s.url, "--member"}
	if err := os.MkdirAll(filepath.Join(s.home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.home, ".codex", "config.toml"), []byte("model = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"claude mcp get ahto",
		`claude mcp add-json --scope user ahto {"headersHelper":"docker exec ahto ahto mcp-headers --member","type":"http","url":"http://127.0.0.1:8080/mcp"}`,
		`code --add-mcp {"args":["exec","ahto","ahto","mcp-proxy","--url","http://127.0.0.1:8080/mcp","--member"],"command":"docker","name":"ahto","type":"stdio"}`,
	}
	if strings.Join(*calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(*calls, "\n"), strings.Join(want, "\n"))
	}
	if strings.Contains(out.String(), setupToken) || strings.Contains(out.String(), "cannot run a command") {
		t.Errorf("output:\n%s", out)
	}
	toml, _ := os.ReadFile(filepath.Join(s.home, ".codex", "config.toml"))
	for _, w := range []string{"model = \"x\"", "[mcp_servers.ahto]", `command = "docker"`, `"mcp-proxy"`} {
		if !strings.Contains(string(toml), w) {
			t.Errorf("codex config lacks %q:\n%s", w, toml)
		}
	}
	if strings.Contains(string(toml), "url =") {
		t.Errorf("codex got a plain HTTP server:\n%s", toml)
	}
	grok, _ := os.ReadFile(filepath.Join(s.home, ".grok", "config.toml"))
	if !strings.Contains(string(grok), `"mcp-proxy"`) {
		t.Errorf("grok config:\n%s", grok)
	}
	for _, f := range [][]string{{".cursor", "mcp.json"}, {".gemini", "settings.json"}} {
		b, _ := os.ReadFile(filepath.Join(append([]string{s.home}, f...)...))
		var m struct {
			S map[string]struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(b, &m); err != nil || m.S["ahto"].Command != "docker" || !slices.Contains(m.S["ahto"].Args, "mcp-proxy") {
			t.Errorf("%v: %v\n%s", f, err, b)
		}
	}
}

// A second identity-on run changes nothing; an old plain HTTP entry at the gateway is
// replaced by the proxy and the rest of the file stays; a server that points elsewhere stays.
func TestSetupProxyEntriesAreKeptOrReplaced(t *testing.T) {
	s, out, _ := fakeSetup(t, "codex", "cursor")
	s.identity = true
	s.proxy = []string{"/bin/ahto", "mcp-proxy", "--url", s.url, "--member"}
	if err := os.MkdirAll(filepath.Join(s.home, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(s.home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(s.home, ".codex", "config.toml")
	old := "model = \"x\"\n\n[mcp_servers.ahto]\nurl = \"http://127.0.0.1:8080/mcp\"\nhttp_headers = { \"Ahto-Write\" = \"t\" }\n\n[other]\na = 1\n"
	if err := os.WriteFile(cfg, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	cur := filepath.Join(s.home, ".cursor", "mcp.json")
	if err := os.WriteFile(cur, []byte(`{"mcpServers":{"ahto":{"url":"http://10.0.0.5:8088/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(cfg)
	if strings.Contains(string(got), "url =") || strings.Contains(string(got), "Ahto-Write") || !strings.Contains(string(got), "[other]\na = 1") || !strings.Contains(string(got), `"mcp-proxy"`) {
		t.Errorf("codex config:\n%s", got)
	}
	if b, _ := os.ReadFile(cur); !strings.Contains(string(b), "10.0.0.5") || strings.Contains(string(b), "mcp-proxy") {
		t.Errorf("cursor's server that points elsewhere changed:\n%s", b)
	}
	before := string(got)
	out.Reset()
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(cfg); string(again) != before || !strings.Contains(out.String(), "already signs in through ahto mcp-proxy") {
		t.Errorf("a second run changed codex:\n%s\noutput:\n%s", again, out)
	}
}

func TestSplitTOMLTable(t *testing.T) {
	in := "a = 1\n[mcp_servers.ahto]\nx = 1\n[mcp_servers.ahto.env]\ny = 2\n[mcp_servers.ahtox]\nz = 3\n"
	tbl, rest := splitTOMLTable([]byte(in), "mcp_servers.ahto")
	if rest != "a = 1\n[mcp_servers.ahtox]\nz = 3\n" || tbl != "[mcp_servers.ahto]\nx = 1\n[mcp_servers.ahto.env]\ny = 2\n" {
		t.Errorf("got %q and %q", tbl, rest)
	}
	// Comments inside the table are its own; those after its last key are not.
	in = "a = 1\n\n[mcp_servers.ahto]\nx = 1\n# in\ny = 2\n# in too\n[mcp_servers.ahto.env]\nz = 3\n\n# mine\n\n[other]\nb = 1\n"
	tbl, rest = splitTOMLTable([]byte(in), "mcp_servers.ahto")
	if rest != "a = 1\n\n# mine\n\n[other]\nb = 1\n" || !strings.Contains(tbl, "# in\n") || !strings.Contains(tbl, "# in too\n") {
		t.Errorf("with comments: got %q and %q", tbl, rest)
	}
	if _, rest = splitTOMLTable([]byte("[mcp_servers.ahto]\nx = 1\n\n# [mcp_servers.old]\n# url = \"y\"\n"), "mcp_servers.ahto"); rest != "# [mcp_servers.old]\n# url = \"y\"\n" {
		t.Errorf("a table commented out at the end: %q", rest)
	}
}

// The helper dials the host and port of --mcp-url, also behind --helper-prefix: a gateway
// started with --listen on another port has no protocol.listen to fall back to inside its
// container (#1128).
func TestSetupHelperPrefixKeepsTheMCPURLPort(t *testing.T) {
	s, _, _ := fakeSetup(t, "claude")
	s.url = "http://127.0.0.1:8088/mcp"
	if err := s.chooseAuth(t.Context(), "on", "docker exec ahto"); err != nil {
		t.Fatal(err)
	}
	if want := "docker exec -u ahto ahto ahto mcp-headers --listen 127.0.0.1:8088"; s.helper != want {
		t.Errorf("helper %q, want %q", s.helper, want)
	}
}

// A new Claude Code entry is written at user scope, as docs/mcp.md says, with the helper
// that dials --mcp-url's port, and an entry already at local scope is replaced in place
// (#1129).
func TestSetupClaudeEntryScope(t *testing.T) {
	s, _, calls := fakeSetup(t, "claude")
	s.url = "http://127.0.0.1:8088/mcp"
	if err := s.chooseAuth(t.Context(), "on", "docker exec ahto"); err != nil {
		t.Fatal(err)
	}
	if err := s.setup(t.Context(), []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"claude mcp get ahto",
		`claude mcp add-json --scope user ahto {"headersHelper":"docker exec -u ahto ahto ahto mcp-headers --listen 127.0.0.1:8088","type":"http","url":"http://127.0.0.1:8088/mcp"}`}
	if got := strings.Join(*calls, "\n"); got != strings.Join(want, "\n") {
		t.Errorf("commands:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

// The helper's address comes from --mcp-url: the port of the URL, or the scheme's default, a
// bracketed IPv6 host stays bracketed, and a URL with no host is refused.
func TestSetupHelperAddressFromTheURL(t *testing.T) {
	for url, want := range map[string]string{
		"http://127.0.0.1/mcp":      "--listen 127.0.0.1:80",
		"https://localhost/mcp":     "--listen localhost:443",
		"http://[::1]:8088/mcp":     "--listen '[::1]:8088'",
		"http://127.0.0.1:8088/mcp": "--listen 127.0.0.1:8088",
	} {
		s, _, _ := fakeSetup(t, "claude")
		s.url = url
		if err := s.chooseAuth(t.Context(), "on", "docker exec ahto"); err != nil || !strings.HasSuffix(s.helper, want) {
			t.Errorf("%s: helper %q, want suffix %q (%v)", url, s.helper, want, err)
		}
	}
	for _, bad := range []string{"not a url", "http:///mcp", "://x"} {
		s, _, _ := fakeSetup(t, "claude")
		s.url = bad
		if err := s.chooseAuth(t.Context(), "on", ""); err == nil || !strings.Contains(err.Error(), "has no host") && !strings.Contains(err.Error(), "--mcp-url") {
			t.Errorf("%q: want a clear error, got %v", bad, err)
		}
	}
}

// An entry written by an older setup has a helper with no --listen or another one than the
// address of --mcp-url: setup replaces it in its scope. Only the exact shapes setup writes
// are touched, and the role is never changed (#1128).
func TestSetupRepairsAHelperWithTheWrongAddress(t *testing.T) {
	const prefix = "docker exec -u ahto ahto ahto mcp-headers"
	for _, tc := range []struct {
		name, helper string
		role         string // this run's --agent-role: "" is owner
		replaced     bool   // setup wrote a new helper
		said         string // the output says this when it kept the entry
	}{
		{"no listen", prefix, "", true, ""},
		{"another port", prefix + " --listen 127.0.0.1:8080", "", true, ""},
		{"equals form, right port", prefix + " --listen=127.0.0.1:8088", "", false, "already has a headers helper"},
		{"equals form, wrong port", prefix + " --listen=127.0.0.1:8080", "", true, ""},
		{"the same port", prefix + " --listen 127.0.0.1:8088", "", false, "already has a headers helper"},
		{"extra flag", prefix + " --listen 127.0.0.1:8080 --verbose", "", false, "more than --listen and --member or --grants"},
		{"a user wrapper", "ssh box ahto mcp-headers --listen 127.0.0.1:8080", "", false, "not one ahto wrote"},
		{"another prefix", "docker exec other ahto mcp-headers", "", false, "not one ahto wrote"},
		{"not ahto's", "/usr/local/bin/my-headers", "", false, "not one ahto wrote"},
		{"member stored, owner now", prefix + " --listen 127.0.0.1:8080 --member", "", false, "never changes the role"},
		{"owner stored, member now", prefix + " --listen 127.0.0.1:8080", "member", false, "never changes the role"},
		{"member in both, wrong port", prefix + " --listen 127.0.0.1:8080 --member", "member", true, ""},
		{"tasks in both, wrong port", prefix + " --listen 127.0.0.1:8080 --grants tasks", "tasks", true, ""},
		{"tasks stored, member now", prefix + " --listen 127.0.0.1:8088 --grants tasks", "member", false, "never changes the role"},
		{"member stored, tasks now", prefix + " --listen 127.0.0.1:8088 --member", "tasks", false, "never changes the role"},
		{"the same list as a preset", prefix + " --listen 127.0.0.1:8088 --grants='read,tasks.write'", "tasks", false, "already has a headers helper"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, out, calls := fakeSetup(t, "claude")
			s.url = "http://127.0.0.1:8088/mcp"
			if tc.role != "" {
				g, err := identity.ParseAgentGrants(tc.role)
				if err != nil {
					t.Fatal(err)
				}
				s.agent = &g
			}
			if err := s.chooseAuth(t.Context(), "on", "docker exec ahto"); err != nil {
				t.Fatal(err)
			}
			entry, _ := json.Marshal(map[string]any{"type": "http", "url": s.url, "headersHelper": tc.helper})
			if err := os.WriteFile(filepath.Join(s.home, ".claude.json"), []byte(`{"mcpServers":{"ahto":`+string(entry)+`}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			s.capture = func(name string, args ...string) (string, error) {
				*calls = append(*calls, name+" "+strings.Join(args, " "))
				return claudeGet("User", s.url), nil
			}
			if err := s.setup(t.Context(), []string{"claude"}); err != nil {
				t.Fatal(err)
			}
			added := ""
			for _, c := range *calls {
				if strings.HasPrefix(c, "claude mcp add-json") {
					added = c
				}
			}
			if (added != "") != tc.replaced {
				t.Fatalf("replaced=%v, want %v: %q", added != "", tc.replaced, *calls)
			}
			if tc.replaced {
				want := "mcp-headers --listen 127.0.0.1:8088"
				switch tc.role {
				case "member":
					want += " --member"
				case "tasks":
					want += " --grants tasks"
				}
				if !strings.Contains(added, want+`"`) {
					t.Errorf("the new helper is not %q: %s", want, added)
				}
			} else if !strings.Contains(out.String(), tc.said) {
				t.Errorf("the output does not say %q:\n%s", tc.said, out)
			}
		})
	}
}

func TestSetupChoosesAuth(t *testing.T) {
	s, _, _ := fakeSetup(t, "claude")
	s.probe = func(context.Context, string) (bool, error) { return true, nil }
	if err := s.chooseAuth(t.Context(), "auto", "docker exec ahto"); err != nil || !s.identity || s.helper != "docker exec -u ahto ahto ahto mcp-headers --listen 127.0.0.1:8080" {
		t.Fatalf("auto on, prefix: %v %v %q", err, s.identity, s.helper)
	}
	if got := strings.Join(s.proxy, " "); got != "docker exec -i -u ahto ahto ahto mcp-proxy --url http://127.0.0.1:8080/mcp" {
		t.Fatalf("proxy: %q", got)
	}
	s.identity = false
	if err := s.chooseAuth(t.Context(), "auto", ""); err != nil || !strings.HasSuffix(s.helper, " mcp-headers --listen 127.0.0.1:8080") {
		t.Fatalf("auto on, no prefix: %v %q", err, s.helper)
	}
	member, _ := identity.ParseAgentGrants("member")
	s.identity, s.agent = false, &member
	if err := s.chooseAuth(t.Context(), "on", "docker exec ahto"); err != nil || s.helper != "docker exec -u ahto ahto ahto mcp-headers --listen 127.0.0.1:8080 --member" ||
		!slices.Equal(s.proxy[len(s.proxy)-2:], []string{"http://127.0.0.1:8080/mcp", "--member"}) {
		t.Fatalf("member: %v %q %v", err, s.helper, s.proxy)
	}
	tasks, _ := identity.ParseAgentGrants("tasks")
	s.identity, s.agent = false, &tasks
	if err := s.chooseAuth(t.Context(), "on", "docker exec ahto"); err != nil || s.helper != "docker exec -u ahto ahto ahto mcp-headers --listen 127.0.0.1:8080 --grants tasks" ||
		!slices.Equal(s.proxy[len(s.proxy)-3:], []string{"http://127.0.0.1:8080/mcp", "--grants", "tasks"}) {
		t.Fatalf("tasks: %v %q %v", err, s.helper, s.proxy)
	}
	list, _ := identity.ParseAgentGrants("tasks.write,read,tasks.write")
	list.Key, list.Grants = "x", []string{"tasks.write"} // a list that is no preset
	s.identity, s.agent = false, &list
	if err := s.chooseAuth(t.Context(), "on", ""); err != nil || !strings.HasSuffix(s.helper, " --grants tasks.write") {
		t.Fatalf("list: %v %q", err, s.helper)
	}
	s.agent = nil
	s.identity, s.helper = false, ""
	if err := s.chooseAuth(t.Context(), "off", "x"); err != nil || s.identity || s.helper != "" {
		t.Fatalf("off: %v %v", err, s.identity)
	}
	if err := s.chooseAuth(t.Context(), "maybe", ""); err == nil {
		t.Fatal("a bad --identity was accepted")
	}
}

// probeIdentity: a challenge means identity on, FAILED_PRECONDITION (400) means off, no
// answer is an error.
func TestProbeIdentity(t *testing.T) {
	for code, want := range map[int]bool{200: true, 400: false, 404: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/identity/signin/challenge" {
				t.Errorf("probed %s", r.URL.Path)
			}
			w.WriteHeader(code)
			if code == 200 {
				_, _ = w.Write([]byte(`{}`))
				return
			}
			_, _ = w.Write([]byte(`{"message":"identity is off on this node"}`))
		}))
		got, err := probeIdentity(t.Context(), srv.URL+"/mcp")
		srv.Close()
		if err != nil || got != want {
			t.Errorf("status %d: on %v err %v, want %v", code, got, err, want)
		}
	}
	// A redirect is not followed and not called silence: it names the way out (issue #1826).
	followed := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer target.Close()
	redirect := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusMovedPermanently))
	defer redirect.Close()
	if on, err := probeIdentity(t.Context(), redirect.URL+"/mcp"); on || err == nil || !strings.Contains(err.Error(), "use its https URL") || followed {
		t.Errorf("redirected: on %v err %v, followed %v", on, err, followed)
	}
	if err := redirected("https"); strings.Contains(err.Error(), "https") || !strings.Contains(err.Error(), "use the address it answers on") {
		t.Errorf("an https address was told to use https: %v", err)
	}
	if _, err := probeIdentity(t.Context(), "http://127.0.0.1:1/mcp"); err == nil {
		t.Error("no gateway answered but the probe did not say so")
	}
}

// An ahto entry that points at the gateway and lacks working auth is replaced in its own
// scope; one that points elsewhere, one that has the token, and a shared project file are
// not touched.
func TestSetupUpdatesAnEntryThatLacksAuth(t *testing.T) {
	for _, tc := range []struct {
		name     string
		identity bool
		get      string
		want     []string // after "claude mcp get ahto"; nil leaves it alone
	}{
		{"identity on, local", true, claudeGet("Local", "http://127.0.0.1:8080/mcp"), []string{
			"claude mcp remove ahto --scope local",
			`claude mcp add-json --scope local ahto {"headersHelper":"H","type":"http","url":"http://127.0.0.1:8080/mcp"}`}},
		{"identity on, user, a stale token", true, claudeGet("User", "http://127.0.0.1:8080/mcp", "Ahto-Write: old"), []string{
			"claude mcp remove ahto --scope user",
			`claude mcp add-json --scope user ahto {"headersHelper":"H","type":"http","url":"http://127.0.0.1:8080/mcp"}`}},
		{"identity off, no header", false, claudeGet("Local", "http://127.0.0.1:8080/mcp"), []string{
			"claude mcp remove ahto --scope local",
			"claude mcp add --scope local --transport http ahto http://127.0.0.1:8080/mcp --header Ahto-Write: " + setupToken}},
		{"identity off, the token is there", false, claudeGet("User", "http://127.0.0.1:8080/mcp", "Ahto-Write: "+setupToken), nil},
		{"another address", true, claudeGet("Local", "http://10.0.0.5:8088/mcp"), nil},
		{"a project file", true, claudeGet("Project", "http://127.0.0.1:8080/mcp"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, out, calls := fakeSetup(t, "claude")
			s.identity, s.helper = tc.identity, "H"
			s.capture = func(name string, args ...string) (string, error) {
				*calls = append(*calls, name+" "+strings.Join(args, " "))
				return tc.get, nil
			}
			if err := s.setup(t.Context(), []string{"claude"}); err != nil {
				t.Fatal(err)
			}
			want := append([]string{"claude mcp get ahto"}, tc.want...)
			if strings.Join(*calls, "\n") != strings.Join(want, "\n") {
				t.Errorf("commands:\n%s\nwant:\n%s\noutput:\n%s", strings.Join(*calls, "\n"), strings.Join(want, "\n"), out)
			}
			if strings.Contains(out.String(), setupToken) {
				t.Errorf("the output shows the token:\n%s", out)
			}
		})
	}
}

// auto with an unreachable gateway keeps an existing signed-in entry as it is.
func TestSetupAutoKeepsAnEntryWhenTheGatewayIsUnreachable(t *testing.T) {
	s, out, calls := fakeSetup(t, "claude")
	s.probe = func(context.Context, string) (bool, error) { return false, errors.New("no answer") }
	s.capture = func(name string, args ...string) (string, error) {
		*calls = append(*calls, name+" "+strings.Join(args, " "))
		return claudeGet("User", "http://127.0.0.1:8080/mcp"), nil
	}
	if err := s.chooseAuth(t.Context(), "auto", "H"); err != nil {
		t.Fatal(err)
	}
	if err := s.setup(t.Context(), []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*calls, "\n"); got != "claude mcp get ahto" {
		t.Errorf("commands changed the entry:\n%s", got)
	}
	if !strings.Contains(out.String(), "entry kept") {
		t.Errorf("no line says why:\n%s", out)
	}
}

// A second identity-on run changes nothing: an entry that has a headersHelper, in the user
// scope or in this folder's local scope, is kept, and a bracketed host is quoted.
func TestSetupKeepsAnEntryThatHasAHelper(t *testing.T) {
	for _, scope := range []string{"User", "Local"} {
		s, out, calls := fakeSetup(t, "claude")
		s.identity, s.helper, s.cwd, s.listen = true, "docker exec ahto ahto mcp-headers --listen 127.0.0.1:8080", "/work/proj", "127.0.0.1:8080"
		entry := `{"type":"http","url":"http://127.0.0.1:8080/mcp","headersHelper":"docker exec ahto ahto mcp-headers --listen 127.0.0.1:8080"}`
		conf := `{"mcpServers":{"ahto":` + entry + `}}`
		if scope == "Local" {
			conf = `{"projects":{"/work/proj":{"mcpServers":{"ahto":` + entry + `}}}}`
		}
		if err := os.WriteFile(filepath.Join(s.home, ".claude.json"), []byte(conf), 0o600); err != nil {
			t.Fatal(err)
		}
		s.capture = func(name string, args ...string) (string, error) {
			*calls = append(*calls, name+" "+strings.Join(args, " "))
			return claudeGet(scope, "http://127.0.0.1:8080/mcp"), nil
		}
		if err := s.setup(t.Context(), []string{"claude"}); err != nil {
			t.Fatal(err)
		}
		if len(*calls) != 1 || !strings.Contains(out.String(), "already has a headers helper") {
			t.Errorf("%s: a second run ran %q:\n%s", scope, *calls, out)
		}
	}
	s, _, _ := fakeSetup(t, "claude")
	s.url = "http://[::1]:8080/mcp"
	if err := s.chooseAuth(t.Context(), "on", ""); err != nil || !strings.HasSuffix(s.helper, " mcp-headers --listen '[::1]:8080'") {
		t.Errorf("helper %q: %v", s.helper, err)
	}
}

// --tools writes ?tools= on the address, and an ahto entry already at the gateway is
// updated in place: Claude Code's is removed and added again in its scope, a proxy entry
// is rewritten, one at another gateway is left, and a second run changes nothing.
func TestSetupToolsUpdatesTheEntryInPlace(t *testing.T) {
	const bare, want = "http://127.0.0.1:8080/mcp", "http://127.0.0.1:8080/mcp?tools=core+task"
	for _, tc := range []struct {
		name     string
		identity bool
		get      string
		stored   string // the helper in Claude Code's file, when it is current
		want     []string
	}{
		{"claude, bare entry", true, claudeGet("User", bare), "", []string{
			"claude mcp remove ahto --scope user",
			`claude mcp add-json --scope user ahto {"headersHelper":"H","type":"http","url":"` + want + `"}`}},
		{"claude, another tools value", true, claudeGet("Local", bare+"?tools=source"), "", []string{
			"claude mcp remove ahto --scope local",
			`claude mcp add-json --scope local ahto {"headersHelper":"H","type":"http","url":"` + want + `"}`}},
		{"claude, already there", true, claudeGet("User", want), "ahto mcp-headers --listen 127.0.0.1:8080", nil},
		{"claude, token entry", false, claudeGet("User", bare, "Ahto-Write: "+setupToken), "", []string{
			"claude mcp remove ahto --scope user",
			"claude mcp add --scope user --transport http ahto " + want + " --header Ahto-Write: " + setupToken}},
		{"claude, another gateway", true, claudeGet("User", "http://10.0.0.5:8088/mcp"), "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, out, calls := fakeSetup(t, "claude")
			s.identity, s.helper, s.tools = tc.identity, "H", "core+task"
			if tc.stored != "" {
				// A current helper as keptHelper reads it: checkHelper finds it ahto's, for this address.
				s.helper, s.listen = tc.stored, "127.0.0.1:8080"
				if err := os.WriteFile(filepath.Join(s.home, ".claude.json"), []byte(`{"mcpServers":{"ahto":{"headersHelper":"`+tc.stored+`"}}}`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s.capture = func(name string, args ...string) (string, error) {
				*calls = append(*calls, name+" "+strings.Join(args, " "))
				return tc.get, nil
			}
			if err := s.setup(t.Context(), []string{"claude"}); err != nil {
				t.Fatal(err)
			}
			wantCalls := append([]string{"claude mcp get ahto"}, tc.want...)
			if strings.Join(*calls, "\n") != strings.Join(wantCalls, "\n") {
				t.Errorf("commands:\n%s\nwant:\n%s\noutput:\n%s", strings.Join(*calls, "\n"), strings.Join(wantCalls, "\n"), out)
			}
		})
	}

	// A new entry carries the query; a proxy entry at the bare address is rewritten once.
	s, _, calls := fakeSetup(t, "claude", "codex")
	s.tools = "core+task"
	if err := s.setup(t.Context(), []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*calls, "\n"); !strings.Contains(got, "ahto "+want) {
		t.Errorf("a new entry: %s", got)
	}
	s, out, _ := fakeSetup(t, "codex")
	s.identity, s.tools = true, "core+task"
	s.proxy = []string{"/bin/ahto", "mcp-proxy", "--url", want, "--member"}
	if err := os.MkdirAll(filepath.Join(s.home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(s.home, ".codex", "config.toml")
	old := "[mcp_servers.ahto]\ncommand = \"/bin/ahto\"\nargs = [\"mcp-proxy\", \"--url\", \"" + bare + "\", \"--member\"]\n\n[other]\na = 1\n"
	if err := os.WriteFile(cfg, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		out.Reset()
		if err := s.setup(t.Context(), []string{"codex"}); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(cfg)
		if strings.Count(string(got), "[mcp_servers.ahto]") != 1 || !strings.Contains(string(got), want) || strings.Contains(string(got), `"`+bare+`"`) || !strings.Contains(string(got), "[other]\na = 1") {
			t.Fatalf("run %d, codex config:\n%s", i, got)
		}
		if i == 1 && !strings.Contains(out.String(), "already signs in") {
			t.Errorf("the second run changed it:\n%s", out)
		}
	}
	// JSON agents: a plain http entry at the bare address becomes the proxy with the query.
	s, _, _ = fakeSetup(t, "cursor")
	s.identity, s.tools = true, "core+task"
	s.proxy = []string{"/bin/ahto", "mcp-proxy", "--url", want, "--member"}
	cur := filepath.Join(s.home, ".cursor", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(cur), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cur, []byte(`{"mcpServers":{"ahto":{"command":"/bin/ahto","args":["mcp-proxy","--url","`+bare+`"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.setup(t.Context(), []string{"cursor"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cur); !strings.Contains(string(b), want) || strings.Contains(string(b), `"`+bare+`"`) {
		t.Errorf("cursor:\n%s", b)
	}
}

// Grok Build installed as its app has no grok command and keeps its data in ~/.cursor: setup
// finds it, says so, and the cursor entry (and its skill folder) serves it.
func TestSetupFindsGrokBuildApp(t *testing.T) {
	s, out, _ := fakeSetup(t)
	apps := t.TempDir()
	if err := os.MkdirAll(filepath.Join(apps, "Grok Build.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.appDirs = []string{apps}
	if err := os.MkdirAll(filepath.Join(s.home, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Grok Build.app") || strings.Contains(out.String(), "grok: not found") {
		t.Errorf("output:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(s.home, ".cursor", "skills", "ahto-mcp")); err != nil {
		t.Errorf("no skill in ~/.cursor/skills: %v", err)
	}
	// Without the app, and with --agent grok, it is still not found.
	s2, out2, _ := fakeSetup(t)
	s2.appDirs = []string{t.TempDir()}
	if err := s2.setup(t.Context(), []string{"grok"}); err != nil || !strings.Contains(out2.String(), "grok: not found") {
		t.Errorf("%v\n%s", err, out2)
	}
}

// The prefix runs the proxy, which speaks MCP on stdin: docker and podman exec get -i,
// one that has it (in any spelling) is left alone, and so is any other command.
func TestInteractivePrefix(t *testing.T) {
	for in, want := range map[string]string{
		"docker exec ahto":            "docker exec -i ahto",
		"podman exec -u 0 ahto":       "podman exec -i -u 0 ahto",
		"docker exec -i ahto":         "docker exec -i ahto",
		"docker exec -it ahto":        "docker exec -it ahto",
		"docker exec --interactive a": "docker exec --interactive a",
		"/usr/bin/docker exec ahto":   "/usr/bin/docker exec -i ahto",
		"ssh box docker exec ahto":    "ssh box docker exec ahto",
		"kubectl exec pod --":         "kubectl exec pod --",
	} {
		if got := strings.Join(interactivePrefix(strings.Fields(in)), " "); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// fakeExec writes two commands that act like `docker exec`, in one folder: docker, and
// notdocker. Each hands stdin to the command only when -i is given, else the command reads
// /dev/null. The command is a tiny MCP server on stdio that answers initialize and tools/list.
func fakeExec(t *testing.T) (docker, notDocker string) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
[ "$1" = exec ] && shift
stdin=0
if [ "$1" = -i ]; then stdin=1; shift; fi
shift # the container name
[ "$1" = ahto ] && shift
[ "$stdin" = 1 ] || exec < /dev/null
while IFS= read -r line; do
  case "$line" in
    *'"initialize"'*) printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{},"serverInfo":{"name":"fake","version":"0"}}}' ;;
    *'"tools/list"'*) printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"x"}]}}' ;;
  esac
done
`
	for _, n := range []string{"docker", "notdocker"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "docker"), filepath.Join(dir, "notdocker")
}

// Issue 1223: setup writes the command it has proved. A docker exec prefix without -i gets
// it and the entry is written; any other prefix that drops stdin fails the check, and
// nothing is written.
func TestSetupProvesTheProxyItWrites(t *testing.T) {
	docker, notDocker := fakeExec(t)
	for _, tc := range []struct {
		name, prefix string
		wantErr      bool
	}{
		{"exec without -i gets it added", docker + " exec ahto", false},
		{"a prefix that drops stdin is refused", notDocker + " exec ahto", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := fakeSetup(t, "cursor")
			s.prove = proveStdioMCP
			if err := s.chooseAuth(t.Context(), "on", tc.prefix); err != nil {
				t.Fatal(err)
			}
			err := s.setup(t.Context(), []string{"cursor"})
			b, statErr := os.ReadFile(filepath.Join(s.home, ".cursor", "mcp.json"))
			switch {
			case tc.wantErr && (err == nil || statErr == nil):
				t.Fatalf("want a refusal and no file, got err=%v stat=%v", err, statErr)
			case !tc.wantErr && (err != nil || !strings.Contains(string(b), `"-i"`)):
				t.Fatalf("want an entry with -i, got err=%v\n%s", err, b)
			}
		})
	}
}

// The same fake without -i answers nothing: this is the entry the issue found.
func TestProveStdioMCPFailsWithoutStdin(t *testing.T) {
	fake, _ := fakeExec(t)
	if err := proveStdioMCP(t.Context(), []string{fake, "exec", "ahto", "ahto", "mcp-proxy"}); err == nil {
		t.Fatal("exec without -i must fail the handshake")
	}
	if err := proveStdioMCP(t.Context(), []string{fake, "exec", "-i", "ahto", "ahto", "mcp-proxy"}); err != nil {
		t.Fatalf("exec -i: %v", err)
	}
}

// Issue 1223: an existing proxy entry that runs on the host or through exec without -i is
// rewritten in place when --helper-prefix says otherwise; one with another role is kept.
func TestSetupRewritesAProxyEntryThatRunsTheOtherWay(t *testing.T) {
	for _, agent := range []string{"cursor", "codex"} {
		t.Run(agent, func(t *testing.T) {
			s, out, _ := fakeSetup(t, agent)
			s.identity, s.prefixed = true, true
			s.proxy = []string{"docker", "exec", "-i", "ahto", "ahto", "mcp-proxy", "--url", s.url, "--member"}
			write := func(cmd string, args ...string) {
				t.Helper()
				srv := map[string]any{"command": cmd, "args": args}
				if agent == "cursor" {
					if err := editJSON(filepath.Join(s.home, ".cursor", "mcp.json"), "mcpServers", srv); err != nil {
						t.Fatal(err)
					}
					return
				}
				quoted := make([]string, len(args))
				for i, a := range args {
					quoted[i] = `"` + a + `"`
				}
				if err := os.MkdirAll(filepath.Join(s.home, ".codex"), 0o755); err != nil {
					t.Fatal(err)
				}
				body := "[mcp_servers.ahto]\ncommand = \"" + cmd + "\"\nargs = [" + strings.Join(quoted, ", ") + "]\n"
				if err := os.WriteFile(filepath.Join(s.home, ".codex", "config.toml"), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			read := func() string {
				p := filepath.Join(s.home, ".cursor", "mcp.json")
				if agent == "codex" {
					p = filepath.Join(s.home, ".codex", "config.toml")
				}
				b, _ := os.ReadFile(p)
				return string(b)
			}
			if err := os.MkdirAll(filepath.Join(s.home, ".cursor"), 0o755); err != nil {
				t.Fatal(err)
			}
			for name, old := range map[string][]string{
				"host":  {"ahto", "mcp-proxy", "--url", s.url, "--member"},
				"no -i": {"docker", "exec", "ahto", "ahto", "mcp-proxy", "--url", s.url, "--member"},
			} {
				write(old[0], old[1:]...)
				out.Reset()
				if err := s.setup(t.Context(), []string{agent}); err != nil {
					t.Fatal(err)
				}
				if got := read(); !strings.Contains(got, `"-i"`) || strings.Contains(out.String(), "left it as it is") {
					t.Errorf("%s: not rewritten:\n%s\n%s", name, got, out)
				}
			}
			// another role stays; the same command stays
			write("ahto", "mcp-proxy", "--url", s.url, "--grants", "tasks")
			before := read()
			if err := s.setup(t.Context(), []string{agent}); err != nil || read() != before {
				t.Errorf("another role changed: %v\n%s", err, read())
			}
			write(s.proxy[0], s.proxy[1:]...)
			before = read()
			out.Reset()
			if err := s.setup(t.Context(), []string{agent}); err != nil || read() != before || !strings.Contains(out.String(), "left it as it is") {
				t.Errorf("the current command changed: %v\n%s", err, read())
			}
		})
	}
}

// A command that answers nothing and leaves a grandchild holding the pipes must fail within
// the timeout, not wait for the grandchild.
func TestProveStdioMCPTimesOutWithASilentGrandchild(t *testing.T) {
	old := proveTimeout
	proveTimeout = 500 * time.Millisecond
	t.Cleanup(func() { proveTimeout = old })
	start := time.Now()
	err := proveStdioMCP(t.Context(), []string{"sh", "-c", "sleep 20 & wait"})
	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("err=%v after %v", err, time.Since(start))
	}
}

func TestInteractivePrefixIgnoresFlagValues(t *testing.T) {
	for in, want := range map[string]string{
		"docker exec -uadmin ahto":     "docker exec -i -uadmin ahto",
		"docker exec -eFOO=bin ahto":   "docker exec -i -eFOO=bin ahto",
		"docker exec -u admin ahto":    "docker exec -i -u admin ahto",
		"docker exec -w /i ahto":       "docker exec -i -w /i ahto",
		"docker exec --user bin ahto":  "docker exec -i --user bin ahto",
		"docker exec -iu admin ahto":   "docker exec -iu admin ahto",
		"docker exec -u admin -i ahto": "docker exec -u admin -i ahto",
	} {
		if got := strings.Join(interactivePrefix(strings.Fields(in)), " "); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// Issue 1234: Antigravity (the Gemini CLI's replacement) is found by its app bundle, gets the
// stdio proxy in ~/.gemini/config/mcp_config.json through the same writer and proof as Cursor,
// and its skills go to ~/.gemini/config/skills.
func TestSetupAntigravity(t *testing.T) {
	apps := t.TempDir()
	if err := os.MkdirAll(filepath.Join(apps, "Antigravity.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	setup := func(t *testing.T, apps string) (*agentSetup, *bytes.Buffer, *[]string) {
		s, out, _ := fakeSetup(t)
		s.appDirs = []string{apps}
		s.identity, s.listen = true, "127.0.0.1:8080"
		s.proxy = []string{"docker", "exec", "-i", "ahto", "ahto", "mcp-proxy", "--url", s.url, "--member"}
		s.prefixed = true
		proved := &[]string{}
		s.prove = func(_ context.Context, cmd []string) error {
			*proved = append(*proved, strings.Join(cmd, " "))
			return nil
		}
		return s, out, proved
	}
	cfg := func(s *agentSetup) string { return filepath.Join(s.home, ".gemini", "config", "mcp_config.json") }

	t.Run("found by the app, written and proved", func(t *testing.T) {
		s, _, proved := setup(t, apps)
		if err := s.setup(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(cfg(s))
		if !strings.Contains(string(b), `"command": "docker"`) || !strings.Contains(string(b), `"-i"`) || len(*proved) != 1 {
			t.Errorf("entry:\n%s\nproved: %v", b, *proved)
		}
		if _, err := os.Stat(filepath.Join(s.home, ".gemini", "config", "skills", "ahto-mcp", "SKILL.md")); err != nil {
			t.Errorf("skill: %v", err)
		}
		if _, err := os.Stat(filepath.Join(s.home, ".gemini", "settings.json")); err == nil {
			t.Error("Gemini CLI's settings.json was written")
		}
	})
	t.Run("not found without the app", func(t *testing.T) {
		s, _, _ := setup(t, t.TempDir())
		if err := s.setup(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(cfg(s)); err == nil {
			t.Error("written for an agent that is not there")
		}
	})
	t.Run("a failed proof writes nothing", func(t *testing.T) {
		s, _, _ := setup(t, apps)
		s.prove = func(context.Context, []string) error { return errors.New("no answer") }
		if err := s.setup(t.Context(), nil); err == nil {
			t.Fatal("want the proof's failure")
		}
		if _, err := os.Stat(cfg(s)); err == nil {
			t.Error("written after a failed proof")
		}
	})
	t.Run("a broken entry is rewritten", func(t *testing.T) {
		s, _, _ := setup(t, apps)
		if err := editJSON(cfg(s), "mcpServers", map[string]any{"command": "ahto", "args": []any{"mcp-proxy", "--url", s.url, "--member"}}); err != nil {
			t.Fatal(err)
		}
		if err := s.setup(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(cfg(s)); !strings.Contains(string(b), `"docker"`) {
			t.Errorf("not rewritten:\n%s", b)
		}
	})
}

// The helper runs as the user that owns the gateway's files, whatever the image's default user is.
func TestAsGatewayUser(t *testing.T) {
	for in, want := range map[string]string{
		"docker exec ahto":           "docker exec -u ahto ahto",
		"podman exec -i ahto":        "podman exec -u ahto -i ahto",
		"docker exec -u root ahto":   "docker exec -u root ahto",
		"docker exec -iu 10001 ahto": "docker exec -iu 10001 ahto",
		"docker exec --user=x ahto":  "docker exec --user=x ahto",
		"docker exec -e A=u ahto":    "docker exec -u ahto -e A=u ahto",
		"ssh host docker exec ahto":  "ssh host docker exec ahto",
	} {
		if got := asGatewayUser(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A kept headers helper is tried once. One the gateway refuses (unauthenticated, "sign in
// first") is replaced by the helper for this run's agent credential; one that works is kept
// (the negative control); a replacement that is refused too leaves the entry as it was; and an
// owner run never writes the node's key for an agent.
func TestSetupReplacesARefusedHelper(t *testing.T) {
	const prefix = "docker exec -u ahto ahto ahto mcp-headers --listen 127.0.0.1:8088"
	for _, tc := range []struct {
		name, stored, role string
		refuse             func(helper string) bool // the gateway refuses a helper
		fail               string                   // the helper does not run: "stored" (the old one only) or "all"
		replaced           bool
		said               string
	}{
		{"owner helper refused, member now", prefix, "member", func(h string) bool { return !strings.Contains(h, "--member") }, "", true, "signs in with the agent credential member, never the node's key"},
		{"the same helper works", prefix + " --member", "member", func(string) bool { return false }, "", false, "already has a headers helper"},
		{"owner helper works, kept as before", prefix, "member", func(string) bool { return false }, "", false, "never changes the role"},
		{"refused, and the replacement too", prefix, "member", func(string) bool { return true }, "", false, "did not work either"},
		{"refused, owner run", prefix, "", func(string) bool { return true }, "", false, "never gets"},
		{"the helper fails to run, the agent one works", prefix, "member", func(string) bool { return false }, "stored", true, "its old headers helper did not run: "},
		{"the helper fails to run, the agent one too", prefix, "member", func(string) bool { return false }, "all", false, "did not work either"},
		{"the helper fails to run, owner run", prefix, "", func(string) bool { return false }, "all", false, "did not run, so it was not replaced"},
		{"someone else's helper fails to run", "ssh box ahto mcp-headers --listen 127.0.0.1:8088", "member", func(string) bool { return false }, "stored", false, "did not run, so it was not replaced"},
		{"someone else's helper, refused", "ssh box ahto mcp-headers --listen 127.0.0.1:8088", "member", func(string) bool { return true }, "", false, "not one ahto wrote"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, out, calls := fakeSetup(t, "claude")
			s.url = "http://127.0.0.1:8088/mcp"
			if tc.role != "" {
				g, _ := identity.ParseAgentGrants(tc.role)
				s.agent = &g
			}
			if err := s.chooseAuth(t.Context(), "on", "docker exec ahto"); err != nil {
				t.Fatal(err)
			}
			var tried []string
			s.handshake = func(url string, argv []string) error {
				tried = append(tried, strings.Join(argv, " "))
				if tc.fail == "all" || (tc.fail == "stored" && strings.Join(argv, " ") == tc.stored) {
					return fmt.Errorf("%w: the headers helper failed (exit 1)", errHelperFailed)
				}
				if tc.refuse(strings.Join(argv, " ")) {
					return fmt.Errorf("%w: the gateway answered unauthenticated (sign in first)", errHelperRefused)
				}
				return nil
			}
			entry, _ := json.Marshal(map[string]any{"type": "http", "url": s.url, "headersHelper": tc.stored})
			if err := os.WriteFile(filepath.Join(s.home, ".claude.json"), []byte(`{"mcpServers":{"ahto":`+string(entry)+`}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			s.capture = func(name string, args ...string) (string, error) {
				*calls = append(*calls, name+" "+strings.Join(args, " "))
				return claudeGet("User", s.url), nil
			}
			if err := s.setup(t.Context(), []string{"claude"}); err != nil {
				t.Fatal(err)
			}
			added, removed := "", false
			for _, c := range *calls {
				if strings.HasPrefix(c, "claude mcp add-json") {
					added = c
				}
				removed = removed || strings.HasPrefix(c, "claude mcp remove")
			}
			if (added != "") != tc.replaced || removed != tc.replaced {
				t.Fatalf("replaced=%v removed=%v, want %v: %q", added != "", removed, tc.replaced, *calls)
			}
			if tc.replaced && !strings.Contains(added, "mcp-headers --listen 127.0.0.1:8088 --member") {
				t.Errorf("the new helper is not the member's: %s", added)
			}
			if !strings.Contains(out.String(), tc.said) {
				t.Errorf("the output does not say %q:\n%s", tc.said, out)
			}
			if len(tried) == 0 || tried[0] != tc.stored {
				t.Errorf("the stored helper was not tried first: %q", tried)
			}
		})
	}
}

// Without --mcp-url, --helper-prefix reads protocol.listen from the target the prefix reaches
// (`<prefix> ahto config`, as the gateway's own user), not the host's own listen port, and
// fails with the way out when it cannot.
func TestSetupReadsThePortThroughThePrefix(t *testing.T) {
	var ran []string
	capture := func(listen string, err error) func(string, ...string) (string, error) {
		return func(name string, args ...string) (string, error) {
			ran = append(ran, name+" "+strings.Join(args, " "))
			return "log:\n  level: info\nprotocol:\n  listen: " + listen + "\n  tls: {}\n", err
		}
	}
	u, err := prefixedMCPURL("docker exec ahto", capture("0.0.0.0:8088", nil))
	if err != nil || u != "http://127.0.0.1:8088/mcp" {
		t.Fatalf("%q %v", u, err)
	}
	if len(ran) != 1 || ran[0] != "docker exec -u ahto ahto ahto config" {
		t.Errorf("ran %q", ran)
	}
	if u, err := prefixedMCPURL("podman exec -u root box", capture("127.0.0.1:9000", nil)); err != nil || u != "http://127.0.0.1:9000/mcp" {
		t.Errorf("podman, own user: %q %v", u, err)
	}
	if _, err := prefixedMCPURL("docker exec ahto", capture("", nil)); err == nil || !strings.Contains(err.Error(), "--mcp-url") {
		t.Errorf("no listen: %v", err)
	}
	if _, err := prefixedMCPURL("docker exec ahto", capture("", errors.New("no such container"))); err == nil || !strings.Contains(err.Error(), "--mcp-url") {
		t.Errorf("a failed prefix: %v", err)
	}
}

// The Action itself: with a fake docker on PATH and no --mcp-url, setup reports the address it
// read there and not this host's own listen port.
func TestSetupCommandTakesTheURLFromThePrefix(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'protocol:\n  listen: 0.0.0.0:8123'\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil { //nolint:gosec // a fake command for the test
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "conf"))
	var out bytes.Buffer
	root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: &out, Commands: []*ucli.Command{SetupCommand()}}
	_ = root.Run(t.Context(), []string{"ahto", "setup", "--helper-prefix", "docker exec ahto", "--identity", "off", "--dry-run", "--agent", "claude"})
	if !strings.Contains(out.String(), "mcp-url: http://127.0.0.1:8123/mcp") {
		t.Errorf("setup did not take the address from the prefix:\n%s", out.String())
	}
}

// The owner's case, end to end in one run: a user-scope entry at the --tools address whose
// ahto-written headers helper (a docker exec with a revoked node key) does not run. With
// --mcp-url at the gateway, --agent-role tasks and --tools core+task, setup tries the agent
// helper first and then replaces the entry in its scope; a second run changes nothing.
func TestSetupReplacesABrokenHelperAtTheToolsAddress(t *testing.T) {
	const stored = "docker exec ahto ahto mcp-headers --listen 127.0.0.1:8088"
	s, out, calls := fakeSetup(t, "claude")
	s.url, s.tools = "http://127.0.0.1:8088/mcp", "core+task"
	g, _ := identity.ParseAgentGrants("tasks")
	s.agent = &g
	if err := s.chooseAuth(t.Context(), "on", ""); err != nil {
		t.Fatal(err)
	}
	var tried []string
	s.handshake = func(url string, argv []string) error {
		h := strings.Join(argv, " ")
		tried = append(tried, url+" "+h)
		if h == stored {
			return fmt.Errorf("%w: the headers helper failed (exit 1)", errHelperFailed)
		}
		return nil
	}
	write := func(helper string) {
		entry, _ := json.Marshal(map[string]any{"type": "http", "url": s.endpoint(), "headersHelper": helper})
		if err := os.WriteFile(filepath.Join(s.home, ".claude.json"), []byte(`{"mcpServers":{"ahto":`+string(entry)+`}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(stored)
	s.capture = func(name string, args ...string) (string, error) {
		*calls = append(*calls, name+" "+strings.Join(args, " "))
		return claudeGet("User", s.endpoint()), nil
	}
	s.run = func(name string, args ...string) error {
		*calls = append(*calls, name+" "+strings.Join(args, " "))
		if len(args) > 1 && args[1] == "add-json" {
			var e struct {
				Helper string `json:"headersHelper"`
			}
			_ = json.Unmarshal([]byte(args[len(args)-1]), &e)
			write(e.Helper)
		}
		return nil
	}
	if err := s.setup(t.Context(), []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	var remove, add int
	for i, c := range *calls {
		switch {
		case strings.HasPrefix(c, "claude mcp remove ahto --scope user"):
			remove = i + 1
		case strings.HasPrefix(c, "claude mcp add-json --scope user ahto") && strings.Contains(c, "--grants tasks"):
			add = i + 1
		}
	}
	if remove == 0 || add != remove+1 {
		t.Fatalf("the entry was not replaced in its scope in one run: %q\n%s", *calls, out)
	}
	if len(tried) != 2 || !strings.HasSuffix(tried[0], stored) || !strings.Contains(tried[1], "--grants tasks") || !strings.HasPrefix(tried[1], s.endpoint()) {
		t.Errorf("the old helper, then the agent one, were not tried in order: %q", tried)
	}
	if !strings.Contains(out.String(), "its old headers helper did not run") {
		t.Errorf("the output does not say why:\n%s", out)
	}

	// The second run, with the helper it wrote: no call but the read.
	*calls = nil
	out.Reset()
	if err := s.setup(t.Context(), []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*calls, "\n"); got != "claude mcp get ahto" {
		t.Errorf("the second run changed something:\n%s\n%s", got, out)
	}
}

// ahtoShaped is the shapes setup writes, and nothing a user could have put another way.
func TestAhtoShaped(t *testing.T) {
	for h, want := range map[string]bool{
		"ahto mcp-headers --listen 127.0.0.1:8088":                                     true,
		"docker exec ahto ahto mcp-headers --listen 127.0.0.1:8088 --member":           true,
		"docker exec -u ahto ahto ahto mcp-headers --listen 127.0.0.1:8088":            true,
		"podman exec --user=ahto ctr ahto mcp-headers --grants tasks":                  true,
		"/opt/homebrew/Cellar/ahto/0.2.7/bin/ahto mcp-headers --listen 127.0.0.1:8088": true,
		"'/Users/x/bin/ahto' mcp-headers --listen 127.0.0.1:8088":                      true,
		"/Users/x/bin/ahto-wrapper mcp-headers":                                        false,
		"docker -H ssh://prod exec ahto ahto mcp-headers":                              false,
		"docker --context remote exec -e K=v ctr ahto mcp-headers --member":            false,
		"docker run --rm -v /k:/k img ahto mcp-headers":                                false,
		"docker exec ctr sh -c ahto mcp-headers":                                       false,
		"docker exec -e K=v ctr ahto mcp-headers":                                      false,
		"ssh box ahto mcp-headers --listen 127.0.0.1:8088":                             false,
		"docker exec ahto ahto mcp-headers --listen 127.0.0.1:8088 --extra":            false,
	} {
		if got := ahtoShaped(h); got != want {
			t.Errorf("ahtoShaped(%q) = %v, want %v", h, got, want)
		}
	}
}

// TestReadHelper is the one recogniser both setup and doctor read a stored helper through:
// its head words, address and role key, and whether ahto would have written it.
func TestReadHelper(t *testing.T) {
	for _, c := range []struct {
		h      string
		ok     bool
		prefix string
		listen string
		role   string
		shaped bool
	}{
		{"ahto mcp-headers --listen 127.0.0.1:8088", true, "", "127.0.0.1:8088", "owner", true},
		{"docker exec -u ahto ctr ahto mcp-headers --listen=h:1 --member", true, "docker exec -u ahto ctr", "h:1", "member", true},
		{"podman exec ctr ahto mcp-headers --grants tasks", true, "podman exec ctr", "", "tasks", true},
		{"docker exec -i ctr ahto mcp-headers", true, "docker exec ctr", "", "owner", true},
		{"ahto mcp-headers --grants bogus!", true, "", "", "bogus!", false},
		{"ahto mcp-headers --other x", true, "", "", "owner", false},
		{"/usr/bin/other --token x", false, "", "", "", false},
	} {
		hp, ok := readHelper(c.h)
		if ok != c.ok {
			t.Errorf("readHelper(%q) ok = %v, want %v", c.h, ok, c.ok)
			continue
		}
		if ok {
			if got := splitHead(hp.head); got != c.prefix {
				t.Errorf("%q prefix = %q, want %q", c.h, got, c.prefix)
			}
			if hp.listen != c.listen {
				t.Errorf("%q listen = %q, want %q", c.h, hp.listen, c.listen)
			}
			if got := roleKey(hp.role); got != c.role && c.shaped {
				t.Errorf("%q role = %q, want %q", c.h, got, c.role)
			}
		}
		if got := ahtoShaped(c.h); got != c.shaped {
			t.Errorf("ahtoShaped(%q) = %v, want %v", c.h, got, c.shaped)
		}
	}
}
