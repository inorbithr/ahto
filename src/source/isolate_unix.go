//go:build unix

package source

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"

	"github.com/inorbithr/ahto/src/internal/procgroup"
)

// workerSupported is whether this system can start a query worker with caps.
const workerSupported = true

// workerCommand is the worker command: the program exe with WorkerArg and env, in a
// process group of its own that is killed when ctx ends (the wall-time cap).
func workerCommand(ctx context.Context, exe string, env []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, WorkerArg)
	cmd.Env = env
	procgroup.CancelWith(cmd, syscall.SIGKILL)
	parentDeath(cmd)
	return cmd
}

// watchWorker ends the worker when it has used its CPU time (macOS does not always stop a
// process at RLIMIT_CPU), when its resident memory has passed c.RSS (macOS does not
// enforce RLIMIT_AS, so the Go heap and the Arrow buffers are otherwise uncapped there),
// or when its parent is gone (the gateway was killed), checking every 100 ms. onCap is
// called once with the reason for a cap.
func watchWorker(c caps, parent int, onCap func(reason string)) {
	// Maxrss is in bytes on macOS and in KiB elsewhere.
	unit := uint64(1024)
	if runtime.GOOS == "darwin" {
		unit = 1
	}
	go func() {
		for range time.Tick(100 * time.Millisecond) {
			if parent > 0 && os.Getppid() != parent {
				os.Exit(1)
			}
			var ru syscall.Rusage
			if (c.CPU == 0 && c.RSS == 0) || syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
				continue
			}
			switch {
			case c.CPU > 0 && time.Duration(ru.Utime.Nano()+ru.Stime.Nano()) >= c.CPU:
				onCap(cpuCapMessage)
			case c.RSS > 0 && uint64(ru.Maxrss)*unit >= c.RSS:
				onCap(memoryCapMessage)
			}
		}
	}()
}

func runtimeCPUs() int { return runtime.NumCPU() }

// applyCaps sets the caps of this process, the worker: the CPU time on every system, the
// address space where the system enforces it (Linux; macOS accepts the limit and never
// applies it, so it is left unset there and watchWorker checks the resident memory).
func applyCaps(c caps) error {
	if c.CPU > 0 {
		// Soft and hard limit are equal: the process is stopped at the limit.
		s := uint64(c.CPU.Seconds())
		if err := syscall.Setrlimit(syscall.RLIMIT_CPU, &syscall.Rlimit{Cur: s, Max: s}); err != nil {
			return fmt.Errorf("cpu cap: %w", err)
		}
	}
	if c.Memory > 0 && runtime.GOOS == "linux" {
		if err := syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: c.Memory, Max: c.Memory}); err != nil {
			return fmt.Errorf("memory cap: %w", err)
		}
	}
	return nil
}

// exitMessage says why a worker ended with no answer, for the client. The kernel stops a
// worker that used its CPU cap with SIGKILL (Go ignores the SIGXCPU before it), so the
// CPU time it used tells that from a kill for memory.
func exitMessage(ps *os.ProcessState, waitErr error, c caps) string {
	if ps != nil {
		if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			switch {
			case ws.Signal() == syscall.SIGXCPU, ws.Signal() == syscall.SIGKILL && c.CPU > 0 && ps.UserTime()+ps.SystemTime() >= c.CPU-time.Second:
				return cpuCapMessage
			case ws.Signal() == syscall.SIGKILL:
				return "the query's process was killed, most likely for the memory it took (lake.limits.query_memory)"
			}
			return fmt.Sprintf("the query's process ended on %s", ws.Signal())
		}
	}
	if waitErr != nil {
		return "the query's process failed"
	}
	return "the query's process ended with no answer"
}
