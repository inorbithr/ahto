//go:build linux

package runas

import (
	"bytes"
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

// fixture is an Env that runs as the test's own user: the switch and the privilege drop
// are no-ops, the helper's "own" ids are made up so the run user may be the real one, and
// the config file is owned by the test user. The home is the run user's, 0700.
type fixture struct {
	env  Env
	home string
	out  *bytes.Buffer
	errs *bytes.Buffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	home := filepath.Join(dir, "agent")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "runas")
	if err := os.WriteFile(conf, []byte("agent\n"), 0o644); err != nil { //nolint:gosec // G306: a config file is not secret
		t.Fatal(err)
	}
	f := &fixture{home: home, out: &bytes.Buffer{}, errs: &bytes.Buffer{}}
	uid, gid := strconv.Itoa(os.Getuid()), strconv.Itoa(os.Getgid())
	f.env = Env{
		ConfigFile: conf, ConfigUid: uint32(os.Getuid()), Uid: -7, Gid: -7,
		Environ: []string{"PATH=/gateway", "HOME=/data", "XDG_DATA_HOME=/data/share", "TMPDIR=/data/tmp", "CLAUDE_CONFIG_DIR=/data/c",
			"LD_PRELOAD=/x.so", "AHTO_AGENT_RUN=1", "TOKEN=run-token"},
		Lookup: func(name string) (*user.User, error) {
			return &user.User{Username: name, Uid: uid, Gid: gid, HomeDir: home}, nil
		},
		Switch: func(uint32, uint32) error { return nil },
		Lock:   func() error { return nil },
		Stdin:  strings.NewReader(""), Stdout: f.out, Stderr: f.errs,
	}
	return f
}

func (f *fixture) run(args ...string) int { return Run(args, f.env) }

// TestRunScratchAndEnv is the run's life: the program gets a fixed environment, a working
// folder and a private TMPDIR under the run user's home, the MCP config as a 0600 file
// whose placeholder was replaced, and its exit code comes back. Afterwards the whole
// folder, the config file with it, is gone.
func TestRunScratchAndEnv(t *testing.T) {
	f := newFixture(t)
	f.env.MCP = pipeWith(t, `{"mcpServers":{"w":{"headers":{"Authorization":"Bearer s"}}}}`)
	code := f.run("--user", "agent", "--mcp-fd", "--", "/bin/sh", "-c",
		`pwd; echo "$HOME $TMPDIR $CLAUDE_CONFIG_DIR $PATH"; env | grep -c -e '^XDG_' -e '^LD_' || true; echo "$TOKEN $AHTO_AGENT_RUN"; stat -c %a "$1"; cat "$1"; exit 3`, "sh", MCPConfig)
	if code != 3 {
		t.Fatalf("exit %d, stderr %q", code, f.errs)
	}
	lines := strings.Split(strings.TrimSpace(f.out.String()), "\n")
	if len(lines) != 6 {
		t.Fatalf("output %q", f.out)
	}
	runs := filepath.Join(f.home, "runs")
	if !strings.HasPrefix(lines[0], runs+"/r-") || !strings.HasSuffix(lines[0], "/work") {
		t.Errorf("working folder %q is not in the scratch folder", lines[0])
	}
	if want := f.home + " " + filepath.Dir(lines[0]) + "/tmp " + f.home + "/.claude " + FixedPath; lines[1] != want {
		t.Errorf("identity %q, want %q", lines[1], want)
	}
	if lines[2] != "0" || lines[3] != "run-token 1" {
		t.Errorf("environment %q %q", lines[2], lines[3])
	}
	if lines[4] != "600" || !strings.Contains(lines[5], "Bearer s") {
		t.Errorf("mcp file mode %q content %q", lines[4], lines[5])
	}
	if left, _ := os.ReadDir(runs); len(left) != 0 {
		t.Errorf("the run's folder is still there: %v", left)
	}
}

func pipeWith(t *testing.T, s string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString(s); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	return r
}

