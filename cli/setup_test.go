package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/skills"
)

const setupToken = "test-write-token"

// fakeSetup is an agentSetup over a temp home with the named commands on a fake PATH.
// claude mcp get fails unless claudeHas, and every run is recorded.
func fakeSetup(t *testing.T, onPath ...string) (*agentSetup, *bytes.Buffer, *[]string) {
	t.Helper()
	home := t.TempDir()
	var out bytes.Buffer
	var calls []string
	s := &agentSetup{
		out: &out, home: home, configDir: filepath.Join(home, "conf"), url: "http://127.0.0.1:8080/mcp",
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
			if name == "claude" && args[1] == "get" {
				return errors.New("no server")
			}
			return nil
		},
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
	s.dry = true
	s.token = func() string { t.Fatal("a dry run read the write token"); return "" }
	if err := s.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 { // only claude mcp get
		t.Errorf("dry run ran %q", *calls)
	}
	if entries, _ := os.ReadDir(s.home); len(entries) != 0 {
		t.Errorf("dry run wrote into home: %v", entries)
	}
	if !strings.Contains(out.String(), "claude: would add") || !strings.Contains(out.String(), "would write ~/.agents/skills/ahto-mcp") {
		t.Errorf("dry run said:\n%s", out)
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
