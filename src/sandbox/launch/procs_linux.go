package launch

import (
	"bytes"
	"os"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// adopt makes this process the parent of every orphan below it, so no process of the run
// can leave: each stays a descendant, and "no child left" is then the kernel's own word
// that none is alive.
func adopt() bool {
	return unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) == nil
}

// stop ends every process of the run and says whether none is left. It asks first, then
// kills. It returns only when none is left, or when it cannot know: while one lives, the
// caller does not give the terminal back, and stuck is called once.
func (p *processes) stop(grace time.Duration, adopted bool, stuck func()) bool {
	for _, pid := range descendants() {
		_ = syscall.Kill(pid, syscall.SIGHUP)
		_ = syscall.Kill(pid, syscall.SIGTERM)
		_ = syscall.Kill(pid, syscall.SIGCONT)
	}
	for end := time.Now().Add(grace); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if p.reap() {
			return adopted
		}
	}
	warn := time.Now().Add(grace)
	for {
		freeze()
		for _, pid := range descendants() {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		time.Sleep(5 * time.Millisecond)
		if p.reap() {
			return adopted
		}
		if stuck != nil && time.Now().After(warn) {
			stuck()
			stuck = nil
		}
	}
}

// freeze stops every descendant, until a look finds no new one: a process that is
// stopped starts no further one.
func freeze() {
	seen := map[int]bool{}
	for range 100 {
		more := false
		for _, pid := range descendants() {
			if !seen[pid] {
				_ = syscall.Kill(pid, syscall.SIGSTOP)
				seen[pid], more = true, true
			}
		}
		if !more {
			return
		}
	}
}

// descendants are the processes below this one, and no other: only they are signalled.
func descendants() []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := map[int][]int{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat") //nolint:gosec // G304: a file of /proc
		if err != nil {
			continue
		}
		// "pid (name) state ppid ...": the name may hold spaces and parentheses.
		f := bytes.Fields(b[bytes.LastIndexByte(b, ')')+1:])
		if len(f) < 2 {
			continue
		}
		if parent, err := strconv.Atoi(string(f[1])); err == nil {
			children[parent] = append(children[parent], pid)
		}
	}
	out := children[os.Getpid()]
	for i := 0; i < len(out); i++ {
		out = append(out, children[out[i]]...)
	}
	return out
}
