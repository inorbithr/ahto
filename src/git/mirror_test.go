package git

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

func mirror(t *testing.T, r *Runner, f Format) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "m.git")
	if err := r.InitMirror(t.Context(), dir, f); err != nil {
		t.Fatal(err)
	}
	return dir
}

// headSpecs fetches every branch and tag into the namespace of remote "r1".
var headSpecs = []string{"+refs/heads/*:refs/ahto/remote/r1/heads/*", "+refs/tags/*:refs/ahto/remote/r1/tags/*"}

func refMap(t *testing.T, r *Runner, dir, prefix string) map[string]LocalRef {
	t.Helper()
	refs, err := r.ForEachRef(t.Context(), dir, prefix)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]LocalRef{}
	for _, ref := range refs {
		m[ref.Name] = ref
	}
	return m
}

// A fixture with two branches, a merge, an annotated and a lightweight tag, a symlink and
// a gitlink arrives whole, with ahto's refs only and the tag peeled.
func TestFetchFixture(t *testing.T) {
	src := gittest.Init(t)
	base := gittest.Commit(t, src, "a.txt", "a\n", "base")
	gittest.Git(t, src, "switch", "-q", "-c", "dev")
	dev := gittest.Commit(t, src, "b.txt", "b\n", "dev")
	gittest.Git(t, src, "switch", "-q", "main")
	gittest.Commit(t, src, "c.txt", "c\n", "main")
	gittest.Git(t, src, "merge", "-q", "--no-ff", "-m", "merge dev", "dev")
	gittest.Git(t, src, "-c", "core.symlinks=true", "update-index", "--add", "--cacheinfo", "120000,"+gittest.Git(t, src, "hash-object", "-w", "--stdin")+",link")
	gittest.Git(t, src, "update-index", "--add", "--cacheinfo", "160000,"+base+",sub")
	gittest.Git(t, src, "commit", "-q", "-m", "link and gitlink")
	tip := gittest.Git(t, src, "rev-parse", "HEAD")
	gittest.Git(t, src, "tag", "-a", "-m", "release", "v1", tip)
	gittest.Git(t, src, "tag", "light", base)

	r := fileRunner(t)
	dir := mirror(t, r, SHA1)
	if err := r.Fetch(t.Context(), dir, src, headSpecs, 0); err != nil {
		t.Fatal(err)
	}
	refs := refMap(t, r, dir, "")
	for name, want := range map[string]string{
		"refs/ahto/remote/r1/heads/main": tip, "refs/ahto/remote/r1/heads/dev": dev,
		"refs/ahto/remote/r1/tags/light": base,
	} {
		if got := refs[name]; string(got.OID) != want || got.Type != "commit" || got.Peeled != "" {
			t.Errorf("%s = %+v, want %s", name, got, want)
		}
	}
	if v1 := refs["refs/ahto/remote/r1/tags/v1"]; v1.Type != "tag" || string(v1.Target()) != tip || v1.OID == v1.Peeled {
		t.Errorf("annotated tag = %+v", v1)
	}
	if len(refs) != 4 {
		t.Errorf("refs = %v, want ahto's four only", refs)
	}
	tree := gittest.Git(t, "", "--git-dir="+dir, "ls-tree", tip)
	if !strings.Contains(tree, "120000 blob") || !strings.Contains(tree, "160000 commit "+base+"\tsub") {
		t.Errorf("tree lacks the symlink or the gitlink:\n%s", tree)
	}
	if ok, err := r.IsAncestor(t.Context(), dir, OID(dev), OID(tip)); !ok || err != nil {
		t.Errorf("dev before the merge: %v %v", ok, err)
	}
	if ok, err := r.IsAncestor(t.Context(), dir, OID(tip), OID(dev)); ok || err != nil {
		t.Errorf("the merge before dev: %v %v", ok, err)
	}
	if _, err := r.IsAncestor(t.Context(), dir, OID(strings.Repeat("1", 40)), OID(tip)); err == nil {
		t.Error("an unknown commit gave no error")
	}

	// Reopening checks the format; a work tree is not a mirror.
	if err := r.InitMirror(t.Context(), dir, SHA1); err != nil {
		t.Errorf("reopening: %v", err)
	}
	if err := r.InitMirror(t.Context(), dir, SHA256); err == nil {
		t.Error("a sha1 mirror opened as sha256")
	}
	if err := r.InitMirror(t.Context(), "rel.git", SHA1); err == nil {
		t.Error("a relative mirror path was accepted")
	}
	s256 := mirror(t, r, SHA256)
	if out := gittest.Git(t, "", "--git-dir="+s256, "rev-parse", "--show-object-format"); out != "sha256" {
		t.Errorf("sha256 mirror has format %s", out)
	}
	if hooks, _ := filepath.Glob(filepath.Join(dir, "hooks", "*")); len(hooks) != 0 {
		t.Errorf("the mirror has template hooks: %v", hooks)
	}
}

