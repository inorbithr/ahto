package launch

import (
	"syscall"
	"time"
)

// adopt is false: macOS has no way for a process to keep the orphans below it, so the
// launcher alone cannot know that none is left.
func adopt() bool { return false }

// stop ends the program's process group and reaps it. A process that left the group
// (setsid) is not found here, so it always answers false; ending those is the
// provider's part, which is not built.
func (p *processes) stop(grace time.Duration, _ bool, _ func()) bool {
	_ = syscall.Kill(-p.pid, syscall.SIGHUP)
	_ = syscall.Kill(-p.pid, syscall.SIGTERM)
	_ = syscall.Kill(-p.pid, syscall.SIGCONT)
	for end := time.Now().Add(grace); !p.exited && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		p.reap()
	}
	_ = syscall.Kill(-p.pid, syscall.SIGKILL)
	for end := time.Now().Add(grace); !p.exited && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		p.reap()
	}
	return false
}
