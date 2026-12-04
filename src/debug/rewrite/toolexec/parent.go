package toolexec

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// WithParentModule fills an empty Config.Dir with the main module's directory, found from
// the working directory of the go command that started this toolexec process. go runs the
// wrapper in each package's own directory, so a module pulled in with a local replace
// looks like the main module from there (#784). When the parent's directory cannot be read
// the config is returned unchanged and the first go.mod above each package is used.
func WithParentModule(c Config) Config {
	if c.Dir != "" {
		return c
	}
	if root := moduleRootAbove(parentDir(os.Getppid())); root != "" {
		c.Dir = root
	}
	return c
}

// moduleRootAbove is the nearest directory at or above dir that holds a go.mod, else "".
func moduleRootAbove(dir string) string {
	for d := dir; d != "" && d != "."; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	return ""
}

// parentDir is the working directory of process pid: /proc on Linux, lsof elsewhere.
func parentDir(pid int) string {
	if d, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid)); err == nil {
		return d
	}
	out, err := exec.Command("lsof", "-a", "-d", "cwd", "-Fn", "-p", fmt.Sprint(pid)).Output()
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(out), "\n") {
		if d, ok := strings.CutPrefix(l, "n"); ok {
			return d
		}
	}
	return ""
}
