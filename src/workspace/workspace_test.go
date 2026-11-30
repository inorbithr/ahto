package workspace

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// newWS is a Workspace with a default local runner and the cap max.
func newWS(t *testing.T, max int64) *Workspace {
	t.Helper()
	var s git.Settings
	s.SetDefaults()
	r, err := git.NewRunner(s, git.Target{})
	if err != nil {
		t.Fatal(err)
	}
	return New(r, max)
}

// write puts content at file under dir with mode perm.
func write(t *testing.T, dir, file, content string, perm os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, perm); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, dir, file, target string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
}

// binary is content git takes for binary: it holds NUL bytes.
func binary(seed byte) string {
	b := make([]byte, 4096)
	for i := range b {
		b[i] = byte(i*7) ^ seed
	}
	return string(b)
}

// fixture is a repository with one commit that holds text, binary, executable,
// symbolic link, nested and ignored-but-tracked files, an untracked .env, and ignored
// build output. It returns the folder and the commit.
func fixture(t *testing.T, format string) (string, git.OID) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fixtures need symbolic links and file modes")
	}
	dir := gittest.Init(t, "--object-format="+format)
	long := strings.Repeat("a line that makes the file long enough to find as renamed\n", 20)
	write(t, dir, "a.txt", "one\ntwo\nthree\n", 0o644)
	write(t, dir, "b.txt", "bee\n", 0o644)
	write(t, dir, "del.txt", "going away\n", 0o644)
	write(t, dir, "ren.txt", long, 0o644)
	write(t, dir, "bin.dat", binary(1), 0o644)
	write(t, dir, "run.sh", "#!/bin/sh\necho hi\n", 0o644)
	write(t, dir, "sub/c.txt", "see\n", 0o644)
	write(t, dir, ".gitignore", "build/\n*.log\n.env\n", 0o644)
	write(t, dir, "keep.log", "tracked although ignored\n", 0o644)
	symlink(t, dir, "link", "a.txt")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "add", "-f", "keep.log")
	gittest.Git(t, dir, "commit", "-q", "-m", "base")
	write(t, dir, ".env", "SECRET=hunter2\n", 0o600)
	return dir, git.OID(gittest.Git(t, dir, "rev-parse", "HEAD"))
}

// unpack bundles HEAD of repo and unpacks it in a new folder.
func unpack(t *testing.T, w *Workspace, repo string) (string, git.OID) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "in.bundle")
	oid, err := w.Bundle(t.Context(), repo, "HEAD", out)
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(t.TempDir(), "work")
	got, err := w.Unpack(t.Context(), out, work)
	if err != nil {
		t.Fatal(err)
	}
	if got != oid {
		t.Fatalf("Unpack gave %s; Bundle gave %s", got, oid)
	}
	return work, oid
}

