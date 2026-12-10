package history

// /proc/<pid>/environ of the bench is readable by every process of the same user, the agent's
// code included, and it holds the environment the bench was started with (Go's os.Setenv does
// not rewrite that block). So a fix run starts by executing itself again with an environment of
// the few variables it needs (RFC 0031, issue 1355, PR 1373): the allow list of childenv.Tools,
// minus secret-looking names, plus CLAUDE_CONFIG_DIR and the names the graders of the tasks
// pass. AHTO_WRITE_TOKEN is not kept; the bench reads the token file beside the lake instead
// (writeToken).

import (
	"os"
	"slices"

	"github.com/inorbithr/ahto/src/internal/childenv"
)

// scrubMarker is set in the second process: it has been through scrubOwnEnv.
const scrubMarker = "AHTO_BENCH_ENV_SCRUBBED"

// benchEnvFor is the environment a bench with fix tasks keeps: what the claude child, git, the
// toolchains and the graders of ts need, and the marker; nothing else of parent.
func benchEnvFor(parent []string, ts []Task) []string {
	pass := []string{"CLAUDE_CONFIG_DIR"}
	for _, l := range graderLangs {
		pass = append(pass, l.pass...)
	}
	for _, t := range ts {
		pass = append(pass, t.TestEnv...)
	}
	env := childenv.Tools(parent, pass...)
	env = slices.DeleteFunc(env, func(kv string) bool {
		return slices.ContainsFunc(append([]string{"XDG_RUNTIME_DIR"}, claudeDropEnv...), func(n string) bool { return len(kv) > len(n) && kv[:len(n)+1] == n+"=" })
	})
	return append(env, scrubMarker+"=1")
}

// scrubOwnEnv runs the bench again with benchEnvFor's environment, when ts has a fix task and
// this process has not been through it. exec replaces the process (syscall.Exec): it returns
// only on an error.
func scrubOwnEnv(ts []Task, exec func(path string, argv, env []string) error) error {
	if !hasFix(ts) || os.Getenv(scrubMarker) != "" {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return exec(exe, os.Args, benchEnvFor(os.Environ(), ts))
}
