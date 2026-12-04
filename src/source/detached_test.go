package source

import (
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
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

// TestHeadTreeOfDetachedHead: the head_tree macro and the batched head resolution read the
// commit a detached snapshot stores in head_target, not a ref of that name (issue 757).
func TestHeadTreeOfDetachedHead(t *testing.T) {
	t.Parallel()
	w := searchFixture(t)
	f := serveParsed(t, w)
	ctx := t.Context()
	older := gittest.Git(t, w, "rev-parse", "HEAD~1")
	want := gittest.Git(t, w, "rev-parse", older+"^{tree}")
	gittest.Git(t, w, "checkout", "-q", "--detach", older)
	crawlParsed(t, f.s, w)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st, release, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for id := range st.repos {
		res, err := st.engine.SQL(ctx, "SELECT head_tree(?)", id)
		if err != nil || len(res.Rows) != 1 || res.Rows[0][0] != want {
			t.Fatalf("head_tree of a detached HEAD = %v, %v; want %s", res, err, want)
		}
	}
}

// TestDetachedNoTargetHint: a detached snapshot whose head_target is NULL (written before
// issue 731, not yet re-crawled) cannot name its head among several tips, and the error
// names the repository and says to crawl again; a snapshot with the target set gives no
// hint (issue 801).
func TestDetachedNoTargetHint(t *testing.T) {
	t.Parallel()
	for _, null := range []bool{true, false} {
		// A clone of its own, crawled on its branch, then detached and crawled again: two tips.
		w := t.TempDir()
		gittest.Git(t, searchFixture(t), "clone", "-q", ".", w)
		s := parsedLake(t, w)
		ctx := t.Context()
		older := gittest.Git(t, w, "rev-parse", "HEAD~1")
		gittest.Git(t, w, "checkout", "-q", "--detach", older)
		crawlParsed(t, s, w)
		if null {
			nullHeadTargets(t, s)
		}
		// Serve only now: a server that was up before the rewrite may have warmed the head of
		// the snapshot, and KeepFrom hands that cache to a manifest of the same snapshot id
		// (#644), so the NULL head_target would never be read. The rewrite happens in place,
		// which a real lake never does to a snapshot.
		f := serveSettings(t, w, s)
		st, release, err := f.srv.acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range st.repos {
			_, err := r.Head(ctx, "commit")
			if null {
				if err == nil || !strings.Contains(err.Error(), "crawl "+r.Row.DisplayName+" again") {
					t.Errorf("NULL head_target: head error = %v; want a hint naming %s", err, r.Row.DisplayName)
				}
			} else if err != nil {
				t.Errorf("head_target set: head = %v; want no error", err)
			}
		}
		release()
	}
}

// nullHeadTargets rewrites the snapshots table as a crawl before issue 731 left it.
func nullHeadTargets(t *testing.T, s lake.Settings) {
	t.Helper()
	l := openWrite(t, s)
	defer func() { _ = l.Close() }()
	old, err := lake.ReadTable[lake.SnapshotRow](l, lake.TableSnapshots)
	if err != nil {
		t.Fatal(err)
	}
	r, err := l.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	w := lake.NewTableWriter[lake.SnapshotRow](l, r, lake.TableSnapshots)
	for i := range old {
		old[i].HeadTarget = nil
	}
	if _, err := w.Write(old...); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Publish(t.Context(), lake.ManifestChange{Replace: []string{lake.TableSnapshots}}); err != nil {
		t.Fatal(err)
	}
}
