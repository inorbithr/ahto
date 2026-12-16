//go:build unix

package source

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/inorbithr/ahto/src/internal/procgroup"
)

// workerSupported is whether this system can start a query worker with caps.
const workerSupported = true

// workerCommand is the worker command: the program exe with WorkerArg and env, in a
// process group of its own that is killed when ctx ends (the wall-time cap).
func workerCommand(ctx context.Context, exe string, env []string) *exec.Cmd {
	// ahto-scan: reviewed exe is os.Executable() (the gateway itself), the one argument is the constant WorkerArg (study 0063)
	cmd := exec.CommandContext(ctx, exe, WorkerArg)
	cmd.Env = env
	procgroup.CancelWith(cmd, syscall.SIGKILL)
	parentDeath(cmd)
	return cmd
}

// capWatch watches the worker: it ends it when the statement under way has used its CPU
// time (macOS does not always stop a process at RLIMIT_CPU), when its resident memory has
// passed the cap (macOS does not enforce RLIMIT_AS, so the Go heap and the Arrow buffers
// are otherwise uncapped there), or when its parent is gone (the gateway was killed), and
// ends a warm worker nobody asked for a long time. It checks every 100 ms.
type capWatch struct {
	mu    sync.Mutex
	c     caps
	start time.Duration // the CPU time the process had when the statement began
	base  uint64        // the resident memory it had then: the cap limits what a statement adds
	idle  time.Duration
	since time.Time // when the last statement ended; zero while one runs or none ran
	run   bool
}

// usage is the CPU time and the resident memory of this process: the current one where
// the system tells it (Linux), else the peak (Maxrss), which only ever grows.
func usage() (cpu time.Duration, rss uint64, ok bool) {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0, 0, false
	}
	// Maxrss is in bytes on macOS and in KiB elsewhere.
	unit := uint64(1024)
	if runtime.GOOS == "darwin" {
		unit = 1
	}
	rss = uint64(ru.Maxrss) * unit
	if now, ok := currentRSS(); ok {
		rss = now
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano()), rss, true
}

// grown is how much the resident memory has grown over the baseline, 0 when it shrank.
func grown(rss, base uint64) uint64 {
	if rss < base {
		return 0
	}
	return rss - base
}

// exitNote writes the one stderr line a worker leaves before it exits. The parent may be gone,
// and Go ends a process on a write to a closed fd 2 with SIGPIPE, so the signal is ignored first
// (the write then fails with EPIPE and the exit status stays code); a reader that stalls costs at
// most 200 ms. The text is a constant or a size, never a query or a path.
func exitNote(code int, why string) {
	signal.Ignore(syscall.SIGPIPE)
	done := make(chan struct{})
	go func() {
		defer close(done)
		fmt.Fprintf(os.Stderr, "ahto: query worker: exit %d: %s\n", code, why)
	}()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
	}
}

// newCapWatch starts the watch. onCap is called once with the reason for a cap.
func newCapWatch(parent int, onCap func(reason string)) *capWatch {
	w := &capWatch{}
	go func() {
		for range time.Tick(100 * time.Millisecond) {
			if parent > 0 && os.Getppid() != parent {
				exitNote(1, "the gateway that started it is gone")
				os.Exit(1)
			}
			w.mu.Lock()
			c, start, base, run, idle, since := w.c, w.start, w.base, w.run, w.idle, w.since
			w.mu.Unlock()
			if !run {
				if idle > 0 && !since.IsZero() && time.Since(since) > idle {
					exitNote(0, "idle too long, retiring")
					os.Exit(0)
				}
				continue
			}
			cpu, rss, ok := usage()
			switch {
			case !ok:
			case c.CPU > 0 && cpu-start >= c.CPU:
				onCap(cpuCapMessage)
			case c.RSS > 0 && grown(rss, base) >= c.RSS:
				onCap(memoryCapMessage)
			}
		}
	}()
	return w
}

// begin starts the watch of a statement under the caps c; idle is how long the worker
// waits for the next one.
func (w *capWatch) begin(c caps, idle time.Duration) {
	cpu, rss, _ := usage()
	w.mu.Lock()
	w.c, w.start, w.base, w.idle, w.since, w.run = c, cpu, rss, idle, time.Time{}, true
	w.mu.Unlock()
}

// end ends the watch of the statement that was answered count-th and says whether the
// worker retires: it answered warmStatements, it has no lifetime cap to keep within, or it
// used half of its CPU lifetime or of its memory.
func (w *capWatch) end(count int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.run, w.since = false, time.Now()
	if count >= warmStatements || w.c.Life == 0 {
		return true
	}
	cpu, rss, ok := usage()
	return !ok || cpu >= w.c.Life/2 || (w.c.RSS > 0 && grown(rss, w.base) >= w.c.RSS/2)
}

func runtimeCPUs() int { return runtime.NumCPU() }

// applyCaps sets the caps of this process, the worker: the CPU time on every system, the
// address space where the system enforces it (Linux; macOS accepts the limit and never
// applies it, so it is left unset there and watchWorker checks the resident memory).
func applyCaps(c caps) error {
	if limit := cmp.Or(c.Life, c.CPU); limit > 0 {
		// Soft and hard limit are equal: the process is stopped at the limit.
		s := uint64(limit.Seconds())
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
// CPU time it used tells that from a kill for memory. A worker that exited on its own and
// left an out-of-memory line on stderr, under a memory cap, was stopped by that cap.
func exitMessage(ps *os.ProcessState, waitErr error, c caps, outOfMem bool) string {
	limit := cmp.Or(c.Life, c.CPU) // the kernel's limit
	if ps != nil {
		if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			switch {
			case ws.Signal() == syscall.SIGXCPU, ws.Signal() == syscall.SIGKILL && limit > 0 && ps.UserTime()+ps.SystemTime() >= limit-time.Second:
				return cpuCapMessage
			case ws.Signal() == syscall.SIGKILL:
				return "the query's process was killed, most likely for the memory it took (lake.limits.query_memory)"
			}
			return fmt.Sprintf("the query's process ended on %s", ws.Signal())
		}
	}
	if waitErr != nil {
		if c.Memory > 0 && outOfMem {
			return memoryCapMessage
		}
		return "the query's process failed"
	}
	return "the query's process ended with no answer"
}
