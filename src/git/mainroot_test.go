package git

import (
	"os"
	"path/filepath"
	"testing"
)

// The files are written by hand, as git writes them: MainRoot must not need git.
func TestMainRoot(t *testing.T) {
	root := t.TempDir()
	put := func(path, text string) {
		t.Helper()
		p := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("repo/.git/HEAD", "ref: refs/heads/main\n")
	put("repo/sub/deep/x", "")
	put("repo/.git/worktrees/linked/commondir", "../..\n")
	put("repo/.git/worktrees/linked/gitdir", filepath.Join(root, "linked/.git")+"\n")
	put("bare.git/HEAD", "ref: refs/heads/main\n")
	put("bare.git/worktrees/ofbare/commondir", "../..\n")
	put("bare.git/worktrees/ofbare/gitdir", filepath.Join(root, "ofbare/.git")+"\n")
	put("ofbare/.git", "gitdir: "+filepath.Join(root, "bare.git/worktrees/ofbare")+"\n")
	put("ofbare/sub/x", "")
	// These name another repository, which does not name them.
	put("points/.git", "gitdir: "+filepath.Join(root, "repo/.git")+"\n")
	put("copied/.git", "gitdir: "+filepath.Join(root, "repo/.git/worktrees/linked")+"\n")
	put("madeup/.git", "gitdir: x\n")
	put("madeup/x/HEAD", "ref: x\n")
	put("madeup/x/commondir", filepath.Join(root, "repo/.git")+"\n")
	put("madeup/x/gitdir", filepath.Join(root, "madeup/.git")+"\n")
	put("linked/.git", "gitdir: "+filepath.Join(root, "repo/.git/worktrees/linked")+"\n")
	put("linked/sub/x", "")
	put("repo/.git/modules/m/HEAD", "ref: refs/heads/main\n")
	put("repo/m/.git", "gitdir: ../.git/modules/m\n")
	put("repo/m/sub/x", "")
	put("broken/.git", "nonsense")
	put("broken/sub/x", "")
	put("plain/sub/x", "")
	want := map[string]string{
		"repo": "repo", "repo/sub/deep": "repo", "linked": "repo", "linked/sub": "repo", "repo/m/sub": "repo/m", "broken/sub": "broken", "plain/sub": "plain/sub",
		"ofbare/sub": "bare.git", "points": "points", "copied": "copied", "madeup": "madeup",
	}
	// A folder with a link to the .git file of a worktree is not that worktree.
	put("aliased/x", "")
	if err := os.Symlink(filepath.Join(root, "linked/.git"), filepath.Join(root, "aliased/.git")); err == nil { // Windows may refuse links
		want["aliased"] = "aliased"
	}
	for dir, want := range want {
		if got := MainRoot(filepath.Join(root, dir)); got != filepath.Join(root, want) {
			t.Errorf("%s: %s, want %s", dir, got, want)
		}
	}
}