// snapshot is every file under dir but .git and skip, as kind, mode and content.
func snapshot(t *testing.T, dir string, skip ...string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if rel == ".git" || slices.ContainsFunc(skip, func(s string) bool { return rel == s || strings.HasPrefix(rel, s+"/") }) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			m[rel] = "link " + target
		case d.Type().IsRegular():
			b, err := os.ReadFile(p) //nolint:gosec // a test fixture
			if err != nil {
				return err
			}
			m[rel] = info.Mode().Perm().String()[3:4] + " " + string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// state is what Apply must leave as it was when it refuses.
func state(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	b.WriteString(gittest.Git(t, dir, "rev-parse", "HEAD"))
	b.WriteString(gittest.Git(t, dir, "status", "--porcelain", "--untracked-files=all", "--ignored"))
	b.WriteString(gittest.Git(t, dir, "ls-files", "-s"))
	snap := snapshot(t, dir)
	for _, k := range slices.Sorted(maps.Keys(snap)) {
		b.WriteString(k + "=" + snap[k] + "\n")
	}
	return b.String()
}

func TestRoundTrip(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			w := newWS(t, 0)
			repo, base := fixture(t, format)
			work, oid := unpack(t, w, repo)
			if oid != base {
				t.Fatalf("Bundle gave %s; HEAD is %s", oid, base)
			}
			if got := gittest.Git(t, work, "rev-parse", BaseRef); got != string(base) {
				t.Errorf("%s is %s; want %s", BaseRef, got, base)
			}
			if got := gittest.Git(t, work, "rev-parse", "--abbrev-ref", "HEAD"); got != "HEAD" {
				t.Errorf("HEAD is on %s; want it detached", got)
			}
			if p, err := w.Patch(t.Context(), work, base); err != nil || len(p) != 0 {
				t.Fatalf("Patch of an untouched folder = %q, %v; want empty", p, err)
			}

			// The run edits, adds, deletes, renames, rewrites a binary, makes a file
			// executable, adds a symbolic link, commits one change, and leaves build
			// output that .gitignore names.
			write(t, work, "a.txt", "one\n2\nthree\n", 0o644)
			write(t, work, "new/file.txt", "brand new\n", 0o644)
			write(t, work, "new.bin", binary(9), 0o644)
			if err := os.Remove(filepath.Join(work, "del.txt")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(work, "ren.txt"), filepath.Join(work, "moved.txt")); err != nil {
				t.Fatal(err)
			}
			write(t, work, "bin.dat", binary(2), 0o644)
			if err := os.Chmod(filepath.Join(work, "run.sh"), 0o755); err != nil {
				t.Fatal(err)
			}
			symlink(t, work, "sub/up", "../b.txt")
			write(t, work, "b.txt", "bee committed\n", 0o644)
			gittest.Git(t, work, "commit", "-q", "-m", "run", "--", "b.txt")
			write(t, work, "build/out.o", "object code\n", 0o644)
			write(t, work, "debug.log", "noise\n", 0o644)

			patch, err := w.Patch(t.Context(), work, base)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{"build/out.o", "debug.log", "GIT binary patch", "rename from ren.txt", "new mode 100755", "new file mode 120000"} {
				if want := !strings.HasPrefix(s, "build") && s != "debug.log"; bytes.Contains(patch, []byte(s)) != want {
					t.Errorf("patch has %q = %v; want %v", s, !want, want)
				}
			}
			if err := w.Apply(t.Context(), repo, base, patch); err != nil {
				t.Fatalf("Apply: %v\n%s", err, patch)
			}
			got := snapshot(t, repo, ".env")
			want := snapshot(t, work, "build", "debug.log")
			if !maps.Equal(got, want) {
				t.Errorf("the repository after Apply differs from the run's folder:\n got %v\nwant %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
				for k := range want {
					if got[k] != want[k] {
						t.Errorf("%s: got %q, want %q", k, got[k], want[k])
					}
				}
			}
			if head := gittest.Git(t, repo, "rev-parse", "HEAD"); head != string(base) {
				t.Errorf("Apply moved HEAD to %s", head)
			}
			staged := gittest.Git(t, repo, "diff", "--cached", "--name-only")
			if !strings.Contains(staged, "moved.txt") || gittest.Git(t, repo, "diff", "--name-only") != "" {
				t.Errorf("the result should be staged, not committed, with nothing unstaged; staged:\n%s", staged)
			}
		})
	}
}

