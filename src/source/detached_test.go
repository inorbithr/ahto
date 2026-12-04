package source

import (
	"testing"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// TestDetachedHeadResolvesAfterRecrawl: a local clone crawled on its branch, then detached
// at an older commit and crawled again, answers every read with no commit at the detached
// commit. The snapshot used to store head_target NULL for a detached HEAD, so the lake had
// two crawled tips and no default branch, and Head failed (issue 731).
func TestDetachedHeadResolvesAfterRecrawl(t *testing.T) {
	t.Parallel()
	w := searchFixture(t)
	f := serveParsed(t, w)
	ctx := t.Context()
	first := git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	older := git.OID(gittest.Git(t, w, "rev-parse", "HEAD~1"))
	if first == older {
		t.Fatal("the fixture needs two commits")
	}
	gittest.Git(t, w, "checkout", "-q", "--detach", string(older))
	crawlParsed(t, f.s, w)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st, release, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, r := range st.repos {
		got, err := r.Head(ctx, "commit")
		if err != nil || got != older {
			t.Fatalf("head after a detached crawl = %s, %v; want %s", got, err, older)
		}
		if b, err := r.DefaultBranch(ctx); err != nil || b != "" {
			t.Errorf("default branch of a detached HEAD = %q, %v; want none", b, err)
		}
	}
}
