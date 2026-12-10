package query_test

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
)

// WarmRust carries on after a repository whose derive fails: the repository first in the list
// fails (its engine is closed), the one after it is still warm, and the error comes back.
func TestWarmRustContinuesAfterAFailingRepository(t *testing.T) {
	w := laketest.TempLake(t)
	s := w.Settings()
	src := gittest.Init(t)
	gittest.Commit(t, src, "src/lib.rs", "mod hidden;\npub mod api;\n", "lib")
	gittest.Commit(t, src, "src/hidden.rs", "pub fn leak() {}\n", "hidden")
	gittest.Commit(t, src, "src/api.rs", "pub fn open() {}\n", "api")
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := query.Derive(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if _, err := parse.Run(t.Context(), w, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
		t.Fatal(err)
	}
	l := laketest.ReopenRead(t, w)
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	dead, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	bad, err := dead.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: "a-bad"})
	if err != nil {
		t.Fatal(err)
	}
	_ = dead.Close()
	good, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: "b-good"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "git", "-C", src, "rev-parse", "HEAD^{tree}").Output()
	if err != nil {
		t.Fatal(err)
	}
	tree := strings.TrimSpace(string(out))
	query.StoreHeadFilesForTest(bad, tree)
	query.StoreHeadFilesForTest(good, tree)
	err = e.WarmRust(t.Context(), []*query.Repo{bad, good})
	if err == nil || !strings.Contains(err.Error(), "a-bad") {
		t.Fatalf("WarmRust error = %v; want the failing repository's", err)
	}
	if !query.RustWarmForTest(good, tree) {
		t.Fatal("the repository after the failing one was not warmed")
	}
}

// The Rust derive reads the imports and symbols of the tree's own .rs blobs, not of the lake:
// a lake with a large Rust repository beside a small one derives the small tree to the same
// rows as the lake-wide SQL did. The lake holds a third repository ("twin") with the same
// module names as "small" and one .rs blob (src/api.rs) shared with it, same content and same
// blob id, so a derive that leaked rows across repositories or trees would differ from the
// lake-wide rows (2026-12-10: 32 to 42 s a repository in the head load for trees with little Rust).
func TestRustDeriveReadsOnlyTheTreesOwnBlobs(t *testing.T) {
	w := laketest.TempLake(t)
	s := w.Settings()
	trees := map[string]string{}
	for name, files := range map[string]map[string]string{
		"small": {"src/lib.rs": "mod hidden;\npub mod api;\npub use hidden::Leak;\nstruct Priv;\nimpl Priv { pub fn m(&self) {} }\n", "src/hidden.rs": "pub struct Leak;\n", "src/api.rs": "pub fn open() {}\n"},
		"twin":  {"src/lib.rs": "mod hidden;\npub mod api;\npub use hidden::Other;\nstruct Twin;\nimpl Twin { pub fn t(&self) {} }\n", "src/hidden.rs": "pub struct Other;\n", "src/api.rs": "pub fn open() {}\n"},
		"big":   {"src/lib.rs": "mod inner;\nmod other;\npub use inner::*;\n", "src/inner.rs": "pub struct Big;\nimpl Big { pub fn go(&self) {} }\n", "src/other.rs": "pub struct Other;\n"},
	} {
		src := gittest.Init(t)
		for f, c := range files {
			gittest.Commit(t, src, f, c, "add "+f)
		}
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{}); err != nil {
			t.Fatal(err)
		}
		out, err := exec.CommandContext(t.Context(), "git", "-C", src, "rev-parse", "HEAD^{tree}").Output()
		if err != nil {
			t.Fatal(err)
		}
		trees[name] = strings.TrimSpace(string(out))
	}
	if _, err := query.Derive(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if _, err := parse.Run(t.Context(), w, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
		t.Fatal(err)
	}
	l := laketest.ReopenRead(t, w)
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	rows := func(tree string, unscoped bool) (string, error) {
		res, err := e.SQL(t.Context(), query.RustHiddenSQLForTest(tree, unscoped))
		if err != nil {
			return "", err
		}
		var out []string
		for _, r := range res.Rows {
			out = append(out, fmt.Sprint(r...))
		}
		slices.Sort(out)
		return strings.Join(out, "\n"), nil
	}
	// (1) the same rows, scoped and not, for each tree.
	for name, tree := range trees {
		old, err := rows(tree, true)
		if err != nil {
			t.Fatal(err)
		}
		got, err := rows(tree, false)
		if err != nil {
			t.Fatal(err)
		}
		if got != old || strings.Count(got, "\n") < 1 {
			t.Errorf("%s: scoped rows differ from the lake-wide ones (or are empty):\nscoped:\n%s\nlake-wide:\n%s", name, got, old)
		}
	}
	// (2) the plan: the scans of imports and symbols carry a blob_oid filter cut from the
	// tree's .rs blobs and emit fewer rows than the lake-wide scans, which carry none.
	type scan struct {
		table  string
		filter bool
		rows   float64
	}
	scans := func(unscoped bool) map[string]scan {
		res, err := e.SQL(t.Context(), "EXPLAIN (ANALYZE, FORMAT JSON) "+query.RustHiddenSQLForTest(trees["small"], unscoped))
		if err != nil {
			t.Fatal(err)
		}
		var plan struct {
			Operator []json.RawMessage `json:"operator"`
		}
		if err := json.Unmarshal([]byte(res.Rows[0][1].(string)), &plan); err != nil {
			t.Fatal(err)
		}
		out := map[string]scan{}
		var walk func(raw json.RawMessage)
		walk = func(raw json.RawMessage) {
			var n struct {
				Name  string            `json:"name"`
				Extra map[string]any    `json:"extra_info"`
				Rows  float64           `json:"intermediate_rows"`
				Kids  []json.RawMessage `json:"children"`
			}
			if err := json.Unmarshal(raw, &n); err != nil {
				t.Fatal(err)
			}
			if f, _ := n.Extra["Filename(s)"].(string); n.Name == "READ_PARQUET" {
				for _, tb := range []string{"imports", "symbols"} {
					if strings.Contains(f, "/"+tb+"/") {
						df := fmt.Sprint(n.Extra["Dynamic Filters"], n.Extra["Filters"])
						out[tb] = scan{tb, strings.Contains(df, "blob_oid IN"), n.Rows}
					}
				}
			}
			for _, k := range n.Kids {
				walk(k)
			}
		}
		for _, o := range plan.Operator {
			walk(o)
		}
		return out
	}
	old, got := scans(true), scans(false)
	for _, tb := range []string{"imports", "symbols"} {
		if old[tb].table == "" || got[tb].table == "" {
			t.Fatalf("no scan of %s in the plan (old %v, scoped %v)", tb, old, got)
		}
		if old[tb].filter || !got[tb].filter {
			t.Errorf("%s scan: blob_oid filter lake-wide=%v scoped=%v; want false and true", tb, old[tb].filter, got[tb].filter)
		}
		if got[tb].rows > old[tb].rows {
			t.Errorf("%s scan emitted %v rows scoped, %v lake-wide", tb, got[tb].rows, old[tb].rows)
		}
	}
}
