package crawl

import (
	"iter"
	"slices"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// forgetDiffs turns the lake into one an ahto without the diff step wrote: the commits are
// there, but no changes, no file versions, no diffed or fileversion seen index, and the
// repository's state is not Diffed.
func forgetDiffs(t *testing.T, s lake.Settings, repoID string) {
	t.Helper()
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	r, err := l.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	st := l.Current().Repos[repoID]
	st.Diffed = false
	change := lake.ManifestChange{
		Repos:   map[string]lake.RepoState{repoID: st},
		Replace: []string{lake.TableChanges, lake.TableFileVersions},
		Seen:    map[string]string{},
	}
	var none iter.Seq[[]byte] = func(func([]byte) bool) {}
	for _, k := range lake.SeenKinds {
		if k.Name != "diffed" && k.Name != "fileversion" {
			continue
		}
		key := lake.SeenKey(k.Name, "sha1")
		out, err := r.Seen(key)
		if err != nil {
			t.Fatal(err)
		}
		if err := lake.WriteSeen(l.Store().Root(), k.Kind, 20, none, out); err != nil {
			t.Fatal(err)
		}
		change.Seen[key] = out
	}
	if err := r.Publish(t.Context(), change); err != nil {
		t.Fatal(err)
	}
}

func keys[T any](t *testing.T, s lake.Settings, table string, key func(T) string) []string {
	t.Helper()
	var out []string
	for _, r := range rows[T](t, s, table) {
		out = append(out, key(r))
	}
	slices.Sort(out)
	return out
}

// TestCrawlDiffsAnOldLake: a lake crawled before the diff step has commits but no changes,
// and its refs have not moved. The next crawl is not unchanged: it diffs the history and
// writes the same changes and file versions a fresh crawl writes; the one after is
// unchanged.
func TestCrawlDiffsAnOldLake(t *testing.T) {
	src := fixture(t)
	s := testSettings(t)
	o := Options{Selection: Selection{AllBranches: true}}
	first := crawlOnce(t, s, src, o)
	changes := keys(t, s, lake.TableChanges, changeKey)
	versions := keys(t, s, lake.TableFileVersions, versionKey)
	if len(changes) == 0 || len(versions) == 0 {
		t.Fatalf("the fixture crawl wrote %d changes and %d file versions", len(changes), len(versions))
	}

	forgetDiffs(t, s, first.RepoID)
	if n := len(rows[lake.ChangeRow](t, s, lake.TableChanges)); n != 0 {
		t.Fatalf("forgetDiffs left %d changes", n)
	}

	again := crawlOnce(t, s, src, o)
	if again.Status != StatusPublished || again.NewCommits != 0 || again.NewChanges != int64(len(changes)) {
		t.Fatalf("the crawl of the old lake: %+v, want published with %d changes and no new commits", again, len(changes))
	}
	if got := keys(t, s, lake.TableChanges, changeKey); !slices.Equal(got, changes) {
		t.Fatalf("changes after the backfill:\n%v\nwant\n%v", got, changes)
	}
	if got := keys(t, s, lake.TableFileVersions, versionKey); !slices.Equal(got, versions) {
		t.Fatalf("file versions after the backfill:\n%v\nwant\n%v", got, versions)
	}
	if third := crawlOnce(t, s, src, o); third.Status != StatusUnchanged {
		t.Fatalf("the crawl after the backfill: %+v, want unchanged", third)
	}
}
