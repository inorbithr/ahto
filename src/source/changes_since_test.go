package source

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// sinceFixture is a repository with a tag at each of its first two commits, a commit
// with a body that holds an email, one with a body of 5000 characters, a merged side
// branch and a last commit: its commits are named by their subjects.
func sinceFixture(t *testing.T) (w string, oids map[string]string) {
	t.Helper()
	w = gittest.Init(t)
	oids = map[string]string{}
	add := func(file, content, msg string) {
		msg = strings.TrimSpace(msg)
		subject, _, _ := strings.Cut(msg, "\n")
		oids[subject] = gittest.Commit(t, w, file, content, msg)
	}
	add("pkg/a/a.go", "package a\n\nfunc Open() {}\n", "first")
	gittest.Git(t, w, "tag", "v1")
	add("pkg/a/a.go", "package a\n\nfunc Open() { _ = 1 }\n", "second\n\nWhy: it was slow.\n\nAsk dev@example.com.\n")
	gittest.Git(t, w, "tag", "-a", "-m", "release two", "v2")
	gittest.Git(t, w, "branch", "rel")
	add("docs/long.md", "# long\n", "third\n\n"+strings.Repeat("word ", 1000))
	gittest.Git(t, w, "checkout", "-q", "-b", "side")
	add("side/s.go", "package side\n", "side work")
	gittest.Git(t, w, "checkout", "-q", "main")
	add("pkg/m.go", "package a\n", "fourth")
	gittest.Git(t, w, "merge", "-q", "--no-ff", "-m", "Merge side", "side")
	// fifth changes a file outside pkg/a as well, so path must narrow the files.
	if err := os.WriteFile(filepath.Join(w, "NOTES.md"), []byte("notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", "--", "NOTES.md")
	add("pkg/a/a.go", "package a\n\nfunc Open() { _ = 2 }\n", "fifth")
	gittest.Git(t, w, "tag", "v3")
	return w, oids
}

func TestChangesSince(t *testing.T) {
	if !duckdb.ArrowBuilt {
		t.Skip("built-ins answer in Arrow")
	}
	w, oids := sinceFixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	f := serveSettings(t, w, s)
	run := func(args map[string]string) []map[string]string {
		t.Helper()
		rows, err := runTool(t, f, "changes_since", args)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	subjects := func(rows []map[string]string) []string {
		var out []string
		for _, r := range rows {
			out = append(out, r["subject"])
		}
		return out
	}
	want := []string{"fifth", "fourth", "side work", "third", "second"}
	// git log --no-merges v1..HEAD, as a set: the commits are made in one second.
	byTag := run(map[string]string{"rev": "v1"})
	if got := subjects(byTag); !sameSet(got, want) {
		t.Errorf("changes_since v1 = %v, want %v and no merge", got, want)
	}
	// An annotated tag is peeled, a short oid and a branch name resolve the same way.
	for rev, wantSubjects := range map[string][]string{
		"v2":               {"fifth", "fourth", "side work", "third"},
		oids["second"][:8]: {"fifth", "fourth", "side work", "third"},
		"rel":              {"fifth", "fourth", "side work", "third"},
		oids["third"]:      {"fifth", "fourth", "side work"},
		"v3":               nil,
		oids["fourth"][:7]: {"fifth", "side work"},
		"side":             {"fifth", "fourth"},
	} {
		if got := subjects(run(map[string]string{"rev": rev})); !sameSet(got, wantSubjects) {
			t.Errorf("changes_since %s = %v, want %v", rev, got, wantSubjects)
		}
	}
	// The row of a commit: author without an email, its files, its body.
	for _, r := range byTag {
		if strings.Contains(r["author"], "@") {
			t.Errorf("an email in the author: %v", r)
		}
		switch r["subject"] {
		case "second":
			if r["commit_oid"] != oids["second"] || r["files"] != "1" || r["paths"] != "pkg/a/a.go" {
				t.Errorf("second = %v", r)
			}
			if !strings.Contains(r["body"], "Why: it was slow.") || strings.Contains(r["body"], "example.com") || strings.HasPrefix(r["body"], "\n") || strings.HasSuffix(r["body"], "\n") {
				t.Errorf("second body = %q, want the message after the subject, trimmed, with the email hidden", r["body"])
			}
		case "fifth":
			if r["body"] != "" {
				t.Errorf("a commit with no body has body %q", r["body"])
			}
		case "third":
			n := len([]rune(r["body"]))
			if n > query.BodyCap+len([]rune(query.BodyCut)) || !strings.HasSuffix(r["body"], query.BodyCut) {
				t.Errorf("third body has %d characters and ends %q, want it capped near %d and marked", n, r["body"][max(0, len(r["body"])-5):], query.BodyCap)
			}
		}
	}
	// path narrows the commits and the files.
	rows := run(map[string]string{"rev": "v1", "path": "pkg/a"})
	if got := subjects(rows); !sameSet(got, []string{"fifth", "second"}) {
		t.Errorf("changes_since v1 path=pkg/a = %v, want fifth and second", got)
	}
	if all := run(map[string]string{"rev": "v1"}); !has(all, map[string]string{"subject": "fifth", "files": "2"}) {
		t.Errorf("without path fifth should list 2 files: %v", all)
	}
	for _, r := range rows {
		if r["paths"] != "pkg/a/a.go" || r["files"] != "1" {
			t.Errorf("path row = %v", r)
		}
	}
	// limit keeps the newest rows.
	if rows := run(map[string]string{"rev": "v1", "limit": "2"}); len(rows) != 2 {
		t.Errorf("limit 2 gave %d rows", len(rows))
	}
	// An unknown rev is an error that names it.
	if _, err := runTool(t, f, "changes_since", map[string]string{"rev": "no-such-tag"}); err == nil || !strings.Contains(err.Error(), "no-such-tag") {
		t.Errorf("unknown rev error = %v, want one naming it", err)
	}
	// A second call is answered from the pure cache: the same rows.
	if again := run(map[string]string{"rev": "v1"}); !slices.EqualFunc(again, byTag, func(a, b map[string]string) bool { return a["commit_oid"] == b["commit_oid"] }) {
		t.Errorf("a repeated call changed its rows")
	}

	// hot_files: a time since is unchanged, a rev since counts only the commits after it.
	hot := func(since string) map[string]string {
		t.Helper()
		rows, err := runTool(t, f, "hot_files", map[string]string{"since": since, "limit": "100"})
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, r := range rows {
			m[r["path"]] = r["commits"]
		}
		return m
	}
	if m := hot(strconv.Itoa(0)); m["pkg/a/a.go"] != "3" {
		t.Errorf("hot_files since a time = %v, want pkg/a/a.go changed 3 times", m)
	}
	if m := hot("v1"); m["pkg/a/a.go"] != "2" || m["docs/long.md"] != "1" || m["side/s.go"] != "1" {
		t.Errorf("hot_files since v1 = %v, want a.go 2 and the files after it", m)
	}
	if m := hot("v2"); m["pkg/a/a.go"] != "1" {
		t.Errorf("hot_files since v2 = %v", m)
	}
	f.srv.Builtins() // keep the server in use until here
}

// TestHistoryBodies checks the commit body in explain_symbol, explain_change and
// symbol_history.
func TestHistoryBodies(t *testing.T) {
	if !duckdb.ArrowBuilt {
		t.Skip("built-ins answer in Arrow")
	}
	w, _ := sinceFixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	f := serveSettings(t, w, s)
	rows, err := runTool(t, f, "explain_symbol", map[string]string{"name": "Open"})
	if err != nil {
		t.Fatal(err)
	}
	var second string
	for _, r := range rows {
		if r["section"] == "history" && strings.Contains(r["detail"], ": second") {
			second = r["detail"]
		}
	}
	if !strings.Contains(second, "Why: it was slow.") || strings.Contains(second, "example.com") {
		t.Errorf("explain_symbol history row for second = %q, want the body, email hidden: %v", second, rows)
	}
	rows, err = runTool(t, f, "explain_change", map[string]string{"paths": "pkg/a/a.go"})
	if err != nil {
		t.Fatal(err)
	}
	second = ""
	for _, r := range rows {
		if r["section"] == "history" && strings.Contains(r["detail"], ": second") {
			second = r["detail"]
		}
	}
	if !strings.Contains(second, "Why: it was slow.") || strings.Contains(second, "example.com") {
		t.Errorf("explain_change history row for second = %q, want the body, email hidden: %v", second, rows)
	}
	hist, err := runTool(t, f, "symbol_history", map[string]string{"name": "Open"})
	if err != nil {
		t.Fatal(err)
	}
	if !has(hist, map[string]string{"subject": "second"}) {
		t.Fatalf("symbol_history = %v", hist)
	}
	for _, r := range hist {
		if r["subject"] == "second" && (!strings.Contains(r["body"], "Why: it was slow.") || strings.Contains(r["body"], "example.com")) {
			t.Errorf("symbol_history body = %q", r["body"])
		}
	}
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
