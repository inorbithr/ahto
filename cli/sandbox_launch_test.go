//go:build unix

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/launch"
)

// sandboxTree is a project folder and a folder outside it, with HOME and the data folder
// of the test.
func sandboxTree(t *testing.T) (dir, outside string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	dir, outside = filepath.Join(base, "work"), filepath.Join(base, "outside")
	if err := errors.Join(os.Mkdir(dir, 0o700), os.Mkdir(outside, 0o700)); err != nil {
		t.Fatal(err)
	}
	return dir, outside
}

func useStandIn(t *testing.T, c sandbox.Confiner) {
	t.Helper()
	old := sandboxConfiner
	t.Cleanup(func() { sandboxConfiner = old })
	sandboxConfiner = func(agent.OSSandbox) (sandbox.Confiner, error) { return c, nil }
}

// The policy file may not be anything the run could change (RFC 0061 R10).
func TestSandboxPolicyPlace(t *testing.T) {
	dir, outside := sandboxTree(t)
	useStandIn(t, standIn{})
	write := func(path, content string) string {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	link := func(err error) {
		t.Helper()
		if err != nil {
			t.Skip(err)
		}
	}
	good := write(filepath.Join(outside, "policy.json"), `{}`)
	if _, _, err := sandboxPolicy(Settings{}, dir, good); err != nil {
		t.Fatalf("a file outside: %v", err)
	}
	inProject := write(filepath.Join(dir, "policy.json"), `{}`)
	toProject := filepath.Join(outside, "to-project.json")
	link(os.Symlink(inProject, toProject))
	fromProject := filepath.Join(dir, "to-outside.json")
	link(os.Symlink(good, fromProject))
	link(os.Symlink(outside, filepath.Join(dir, "way")))
	link(os.Symlink(filepath.Join(dir, "way"), filepath.Join(outside, "by-way")))
	twice := write(filepath.Join(outside, "twice.json"), `{}`)
	link(os.Link(twice, filepath.Join(dir, "second-name.json")))
	writable := filepath.Join(outside, "writable")
	if err := os.Mkdir(writable, 0o700); err != nil {
		t.Fatal(err)
	}
	named := write(filepath.Join(writable, "policy.json"), `{"write":["`+writable+`"]}`)
	pipe := filepath.Join(outside, "pipe")
	link(syscall.Mkfifo(pipe, 0o600))
	large := write(filepath.Join(outside, "large.json"), `{}`+strings.Repeat(" ", maxPolicyFile))
	for name, path := range map[string]string{
		"in the project":                 inProject,
		"a link to the project":          toProject,
		"a link in the project":          fromProject,
		"by way of a link in it":         filepath.Join(outside, "by-way", "policy.json"),
		"a hard link":                    twice,
		"in a folder it names as writes": named,
		"a pipe":                         pipe,
		"a folder":                       outside,
		"too large":                      large,
	} {
		if _, _, err := sandboxPolicy(Settings{}, dir, path); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// Swapped after the open: the opened file is read, and the name is then refused.
	f, err := openPolicyFile(good)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	other := write(filepath.Join(outside, "other.json"), `{"hosts":["swapped.example.org"]}`)
	if err := os.Rename(other, good); err != nil {
		t.Fatal(err)
	}
	add, err := readPolicyFile(f, good)
	if err != nil || len(add.Hosts) != 0 {
		t.Errorf("read after the swap: %+v, %v", add, err)
	}
	if err := policyPlaced(sandbox.Policy{}, dir, good, f); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("swapped file: %v", err)
	}
}

// Without a provider "sandbox launch" starts nothing and dials no gate: nothing built
// into ahto, and no setting, makes it run a program.
func TestSandboxLaunchRefused(t *testing.T) {
	dir, _ := sandboxTree(t)
	t.Setenv(launch.HoldEnv, "not-a-real-value")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	marker := filepath.Join(dir, "started")
	var cfg Settings
	for _, mode := range []string{"", "observe", "require"} {
		cfg.Agents.OSSandbox.Mode = mode
		if _, err := sandboxConfiner(cfg.Agents.OSSandbox); err == nil {
			t.Fatalf("mode %q has a provider", mode)
		}
	}
	root := &ucli.Command{Name: "ahto", Commands: []*ucli.Command{SandboxCommand()}}
	err := root.Run(t.Context(), []string{"ahto", "sandbox", "launch", "--worktree", dir, "--", "touch", marker})
	if err == nil || !strings.Contains(err.Error(), "no sandbox provider") {
		t.Errorf("launch: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the program ran")
	}
	if os.Getenv(launch.HoldEnv) != "" {
		t.Error("the hold value stayed in the environment")
	}
}
