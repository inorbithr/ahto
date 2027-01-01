package query

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// The Version of a repository moves with every crawl that makes its cut history longer, over one lake and over several, and
// is the bare snapshot for one that was never cut. When the rows cannot be read it is another in every state of the lake.
func TestVersionOfACutHistory(t *testing.T) {
	cut, whole := gittest.Init(t), gittest.Init(t)
	for _, m := range []string{"one", "two", "three", "four"} {
		gittest.Commit(t, cut, "a.txt", m+"\n", m)
	}
	gittest.Commit(t, whole, "b.txt", "b\n", "b")
	root := t.TempDir()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(root, "one")
	s.Locations = []lake.Location{{Dir: filepath.Join(root, "two"), Orgs: []string{"example.com/two"}}}
	// The cut one is in the second lake, which an engine reads beside the first.
	deepen := func(dir, src string, depth int) string {
		t.Helper()
		at := s
		at.Dir, at.Locations = dir, nil
		l := laketest.OpenWrite(t, at)
		defer func() { _ = l.Close() }()
		in, err := crawl.ResolveInputs(at, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Depth: depth})
		if err != nil {
			t.Fatal(err)
		}
		return res.RepoID
	}
	never, id := deepen(s.Dir, whole, 0), deepen(s.Locations[0].Dir, cut, 2)
	open := func() (one, both *Engine) {
		t.Helper()
		ls, err := lake.OpenAll(t.Context(), s)
		if err != nil || len(ls) != 2 {
			t.Fatal(len(ls), err)
		}
		t.Cleanup(func() {
			for _, l := range ls {
				_ = l.Close()
			}
		})
		if one, err = Open(t.Context(), ls[1]); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = one.Close() })
		if both, err = OpenLakes(t.Context(), ls); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = both.Close() })
		return one, both
	}
	version := func(e *Engine, id string) string {
		t.Helper()
		r, err := e.Repo(lake.RepositoryRow{RepoID: id})
		if err != nil {
			t.Fatal(err)
		}
		if bare := r.Version() == r.Snapshot; bare == r.MayGrow() {
			t.Errorf("Version %s of snapshot %s, MayGrow %v", r.Version(), r.Snapshot, r.MayGrow())
		}
		return r.Version()
	}
	seen := map[string]bool{}
	var was [2]*Engine
	for _, depth := range []int{2, 3, 0} {
		deepen(s.Locations[0].Dir, cut, depth)
		one, both := open()
		for i, e := range []*Engine{one, both} {
			if err := e.LoadHistories(t.Context(), was[i]); err != nil {
				t.Fatal(err)
			}
			v := version(e, id)
			if key := string(rune('0'+i)) + v; seen[key] || !strings.Contains(v, "+") {
				t.Errorf("depth %d, engine %d: Version %s is not a new one of a cut history", depth, i, v)
			} else {
				seen[key] = true
			}
			was[i] = e
		}
		if v := version(both, never); strings.Contains(v, "+") {
			t.Errorf("Version %s of a history that was never cut", v)
		}
	}

	// The same files are not read again: an engine that cannot read takes the last answer.
	one, both := open()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := one.LoadHistories(ctx, was[0]); err != nil || version(one, id) != version(was[0], id) {
		t.Errorf("with the files of the state before: %v, %s", err, version(one, id))
	}
	// Without it the read fails, and every repository has the position of this state.
	if err := both.LoadHistories(ctx, nil); err == nil {
		t.Error("a cancelled read is no error")
	}
	for _, repo := range []string{id, never} {
		if v := version(both, repo); !strings.HasSuffix(v, "+"+both.Snapshot()) {
			t.Errorf("Version %s after a failed read, want the position %s in it", v, both.Snapshot())
		}
	}
	// What failed is not believed by the state after it.
	_, next := open()
	if err := next.LoadHistories(t.Context(), both); err != nil || version(next, never) != version(was[1], never) || version(next, id) != version(was[1], id) {
		t.Errorf("after a failed read: %v, %s, want %s", err, version(next, id), version(was[1], id))
	}
}