// TestRunRefusals proves each refusal ends the request with 125 and the program never runs:
// another user than the configured one, root, root's group, the helper's own uid and gid,
// a symlinked, loose or foreign home, a config file others can write, a relative program.
func TestRunRefusals(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	prog := []string{"--", "/bin/sh", "-c", "echo ran > " + marker}
	cases := map[string]func(f *fixture) []string{
		"other user": func(f *fixture) []string { return append([]string{"--user", "root"}, prog...) },
		"uid 0": func(f *fixture) []string {
			f.env.Lookup = fakeUser("0", strconv.Itoa(os.Getgid()), f.home)
			return append([]string{"--user", "agent"}, prog...)
		},
		"gid 0": func(f *fixture) []string {
			f.env.Lookup = fakeUser(strconv.Itoa(os.Getuid()), "0", f.home)
			return append([]string{"--user", "agent"}, prog...)
		},
		"own uid": func(f *fixture) []string {
			f.env.Uid = os.Getuid()
			return append([]string{"--user", "agent"}, prog...)
		},
		"own gid": func(f *fixture) []string {
			f.env.Gid = os.Getgid()
			return append([]string{"--user", "agent"}, prog...)
		},
		"symlinked home": func(f *fixture) []string {
			real := filepath.Join(filepath.Dir(f.home), "elsewhere")
			must(t, os.Mkdir(real, 0o700))
			must(t, os.Remove(f.home))
			must(t, os.Symlink(real, f.home))
			return append([]string{"--user", "agent"}, prog...)
		},
		"loose home": func(f *fixture) []string {
			must(t, os.Chmod(f.home, 0o755))
			return append([]string{"--user", "agent"}, prog...)
		},
		"file home": func(f *fixture) []string {
			must(t, os.Remove(f.home))
			must(t, os.WriteFile(f.home, nil, 0o600))
			return append([]string{"--user", "agent"}, prog...)
		},
		"config others write": func(f *fixture) []string {
			must(t, os.Chmod(f.env.ConfigFile, 0o666))
			return append([]string{"--user", "agent"}, prog...)
		},
		"config not owned": func(f *fixture) []string { f.env.ConfigUid++; return append([]string{"--user", "agent"}, prog...) },
		"no config": func(f *fixture) []string {
			f.env.ConfigFile += "-none"
			return append([]string{"--user", "agent"}, prog...)
		},
		"relative program": func(f *fixture) []string { return []string{"--user", "agent", "--", "sh"} },
		"no user":          func(f *fixture) []string { return prog },
		"failed switch": func(f *fixture) []string {
			f.env.Switch = func(uint32, uint32) error { return syscall.EPERM }
			return append([]string{"--user", "agent"}, prog...)
		},
		"failed drop": func(f *fixture) []string {
			f.env.Lock = func() error { return syscall.EPERM }
			return append([]string{"--user", "agent"}, prog...)
		},
	}
	for name, mk := range cases {
		f := newFixture(t)
		args := mk(f)
		if code := f.run(args...); code != exitRefused {
			t.Errorf("%s: exit %d, want %d (stderr %q)", name, code, exitRefused, f.errs)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Fatalf("%s: the program ran", name)
		}
	}
}

func fakeUser(uid, gid, home string) func(string) (*user.User, error) {
	return func(name string) (*user.User, error) {
		return &user.User{Username: name, Uid: uid, Gid: gid, HomeDir: home}, nil
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// TestSweep proves a later run removes the folder a killed run left (its lock is free) and
// keeps the folder of a run that is alive.
func TestSweep(t *testing.T) {
	parent := t.TempDir()
	dead := filepath.Join(parent, "r-dead")
	must(t, os.MkdirAll(dead, 0o700))
	must(t, os.WriteFile(filepath.Join(dead, ".lock"), nil, 0o600))
	must(t, os.WriteFile(filepath.Join(dead, "mcp.json"), []byte("secret"), 0o600))
	live, err := newScratch(parent)
	must(t, err)
	defer live.remove()
	young := filepath.Join(parent, "r-young") // no lock file yet: a run starting
	must(t, os.Mkdir(young, 0o700))
	old := filepath.Join(parent, "r-old") // no lock file for a long time: nothing runs there
	must(t, os.Mkdir(old, 0o700))
	past := time.Now().Add(-time.Hour)
	must(t, os.Chtimes(old, past, past))
	sweep(parent)
	var names []string
	ents, _ := os.ReadDir(parent)
	for _, e := range ents {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	if want := []string{filepath.Base(live.dir), "r-young"}; !slices.Equal(names, want) {
		t.Errorf("after the sweep: %v, want %v", names, want)
	}
}

func TestParse(t *testing.T) {
	r, err := parse([]string{"--user", "agent", "--cwd", "/w", "--mcp-fd", "--", "/bin/x", "a", "--user"})
	if err != nil || r.user != "agent" || r.cwd != "/w" || !r.mcp || r.prog != "/bin/x" || !slices.Equal(r.args, []string{"a", "--user"}) {
		t.Errorf("parse: %+v %v", r, err)
	}
	for _, bad := range [][]string{nil, {"--user"}, {"--bogus"}, {"--user", "a", "--"}, {"--"}} {
		if _, err := parse(bad); err == nil {
			t.Errorf("parse %v was accepted", bad)
		}
	}
}

func TestFilterAndArgv(t *testing.T) {
	got := Filter([]string{"A=1", "HOME=/x", "XDG_X=1", "LD_PRELOAD=y", "DYLD_X=1", "CLAUDE_CONFIG_DIR=/c", "TMPDIR=/t", "PATH=/p", "B=2"})
	if !slices.Equal(got, []string{"A=1", "B=2"}) {
		t.Errorf("Filter %v", got)
	}
	a := Argv(Options{User: "agent", Cwd: "/w", HasMCP: true, Program: "/bin/claude", ProgramArg: []string{"-p"}})
	if want := []string{"--user", "agent", "--cwd", "/w", "--mcp-fd", "--", "/bin/claude", "-p"}; !slices.Equal(a, want) {
		t.Errorf("Argv %v", a)
	}
}
