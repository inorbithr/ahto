package syncer

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// TestWatchFolders adds a folder, commits in it and expects the watcher to queue a sync
// with the change trigger and no other job.
func TestWatchFolders(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "README.md", "one\n", "first")
	y, err := New(settings(t), Options{Version: "test", Logger: zerolog.Nop(), Tick: time.Hour, LockWait: time.Second,
		AllowLocal: true, Watch: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(y.Close)
	y.Start()

	hour := time.Hour
	j, err := y.Add(AddRequest{URL: src, Interval: &hour})
	if err != nil {
		t.Fatal(err)
	}
	repo := wait(t, y, j.ID).Repo
	time.Sleep(100 * time.Millisecond) // the watcher reloads and records the folder
	if n := len(y.Jobs(repo)); n != 1 {
		t.Fatalf("before a change the repository has %d jobs, want the add only", n)
	}

	gittest.Commit(t, src, "README.md", "two\n", "second")
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		for _, j := range y.Jobs(repo) {
			if j.Trigger == TriggerChange {
				if j = wait(t, y, j.ID); j.State != StateDone || j.Kind != KindSync {
					t.Fatalf("the change's job finished as %+v", j)
				}
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no sync was queued after a commit")
}

func TestRefsPrint(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "README.md", "one\n", "first")
	print := func() string {
		t.Helper()
		fp, err := refsPrint(src)
		if err != nil {
			t.Fatal(err)
		}
		return fp
	}
	a := print()
	if err := os.WriteFile(filepath.Join(src, "README.md"), []byte("edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if print() != a {
		t.Fatal("a work-tree edit changed the fingerprint")
	}
	gittest.Commit(t, src, "README.md", "two\n", "second")
	b := print()
	if b == a {
		t.Fatal("a commit left the fingerprint")
	}
	gittest.Git(t, src, "tag", "v1")
	if print() == b {
		t.Fatal("a tag left the fingerprint")
	}

	// A linked worktree and a bare clone resolve to the git directory that holds refs.
	same := func(got, want string) {
		t.Helper()
		g, _ := filepath.EvalSymlinks(got)
		w, _ := filepath.EvalSymlinks(want)
		if g != w {
			t.Fatalf("commonDir = %s, want %s", got, want)
		}
	}
	wt := filepath.Join(t.TempDir(), "wt")
	gittest.Git(t, src, "worktree", "add", "-b", "side", wt)
	got, err := commonDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	same(got, filepath.Join(src, ".git"))
	bare := gittest.Bare(t, src)
	if got, err = commonDir(bare); err != nil {
		t.Fatal(err)
	}
	same(got, bare)
	if _, err := commonDir(t.TempDir()); err == nil {
		t.Fatal("an empty folder has a git directory")
	}
}
