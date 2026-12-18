package toolexec

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// withMainModule fills an empty Config.Dir with the main module's directory, found from
// the working directory of the go command that started this toolexec process. go runs the
// wrapper in each package's own directory, so a module pulled in with a local replace
// looks like the main module from there (#784).
//
// It runs only for a compile with no package list and no AHTO_PROBE_MODULE, once per
// process (go starts one wrapper process per tool call), and never for -V=full, so the
// resolved directory is not part of Config.String(): the tool version, and with it the
// build cache, stays the same for every checkout path.
//
// The config is returned unchanged, and the first go.mod above each package is used, when
// the parent is not the go command (a forking wrapper such as sh -c sits between), its
// directory cannot be read, or a go.work applies (several main modules).
func withMainModule(c Config) Config {
	if c.Dir != "" || len(c.Packages) != 0 {
		return c
	}
	ppid := os.Getppid()
	if !isGoCommand(parentExe(ppid)) {
		return c
	}
	if root := mainModuleDir(parentDir(ppid), os.Getenv("GOWORK")); root != "" {
		c.Dir = root
	}
	return c
}

// isGoCommand reports whether an executable path is the go command.
func isGoCommand(exe string) bool {
	return strings.TrimSuffix(filepath.Base(strings.TrimSpace(exe)), ".exe") == "go"
}

// mainModuleDir is the directory of the go.mod nearest to cwd, "" when cwd is unknown, no
// go.mod is above it, or a workspace applies: GOWORK names a file, or a go.work sits at or
// above cwd. A workspace has several main modules, which one directory cannot name, so
// the caller keeps the old rule there; AHTO_PROBE_PACKAGES names the packages instead.
func mainModuleDir(cwd, gowork string) string {
	if cwd == "" || gowork != "" && gowork != "off" {
		return ""
	}
	root, _ := moduleOf(Config{}, cwd)
	if root == "" {
		return ""
	}
	if gowork == "" {
		for d := cwd; ; d = filepath.Dir(d) {
			if _, err := os.Stat(filepath.Join(d, "go.work")); err == nil {
				return ""
			}
			if filepath.Dir(d) == d {
				break
			}
		}
	}
	return root
}

// probeTimeout bounds each helper process (lsof, ps) a lookup starts. A var so a test on a
// loaded runner can wait longer; nothing else writes it.
var probeTimeout = 2 * time.Second

// parentExe is the executable of process pid: /proc on Linux, ps elsewhere.
func parentExe(pid int) string {
	if p, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil {
		return p
	}
	return psComm(pid)
}

// parentDir is the working directory of process pid: /proc on Linux, lsof elsewhere.
func parentDir(pid int) string {
	if d, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid)); err == nil {
		return d
	}
	return lsofDir(pid)
}

func psComm(pid int) string {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "comm=", "-p", fmt.Sprint(pid)).Output() //nolint:gosec // G204: fixed program, the argument is our parent pid
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func lsofDir(pid int) string {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-a", "-d", "cwd", "-Fn", "-p", fmt.Sprint(pid)).Output() //nolint:gosec // G204: fixed program, the argument is our parent pid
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
