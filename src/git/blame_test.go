package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// Blame gives each line of a file the commit, the path and the line that git blame gives
// it, through edits, a rename and a quoted name, and the commit's author and summary.
func TestBlameMatchesGit(t *testing.T) {
	gittest.RequireGit(t)
	src := gittest.Init(t)
	write := func(name, content, author, msg string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(src, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, src, "add", "-A")
		gittest.Git(t, src, "-c", "user.name="+author, "-c", "user.email="+strings.ToLower(author)+"@example.com",
			"commit", "-q", "-m", msg)
	}
	write("a.txt", "one\ntwo\nthree\nfour\n", "Ana", "add a")
	write("a.txt", "one\nTWO\nthree\nfour\nfive\n", "Bo", "edit a")
	gittest.Git(t, src, "mv", "a.txt", "b \"q\".txt")
	write("b \"q\".txt", "zero\none\nTWO\nthree\nfour\nfive\n", "Cy", "move and edit")
	write("b \"q\".txt", "zero\none\nTWO\n3\nfour\nfive\n", "Ana", "edit again")
	head := OID(gittest.Git(t, src, "rev-parse", "HEAD"))

	r := fileRunner(t)
	b, err := r.Blame(t.Context(), filepath.Join(src, ".git"), head, `b "q".txt`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range b.Hunks {
		for i := range h.Lines {
			got = append(got, fmt.Sprintf("%s %s %d %d", h.Commit, h.Path, h.OrigLine+i, h.Line+i))
		}
	}
	var want []string
	var oid, orig, final, path string
	for l := range strings.Lines(gittest.Git(t, src, "-c", "core.quotePath=false", "blame", "--line-porcelain", string(head), "--", `b "q".txt`)) {
		l = strings.TrimSuffix(l, "\n")
		switch f := strings.Fields(l); {
		case strings.HasPrefix(l, "\t"):
			want = append(want, fmt.Sprintf("%s %s %s %s", oid, path, orig, final))
		case strings.HasPrefix(l, "filename "):
			path = unquotePath(strings.TrimPrefix(l, "filename "))
		case len(f) >= 3 && len(f[0]) == 40:
			oid, orig, final = f[0], f[1], f[2]
		}
	}
	if !slices.Equal(got, want) || len(want) != 6 {
		t.Fatalf("blame:\n%q\nwant\n%q", got, want)
	}
	if !slices.ContainsFunc(b.Hunks, func(h BlameHunk) bool { return h.Path == "a.txt" }) {
		t.Errorf("no hunk is from a.txt before the rename: %+v", b.Hunks)
	}
	if len(b.Commits) != 4 {
		t.Errorf("commits: %+v", b.Commits)
	}
	for _, c := range b.Commits {
		want := gittest.Git(t, src, "log", "-1", "--format=%an|%ae|%at|%s", string(c.OID))
		if got := fmt.Sprintf("%s|%s|%d|%s", c.Author, c.AuthorEmail, c.AuthorTime, c.Summary); got != want {
			t.Errorf("commit %s: %s, want %s", c.OID, got, want)
		}
		if root := c.Summary == "add a"; c.Boundary != root || (c.Previous == "") != root {
			t.Errorf("commit %s: boundary %v, previous %q", c.Summary, c.Boundary, c.Previous)
		}
	}

	if _, err := r.Blame(t.Context(), filepath.Join(src, ".git"), head, "nope.txt"); err == nil {
		t.Error("a missing path was blamed")
	}
	if _, err := r.Blame(t.Context(), filepath.Join(src, ".git"), head, "--help"); err == nil {
		t.Error("an option as a path was blamed")
	}

	// The parser refuses broken framing.
	a := strings.Repeat("a", 40)
	for _, bad := range [][]string{
		{"\tline"}, {"author x"}, {a + " 1 1 1", a + " 1 1 1"}, {a + " 1 1"}, {a + " x 1 1"}, {a + " 1 1 1", "author x"},
	} {
		p := &blameParser{index: map[OID]int{}}
		var err error
		for _, rec := range bad {
			if err = p.feed([]byte(rec)); err != nil {
				break
			}
		}
		if err == nil {
			_, err = p.end()
		}
		if err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestEnsureCommitGraph(t *testing.T) {
	gittest.RequireGit(t)
	src := gittest.Init(t)
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, src, "add", "-A")
	gittest.Git(t, src, "-c", "user.name=Ana", "-c", "user.email=ana@example.com", "commit", "-q", "-m", "add a")
	gd := filepath.Join(src, ".git")
	head := OID(gittest.Git(t, src, "rev-parse", "HEAD"))
	r := fileRunner(t)
	graph := filepath.Join(gd, "objects", "info", "commit-graphs")
	if _, err := os.Stat(graph); err == nil {
		t.Fatal("the fresh repository has a commit-graph")
	}
	b, err := r.Blame(t.Context(), gd, head, "a.txt")
	if err != nil || len(b.Hunks) != 1 {
		t.Fatalf("blame: %v, %d hunks", err, len(b.Hunks))
	}
	if _, err := os.Stat(graph); err != nil {
		t.Fatalf("blame wrote no commit-graph: %v", err)
	}
}

// TestBlameTooLarge: what a blame holds has a bound, by its hunks with their paths and by what the commits say. A line inside
// a hunk holds nothing.
func TestBlameTooLarge(t *testing.T) {
	ids := []string{strings.Repeat("a", 40), strings.Repeat("b", 40)}
	feed := func(p *blameParser, recs ...string) (err error) {
		for _, r := range recs {
			if err = p.feed([]byte(r)); err != nil {
				return err
			}
		}
		return nil
	}
	p := &blameParser{index: map[OID]int{}}
	if err := feed(p, ids[0]+" 1 1 400000", "\tx"); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 400_000; i++ {
		n := strconv.Itoa(i)
		if err := feed(p, ids[0]+" "+n+" "+n, "\tx"); err != nil {
			t.Fatalf("line %d of one hunk: %v", i, err)
		}
	}
	p, hunks := &blameParser{index: map[OID]int{}}, 0
	var err error
	for err == nil && hunks < 400_000 {
		hunks++
		n := strconv.Itoa(hunks)
		err = feed(p, ids[hunks%2]+" "+n+" "+n+" 1", "\tx")
	}
	if !errors.Is(err, ErrBlameTooLarge) || hunks < 100_000 || hunks > 140_000 {
		t.Errorf("%d hunks: %v", hunks, err)
	}
	for _, c := range []struct {
		path, hunks int
		want        error
	}{{40, 41_000, nil}, {1000, 41_000, ErrBlameTooLarge}} { // a large real file has 41,000 hunks
		p = &blameParser{index: map[OID]int{}}
		err = feed(p, ids[0]+" 1 1 1", "filename "+strings.Repeat("p", c.path), "\tx", ids[1]+" 2 2 1", "filename "+strings.Repeat("p", c.path), "\tx")
		for i := 3; err == nil && i <= c.hunks; i++ {
			n := strconv.Itoa(i)
			err = feed(p, ids[i%2]+" "+n+" "+n+" 1", "\tx")
		}
		if !errors.Is(err, c.want) {
			t.Errorf("%d hunks with a path of %d bytes: %v, want %v", c.hunks, c.path, err, c.want)
		}
	}
	p = &blameParser{index: map[OID]int{}}
	err = feed(p, ids[0]+" 1 1 1")
	for i := 0; err == nil && i < 32; i++ {
		err = feed(p, "summary "+strings.Repeat("s", 1<<20))
	}
	if !errors.Is(err, ErrBlameTooLarge) {
		t.Errorf("long summaries: %v", err)
	}
}
