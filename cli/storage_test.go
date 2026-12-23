package cli

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// sums is each table's row count and a checksum of its sorted rows, through the views.
func sums(t *testing.T, ahto func(args ...string) string) map[string]string {
	t.Helper()
	var parts []string
	for _, tb := range lake.Tables {
		parts = append(parts, "SELECT '"+tb+"' AS t, count(*) || ' ' || md5(coalesce(string_agg(r::VARCHAR, chr(10) ORDER BY r::VARCHAR), '')) AS s FROM "+tb+" r")
	}
	var rows []struct{ T, S string }
	if err := json.Unmarshal([]byte(ahto("query", "sql", "-o", "json", strings.Join(parts, " UNION ALL "))), &rows); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range rows {
		out[r.T] = r.S
	}
	return out
}

// manifestRows is each table's file and row counts from the manifest.
func manifestRows(t *testing.T, ahto func(args ...string) string) map[string]query.Table {
	t.Helper()
	var tables []query.Table
	if err := json.Unmarshal([]byte(ahto("query", "tables", "-o", "json")), &tables); err != nil {
		t.Fatal(err)
	}
	out := map[string]query.Table{}
	for _, tb := range tables {
		out[tb.Name] = tb
	}
	return out
}

// Compaction keeps every row and its content and leaves one file per table, which repo
// list, a re-crawl and storage verify read; gc after repo rm takes out what only the
// removed repository reached and keeps what another repository shares.
func TestStorageCompactGCVerify(t *testing.T) {
	ahto, lakeDir, work := lakeCLI(t)
	gittest.Commit(t, work, "later.txt", "later\n", "later")
	ahto("crawl", "--all-branches", "--tag", "*", work)
	ahto("storage", "verify")

	before, filesBefore := sums(t, ahto), manifestRows(t, ahto)
	if out := ahto("storage", "compact"); !strings.Contains(out, "no table has more than 64 files") {
		t.Errorf("compact with the default threshold:\n%s", out)
	}
	var ws []query.Rewritten
	if err := json.Unmarshal([]byte(ahto("storage", "compact", "--min-files", "1", "-o", "json")), &ws); err != nil {
		t.Fatal(err)
	}
	if len(ws) == 0 {
		t.Fatal("compact rewrote no table")
	}
	for _, w := range ws {
		if w.FilesBefore < 2 || w.FilesAfter != 1 || w.RowsBefore != w.RowsAfter || w.RowsAfter != filesBefore[w.Table].Rows {
			t.Errorf("compacted %+v", w)
		}
	}
	after := manifestRows(t, ahto)
	for name, tb := range filesBefore {
		if after[name].Rows != tb.Rows {
			t.Errorf("%s has %d rows after compaction, %d before", name, after[name].Rows, tb.Rows)
		}
	}
	if got := sums(t, ahto); !maps.Equal(got, before) {
		t.Errorf("compaction changed the rows:\n%v\nbefore\n%v", got, before)
	}
	ahto("storage", "verify")
	if out := ahto("repo", "list"); !strings.Contains(out, filepath.Base(work)) {
		t.Errorf("repo list after compaction:\n%s", out)
	}
	ahto("query", "sql", "SELECT * FROM repositories")
	gittest.Commit(t, work, "again.txt", "again\n", "again")
	ahto("crawl", "--all-branches", "--tag", "*", work)
	ahto("storage", "verify")
	ahto("storage", "compact", "commits")

	// A clone shares every object of work and adds one commit.
	kept := sums(t, ahto)
	clone := filepath.Join(t.TempDir(), "clone")
	gittest.Git(t, work, "clone", "-q", work, clone)
	gittest.Git(t, clone, "config", "user.email", "c@example.com")
	gittest.Git(t, clone, "config", "user.name", "c")
	only := gittest.Commit(t, clone, "only.txt", "only in the clone\n", "clone only")
	ahto("crawl", "--tag", "*", clone)
	ahto("storage", "verify")
	var repos []repoDoc
	if err := json.Unmarshal([]byte(ahto("repo", "list", "-o", "json")), &repos); err != nil || len(repos) != 2 {
		t.Fatalf("repo list: %v %+v", err, repos)
	}
	i := slices.IndexFunc(repos, func(r repoDoc) bool { return strings.HasSuffix(r.Name, "clone") })
	if i < 0 {
		t.Fatalf("no clone in %+v", repos)
	}
	gone := repos[i].RepoID
	ahto("repo", "rm", gone)
	var c query.Collected
	if err := json.Unmarshal([]byte(ahto("storage", "gc", "-o", "json")), &c); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Repos, []string{gone}) || c.Dropped["commits"] != 1 || c.Dropped["snapshots"] != 1 || len(c.Tables) == 0 {
		t.Errorf("gc = %+v", c)
	}
	ahto("storage", "verify")
	got := sums(t, ahto)
	for _, tb := range lake.Tables {
		if got[tb] != kept[tb] {
			t.Errorf("%s after gc: %s, before the clone %s", tb, got[tb], kept[tb])
		}
	}
	if out := ahto("query", "sql", "SELECT count(*) FROM commits WHERE commit_oid = '"+only+"'"); !strings.Contains(out, "0") {
		t.Errorf("the clone's commit is still in the lake:\n%s", out)
	}
	if out := ahto("repo", "list", "--all"); strings.Contains(out, gone) {
		t.Errorf("the removed repository is still listed after gc:\n%s", out)
	}
	if out := ahto("query", "sql", "SELECT count(*) AS n FROM repositories WHERE repo_id = '"+gone+"'"); !strings.Contains(out, "0") {
		t.Errorf("the removed repository still has a row after gc:\n%s", out)
	}
	if b, err := os.ReadFile(filepath.Join(lakeDir, "forgotten.json")); err != nil || !strings.Contains(string(b), gone) { //nolint:gosec // the test's own lake
		t.Errorf("gc did not keep the name of the removed repository: %v\n%s", err, b)
	}
	if out := ahto("storage", "gc"); !strings.Contains(out, "nothing to collect") {
		t.Errorf("a second gc:\n%s", out)
	}
	if _, err := runCLI(t, "", "--lake", lakeDir, "storage", "compact", "nope"); err == nil {
		t.Error("compact of an unknown table succeeded")
	}
	data, _ := filepath.Glob(filepath.Join(lakeDir, "data", "commits", "*.parquet"))
	for _, f := range data {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := runCLI(t, "", "--lake", lakeDir, "storage", "verify"); err == nil || len(data) == 0 {
		t.Errorf("verify passed with no commits files: %v\n%s", err, out)
	}
}
