package query_test

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
)

// WarmRust carries on after a repository whose derive fails: the repository first in the list
// fails (its engine is closed), the one after it is still warm, and the error comes back.
func TestWarmRustContinuesAfterAFailingRepository(t *testing.T) {
	w := laketest.TempLake(t)
	s := w.Settings()
	src := gittest.Init(t)
	gittest.Commit(t, src, "src/lib.rs", "mod hidden;\npub mod api;\n", "lib")
	gittest.Commit(t, src, "src/hidden.rs", "pub fn leak() {}\n", "hidden")
	gittest.Commit(t, src, "src/api.rs", "pub fn open() {}\n", "api")
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := query.Derive(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if _, err := parse.Run(t.Context(), w, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
		t.Fatal(err)
	}
	l := laketest.ReopenRead(t, w)
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	dead, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	bad, err := dead.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: "a-bad"})
	if err != nil {
		t.Fatal(err)
	}
	_ = dead.Close()
	good, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: "b-good"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "git", "-C", src, "rev-parse", "HEAD^{tree}").Output()
	if err != nil {
		t.Fatal(err)
	}
	tree := strings.TrimSpace(string(out))
	query.StoreHeadFilesForTest(bad, tree)
	query.StoreHeadFilesForTest(good, tree)
	err = e.WarmRust(t.Context(), []*query.Repo{bad, good})
	if err == nil || !strings.Contains(err.Error(), "a-bad") {
		t.Fatalf("WarmRust error = %v; want the failing repository's", err)
	}
	if !query.RustWarmForTest(good, tree) {
		t.Fatal("the repository after the failing one was not warmed")
	}
}

// The Rust rows of the head tree are kept in warm/ and read back at the next start of the same
// snapshot (no derive); a moved snapshot derives again; a damaged, cut or old-format file is
// ignored and rewritten (#1429).
func TestRustRowsKeptAcrossRestart(t *testing.T) {
	w := laketest.TempLake(t)
	s := w.Settings()
	src := gittest.Init(t)
	gittest.Commit(t, src, "src/lib.rs", "mod hidden;\npub mod api;\n", "lib")
	gittest.Commit(t, src, "src/hidden.rs", "pub fn leak() {}\n", "hidden")
	gittest.Commit(t, src, "src/api.rs", "pub fn open() {}\n", "api")
	var id string
	crawlParse := func(l *lake.Lake) {
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		id = res.RepoID
		if _, err := query.Derive(t.Context(), l); err != nil {
			t.Fatal(err)
		}
		if _, err := parse.Run(t.Context(), l, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
			t.Fatal(err)
		}
	}
	crawlParse(w)
	headTree := func() string {
		out, err := exec.CommandContext(t.Context(), "git", "-C", src, "rev-parse", "HEAD^{tree}").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	// start is one start of the gateway: a new engine over the lake, the Rust warm-up of the head.
	start := func() (*query.Engine, *query.Repo, string) {
		l, err := lake.Open(t.Context(), s, lake.Read)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		e, err := query.Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		r, err := e.Repo(lake.RepositoryRow{RepoID: id, DisplayName: "rust-repo"})
		if err != nil {
			t.Fatal(err)
		}
		tree := headTree()
		query.StoreHeadFilesForTest(r, tree)
		if err := e.WarmRust(t.Context(), []*query.Repo{r}); err != nil {
			t.Fatal(err)
		}
		return e, r, tree
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	e1, r1, tree := start()
	if query.RustDerivesForTest(e1) != 1 || query.RustFilesForTest(e1) != 0 {
		t.Fatalf("first start: %d derives, %d files; want 1 and 0", query.RustDerivesForTest(e1), query.RustFilesForTest(e1))
	}
	want := query.RustRowsForTest(r1, tree)
	if len(want) == 0 {
		t.Fatal("no Rust rows derived: the test lake has hidden items")
	}
	path, _ := query.KeptPathsForTest(e1, id)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no kept file after the first start: %v", err)
	}

	e2, r2, _ := start()
	if query.RustDerivesForTest(e2) != 0 || query.RustFilesForTest(e2) != 1 {
		t.Fatalf("second start: %d derives, %d files; want 0 and 1", query.RustDerivesForTest(e2), query.RustFilesForTest(e2))
	}
	if got := query.RustRowsForTest(r2, tree); !slices.Equal(got, want) {
		t.Errorf("kept rows = %v, want %v", got, want)
	}

	// Files that must not be trusted.
	fix := func(b []byte) []byte {
		binary.LittleEndian.PutUint32(b[len(b)-4:], crc32.ChecksumIEEE(b[:len(b)-4]))
		return b
	}
	flipped := append([]byte(nil), good...)
	flipped[len(flipped)/2] ^= 0xff
	oldVersion := fix(append([]byte(nil), good...))
	binary.LittleEndian.PutUint32(oldVersion[4:], 0)
	oldVersion = fix(oldVersion)
	otherSchema := append([]byte(nil), good...)
	otherSchema[8] ^= 1
	for name, bad := range map[string][]byte{
		"flipped": flipped, "truncated": good[:len(good)/2], "empty": {},
		"old version": oldVersion, "other schema": fix(otherSchema), "not ours": []byte("hello"),
	} {
		if err := os.WriteFile(path, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		e, r, _ := start()
		if query.RustDerivesForTest(e) != 1 || query.RustFilesForTest(e) != 0 {
			t.Errorf("%s: %d derives, %d files; want 1 and 0", name, query.RustDerivesForTest(e), query.RustFilesForTest(e))
		}
		if got := query.RustRowsForTest(r, tree); !slices.Equal(got, want) {
			t.Errorf("%s: rows = %v, want %v", name, got, want)
		}
		if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, good) {
			t.Errorf("%s: file not rewritten as it was (%d bytes, err %v)", name, len(b), err)
		}
	}

	// The snapshot moves (a new commit, crawled and parsed): the old file is not used.
	gittest.Commit(t, src, "src/more.rs", "pub fn more() {}\n", "more")
	w2 := laketest.OpenWrite(t, s)
	crawlParse(w2)
	if err := w2.Close(); err != nil {
		t.Fatal(err)
	}
	e3, _, tree3 := start()
	if tree3 == tree {
		t.Fatal("the tree did not change")
	}
	if query.RustDerivesForTest(e3) != 1 || query.RustFilesForTest(e3) != 0 {
		t.Errorf("moved snapshot: %d derives, %d files; want 1 and 0", query.RustDerivesForTest(e3), query.RustFilesForTest(e3))
	}
}
