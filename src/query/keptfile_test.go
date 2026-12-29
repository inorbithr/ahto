package query

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// PruneKept removes the kept files of repositories the manifest no longer holds, and nothing
// else: a present repository's files, a symbolic link, a folder and foreign names stay (#1430).
func TestPruneKeptRemovesOnlyRemovedRepositories(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	var ids []string
	for _, f := range []string{"a", "b", "c"} {
		src := gittest.Init(t)
		gittest.Commit(t, src, f, f+"\n", f)
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.RepoID)
	}
	open := func() *Engine {
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		return e
	}
	// The kept file for every repository, as a start writes them.
	e := open()
	warm := filepath.Join(e.dir, "warm")
	if err := os.MkdirAll(warm, 0o750); err != nil {
		t.Fatal(err)
	}
	touch := func(p string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range ids {
		for _, k := range keptKinds {
			touch(e.keptPath(k, id))
		}
	}
	// Remove b from the lake; a new engine sees the manifest without it.
	if _, err := crawl.Remove(t.Context(), l, ids[1]); err != nil {
		t.Fatal(err)
	}
	e = open()
	outside := filepath.Join(t.TempDir(), "outside.bin")
	touch(outside)
	link := filepath.Join(warm, "rust-0123456789abcdef.bin")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	stranger := filepath.Join(warm, "rust-fedcba9876543210.bin") // a hash no repository has
	touch(stranger)
	notes := filepath.Join(warm, "notes.txt")
	touch(notes)
	odd := filepath.Join(warm, "rust-short.bin")
	touch(odd)
	dirName := filepath.Join(warm, "rust-aaaaaaaaaaaaaaaa.bin")
	if err := os.Mkdir(dirName, 0o750); err != nil {
		t.Fatal(err)
	}

	// c is passed as still served, though the manifest says it too is present: both stay. Only
	// b's files and the stranger's go.
	if n := e.PruneKept([]string{ids[2]}); n != len(keptKinds)+1 {
		t.Errorf("PruneKept removed %d files, want %d", n, len(keptKinds)+1)
	}
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	for _, k := range keptKinds {
		for i, id := range ids {
			if got, want := exists(e.keptPath(k, id)), i != 1; got != want {
				t.Errorf("%s file of repository %d exists = %v, want %v", k.prefix, i, got, want)
			}
		}
	}
	for name, p := range map[string]string{"link": link, "link target": outside, "notes": notes, "short name": odd, "folder": dirName} {
		if !exists(p) {
			t.Errorf("%s was removed", name)
		}
	}
	if exists(stranger) {
		t.Error("the file of a hash no repository has stays")
	}
	if n := e.PruneKept(nil); n != 0 {
		t.Errorf("a second prune removed %d files, want 0", n)
	}
}