// A keep ref holds a tip that a force-push removed, through a --prune fetch.
func TestKeepRefsSurviveForcePush(t *testing.T) {
	src := gittest.Init(t)
	base := gittest.Commit(t, src, "a.txt", "a\n", "base")
	old := gittest.Commit(t, src, "a.txt", "b\n", "old")
	gittest.Git(t, src, "switch", "-q", "-c", "gone")
	gittest.Git(t, src, "switch", "-q", "main")

	r := fileRunner(t)
	dir := mirror(t, r, SHA1)
	if err := r.Fetch(t.Context(), dir, src, headSpecs, 0); err != nil {
		t.Fatal(err)
	}
	if err := r.Keep(t.Context(), dir, []OID{OID(old)}); err != nil {
		t.Fatal(err)
	}

	gittest.Git(t, src, "reset", "-q", "--hard", base)
	rewritten := gittest.Commit(t, src, "a.txt", "c\n", "rewritten")
	gittest.Git(t, src, "branch", "-q", "-D", "gone")
	if err := r.Fetch(t.Context(), dir, src, headSpecs, 0); err != nil {
		t.Fatal(err)
	}
	refs := refMap(t, r, dir, "refs/ahto/")
	if string(refs["refs/ahto/remote/r1/heads/main"].OID) != rewritten {
		t.Errorf("main = %+v, want %s", refs["refs/ahto/remote/r1/heads/main"], rewritten)
	}
	if _, ok := refs["refs/ahto/remote/r1/heads/gone"]; ok {
		t.Error("--prune kept a deleted branch")
	}
	if string(refs[KeepRef(OID(old))].OID) != old {
		t.Errorf("keep ref = %+v", refs[KeepRef(OID(old))])
	}
	gittest.Git(t, "", "--git-dir="+dir, "-c", "gc.auto=0", "gc", "-q", "--prune=now")
	if !r.HasCommit(t.Context(), dir, OID(old)) {
		t.Error("the force-pushed commit did not survive gc")
	}
	if ok, _ := r.IsAncestor(t.Context(), dir, OID(old), OID(rewritten)); ok {
		t.Error("the rewritten tip descends from the old one")
	}

	// UpdateRefs is all or nothing: a failed condition applies none of the updates.
	err := r.UpdateRefs(t.Context(), dir, []RefUpdate{
		{Name: "refs/ahto/x", New: OID(base)},
		{Name: KeepRef(OID(old)), New: OID(base), Old: OID(rewritten)},
	})
	if err == nil {
		t.Fatal("a stale condition was accepted")
	}
	if _, ok := refMap(t, r, dir, "refs/ahto/x")["refs/ahto/x"]; ok {
		t.Error("a failed transaction applied an update")
	}
	if err := r.UpdateRefs(t.Context(), dir, []RefUpdate{{Name: KeepRef(OID(old)), Old: OID(old)}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := refMap(t, r, dir, KeepPrefix)[KeepRef(OID(old))]; ok {
		t.Error("the delete left the keep ref")
	}
}

// A commit at no ref arrives directly; when the server refuses unadvertised ids it
// arrives through the heads, and a commit at no head fails, naming it.
func TestFetchCommitFallback(t *testing.T) {
	src := gittest.Init(t)
	parent := gittest.Commit(t, src, "a.txt", "a\n", "parent")
	gittest.Commit(t, src, "a.txt", "b\n", "tip")
	gittest.Git(t, src, "switch", "-q", "-c", "side")
	lost := gittest.Commit(t, src, "a.txt", "lost\n", "lost")
	gittest.Git(t, src, "switch", "-q", "main")
	gittest.Git(t, src, "branch", "-q", "-D", "side")
	heads := headSpecs[:1]

	r := fileRunner(t)
	dir := mirror(t, r, SHA1)
	dst := "refs/ahto/remote/r1/commits/" + parent
	if err := r.FetchCommit(t.Context(), dir, src, OID(parent), dst, heads, 0); err != nil {
		t.Fatalf("direct: %v", err)
	}
	if refs := refMap(t, r, dir, "refs/ahto/"); string(refs[dst].OID) != parent || len(refs) != 1 {
		t.Errorf("direct fetch refs = %v", refs)
	}

	// A git that refuses any id refspec, as a server without allowAnySHA1InWant does.
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip(err)
	}
	refusing := gittest.FakeGit(t, `for a in "$@"; do case "$a" in +[0-9a-f]*:*) echo "fatal: remote error: upload-pack: not our ref ${a%%:*}" >&2; exit 128;; esac; done
exec '`+real+`' "$@"`)
	r = fileRunner(t, refusing)
	dir = mirror(t, r, SHA1)
	if err := r.FetchCommit(t.Context(), dir, src, OID(parent), dst, heads, 0); err != nil {
		t.Fatalf("fallback: %v", err)
	}
	if refs := refMap(t, r, dir, "refs/ahto/"); string(refs[dst].OID) != parent || refs["refs/ahto/remote/r1/heads/main"].OID == "" {
		t.Errorf("fallback refs = %v", refs)
	}
	err = r.FetchCommit(t.Context(), dir, src, OID(lost), "refs/ahto/remote/r1/commits/"+lost, heads, 0)
	if err == nil || !strings.Contains(err.Error(), lost) {
		t.Errorf("a commit at no head: %v", err)
	}
	if err := r.FetchCommit(t.Context(), dir, src, OID(lost), "refs/ahto/x", nil, 0); err == nil || !strings.Contains(err.Error(), lost) {
		t.Errorf("no fallback: %v", err)
	}
	if r.Fetch(t.Context(), dir, src, nil, 0) == nil {
		t.Error("a fetch with no refspecs ran")
	}
}
