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

// TestKeptAnswer: an answer comes back for the same call, question and snapshot only; a damaged
// file and dropAnswers leave none, and dropAnswers leaves the other kinds of kept file.
func TestKeptAnswer(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.go", "package a\n", "a")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	r, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if r.KeepAnswer("GetFile", "k", []byte("x")) {
		t.Error("an answer of a call that is not kept was written")
	}
	if !r.KeepAnswer("stats", "k", []byte("answer")) {
		t.Fatal("the answer was not written")
	}
	if b, ok := r.KeptAnswer("stats", "k"); !ok || string(b) != "answer" {
		t.Errorf("kept answer %q, %v", b, ok)
	}
	if _, ok := r.KeptAnswer("stats", "other"); ok {
		t.Error("another question got the answer")
	}
	at := r.Snapshot
	r.Snapshot = "another"
	if _, ok := r.KeptAnswer("stats", "k"); ok {
		t.Error("another snapshot got the answer")
	}
	r.Snapshot = at
	p := e.keptPath(answerKinds["stats"], r.Row.RepoID)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)-6] ^= 1
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.KeptAnswer("stats", "k"); ok {
		t.Error("a damaged file answered")
	}
	if !e.writeRustFile(r, "tree", nil) || !r.KeepAnswer("GetTree", "k", nil) {
		t.Fatal("the files were not written")
	}
	e.dropAnswers()
	if _, ok := r.KeptAnswer("GetTree", "k"); ok {
		t.Error("dropAnswers left an answer")
	}
	if e.readRustFile(r, "tree") == nil {
		t.Error("dropAnswers took the Rust rows")
	}
}