func TestBundleLeavesTheFolderBehind(t *testing.T) {
	w := newWS(t, 0)
	repo, _ := fixture(t, "sha1")
	write(t, repo, "a.txt", "LOCAL EDIT\n", 0o644)
	write(t, repo, "staged.txt", "STAGED SECRET\n", 0o644)
	gittest.Git(t, repo, "add", "staged.txt")
	write(t, repo, "untracked.txt", "UNTRACKED SECRET\n", 0o644)
	before := state(t, repo)
	work, _ := unpack(t, w, repo)
	if after := state(t, repo); after != before {
		t.Errorf("Bundle changed the repository:\n%s\n---\n%s", before, after)
	}
	for _, f := range []string{".env", "staged.txt", "untracked.txt"} {
		if _, err := os.Lstat(filepath.Join(work, f)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s reached the unpacked folder", f)
		}
	}
	// No object in the unpacked repository holds what never was committed.
	all := gittest.Git(t, work, "cat-file", "--batch-all-objects", "--batch")
	for _, s := range []string{"hunter2", "LOCAL EDIT", "STAGED SECRET", "UNTRACKED SECRET"} {
		if strings.Contains(all, s) {
			t.Errorf("an object in the unpacked folder holds %q", s)
		}
	}
	if got := gittest.Git(t, work, "status", "--porcelain"); got != "" {
		t.Errorf("the unpacked folder is not clean:\n%s", got)
	}
}

func TestPatchCap(t *testing.T) {
	repo, base := fixture(t, "sha1")
	work, _ := unpack(t, newWS(t, 0), repo)
	write(t, work, "big.txt", strings.Repeat("x", 10_000), 0o644)
	if _, err := newWS(t, 1000).Patch(t.Context(), work, base); !errors.Is(err, ErrPatchTooLarge) {
		t.Fatalf("Patch over the cap = %v; want ErrPatchTooLarge", err)
	}
	patch, err := newWS(t, 0).Patch(t.Context(), work, base)
	if err != nil {
		t.Fatal(err)
	}
	before := state(t, repo)
	if err := newWS(t, 1000).Apply(t.Context(), repo, base, patch); !errors.Is(err, ErrPatchTooLarge) {
		t.Fatalf("Apply over the cap = %v; want ErrPatchTooLarge", err)
	}
	if after := state(t, repo); after != before {
		t.Errorf("a refused Apply changed the repository")
	}
}

func TestUnpackRefuses(t *testing.T) {
	w := newWS(t, 0)
	repo, _ := fixture(t, "sha1")
	gittest.Git(t, repo, "branch", "other")
	gittest.Commit(t, repo, "more.txt", "more\n", "more")
	dir := t.TempDir()
	good := filepath.Join(dir, "good.bundle")
	if _, err := w.Bundle(t.Context(), repo, "HEAD", good); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(good) //nolint:gosec // a test fixture
	if err != nil {
		t.Fatal(err)
	}
	head := bytes.Index(raw, []byte("\n\n")) + 2
	flipped := bytes.Clone(raw)
	flipped[head+40] ^= 0xff
	twoRefs := filepath.Join(dir, "two.bundle")
	gittest.Git(t, repo, "bundle", "create", "-q", twoRefs, "main", "other")
	thin := filepath.Join(dir, "thin.bundle")
	gittest.Git(t, repo, "bundle", "create", "-q", thin, "other..main")
	files := map[string][]byte{
		"truncated": raw[:len(raw)-30],
		"flipped":   flipped,
		"no header": raw[head:],
		"empty":     nil,
	}
	cases := map[string]string{"two refs": twoRefs, "prerequisites": thin}
	for name, b := range files {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".bundle")
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		cases[name] = p
	}
	for name, bundle := range cases {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "work")
			if _, err := w.Unpack(t.Context(), bundle, dir); !errors.Is(err, ErrBadBundle) {
				t.Fatalf("Unpack = %v; want ErrBadBundle", err)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Errorf("a failed Unpack left %d entries in the folder", len(entries))
			}
		})
	}
	t.Run("not empty", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "mine.txt", "keep me\n", 0o644)
		if _, err := w.Unpack(t.Context(), good, dir); !errors.Is(err, ErrNotEmpty) {
			t.Fatalf("Unpack = %v; want ErrNotEmpty", err)
		}
		if got := snapshot(t, dir); len(got) != 1 || got["mine.txt"] != "- keep me\n" {
			t.Errorf("Unpack touched a folder it refused: %v", got)
		}
	})
}

