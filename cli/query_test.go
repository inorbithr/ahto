package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

// lakeCLI crawls the history fixture into a new lake and returns a function that runs
// ahto on it and fails the test on an error.
func lakeCLI(t *testing.T) (ahto func(args ...string) string, lakeDir, work string) {
	t.Helper()
	work = historyFixture(t)
	lakeDir = filepath.Join(t.TempDir(), "lake")
	ahto = ahtoOn(t, lakeDir)
	ahto("crawl", "--all-branches", "--tag", "*", work)
	return ahto, lakeDir, work
}

// ahtoOn returns a function that runs ahto on the lake in lakeDir and fails t on an error.
func ahtoOn(t *testing.T, lakeDir string) func(args ...string) string {
	return func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, "", append([]string{"--lake", lakeDir}, args...)...)
		if err != nil {
			t.Fatalf("ahto %s: %v", strings.Join(args, " "), err)
		}
		return out
	}
}

// query file prints the last result of a script; explain prints a profile; schema
// describes every column; an export to JSON, CSV and Parquet reads back as the rows it
// was made from.
func TestQueryFileExplainSchemaExport(t *testing.T) {
	ahto, lakeDir, _ := lakeCLI(t)
	dir := t.TempDir()

	script := filepath.Join(dir, "q.sql")
	body := "CREATE TEMP TABLE c AS SELECT commit_oid FROM commits;\n-- a comment\nSELECT count(*) AS n FROM c;\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(ahto("query", "sql", "-o", "csv", "SELECT count(*) AS n FROM commits"))
	if got := strings.TrimSpace(ahto("query", "file", "-o", "csv", script)); got != want || got == "n\n0" {
		t.Errorf("query file = %q, want %q", got, want)
	}

	var ops []struct {
		Depth int    `json:"depth"`
		Name  string `json:"name"`
		Rows  int64  `json:"rows"`
	}
	if err := json.Unmarshal([]byte(ahto("query", "explain", "-o", "json", "SELECT sum(parent_count) FROM commits")), &ops); err != nil {
		t.Fatal(err)
	}
	scans := 0
	for _, o := range ops[1:] {
		if o.Depth < 1 || o.Name == "" {
			t.Errorf("operator %+v", o)
		}
		if (strings.Contains(o.Name, "SCAN") || strings.Contains(o.Name, "PARQUET")) && o.Rows > 0 {
			scans++
		}
	}
	if len(ops) < 3 || ops[0].Name != "QUERY" || ops[0].Depth != 0 || scans == 0 {
		t.Errorf("explain = %+v", ops)
	}
	if out := ahto("query", "explain", "SELECT * FROM files_at((SELECT tree_oid FROM commits LIMIT 1))"); !strings.Contains(out, "OPERATOR") || !strings.Contains(out, "QUERY") {
		t.Errorf("explain table:\n%s", out)
	}

	var cols []columnDoc
	if err := json.Unmarshal([]byte(ahto("query", "schema", "-o", "json")), &cols); err != nil {
		t.Fatal(err)
	}
	tables := map[string]bool{}
	for _, c := range cols {
		tables[c.Table] = true
		if c.Type == "" || c.Description == "" {
			t.Errorf("column %s.%s has no type or description", c.Table, c.Column)
		}
	}
	if !tables["blob_contents"] || !tables["tree_files"] || !tables["syntax_nodes"] || !tables["advisories"] || !tables["author_logins"] || !tables["package_versions"] || !tables["deps_shadow"] || len(tables) != 37 {
		t.Errorf("schema has %d tables: %v", len(tables), tables)
	}
	if out := ahto("query", "schema", "blob_contents"); !strings.Contains(out, "blob_oid") || !strings.Contains(out, "VARCHAR") || strings.Contains(out, "commit_oid") {
		t.Errorf("schema blob_contents:\n%s", out)
	}
	if out := ahto("query", "tables"); !strings.Contains(out, "blob_contents") {
		t.Errorf("query tables has no blob_contents:\n%s", out)
	}
	// The default scope keeps the text blobs of the baseline tree.
	if tb := manifestRows(t, ahto)["blob_contents"]; tb.Rows == 0 || tb.Files == 0 {
		t.Errorf("query tables: blob_contents %+v", tb)
	}
	if out := ahto("query", "sql", "-o", "json", "SELECT count(*) AS n FROM blob_contents JOIN blobs USING (blob_oid) WHERE is_binary OR NOT utf8_valid"); !strings.Contains(out, `"n": 0`) {
		t.Errorf("blob_contents has binary or non-UTF-8 blobs:\n%s", out)
	}

	// Text with a comma, a quote and a line break, NULLs, integers and booleans.
	const q = `SELECT c.commit_oid, c.parent_count, c.author_name, c.author_ts, c.message, c.encoding, b.is_binary
FROM commits c LEFT JOIN blobs b ON b.blob_oid = c.tree_oid
UNION ALL SELECT 'x', 0, 'a, "b"' || chr(10) || 'c', -1, NULL, 'e', true
ORDER BY 1`
	orig := ahto("query", "sql", "-o", "csv", q)
	if strings.Count(orig, "\n") < 10 {
		t.Fatalf("too few rows to compare:\n%s", orig)
	}
	readers := map[string]string{"json": "read_json('%s')", "csv": "read_csv('%s')", "parquet": "read_parquet('%s')"}
	for format, reader := range readers {
		out := filepath.Join(dir, "export."+format)
		args := []string{"query", "export", "--format", format, "--out", out}
		if format == "parquet" {
			args = append(args, "--compression", "lz4")
		}
		if msg := ahto(append(args, q)...); !strings.Contains(msg, "wrote ") {
			t.Errorf("export %s: %q", format, msg)
		}
		back := ahto("query", "sql", "-o", "csv", "SELECT * FROM "+strings.Replace(reader, "%s", out, 1)+" ORDER BY 1")
		if back != orig {
			t.Errorf("%s export does not round-trip:\n%s\nwant\n%s", format, back, orig)
		}
	}
	// Arrow is no DuckDB reader: read it back with arrow.ReadIPC and compare the ids.
	if duckdb.ArrowBuilt {
		out := filepath.Join(dir, "export.arrow")
		if msg := ahto("query", "export", "--format", "arrow", "--out", out, q); !strings.Contains(msg, "wrote ") {
			t.Errorf("export arrow: %q", msg)
		}
		f, err := os.Open(out) //nolint:gosec // the test's own file
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		r, err := arrow.ReadIPC(f)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Release()
		var ids []string
		for r.Next() {
			col := r.RecordBatch().Column(0)
			for i := range col.Len() {
				ids = append(ids, col.ValueStr(i))
			}
		}
		if want := ahto("query", "sql", "-o", "csv", "SELECT commit_oid FROM ("+q+") ORDER BY 1"); r.Err() != nil ||
			"commit_oid\n"+strings.Join(ids, "\n")+"\n" != want {
			t.Errorf("arrow export: %v\n%q\nwant\n%q", r.Err(), ids, want)
		}
	}

	for _, bad := range [][]string{
		{"query", "file"}, {"query", "file", filepath.Join(dir, "nope.sql")}, {"query", "explain"},
		{"query", "schema", "nope"}, {"query", "export", "--out", filepath.Join(dir, "x"), "SELECT 1", "2"},
		{"query", "export", "--format", "xml", "--out", filepath.Join(dir, "x"), "SELECT 1"},
		{"query", "export", "--format", "csv", "--compression", "zstd", "--out", filepath.Join(dir, "x"), "SELECT 1"},
		{"query", "export", "--format", "arrow", "--compression", "zstd", "--out", filepath.Join(dir, "x"), "SELECT 1"},
		{"query", "export", "--compression", "brotli", "--out", filepath.Join(dir, "x"), "SELECT 1"},
		{"query", "export", "SELECT 1"},
	} {
		if _, err := runCLI(t, "", append([]string{"--lake", lakeDir}, bad...)...); err == nil {
			t.Errorf("ahto %q succeeded", bad)
		}
	}
}
