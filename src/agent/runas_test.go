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
	"syscall"
	"testing"
	"time"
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

// TestCheckRunUser proves gid 0, the gateway's own gid and uid, and an unclean home are refused.
func TestCheckRunUser(t *testing.T) {
	u := func(uid, gid, home string) *user.User {
		return &user.User{Username: "agent", Uid: uid, Gid: gid, HomeDir: home}
	}
	for name, c := range map[string]*user.User{
		"uid 0": u("0", "10002", "/data/agent"), "gid 0": u("10002", "0", "/data/agent"),
		"gateway uid": u("10001", "10002", "/data/agent"), "gateway gid": u("10002", "10001", "/data/agent"), "data folder owner": u("10003", "10002", "/data/agent"),
		"relative": u("10002", "10002", "agent"), "not clean": u("10002", "10002", "/data/../data/agent"),
	} {
		if _, err := checkRunUser(name, c, 10001, 10001, 10003); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := checkRunUser("agent", u("10002", "10002", "/data/agent"), 10001, 10001, 10003); err != nil {
		t.Error(err)
	}
}

// TestCheckHomeNeverFollows proves the gateway refuses a planted symlink, a file, a loose
// folder and a missing one as the run user's home, and changes nothing.
func TestCheckHomeNeverFollows(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(real, 0o700))
	link, file, open := filepath.Join(dir, "link"), filepath.Join(dir, "file"), filepath.Join(dir, "open")
	must(os.Symlink(real, link))
	must(os.WriteFile(file, nil, 0o600))
	must(os.Mkdir(open, 0o755)) //nolint:gosec // G301: the point of the test
	must(os.Chmod(open, 0o755)) //nolint:gosec // G302: umask-proof
	uid := uint32(os.Geteuid())
	for _, h := range []string{link, file, open, filepath.Join(dir, "missing")} {
		if err := (&runUser{uid: uid, home: h}).checkHome(); err == nil {
			t.Errorf("home %s was accepted", h)
		}
	}
	if err := (&runUser{uid: uid, home: real}).checkHome(); err != nil {
		t.Error(err)
	}
	if err := (&runUser{uid: uid + 1, home: real}).checkHome(); err == nil {
		t.Error("another user's home was accepted")
	}
	if fi, _ := os.Lstat(open); fi.Mode().Perm() != 0o755 {
		t.Error("the gateway changed the loose home's mode")
	}
}

// TestRunUserEnv proves the run's environment names the run user's home and drops the
// gateway's XDG folders, which hold the gateway's data in the image.
func TestRunUserEnv(t *testing.T) {
	u := &runUser{uid: uint32(os.Geteuid()), home: "/data/agent"}
	got := u.env([]string{"PATH=/bin", "HOME=/data", "XDG_DATA_HOME=/data/share", "XDG_CONFIG_HOME=/data/config", "USER=ahto", "AHTO_AGENT_RUN=1", "TMPDIR=/data/tmp", "CLAUDE_CONFIG_DIR=/data/config/claude"})
	for _, kv := range got {
		if strings.HasPrefix(kv, "XDG_") || kv == "HOME=/data" || kv == "USER=ahto" || strings.HasPrefix(kv, "TMPDIR=") || kv == "CLAUDE_CONFIG_DIR=/data/config/claude" {
			t.Errorf("kept %q in %v", kv, got)
		}
	}
	if !slices.Contains(got, "HOME=/data/agent") || !slices.Contains(got, "PATH=/bin") || !slices.Contains(got, "AHTO_AGENT_RUN=1") {
		t.Errorf("env %v", got)
	}
}

// TestRunAsFailsClosed proves a run whose run_as cannot be used does not start the CLI as
// the gateway's user: it is refused, and the CLI never runs.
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
	if _, err := os.Stat(marker); err == nil {
		t.Error("the CLI ran")
	}
}

// TestRunAsHidesTheGatewaysFiles is the proof that matters, and runs as root only (the CI
// image of a Linux test host, a container): a run as another user reads its own home and
// cannot read the gateway's 0700 folder. AHTO_TEST_RUN_AS names an existing user.
func TestRunAsHidesTheGatewaysFiles(t *testing.T) {
	spec := os.Getenv("AHTO_TEST_RUN_AS")
	if spec == "" || os.Geteuid() != 0 && os.Getenv("AHTO_TEST_RUN_AS_CAPS") == "" {
		t.Skip("needs AHTO_TEST_RUN_AS and root or CAP_SETUID, CAP_SETGID and CAP_CHOWN")
	}
	data := t.TempDir()
	if err := os.Chmod(data, 0o755); err != nil {
		t.Fatal(err)
	}
	keys := filepath.Join(data, "p2p")
	if err := os.Mkdir(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keys, "node.key"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	cli := fakeCLI(t, `if [ "$1" = --version ]; then echo 1.0.0; exit 0; fi
p=$(cat)
if cat "`+keys+`/node.key" >/dev/null 2>&1; then r=READ; else r=DENIED; fi
printf '{"type":"result","result":"%s uid=%s home=%s","is_error":false,"num_turns":1}\n' "$r" "$(id -u)" "$HOME"`)
	a := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}, nil, true)
	a.setRunAs(spec)
	ch, err := a.Run(context.Background(), Task{Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := Collect(context.Background(), ch)
	if err != nil {
		t.Fatal(err)
	}
	u, err := lookupRunUser(spec)
	if err != nil {
		t.Fatal(err)
	}
	if want := "DENIED uid=" + strconv.Itoa(int(u.uid)) + " home=" + u.home; r.Text != want {
		t.Errorf("run saw %q, want %q", r.Text, want)
	}
	if fi, err := os.Stat(u.home); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("home %v %v, want 0700", fi, err)
	}
}

// TestCheckRunUserDataOwner proves run_as may not be the data folder's owner, and that a
// different user, or an owner that is not known (-1), passes.
func TestCheckRunUserDataOwner(t *testing.T) {
	a := &user.User{Username: "agent", Uid: "10002", Gid: "10002", HomeDir: "/data/agent"}
	for dataUID, wantErr := range map[int]bool{10002: true, 10003: false, -1: false} {
		_, err := checkRunUser("agent", a, 10001, 10001, dataUID)
		if (err != nil) != wantErr {
			t.Errorf("data folder owner %d: err = %v, want error %v", dataUID, err, wantErr)
		}
	}
}

// TestChownDirNeverFollows proves the run folder is handed over through an open descriptor:
// a link in its place is refused and its target left alone, a real folder is handed over.
func TestChownDirNeverFollows(t *testing.T) {
	dir := t.TempDir()
	real, link := filepath.Join(dir, "real"), filepath.Join(dir, "link")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	u := &runUser{uid: uint32(os.Geteuid()), gid: uint32(os.Getegid())} // no privilege needed
	if err := u.chownDir(link); err == nil || !errors.Is(err, syscall.ELOOP) && !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("chownDir through a link: err = %v, want it refused", err)
	}
	if err := u.chownDir(filepath.Join(dir, "file-not-dir")); err == nil {
		t.Error("chownDir of a missing path was accepted")
	}
	if err := u.chownDir(real); err != nil {
		t.Errorf("chownDir of a real folder: %v", err)
	}
}

// TestChownFileThroughDescriptor proves a made file is handed over through its open
// descriptor, not its path.
func TestChownFileThroughDescriptor(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "mcp-*.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	u := &runUser{uid: uint32(os.Geteuid()), gid: uint32(os.Getegid())}
	if err := u.chownFile(f); err != nil {
		t.Error(err)
	}
}