// hostile is a hand-made patch that adds one file at path with content, in git's
// format.
func hostile(path, mode, content string) []byte {
	return []byte("diff --git a/" + path + " b/" + path + "\nnew file mode " + mode + "\n--- /dev/null\n+++ b/" + path +
		"\n@@ -0,0 +1 @@\n+" + content + "\n\\ No newline at end of file\n")
}

func TestApplyRefuses(t *testing.T) {
	outside := t.TempDir()
	cases := []struct {
		name string
		// setup changes the repository after the bundle and returns the patch.
		setup func(t *testing.T, w *Workspace, repo, work string, base git.OID) []byte
		want  error
	}{
		{"head moved", func(t *testing.T, w *Workspace, repo, work string, base git.OID) []byte {
			p := patchOf(t, w, work, base, "a.txt", "changed\n")
			gittest.Commit(t, repo, "b.txt", "moved on\n", "moved on")
			return p
		}, ErrHeadMoved},
		{"dirty tracked file", func(t *testing.T, w *Workspace, repo, work string, base git.OID) []byte {
			write(t, repo, "b.txt", "uncommitted\n", 0o644)
			return patchOf(t, w, work, base, "a.txt", "changed\n")
		}, ErrDirty},
		{"conflict with base", func(t *testing.T, w *Workspace, repo, work string, base git.OID) []byte {
			return []byte("diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,3 +1,3 @@\n one\n-not what base has\n+2\n three\n")
		}, ErrDoesNotApply},
		{"untracked file in the way", func(t *testing.T, w *Workspace, repo, work string, base git.OID) []byte {
			write(t, repo, "fresh.txt", "the user's own\n", 0o644)
			return patchOf(t, w, work, base, "fresh.txt", "the run's\n")
		}, ErrDoesNotApply},
		{"untracked link in the way", func(t *testing.T, w *Workspace, repo, work string, base git.OID) []byte {
			symlink(t, repo, "out", outside)
			return patchOf(t, w, work, base, "out/x.txt", "through the link\n")
		}, ErrDoesNotApply},
		{"dot dot", func(*testing.T, *Workspace, string, string, git.OID) []byte {
			return hostile("../escape.txt", "100644", "x")
		}, ErrDoesNotApply},
		{"absolute path", func(*testing.T, *Workspace, string, string, git.OID) []byte {
			return hostile("/"+filepath.ToSlash(outside)+"/abs.txt", "100644", "x")
		}, ErrDoesNotApply},
		{".git hook", func(*testing.T, *Workspace, string, string, git.OID) []byte {
			return hostile(".git/hooks/post-checkout", "100755", "#!/bin/sh")
		}, ErrDoesNotApply},
		{".GIT hook", func(*testing.T, *Workspace, string, string, git.OID) []byte {
			return hostile(".GIT/hooks/post-checkout", "100755", "#!/bin/sh")
		}, ErrDoesNotApply},
		{".git/info/attributes", func(*testing.T, *Workspace, string, string, git.OID) []byte {
			return hostile(".git/info/attributes", "100644", "* filter=x")
		}, ErrDoesNotApply},
		{"submodule", func(*testing.T, *Workspace, string, string, git.OID) []byte {
			id := strings.Repeat("1", 40)
			return []byte("diff --git a/mod b/mod\nnew file mode 160000\nindex 0000000000000000000000000000000000000000.." + id +
				"\n--- /dev/null\n+++ b/mod\n@@ -0,0 +1 @@\n+Subproject commit " + id + "\n")
		}, ErrUnsafe},
		{"link up", func(*testing.T, *Workspace, string, string, git.OID) []byte {
			return hostile("sub/up", "120000", "../..")
		}, ErrUnsafe},
		{"link absolute", func(*testing.T, *Workspace, string, string, git.OID) []byte {
			return hostile("abs", "120000", outside)
		}, ErrUnsafe},
		{"link into .git", func(*testing.T, *Workspace, string, string, git.OID) []byte {
			return hostile("hooks", "120000", ".git/hooks")
		}, ErrUnsafe},
		{"link through a link", func(t *testing.T, w *Workspace, repo, work string, base git.OID) []byte {
			// sub/s -> ../e is inside, and so is x -> sub/s/../.. read as text, but
			// followed it climbs out.
			symlink(t, work, "sub/s", "../e")
			symlink(t, work, "x", "sub/s/../..")
			p, err := w.Patch(t.Context(), work, base)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}, ErrUnsafe},
		{"existing link retargeted", func(*testing.T, *Workspace, string, string, git.OID) []byte {
			return []byte("diff --git a/link b/link\n--- a/link\n+++ b/link\n@@ -1 +1 @@\n-a.txt\n\\ No newline at end of file\n+../../..\n\\ No newline at end of file\n")
		}, ErrUnsafe},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWS(t, 0)
			repo, base := fixture(t, "sha1")
			work, _ := unpack(t, w, repo)
			patch := c.setup(t, w, repo, work, base)
			before := state(t, repo)
			err := w.Apply(t.Context(), repo, base, patch)
			if !errors.Is(err, c.want) {
				t.Fatalf("Apply = %v; want %v\n%s", err, c.want, patch)
			}
			t.Log(err)
			if after := state(t, repo); after != before {
				t.Errorf("a refused Apply changed the repository:\n%s\n---\n%s", before, after)
			}
			if entries, _ := os.ReadDir(outside); len(entries) != 0 {
				t.Errorf("Apply wrote %d entries outside the repository", len(entries))
			}
			if _, err := os.Lstat(filepath.Join(filepath.Dir(repo), "escape.txt")); err == nil {
				t.Errorf("Apply wrote above the repository")
			}
		})
	}
}

