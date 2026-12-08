package lake

import (
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// SpillPrefix starts the name of a spill folder under tmp/: spill-<pid>-<random>.
const SpillPrefix = "spill-"

// SpillOwner is the pid in the name of a spill folder, and whether name is one.
func SpillOwner(name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, SpillPrefix)
	if !ok {
		return 0, false
	}
	text, _, _ := strings.Cut(rest, "-")
	pid, err := strconv.Atoi(text)
	return pid, err == nil
}

// PidAlive says whether a process with pid runs; true when it cannot tell (Windows).
func PidAlive(pid int) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}
