package query

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake/laketest"
)

// An engine with no spill folder given spills under the lake's tmp/, not the system
// temporary folder, and removes the folder on Close (#1209).
func TestSpillDefaultsToLakeTmp(t *testing.T) {
	l := laketest.ReopenRead(t, laketest.TempLake(t))
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	spill := e.spill
	if filepath.Dir(spill) != filepath.Clean(l.TmpDir()) || !strings.HasPrefix(filepath.Base(spill), spillPrefix+strconv.Itoa(os.Getpid())+"-") {
		t.Fatalf("spill = %q, want a %s folder under %q", spill, spillPrefix, l.TmpDir())
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(spill); !os.IsNotExist(err) {
		t.Fatalf("spill folder is left after Close: %v", err)
	}
}

// A spill folder given wins: the engine makes none of its own.
func TestSpillExplicitFolderWins(t *testing.T) {
	l := laketest.ReopenRead(t, laketest.TempLake(t))
	dir := filepath.Join(t.TempDir(), "mine")
	e, err := open(t.Context(), l, false, dir, "1GB")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	if e.spill != "" {
		t.Fatalf("engine made its own spill folder %q", e.spill)
	}
	if entries, _ := os.ReadDir(l.TmpDir()); len(entries) != 0 {
		t.Fatalf("lake tmp/ has %d entries, want none", len(entries))
	}
}

// Stale cleanup removes the spill folders of a process that is gone, and only those.
func TestCleanStaleSpillRemovesOnlyItsOwn(t *testing.T) {
	tmp := t.TempDir()
	start := time.Now()
	old := start.Add(-time.Hour)
	self := os.Getpid()
	mk := func(name string, mtime time.Time) string {
		p := filepath.Join(tmp, name)
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}
	staleSelf := mk(spillPrefix+strconv.Itoa(self)+"-old", old) // this pid, from before this process
	liveSelf := mk(spillPrefix+strconv.Itoa(self)+"-new", start.Add(time.Second))
	dead := mk(spillPrefix+"2147483646-x", start.Add(time.Second)) // no such process
	other := mk("keep-me", old)
	noPid := mk(spillPrefix+"abc", old)
	file := filepath.Join(tmp, spillPrefix+"1-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cleanStaleSpill(tmp, self, start)
	for p, want := range map[string]bool{staleSelf: false, dead: runtime.GOOS == "windows", liveSelf: true, other: true, noPid: true, file: true} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(p), err == nil, want)
		}
	}
}

// A write open of the lake while an engine spills under its tmp/ does not delete the
// engine's spill files: a query that spills still succeeds (#1209, seen on the demo).
func TestSpillSurvivesWriteOpen(t *testing.T) {
	w := laketest.TempLake(t)
	s := w.Settings()
	l := laketest.ReopenRead(t, w)
	e, err := OpenStage(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	if _, err := e.SQL(t.Context(), "SET memory_limit='200MB'; SET threads=1"); err != nil {
		t.Fatal(err)
	}
	w2 := laketest.OpenWrite(t, s)
	_ = w2
	if _, err := os.Stat(e.spill); err != nil {
		t.Fatalf("spill folder gone after a write open: %v", err)
	}
	if _, err := e.SQL(t.Context(), "SELECT count(*) FROM (SELECT i, md5(i::VARCHAR) m FROM range(20000000) t(i) ORDER BY m)"); err != nil {
		t.Fatalf("a query that spills failed after a write open: %v", err)
	}
}

// A statement whose spill passes the cap fails cleanly with Out of Memory naming
// max_temp_directory_size (nothing hangs, nothing fills the disk), and the same statement
// fits under the default cap, which since #1410 is far above 4GB on a roomy disk. The cap is
// one budget for the engine: a second statement after a failed one runs.
func TestSpillPastCapFailsCleanly(t *testing.T) {
	l := laketest.ReopenRead(t, laketest.TempLake(t))
	e, err := open(t.Context(), l, false, "", "64MB")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	const sortQ = `SELECT count(*) FROM (SELECT i, md5(i::VARCHAR) AS h FROM range(3000000) t(i) ORDER BY h)`
	if _, err := e.db.ExecContext(t.Context(), `SET max_temp_directory_size='20MB'`); err != nil {
		t.Fatal(err)
	}
	_, err = e.db.ExecContext(t.Context(), sortQ)
	if err == nil || !strings.Contains(err.Error(), "max_temp_directory_size") {
		t.Fatalf("a spill past the cap: err = %v, want an error naming max_temp_directory_size", err)
	}
	if _, err := e.db.ExecContext(t.Context(), `SET max_temp_directory_size='2GB'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(t.Context(), sortQ); err != nil {
		t.Fatalf("the same statement under a roomy cap: %v", err)
	}
}
