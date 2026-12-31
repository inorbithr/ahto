package source

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/semaphore"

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

// TestCodeIndexLargeFile: of a file over an eighth of the limit of the index only the start is read. A binary one leaves the index as it is,
// a text makes the search go on without it. Not parallel: it counts what the process allocates.
func TestCodeIndexLargeFile(t *testing.T) {
	r, _, _ := codeIndexFixture(t)
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.go", "package a\n", "a small file")
	const size, limit = 32 << 20, 128 << 20
	gittest.Commit(t, w, "large.bin", "\x00"+strings.Repeat("a", size), "a large binary file")
	build := func() (*codeIndex, uint64) {
		t.Helper()
		dir, head := gittest.Bare(t, w), git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		x, err := buildCodeIndex(t.Context(), r, dir, head, limit, nil)
		runtime.ReadMemStats(&after)
		if err != nil {
			t.Fatal(err)
		}
		return x, after.TotalAlloc - before.TotalAlloc
	}
	x, took := build()
	if _, ok := x.textOf("a.go"); !ok || x.tooBig {
		t.Errorf("beside a large binary file: too big %v, a.go in the index %v", x.tooBig, ok)
	}
	if _, ok := x.textOf("large.bin"); ok {
		t.Error("the binary file is in the index")
	}
	if took > size/2 {
		t.Errorf("a file of %d bytes took %d", size, took)
	}
	gittest.Commit(t, w, "large.txt", strings.Repeat("a line\n", size/7), "a large text")
	if x, took := build(); !x.tooBig || took > size/2 {
		t.Errorf("with a large text: too big %v, %d bytes taken", x.tooBig, took)
	}
}

// TestCodeIndexOverTheLimitHoldsNothing: blobs over the limit together are counted before any text is held. Text over it takes no
// memory and asks no room of other indexes; little text among many binary files gives the index it gives without a limit. Not parallel:
// it counts what the process allocates.
func TestCodeIndexOverTheLimitHoldsNothing(t *testing.T) {
	r, _, _ := codeIndexFixture(t)
	const size, limit = 1 << 20, 32 << 20
	repo := func(sep string) (string, git.OID) {
		w := gittest.Init(t)
		for i := range limit/size + 8 {
			text := fmt.Sprintf("%07d", i) + sep + strings.Repeat("a line\n", size/7)
			if i%10 == 0 {
				text = fmt.Sprintf("small text %d\n", i)
			}
			if err := os.WriteFile(filepath.Join(w, fmt.Sprintf("f%02d", i)), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		gittest.Git(t, w, "add", "-A")
		gittest.Git(t, w, "commit", "-q", "-m", "many files")
		return gittest.Bare(t, w), git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	}
	build := func(dir string, head git.OID, limit int64) (x *codeIndex, took uint64, asked int64) {
		t.Helper()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		x, err := buildCodeIndex(t.Context(), r, dir, head, limit, func(n int64) bool { asked = max(asked, n); return true })
		runtime.ReadMemStats(&after)
		if err != nil {
			t.Fatal(err)
		}
		return x, after.TotalAlloc - before.TotalAlloc, asked
	}
	dir, head := repo("\n")
	if x, took, asked := build(dir, head, limit); !x.tooBig || took > limit/2 || asked != 0 {
		t.Errorf("text over the limit: too big %v, %d bytes taken, room for %d asked", x.tooBig, took, asked)
	}
	dir, head = repo("\x00")
	want, _, _ := build(dir, head, 0)
	x, took, asked := build(dir, head, limit)
	if len(want.files) != 4 || !reflect.DeepEqual(x, want) {
		t.Errorf("small texts among binary files: %d files, too big %v; without a limit %d", len(x.files), x.tooBig, len(want.files))
	}
	if took > limit/2 || asked != int64(len(want.text)) {
		t.Errorf("small texts among binary files: %d bytes taken, room for %d asked; the text has %d", took, asked, len(want.text))
	}
}

// TestHitCountsOnce: the ranges of a hit in a line full of the word take one pass. 2 MB took a minute and more when each
// match counted from the start of the line.
func TestHitCountsOnce(t *testing.T) {
	start := time.Now()
	h := newCodeMatcher([]string{"ab"}).hit(git.GrepLine{Path: "a.txt", Line: 1, Text: "ü" + strings.Repeat("ab ", 700_000)})
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("one hit took %v", took)
	}
	if r := h.GetRanges(); len(r) != 133 || r[0].GetStart() != 1 || r[132].GetStart() != 397 || r[132].GetEnd() != 399 {
		t.Errorf("%d ranges: %v", len(h.GetRanges()), h.GetRanges())
	}
}

// TestGrepLongLine: of a very long line a hit keeps the part with the first word, the same from the index as from git grep.
func TestGrepLongLine(t *testing.T) {
	r, _, _ := codeIndexFixture(t)
	w := gittest.Init(t)
	fill := strings.Repeat("ü ", 100_000)
	gittest.Commit(t, w, "long.txt", "start\n"+fill+"the NEEDLE is here, one needle\n"+strings.Repeat("needle ", 100_000)+"\nneedle "+fill, "long lines")
	head := git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	dir := gittest.Bare(t, w)
	x, err := buildCodeIndex(t.Context(), r, dir, head, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, words := range [][]string{{"needle"}, {"one", "needle"}, {"zz\nneedle"}} {
		got, _, ok := x.grep(t.Context(), words, "long.txt", 10)
		want, _, err := r.Grep(t.Context(), dir, head, words, "long.txt", 10)
		if !ok || err != nil || len(want) == 0 || !slices.Equal(got, want) {
			t.Fatalf("%q: %d lines from the index, %d from git grep, %v", words, len(got), len(want), err)
		}
		for _, l := range got {
			if len(l.Text) > 8<<10 || !utf8.ValidString(l.Text) || !strings.Contains(strings.ToLower(l.Text), "needle") {
				t.Errorf("%q, line %d: %d bytes kept", words, l.Line, len(l.Text))
			}
			h := newCodeMatcher(words).hit(l)
			if !h.GetCut() || len(h.GetRanges()) == 0 {
				t.Errorf("%q, line %d: cut %v, %d ranges", words, l.Line, h.GetCut(), len(h.GetRanges()))
			}
		}
	}
}

// TestGrepOverTheBudget: a search in a file larger than the budget for copies waits for all of it, not for ever. Not parallel: it
// makes the budget smaller.
func TestGrepOverTheBudget(t *testing.T) {
	size, budget := lowerBytes, lowered
	lowerBytes, lowered = freeRead, semaphore.NewWeighted(freeRead)
	t.Cleanup(func() { lowerBytes, lowered = size, budget })
	text := []byte(strings.Repeat("a line\n", freeRead/3) + "the needle\n")
	x := &codeIndex{text: text, files: []indexedFile{{path: "a.txt", size: len(text), bloom: newIndexBuilder(0).bloom(text)}, {path: "b.txt", size: len(text), bloom: newIndexBuilder(0).bloom(text)}}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, most := range []int{1, 10, 10} { // the first ends inside the second file: what it took is given back
		if lines, more, ok := x.grep(ctx, []string{"needle"}, "", most); !ok || len(lines) != min(most, 2) || more != (most == 1) {
			t.Errorf("at most %d: %d lines, more %v, ok %v, %v", most, len(lines), more, ok, ctx.Err())
		}
	}
}
