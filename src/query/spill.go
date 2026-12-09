package query

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/internal/diskfree"
	"github.com/inorbithr/ahto/src/lake"
)

// spillPrefix starts the name of every spill folder an engine makes; the pid follows, so a
// process that starts later knows whose folder is stale (cleanStaleSpill), and a lake write
// open leaves a running process's alone (lake.SpillOwner).
const spillPrefix = lake.SpillPrefix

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
		pid, ok := lake.SpillOwner(e.Name())
		if !ok || !e.IsDir() {
			continue
		}
		if pid == self {
			if info, err := e.Info(); err != nil || !info.ModTime().Before(start) {
				continue
			}
		} else if lake.PidAlive(pid) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(tmp, e.Name())); err == nil {
			log.Info().Str("dir", filepath.Join(tmp, e.Name())).Msg("query: removed a stale spill folder")
		}
	}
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

// spillCap is the max_temp_directory_size of an engine that spills into dir: every engine
// that gets a temp_directory gets its cap here (lake.limits.spill_max, else the lesser of 32GB
// and a quarter of the disk's free space). A spill past it is an Out of Memory error, which
// exportSorted answers by cutting the range in two (atlas/adr/0067).
func spillCap(lim lake.Limits, dir string) string {
	free, ok := diskfree.Free(dir)
	return lim.SpillLimit(free, ok)
}
