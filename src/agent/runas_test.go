//go:build unix

package agent

import (
	"context"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/runas"
)

// TestLookupRunUserRefusals proves run_as refuses the choices that are no separation: root,
// the gateway's own user, and a user that does not exist.
func TestLookupRunUserRefusals(t *testing.T) {
	for _, spec := range []string{"root", "0", strconv.Itoa(os.Geteuid()), "no-such-user-ahto", "no such"} {
		if _, err := lookupRunUser(spec); err == nil {
			t.Errorf("run_as %q was accepted", spec)
		}
	}
}

// TestCheckRunUser proves the refusals one by one on made-up accounts: uid 0, gid 0 (a
// user in root's group), the gateway's own uid, the gateway's own gid, and a home that is
// relative or not clean. The good one passes.
func TestCheckRunUser(t *testing.T) {
	const euid, egid = 10001, 10001
	u := func(uid, gid, home string) *user.User {
		return &user.User{Username: "agent", Uid: uid, Gid: gid, HomeDir: home}
	}
	for name, c := range map[string]*user.User{
		"uid 0":        u("0", "10002", "/data/agent"),
		"gid 0":        u("10002", "0", "/data/agent"),
		"gateway uid":  u("10001", "10002", "/data/agent"),
		"gateway gid":  u("10002", "10001", "/data/agent"),
		"relative":     u("10002", "10002", "agent"),
		"not clean":    u("10002", "10002", "/data/../data/agent"),
		"not a number": u("x", "10002", "/data/agent"),
	} {
		if _, err := checkRunUser(name, c, euid, egid); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	got, err := checkRunUser("agent", u("10002", "10002", "/data/agent"), euid, egid)
	if err != nil || got.uid != 10002 || got.gid != 10002 || got.name != "agent" || got.home != "/data/agent" {
		t.Errorf("good user: %+v %v", got, err)
	}
}

// TestRunAsFailsClosed proves a run whose run_as cannot be used does not start the CLI as
// the gateway's user: it is refused, and the CLI never runs. A helper that is not
// installed is the same.
func TestRunAsFailsClosed(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	cli := fakeCLI(t, `echo ran > `+marker)
	for _, spec := range []string{"root", "no-such-user-ahto"} {
		a := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}, nil, true)
		a.setRunAs(spec)
		if _, err := a.Run(context.Background(), Task{Prompt: "x"}); !errors.Is(err, ErrNotReady) {
			t.Errorf("run_as %q: %v, want ErrNotReady", spec, err)
		}
		c := newCodex(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Binary: cli, Timeout: time.Minute}, nil, true)
		c.setRunAs(spec)
		if _, err := c.Run(context.Background(), Task{Prompt: "x"}); !errors.Is(err, ErrNotReady) {
			t.Errorf("codex run_as %q: %v, want ErrNotReady", spec, err)
		}
	}
	t.Setenv("PATH", t.TempDir()) // no ahto-runas
	a := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}, nil, true)
	u := &runUser{uid: 10002, gid: 10002, name: "agent", home: t.TempDir()}
	if _, err := a.startAs(context.Background(), Task{Prompt: "x"}, nil, nil, "", &claudeParser{names: map[string]string{}}, nil, "", u); !errors.Is(err, ErrNotReady) {
		t.Errorf("no helper: %v, want ErrNotReady", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the CLI ran")
	}
}

// TestRunAsGoesThroughTheHelper proves what the gateway hands over: the helper is what it
// starts, with the user, the program and the placeholder for the MCP config; the config
// itself arrives on descriptor 3 and is not in the arguments; the environment has none of
// the variables the helper owns; and the gateway made no folder or file of its own for the
// run (the helper does, and removes them).
func TestRunAsGoesThroughTheHelper(t *testing.T) {
	out, tmp, bin := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	helper := filepath.Join(bin, runas.Helper)
	script := "#!/bin/sh\necho \"$@\" > " + out + "/argv\ncat <&3 > " + out + "/mcp\nenv > " + out + "/env\n" +
		`printf '{"type":"result","result":"ok","is_error":false,"num_turns":1}\n'` + "\n"
	if err := os.WriteFile(helper, []byte(script), 0o755); err != nil { //nolint:gosec // G306: a test program
		t.Fatal(err)
	}
	cli := fakeCLI(t, `exit 0`)
	servers := map[string]MCPServer{"web": {URL: "http://127.0.0.1:1/mcp", Headers: map[string]string{"Authorization": "Bearer run-secret"}}}
	a := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}, servers, true)
	u := &runUser{uid: 10002, gid: 10002, name: "agent", home: "/data/agent"}
	args, done, err := privateMCPConfig(a.args(Task{Prompt: "x"}, false), servers, nil, u)
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=/gateway/bin", "HOME=/data", "XDG_DATA_HOME=/data/share", "TMPDIR=/data/tmp", "CLAUDE_CONFIG_DIR=/data/config",
		"LD_PRELOAD=/x.so", "AHTO_AGENT_RUN=1", "ANTHROPIC_API_KEY=run-token"}
	ch, err := a.startAs(context.Background(), Task{Prompt: "x"}, args, env, "x", &claudeParser{names: map[string]string{}}, done, "", u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Collect(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	argv := read(t, out, "argv")
	if !strings.HasPrefix(argv, "--user agent --mcp-fd -- "+cli+" ") || !strings.Contains(argv, runas.MCPConfig) || strings.Contains(argv, "run-secret") {
		t.Errorf("helper arguments %q", argv)
	}
	if got := read(t, out, "mcp"); got != u.mcp || !strings.Contains(got, "Bearer run-secret") {
		t.Errorf("descriptor 3 held %q, want the MCP config", got)
	}
	got := strings.Split(read(t, out, "env"), "\n")
	for _, bad := range []string{"HOME=/data", "XDG_DATA_HOME=/data/share", "TMPDIR=/data/tmp", "CLAUDE_CONFIG_DIR=/data/config", "LD_PRELOAD=/x.so", "PATH=/gateway/bin"} {
		if slices.Contains(got, bad) {
			t.Errorf("the helper got %s", bad)
		}
	}
	for _, want := range []string{"AHTO_AGENT_RUN=1", "ANTHROPIC_API_KEY=run-token"} {
		if !slices.Contains(got, want) {
			t.Errorf("the helper lost %s", want)
		}
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("the gateway left %d entries in its temp folder", len(left))
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimRight(string(b), "\n")
}

// TestRunAsRefusesAPlantedHome proves the gateway refuses a run user's home that is a
// symbolic link, a plain file, or open to others, and never follows it.
func TestRunAsRefusesAPlantedHome(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link, file, open := filepath.Join(dir, "link"), filepath.Join(dir, "file"), filepath.Join(dir, "open")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(open, 0o755); err != nil { //nolint:gosec // G301: the point of the test
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o755); err != nil { //nolint:gosec // G302: umask-proof
		t.Fatal(err)
	}
	uid := uint32(os.Geteuid())
	for _, home := range []string{link, file, open, filepath.Join(dir, "missing")} {
		if err := runas.CheckHome(home, uid); err == nil {
			t.Errorf("home %s was accepted", home)
		}
	}
	if err := runas.CheckHome(target, uid); err != nil {
		t.Errorf("a real 0700 home of the user: %v", err)
	}
	if err := runas.CheckHome(target, uid+1); err == nil {
		t.Error("a home of another user was accepted")
	}
}
