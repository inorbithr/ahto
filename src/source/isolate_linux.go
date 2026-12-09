//go:build linux

package source

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// parentDeath has the kernel kill the worker when the thread that started it ends, which
// is when the gateway dies (watchWorker covers the other systems, and the rest of the
// cases where the thread ends first).
func parentDeath(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}

// currentRSS is the resident memory of this process now, from /proc (Maxrss is only the
// peak, which counts what the worker started with against its cap).
func currentRSS() (uint64, bool) {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, false
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0, false
	}
	pages, err := strconv.ParseUint(f[1], 10, 64)
	return pages * uint64(os.Getpagesize()), err == nil
}
