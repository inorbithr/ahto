package source

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// codeIndexFixture is a bare mirror whose head holds what git grep treats specially: a
// symlink, a binary file, CRLF lines, a file with no final line feed, two paths with one
// blob, a file too short for a trigram, upper case and bytes outside ASCII.
func codeIndexFixture(t *testing.T) (*git.Runner, string, git.OID) {
	t.Helper()
	w := gittest.Init(t)
	write := func(p, content string) {
		if err := os.MkdirAll(filepath.Join(w, filepath.Dir(p)), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w, p), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "package a\n\n// OpenConn opens a conn.\nfunc OpenConn() {}\n// openconn again, OPENCONN loud\n")
	write("b/crlf.txt", "first line\r\nOpenConn here\r\nlast conn\r\n")
	write("b/nofinal.txt", "conn one\nconn two OpenConn")
	write("c/dup1.go", "// OpenConn twin\nvar x = 1\n")
	write("c/dup2.go", "// OpenConn twin\nvar x = 1\n")
	write("d/bin.dat", "OpenConn\x00binary\n")
	write("d/late-nul.txt", strings.Repeat("conn line\n", 900)+"\x00OpenConn after the sniff\n")
	write("e/tiny", "ab")
	write("e/utf8.md", "Ünïcode conn — OpenConn in prose\nстрока conn\n")
	write("f/many.txt", strings.Repeat("conn x\n", 40))
	write(".gitattributes", "*.lock -diff\n")
	write("g/deps.lock", "OpenConn 1.2.3\n")
	if err := os.Symlink("a.go", filepath.Join(w, "link.go")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", "-A")
	gittest.Git(t, w, "commit", "-q", "-m", "fixture")
	bare := gittest.Bare(t, w)
	var s git.Settings
	s.SetDefaults()
	r, err := git.NewRunner(s, git.Target{})
	if err != nil {
		t.Fatal(err)
	}
	return r, bare, git.OID(gittest.Git(t, bare, "rev-parse", "HEAD"))
}

// TestCodeIndexGrepMatchesGitGrep: the index answers each search with the lines, order,
// numbers and texts git grep answers, and says when it cannot.
func TestCodeIndexGrepMatchesGitGrep(t *testing.T) {
	t.Parallel()
	r, dir, head := codeIndexFixture(t)
	x, err := buildCodeIndex(t.Context(), r, dir, head, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range x.files {
		if f.path == "d/bin.dat" || f.path == "link.go" {
			t.Errorf("the index holds %s, which git grep skips", f.path)
		}
	}
	for _, tc := range []struct {
		words []string
		max   int
	}{
		{[]string{"OpenConn"}, 1000},
		{[]string{"openconn"}, 1000},
		{[]string{"conn"}, 1000},
		{[]string{"conn"}, 7},
		{[]string{"conn"}, 40},
		{[]string{"conn", "open"}, 1000},
		{[]string{"twin", "OPENCONN"}, 1000},
		{[]string{"line"}, 1000},
		{[]string{"ab"}, 1000},
		{[]string{"a"}, 1000},
		{[]string{"absent-word"}, 1000},
		{[]string{"conn", "absent"}, 1000},
		{[]string{"1.2.3"}, 1000},
		{[]string{"x = 1"}, 1000},
	} {
		want, wantFull, err := r.Grep(t.Context(), dir, head, tc.words, "", tc.max)
		if err != nil {
			t.Fatal(err)
		}
		got, more, ok := x.grep(t.Context(), tc.words, "", tc.max)
		if !ok {
			t.Errorf("%q: the index could not answer", tc.words)
			continue
		}
		if !slices.Equal(got, want) || more != wantFull {
			t.Errorf("%q max %d:\n index    %v more=%v\n git grep %v full=%v", tc.words, tc.max, got, more, want, wantFull)
		}
	}
	for _, words := range [][]string{{"Ünïcode"}, {"строка"}, {"conn", ""}, {"a\nü"}} {
		if _, _, ok := x.grep(t.Context(), words, "", 10); ok {
			t.Errorf("%q: the index answered a search git grep folds differently", words)
		}
	}
}

// TestCodeIndexTooBig: a head whose text passes the limit is marked, not kept in part.
func TestCodeIndexTooBig(t *testing.T) {
	t.Parallel()
	r, dir, head := codeIndexFixture(t)
	x, err := buildCodeIndex(t.Context(), r, dir, head, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !x.tooBig || len(x.files) != 0 || len(x.text) != 0 {
		t.Fatalf("index over the limit: tooBig=%v files=%d text=%d", x.tooBig, len(x.files), len(x.text))
	}
	if _, _, ok := x.grep(t.Context(), []string{"conn"}, "", 10); ok {
		t.Fatal("a tooBig index answered")
	}
}

// waitCodeIndex is the code index of repository id at its head, built if it is not.
func waitCodeIndex(b testing.TB, srv *Server, id string) *codeIndex {
	b.Helper()
	st, release, err := srv.acquire(b.Context())
	if err != nil {
		b.Fatal(err)
	}
	defer release()
	r := st.repos[id]
	head, err := r.Head(b.Context(), "commit")
	if err != nil {
		b.Fatal(err)
	}
	x, err := srv.codeIndex(b.Context(), st, r, head, true)
	if err != nil || x == nil || x.tooBig {
		b.Fatalf("code index: %v %v", x, err)
	}
	return x
}

// TestCodeIndexCacheKeepsALargeIndex: the code index cache keeps an index far over an
// eighth of search_memory, the limit newLRU sets for small answers. Under that limit a
// large repository's index was refused as it was built, so every search built it again
// and ran git grep, cut at its budget.
func TestCodeIndexCacheKeepsALargeIndex(t *testing.T) {
	t.Parallel()
	const bound = 1 << 20
	x := &codeIndex{text: make([]byte, bound/2), files: []indexedFile{{path: "a.go", size: bound / 2}}}
	small := newLRU(codeIndexEntries, bound)
	small.add("big", x)
	if _, ok := small.get("big"); ok {
		t.Fatal("newLRU kept a value over an eighth of its bound; the test no longer shows the refusal")
	}
	c := newWholeLRU(codeIndexEntries, bound)
	c.add("big", x)
	if v, ok := c.get("big"); !ok || v.(*codeIndex) != x {
		t.Fatal("the code index cache refused an index of half its bound")
	}
	// A second index of the same size passes the bound together: the older one goes.
	y := &codeIndex{text: make([]byte, bound/2)}
	c.add("big2", y)
	if _, ok := c.get("big"); ok {
		t.Fatal("two indexes over the bound were both kept")
	}
	if _, ok := c.get("big2"); !ok {
		t.Fatal("the newest index was not kept")
	}
}

// TestCodeIndexTooBigStopsAtLimit: a build that hits its limit on a head whose blobs fill
// git's pipe ends at once, not when git's timeout does, and keeps nothing (#1174).
func TestCodeIndexTooBigStopsAtLimit(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	for i := range 24 {
		b := make([]byte, 256<<10)
		for j := range b {
			b[j] = byte(((j*131 + i*17) ^ (j >> 5)) | 1) // text: no NUL, no repeat for git to delta
		}
		if err := os.WriteFile(filepath.Join(w, fmt.Sprintf("f%02d.txt", i)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, w, "add", "-A")
	gittest.Git(t, w, "commit", "-q", "-m", "big")
	bare := gittest.Bare(t, w)
	var s git.Settings
	s.SetDefaults()
	r, err := git.NewRunner(s, git.Target{})
	if err != nil {
		t.Fatal(err)
	}
	head := git.OID(gittest.Git(t, bare, "rev-parse", "HEAD"))
	done := make(chan *codeIndex, 1)
	go func() {
		x, err := buildCodeIndex(t.Context(), r, bare, head, 1<<20, nil)
		if err != nil {
			t.Error(err)
		}
		done <- x
	}()
	select {
	case x := <-done:
		if x == nil || !x.tooBig || len(x.text) != 0 {
			t.Fatalf("index over the limit: %+v", x)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the build did not end at its limit: it waits for a git nobody reads")
	}
}
