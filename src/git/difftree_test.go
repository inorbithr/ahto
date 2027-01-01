package git

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// The parser reads the framing of `diff-tree --stdin -z --raw` and refuses a broken one.
func TestDiffParser(t *testing.T) {
	zero := strings.Repeat("0", 40)
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	in := strings.Join([]string{
		a, ":000000 100644 " + zero + " " + b + " A", "new file",
		b, ":100644 100755 " + b + " " + b + " M", "x", ":120000 000000 " + a + " " + zero + " D", "l",
	}, "\x00") + "\x00"
	var got []string
	p := &diffParser{fn: func(c Change) error {
		got = append(got, string(c.Commit[:1])+" "+string(c.Status)+" "+c.OldMode+" "+c.NewMode+" "+string(c.Path))
		return nil
	}}
	for rec := range strings.SplitSeq(strings.TrimSuffix(in, "\x00"), "\x00") {
		if err := p.feed([]byte(rec)); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"a A 000000 100644 new file", "b M 100644 100755 x", "b D 120000 000000 l"}
	if err := p.end(); err != nil || !slices.Equal(got, want) {
		t.Fatalf("parsed %q, %v; want %q", got, err, want)
	}
	for _, bad := range [][]string{{":000000 100644 " + zero + " " + b + " A"}, {a, ":1 2 3"}, {"not an id"}} {
		p := &diffParser{fn: func(Change) error { return nil }}
		var err error
		for _, rec := range bad {
			if err = p.feed([]byte(rec)); err != nil {
				break
			}
		}
		if err == nil {
			err = p.end()
		}
		if err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	p = &diffParser{fn: func(Change) error { return nil }}
	if err := p.feed([]byte(a)); err != nil {
		t.Fatal(err)
	}
	if err := p.feed([]byte(":000000 100644 " + zero + " " + b + " A")); err != nil {
		t.Fatal(err)
	}
	if p.end() == nil {
		t.Error("a change with no path was accepted")
	}
}

// DiffTree against real git: a root commit against the empty tree, a delete, a mode
// change, a type change, a merge against its first parent, and an empty commit with no
// call.
func TestDiffTree(t *testing.T) {
	w := gittest.Init(t)
	root := gittest.Commit(t, w, "a.txt", "one\n", "root")
	gittest.Git(t, w, "checkout", "-q", "-b", "dev")
	gittest.Commit(t, w, "dev.txt", "dev\n", "dev")
	gittest.Git(t, w, "checkout", "-q", "main")
	if err := os.Symlink("a.txt", filepath.Join(w, "l")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", "l")
	gittest.Git(t, w, "update-index", "--chmod=+x", "a.txt")
	gittest.Git(t, w, "commit", "-q", "-m", "mode and link")
	second := gittest.Git(t, w, "rev-parse", "HEAD")
	gittest.Git(t, w, "rm", "-q", "l")
	gittest.Commit(t, w, "l", "file now\n", "type change")
	third := gittest.Git(t, w, "rev-parse", "HEAD")
	gittest.Git(t, w, "merge", "-q", "--no-ff", "-m", "merge", "dev")
	merge := gittest.Git(t, w, "rev-parse", "HEAD")
	gittest.Git(t, w, "commit", "-q", "--allow-empty", "-m", "empty")
	empty := gittest.Git(t, w, "rev-parse", "HEAD")

	pairs := []DiffPair{{Commit: OID(root)}, {Commit: OID(second), Parent: OID(root)},
		{Commit: OID(third), Parent: OID(second)}, {Commit: OID(merge), Parent: OID(third)},
		{Commit: OID(empty), Parent: OID(merge)}}
	var got []string
	err := fileRunner(t).DiffTree(t.Context(), filepath.Join(w, ".git"), pairs, func(c Change) error {
		got = append(got, string(c.Commit[:7])+" "+string(c.Status)+" "+c.OldMode+" "+c.NewMode+" "+string(c.Path))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		root[:7] + " A 000000 100644 a.txt",
		second[:7] + " M 100644 100755 a.txt", second[:7] + " A 000000 120000 l",
		third[:7] + " T 120000 100644 l",
		merge[:7] + " A 000000 100644 dev.txt",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("changes\n%q\nwant\n%q", got, want)
	}
}

// .gitmodules is read as data: include.path is not followed, credentials are stripped,
// a relative URL stays as written.
func TestGitmodules(t *testing.T) {
	w := gittest.Init(t)
	evil := filepath.Join(t.TempDir(), "evil.cfg")
	if err := os.WriteFile(evil, []byte("[submodule \"evil\"]\n\tpath = evil\n\turl = https://evil.example/x.git\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := "[include]\n\tpath = " + evil + "\n" +
		"[submodule \"ext\"]\n\tpath = ext\n\turl = https://user:s3cret@example.com/ext.git\n\tbranch = main\n" +
		"[submodule \"rel\"]\n\tpath = third_party/rel\n\turl = ../rel.git\n"
	gittest.Commit(t, w, ".gitmodules", body, "modules")
	blob := gittest.Git(t, w, "rev-parse", "HEAD:.gitmodules")
	subs, err := fileRunner(t).Gitmodules(t.Context(), filepath.Join(w, ".git"), OID(blob))
	if err != nil {
		t.Fatal(err)
	}
	want := []Submodule{{Name: "ext", Path: "ext", URL: "https://example.com/ext.git", Branch: "main"},
		{Name: "rel", Path: "third_party/rel", URL: "../rel.git"}}
	if !slices.Equal(subs, want) {
		t.Fatalf("submodules %+v, want %+v", subs, want)
	}
	// 1.2 MB of file, 1 GB of answer.
	gittest.Commit(t, w, ".gitmodules", "[submodule \""+strings.Repeat("n", 1<<20)+"\"]\n"+strings.Repeat("\tpath = a\n", 1000), "a long name")
	if subs, err := fileRunner(t).Gitmodules(t.Context(), filepath.Join(w, ".git"), OID(gittest.Git(t, w, "rev-parse", "HEAD:.gitmodules"))); err == nil {
		t.Errorf("a name git repeats for each key: %d submodules", len(subs))
	}
	if got := ParseGitmodules([]byte("submodule.a.url\ngit@example.com:o/r.git\x00submodule.noval\x00core.bare\nfalse\x00")); len(got) != 1 || got[0].Name != "a" {
		t.Fatalf("parse: %+v", got)
	}
}

// NumStat against real git: a root commit, an edit, a binary file, a delete, and a merge
// against its first parent only.
func TestNumStat(t *testing.T) {
	w := gittest.Init(t)
	root := gittest.Commit(t, w, "a.txt", "one\ntwo\n", "root")
	gittest.Git(t, w, "checkout", "-q", "-b", "dev")
	gittest.Commit(t, w, "dev.txt", "dev\n", "dev")
	gittest.Git(t, w, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(w, "b.bin"), []byte{0, 1, 2, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", "b.bin")
	edit := gittest.Commit(t, w, "a.txt", "one\nthree\nfour\n", "edit")
	gittest.Git(t, w, "rm", "-q", "a.txt")
	gittest.Git(t, w, "commit", "-q", "-m", "delete")
	del := gittest.Git(t, w, "rev-parse", "HEAD")
	gittest.Git(t, w, "merge", "-q", "--no-ff", "-m", "merge", "dev")
	merge := gittest.Git(t, w, "rev-parse", "HEAD")
	dir := filepath.Join(w, ".git")
	r := fileRunner(t)
	for _, c := range []struct {
		commit, parent string
		want           map[string]Stat
	}{
		{root, "", map[string]Stat{"a.txt": {Added: 2}}},
		{edit, root, map[string]Stat{"a.txt": {Added: 2, Deleted: 1}, "b.bin": {Binary: true}}},
		{del, edit, map[string]Stat{"a.txt": {Deleted: 3}}},
		{merge, del, map[string]Stat{"dev.txt": {Added: 1}}},
	} {
		got, err := r.NumStat(t.Context(), dir, OID(c.commit), OID(c.parent))
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.commit[:7], got, c.want)
		}
	}
	for _, bad := range []string{"1\t2", "x\t2\tp", "-\t3\tp", "1\t2\t"} {
		if _, _, err := parseNumStat([]byte(bad)); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

// Patch reads at most max bytes: git is stopped at the cap, the text ends on a whole line
// and truncated says so; a diff that fits is whole (issue 1122).
func TestPatchIsCapped(t *testing.T) {
	w := gittest.Init(t)
	root := gittest.Commit(t, w, "a.txt", "one\n", "root")
	big := strings.Repeat("a line of a large vendored file\n", 200_000) // 6 MB
	head := gittest.Commit(t, w, "vendor/big.txt", big, "vendor")
	r, gd := fileRunner(t), filepath.Join(w, ".git")
	ctx := t.Context()

	whole, cut, err := r.Patch(ctx, gd, OID(head), OID(root), "", len(big)*2)
	if err != nil || cut || !strings.Contains(whole, "+a line of a large vendored file\n") || len(whole) <= len(big) {
		t.Fatalf("whole: cut %v, %d bytes, %v", cut, len(whole), err)
	}
	got, cut, err := r.Patch(ctx, gd, OID(head), OID(root), "", 4096)
	if err != nil || !cut || len(got) > 4096 || !strings.HasSuffix(got, "\n") || !strings.HasPrefix(got, "diff --git") {
		t.Fatalf("capped: cut %v, %d bytes, %v", cut, len(got), err)
	}
	// RunCapped itself returns the first max bytes of a stream far larger than the cap.
	out, cut, err := r.RunCapped(ctx, gd, 100, "cat-file", "blob", head+":vendor/big.txt")
	if err != nil || !cut || len(out) != 100 {
		t.Fatalf("RunCapped: cut %v, %d bytes, %v", cut, len(out), err)
	}
	if _, _, err := r.RunCapped(ctx, gd, 0, "status"); err == nil {
		t.Error("RunCapped with cap 0 was accepted")
	}
}

// Hostile arguments are refused or harmless: an id that is an option, and paths that start
// with a dash or climb out.
func TestPatchHostileArguments(t *testing.T) {
	w := gittest.Init(t)
	root := gittest.Commit(t, w, "a.txt", "one\n", "root")
	head := gittest.Commit(t, w, "-x.txt", "two\n", "dash")
	r, gd := fileRunner(t), filepath.Join(w, ".git")
	out := filepath.Join(t.TempDir(), "pwned")
	for _, c := range [][2]string{{"--output=" + out, root}, {head, "--output=" + out}, {"-p", ""}} {
		if _, _, err := r.Patch(t.Context(), gd, OID(c[0]), OID(c[1]), "", 1000); err == nil {
			t.Errorf("Patch(%q, %q) was accepted", c[0], c[1])
		}
	}
	for _, p := range []string{"--output=" + out, "-x.txt", "../a.txt", "../../etc/passwd", "--help"} {
		got, _, err := r.Patch(t.Context(), gd, OID(head), OID(root), p, 1000)
		if p == "-x.txt" { // a literal path that exists: found as a path, not as an option
			if err != nil || !strings.Contains(got, "-x.txt") {
				t.Errorf("path %q: %q, %v", p, got, err)
			}
			continue
		}
		if err == nil && got != "" {
			t.Errorf("path %q gave a diff: %q", p, got)
		}
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("an argument wrote a file")
	}
}
