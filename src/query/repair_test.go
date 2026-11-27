package query

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// TestRepairIdents takes a lake in the shape a crawl before 2026-11-27 wrote for a Latin-1
// author line (NULL name, email and time, the raw bytes kept, path_changes copying the
// NULLs) and checks that RepairIdents fills commits and path_changes from the raw bytes,
// keeps them, and that a second run finds nothing.
func TestRepairIdents(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	gittest.Commit(t, src, "b.txt", "two\n", "two") // rewritten below with a Latin-1 author
	tree := strings.TrimSpace(gittest.Git(t, src, "rev-parse", "HEAD^{tree}"))
	parent := strings.TrimSpace(gittest.Git(t, src, "rev-parse", "HEAD~1"))
	body := fmt.Sprintf("tree %s\nparent %s\nauthor Ilpo J\xe4rvinen <x@example.org> 1194758588 +0200\n"+
		"committer Ilpo J\xe4rvinen <x@example.org> 1194758588 +0200\n\ntwo\n", tree, parent)
	obj := filepath.Join(t.TempDir(), "commit")
	if err := os.WriteFile(obj, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	oid := strings.TrimSpace(gittest.Git(t, src, "hash-object", "-w", "-t", "commit", obj))
	gittest.Git(t, src, "update-ref", "HEAD", oid)

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Derive(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	// The old shape: the parts of a raw line were NULL, in commits and in path_changes.
	mt, err := begin(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	m := l.Current()
	blank := func(table, cols string, rows int64) {
		t.Helper()
		var set []string
		for _, c := range strings.Split(cols, " ") {
			set = append(set, fmt.Sprintf("CASE WHEN t.commit_oid = '%s' THEN NULL ELSE t.%s END AS %s", oid, c, c))
		}
		q := fmt.Sprintf("SELECT t.* EXCLUDE (filename, file_row_number) REPLACE (%s) FROM %s AS t ORDER BY %s, t.filename, t.file_row_number",
			strings.Join(set, ", "), readParquet(mt.e.dir, m.Files(table), true), sortKeys[table])
		if err := mt.replace(t.Context(), table, q, rows); err != nil {
			t.Fatal(err)
		}
	}
	blank(lake.TableCommits, "author_name author_email author_ts author_tz committer_name committer_email committer_ts committer_tz", m.Rows(lake.TableCommits))
	blank(lake.TablePathChanges, "author_name author_email author_ts", m.Rows(lake.TablePathChanges))
	if err := mt.finish(t.Context(), lake.ManifestChange{Replace: []string{lake.TableCommits, lake.TablePathChanges}}, nil); err != nil {
		t.Fatal(err)
	}
	one := func(q string) string {
		t.Helper()
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = e.Close() }()
		res, err := e.SQL(t.Context(), q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		var out []string
		for _, r := range res.Rows {
			for _, v := range r {
				out = append(out, fmt.Sprint(v))
			}
		}
		return strings.Join(out, "|")
	}
	commit := "SELECT coalesce(author_name, 'NULL'), coalesce(author_ts, 0), coalesce(committer_name, 'NULL'), author_raw IS NOT NULL FROM commits WHERE commit_oid = '" + oid + "'"
	path := "SELECT coalesce(author_name, 'NULL'), coalesce(author_ts, 0) FROM path_changes WHERE commit_oid = '" + oid + "'"
	if got := one(commit); got != "NULL|0|NULL|true" {
		t.Fatalf("before the repair: %s", got)
	}

	r, err := RepairIdents(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	if r.Commits != 1 || r.Tags != 0 || len(r.Tables) != 2 {
		t.Fatalf("repaired %+v, want 1 commit in commits and path_changes", r)
	}
	if got := one(commit); got != "Ilpo Järvinen|1194758588|Ilpo Järvinen|true" {
		t.Fatalf("commits after the repair: %s", got)
	}
	if got := one(path); got != "Ilpo Järvinen|1194758588" {
		t.Fatalf("path_changes after the repair: %s", got)
	}
	if n := one("SELECT count(*) FROM commits"); n != "2" {
		t.Fatalf("commits rows %s, want 2", n)
	}
	seq := l.Current().Seq
	again, err := RepairIdents(t.Context(), l)
	if err != nil || again.Commits != 0 || len(again.Tables) != 0 || l.Current().Seq != seq {
		t.Fatalf("second run: %+v, %v, manifest %d then %d", again, err, seq, l.Current().Seq)
	}
}
