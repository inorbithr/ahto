package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/launch"
)

// launchChildEnv makes the test binary "ahto sandbox launch" with the provider bare.
const launchChildEnv = "AHTO_TEST_SANDBOX_LAUNCH"

// bare starts the program as it is, with no sandbox at all. It exists in this test only.
type bare struct{ standIn }

func (bare) Command(_ sandbox.Policy, argv []string) ([]string, []string, error) {
	return argv, os.Environ(), nil
}

func init() {
	if os.Getenv(launchChildEnv) == "" {
		return
	}
	sandboxConfiner = func(agent.OSSandbox) (sandbox.Confiner, error) { return bare{}, nil }
	root := &ucli.Command{Name: "ahto", Commands: []*ucli.Command{SandboxCommand()}}
	if err := root.Run(context.Background(), os.Args); err != nil {
		_, _ = os.Stderr.WriteString(err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}

// The start line "sandbox command" answers, run as it is in a terminal: names that a
// shell would expand reach the program and the folder unchanged (RFC 0061 R24).
func TestSandboxStartLineRuns(t *testing.T) {
	dir, outside := sandboxTree(t)
	useStandIn(t, bare{})
	dir = filepath.Join(dir, "a $(touch x) `touch y` \"q\" 'r'; z\nnext")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	arg := "$(touch z) `touch w` \"'\n*"
	policy := filepath.Join(outside, "$(touch p).json")
	if err := os.WriteFile(policy, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	start, err := sandboxStart(Settings{}, self, nil, dir, policy,
		[]string{"sh", "-c", `pwd > pwd; printf %s "$1" > arg; exit 3`, "sh", arg})
	if err != nil {
		t.Fatal(err)
	}
	ptm, pts, _, err := launch.OpenPTY()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ptm.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, start.Argv[0], start.Argv[1:]...) //nolint:gosec // the test binary
	cmd.Env = append(os.Environ(), launchChildEnv+"=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pts, pts, pts
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	err = cmd.Start()
	_ = pts.Close()
	if err != nil {
		t.Fatal(err)
	}
	// Read what the launcher writes, and answer nothing: it waits its limit, then ends.
	go func() { _, _ = io.Copy(io.Discard, ptm) }()
	_ = cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code != 3 {
		t.Errorf("exit code %d", code)
	}
	for name, want := range map[string]string{"pwd": dir + "\n", "arg": arg} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"p", "w", "x", "y", "z"} {
		for _, in := range []string{dir, filepath.Dir(dir), outside} {
			if _, err := os.Stat(filepath.Join(in, name)); err == nil {
				t.Errorf("a name was run by a shell: %s/%s", in, name)
			}
		}
	}
}