// patchOf writes content at file in the run's folder and returns the patch.
func patchOf(t *testing.T, w *Workspace, work string, base git.OID, file, content string) []byte {
	t.Helper()
	write(t, work, file, content, 0o644)
	p, err := w.Patch(t.Context(), work, base)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckPath(t *testing.T) {
	for p, ok := range map[string]bool{
		"a.txt": true, "dir/b.txt": true, ".github/x": true, ".gitignore": true, "a/.gitkeep": true,
		"": false, "/abs": false, "a//b": false, "./a": false, "a/../b": false, "..": false,
		".git": false, ".git/config": false, "a/.GIT/x": false, ".git./x": false, ".git /x": false,
		"GIT~1/x": false, `a\b`: false, "a\x00b": false, ".git:x/y": false, "git~1 /x": false,
		".gitattributes": false, "a/b/.gitattributes": false, ".GitAttributes": false, ".gitattributes.": false,
		".gitattributes /x": false, ".gitattributes::$DATA": false, "GITATT~1": false, "a/gitatt~4": false,
		"gi7d29~1": false, "GI7D~123": false, ".gitmodules": false, "a/.gitmodules": false, ".GITMODULES.": false,
		"gitmod~2": false, "gi7eba~9": false, ".lfsconfig": false, "a/.LfsConfig": false, "lfscon~1": false,
		".gitattributes-old": true, "x.gitattributes": true, "gitatt~5": true, "gi7d29~0": true, "gi7d30~1": true,
		"gitattributes": true, ".lfsconfig.d/x": true, ".gitmodules~": true,
	} {
		if err := checkPath(p); (err == nil) != ok {
			t.Errorf("checkPath(%q) = %v; want ok %v", p, err, ok)
		}
	}
}

func TestResolve(t *testing.T) {
	mk := func(m map[string]string) links {
		l := links{exact: m, folded: map[string]string{}}
		for k, v := range m {
			l.folded[strings.ToLower(k)] = v
		}
		return l
	}
	for _, c := range []struct {
		name  string
		links map[string]string
		path  string
		ok    bool
	}{
		{"sibling", map[string]string{"a": "b"}, "a", true},
		{"up inside", map[string]string{"d/a": "../b"}, "d/a", true},
		{"dangling inside", map[string]string{"a": "no/such/file"}, "a", true},
		{"chain inside", map[string]string{"a": "b", "b": "c/d", "c": "e"}, "a", true},
		{"up out", map[string]string{"d/a": "../.."}, "d/a", false},
		{"absolute", map[string]string{"a": "/etc/passwd"}, "a", false},
		{"drive", map[string]string{"a": "C:/Windows"}, "a", false},
		{"backslash", map[string]string{"a": `..\..`}, "a", false},
		{"empty", map[string]string{"a": ""}, "a", false},
		{"into .git", map[string]string{"a": "d/../.git/hooks"}, "a", false},
		{"through a link", map[string]string{"d/s": "../e", "x": "d/s/../.."}, "x", false},
		{"loop", map[string]string{"a": "b", "b": "a"}, "a", false},
		{"other case", map[string]string{"a": "B/x", "b": ".."}, "a", false},
	} {
		if err := mk(c.links).resolve(c.path); (err == nil) != c.ok {
			t.Errorf("%s: resolve = %v; want ok %v", c.name, err, c.ok)
		}
	}
}

// TestApplyRefusesGitSettings proves that a patch cannot add, change, delete or rename
// a file that tells git or Git LFS how to treat the working tree: .gitattributes at
// any depth, .gitmodules and .lfsconfig. The repository configures a smudge filter x
// that leaves a marker file when it runs, as an LFS or encryption filter in the user's
// .git/config would run; a patch that routes files to x must not make it run.
func TestApplyRefusesGitSettings(t *testing.T) {
	const (
		attrs   = "* filter=x\n"
		modules = "[submodule \"m\"]\n\tpath = m\n\turl = https://example.com/m.git\n"
		lfs     = "[lfs]\n\turl = https://example.com/lfs\n"
	)
	add := func(file, content string) func(*testing.T, string) {
		return func(t *testing.T, work string) { write(t, work, file, content, 0o644) }
	}
	del := func(file string) func(*testing.T, string) {
		return func(t *testing.T, work string) {
			if err := os.Remove(filepath.Join(work, filepath.FromSlash(file))); err != nil {
				t.Fatal(err)
			}
		}
	}
	mv := func(from, to string) func(*testing.T, string) {
		return func(t *testing.T, work string) {
			if err := os.Rename(filepath.Join(work, from), filepath.Join(work, to)); err != nil {
				t.Fatal(err)
			}
		}
	}
	cases := []struct {
		name string
		// seed is committed in the repository before the run starts.
		seed map[string]string
		edit func(t *testing.T, work string)
		// path is the path the error must name.
		path string
	}{
		{"add .gitattributes", nil, add(".gitattributes", attrs), ".gitattributes"},
		{"add nested .gitattributes", nil, add("sub/deep/.gitattributes", attrs), "sub/deep/.gitattributes"},
		{"change .gitattributes", map[string]string{".gitattributes": "*.dat binary\n"}, add(".gitattributes", attrs), ".gitattributes"},
		{"change nested .gitattributes", map[string]string{"sub/.gitattributes": "*.dat binary\n"}, add("sub/.gitattributes", attrs), "sub/.gitattributes"},
		{"delete .gitattributes", map[string]string{".gitattributes": "*.dat binary\n"}, del(".gitattributes"), ".gitattributes"},
		{"rename into .gitattributes", map[string]string{"attrs.txt": attrs}, mv("attrs.txt", ".gitattributes"), ".gitattributes"},
		{"rename .gitattributes away", map[string]string{".gitattributes": attrs}, mv(".gitattributes", "attrs.txt"), ".gitattributes"},
		{"add .gitmodules", nil, add(".gitmodules", modules), ".gitmodules"},
		{"add nested .gitmodules", nil, add("sub/.gitmodules", modules), "sub/.gitmodules"},
		{"change .gitmodules", map[string]string{".gitmodules": modules}, add(".gitmodules", modules+"\tbranch = x\n"), ".gitmodules"},
		{"delete .gitmodules", map[string]string{".gitmodules": modules}, del(".gitmodules"), ".gitmodules"},
		{"add .lfsconfig", nil, add(".lfsconfig", lfs), ".lfsconfig"},
		{"change .lfsconfig", map[string]string{".lfsconfig": lfs}, add(".lfsconfig", "[lfs]\n\turl = https://example.net/lfs\n"), ".lfsconfig"},
		{"delete .lfsconfig", map[string]string{".lfsconfig": lfs}, del(".lfsconfig"), ".lfsconfig"},
		{"rename .lfsconfig away", map[string]string{".lfsconfig": lfs}, mv(".lfsconfig", "lfs.txt"), ".lfsconfig"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWS(t, 0)
			repo, _ := fixture(t, "sha1")
			for _, f := range slices.Sorted(maps.Keys(c.seed)) {
				write(t, repo, f, c.seed[f], 0o644)
				gittest.Git(t, repo, "add", f)
			}
			if len(c.seed) > 0 {
				gittest.Git(t, repo, "commit", "-q", "-m", "seed")
			}
			base := git.OID(gittest.Git(t, repo, "rev-parse", "HEAD"))
			marker := filepath.Join(t.TempDir(), "smudged")
			gittest.Git(t, repo, "config", "filter.x.smudge", "touch '"+marker+"'; cat")
			gittest.Git(t, repo, "config", "filter.x.clean", "cat")
			work, _ := unpack(t, w, repo)
			c.edit(t, work)
			patch, err := w.Patch(t.Context(), work, base)
			if err != nil {
				t.Fatal(err)
			}
			before := state(t, repo)
			err = w.Apply(t.Context(), repo, base, patch)
			if _, statErr := os.Stat(marker); statErr == nil {
				t.Errorf("Apply ran the repository's smudge filter on the patch's content")
			}
			if !errors.Is(err, ErrUnsafe) {
				t.Fatalf("Apply = %v; want ErrUnsafe\n%s", err, patch)
			}
			if !strings.Contains(err.Error(), c.path) {
				t.Errorf("Apply = %v; want the path %s in the error", err, c.path)
			}
			if after := state(t, repo); after != before {
				t.Errorf("a refused Apply changed the repository:\n%s\n---\n%s", before, after)
			}
		})
	}
}

