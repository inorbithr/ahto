package query

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rs/zerolog/log"
)

// spillPrefix starts the name of every spill folder an engine makes; the pid follows, so a
// process that starts later knows whose folder is stale (cleanStaleSpill).
const spillPrefix = "spill-"

var (
	processStart = time.Now()
	cleaned      sync.Map
	warned       sync.Map
)

// spillFolder makes the folder an engine spills into when none is given: spill-<pid>-XXXX
// under tmp (the lake's tmp/), else under the system temporary folder. DuckDB's spill is
// disk when tmp is on a disk; the system temporary folder is a tmpfs under systemd
// PrivateTmp, where spill is memory the cgroup counts (#1209). tmp is not made: a lake
// that is not there falls back. Folders a killed process left in tmp are removed first.
func spillFolder(tmp string) (string, error) {
	if tmp != "" {
		if _, loaded := cleaned.LoadOrStore(tmp, true); !loaded {
			cleanStaleSpill(tmp, os.Getpid(), processStart)
		}
		if d, err := os.MkdirTemp(tmp, spillPrefix+strconv.Itoa(os.Getpid())+"-"); err == nil {
			return d, nil
		}
	}
	return os.MkdirTemp("", "ahto-spill-")
}

// cleanStaleSpill removes the spill folders under tmp that a process that is gone made: one
// whose pid is not running, or, for this process's pid (a restart in a container reuses it),
// one older than start. Other names, and folders of a running process, stay.
func cleanStaleSpill(tmp string, self int, start time.Time) {
	entries, err := os.ReadDir(tmp)
	if err != nil {
		return
	}
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), spillPrefix)
		if !ok || !e.IsDir() {
			continue
		}
		pidText, _, _ := strings.Cut(rest, "-")
		pid, err := strconv.Atoi(pidText)
		if err != nil {
			continue
		}
		if pid == self {
			if info, err := e.Info(); err != nil || !info.ModTime().Before(start) {
				continue
			}
		} else if pidAlive(pid) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(tmp, e.Name())); err == nil {
			log.Info().Str("dir", filepath.Join(tmp, e.Name())).Msg("query: removed a stale spill folder")
		}
	}
}

// pidAlive says whether a process with pid runs; true when it cannot tell (Windows).
func pidAlive(pid int) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || err == syscall.EPERM
}

// warnTmpfs logs once per folder when dir is on a tmpfs: spill there counts as memory.
func warnTmpfs(dir string) {
	if !onTmpfs(dir) {
		return
	}
	if _, dup := warned.LoadOrStore(filepath.Dir(dir), true); dup {
		return
	}
	log.Warn().Str("dir", dir).
		Msg("query: spill folder is on a tmpfs, so spill counts as memory and does not relieve it")
}
