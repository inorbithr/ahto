//go:build !unix

package source

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// workerSupported is false where there is no process group to kill and no rlimit: the
// query stays in process.
const workerSupported = false

func workerCommand(ctx context.Context, exe string, env []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, WorkerArg)
	cmd.Env = env
	return cmd
}

func runtimeCPUs() int { return runtime.NumCPU() }

func watchWorker(time.Duration, int, func()) {}

func applyCaps(caps) error { return nil }

func exitMessage(*os.ProcessState, error, caps) string {
	return "the query's process ended with no answer"
}