// TestApplyKeepsUntouchedGitSettings proves that the refusal looks only at the paths a
// patch changes: a repository that already has .gitattributes, .gitmodules and
// .lfsconfig still takes a patch that edits another file, and those files stay as they were.
func TestApplyKeepsUntouchedGitSettings(t *testing.T) {
	seed := map[string]string{
		".gitattributes":     "*.dat binary\n",
		"sub/.gitattributes": "*.bin binary\n",
		".gitmodules":        "[submodule \"m\"]\n\tpath = m\n\turl = https://example.com/m.git\n",
		".lfsconfig":         "[lfs]\n\turl = https://example.com/lfs\n",
	}
	w := newWS(t, 0)
	repo, _ := fixture(t, "sha1")
	for _, f := range slices.Sorted(maps.Keys(seed)) {
		write(t, repo, f, seed[f], 0o644)
		gittest.Git(t, repo, "add", f)
	}
	gittest.Git(t, repo, "commit", "-q", "-m", "seed")
	base := git.OID(gittest.Git(t, repo, "rev-parse", "HEAD"))
	work, _ := unpack(t, w, repo)
	write(t, work, "notes.txt", "a change next to the settings files\n", 0o644)
	patch, err := w.Patch(t.Context(), work, base)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Apply(t.Context(), repo, base, patch); err != nil {
		t.Fatalf("Apply = %v; want the patch to apply\n%s", err, patch)
	}
	if got, err := os.ReadFile(filepath.Join(repo, "notes.txt")); err != nil || string(got) != "a change next to the settings files\n" {
		t.Errorf("notes.txt = %q, %v; want the patched content", got, err)
	}
	for f, want := range seed {
		if got, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(f))); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want it untouched", f, got, err)
		}
	}
}
