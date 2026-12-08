package lake

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

// A write open empties tmp/ but keeps the spill folders of a process that runs: an engine of
// the gateway spills there while a crawl opens the lake (#1209). A dead pid's folder goes.
func TestWriteOpenKeepsLiveSpillFolders(t *testing.T) {
	var s Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := Open(t.Context(), s, Write)
	if err != nil {
		t.Fatal(err)
	}
	tmp := l.TmpDir()
	live := filepath.Join(tmp, SpillPrefix+strconv.Itoa(os.Getpid())+"-x")
	dead := filepath.Join(tmp, SpillPrefix+"2147483646-x")
	other := filepath.Join(tmp, "scratch")
	for _, d := range []string{live, dead, other} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l, err = Open(t.Context(), s, Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	for d, want := range map[string]bool{live: true, dead: runtime.GOOS == "windows", other: false} { // Windows cannot tell a dead pid
		if _, err := os.Stat(d); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(d), err == nil, want)
		}
	}
}
