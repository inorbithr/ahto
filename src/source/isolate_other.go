//go:build !unix

package source

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// workerSupported is false where there is no process group to kill and no rlimit: the
// query stays in process.
const workerSupported = false

func workerCommand(ctx context.Context, exe string, env []string) *exec.Cmd {
	// ahto-scan: reviewed exe is os.Executable() (the gateway itself), the one argument is the constant WorkerArg (study 0063)
	cmd := exec.CommandContext(ctx, exe, WorkerArg)
	cmd.Env = env
	return cmd
}

func runtimeCPUs() int { return runtime.NumCPU() }

// capWatch is the watch of a worker, which needs the process caps this system lacks.
type capWatch struct{}

func newCapWatch(int, func(string)) *capWatch { return &capWatch{} }

func (*capWatch) begin(caps, time.Duration) {}

func (*capWatch) end(int) bool { return true }

func applyCaps(caps) error { return nil }

func exitMessage(*os.ProcessState, error, caps, bool) string {
	return "the query's process ended with no answer"
}

// exitNote writes the one stderr line a worker leaves before it exits (isolate_unix.go).
func exitNote(code int, why string) {
	fmt.Fprintf(os.Stderr, "ahto: query worker: exit %d: %s\n", code, why)
}
