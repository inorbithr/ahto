package upgrade

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The release workflows read secrets and variables that GitHub never gives back, so
// CREDENTIALS.md is the only place a person or an agent can learn that one exists and where.
// These tests keep it equal to .github/workflows/*.yml (atlas/rfc/0044, 2026-12-08).

// ref matches secrets.NAME, vars.NAME and the bracket forms secrets['NAME'].
var ref = regexp.MustCompile(`\b(secrets|vars)(?:\.([A-Za-z_][A-Za-z0-9_]*)|\[\s*['"]([A-Za-z_][A-Za-z0-9_]*)['"]\s*\])`)

// workflowRefs returns the names the workflow texts read, as "secret NAME" or "variable NAME".
// Comments are cut first so prose that mentions a name is not a read.
func workflowRefs(t *testing.T, texts map[string]string) map[string]bool {
	t.Helper()
	got := map[string]bool{}
	for _, text := range texts {
		for _, line := range strings.Split(text, "\n") {
			if i := strings.Index(line, "#"); i == 0 || (i > 0 && (line[i-1] == ' ' || line[i-1] == '\t')) {
				line = line[:i]
			}
			for _, m := range ref.FindAllStringSubmatch(line, -1) {
				kind, name := "secret", m[2]+m[3]
				if m[1] == "vars" {
					kind = "variable"
				}
				got[kind+" "+name] = true
			}
		}
	}
	return got
}

// inventoryRows returns the rows of the first table of CREDENTIALS.md whose first cell is a
// code-quoted NAME: "secret NAME" (a built-in token counts as a secret) or "variable NAME", mapped
// to whether the row says it is used outside workflows.
func inventoryRows(t *testing.T, md string) map[string]bool {
	t.Helper()
	rows := map[string]bool{}
	for _, line := range strings.Split(md, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 6 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`") {
			continue
		}
		name := strings.Trim(strings.TrimSpace(cells[1]), "`")
		kind := strings.TrimSpace(cells[2])
		if kind == "built-in" {
			kind = "secret"
		}
		if kind != "secret" && kind != "variable" {
			continue
		}
		key := kind + " " + name
		if _, dup := rows[key]; dup {
			t.Errorf("CREDENTIALS.md lists %q twice", key)
		}
		rows[key] = strings.HasPrefix(strings.TrimSpace(cells[4]), "outside workflows")
	}
	return rows
}

func diff(a, b map[string]bool, skip map[string]bool) []string {
	var out []string
	for k := range a {
		if !b[k] && !skip[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func repoText(t *testing.T, parts ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func workflowTexts(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows found: %v", err)
	}
	texts := map[string]string{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		texts[f] = string(raw)
	}
	return texts
}

// A workflow that reads a secret or variable CREDENTIALS.md does not list fails, and so does
// a listed one no workflow reads (unless its row says "outside workflows").
func TestCredentialsInventoryMatchesWorkflows(t *testing.T) {
	read := workflowRefs(t, workflowTexts(t))
	rows := inventoryRows(t, repoText(t, "CREDENTIALS.md"))
	if len(read) == 0 || len(rows) == 0 {
		t.Fatalf("parsed %d workflow reads and %d inventory rows; the parser is broken", len(read), len(rows))
	}
	listed := map[string]bool{}
	outside := map[string]bool{}
	for k, o := range rows {
		listed[k] = true
		outside[k] = o
	}
	if missing := diff(read, listed, nil); len(missing) > 0 {
		t.Errorf("workflows read these but CREDENTIALS.md does not list them: %v", missing)
	}
	if stale := diff(listed, read, outside); len(stale) > 0 {
		t.Errorf("CREDENTIALS.md lists these but no workflow reads them (mark a row \"outside workflows\" if one is used elsewhere): %v", stale)
	}
}

// The parser itself: a read the inventory lacks is found, comments and prose are not reads.
func TestCredentialsParserFindsUnlistedReads(t *testing.T) {
	texts := map[string]string{"x.yml": "a: ${{ secrets.NOT_LISTED }}\n# secrets.IN_COMMENT\nb: ${{ vars['A_VAR'] }} # vars.TRAILING\n"}
	got := workflowRefs(t, texts)
	if !got["secret NOT_LISTED"] || !got["variable A_VAR"] || len(got) != 2 {
		t.Errorf("got %v", got)
	}
	rows := inventoryRows(t, "| `NOT_HERE` | secret | x | outside workflows: demo | y | z | w |\n| `GITHUB_TOKEN` | built-in | a | b | c | d | e |\n")
	if !rows["secret NOT_HERE"] || rows["secret GITHUB_TOKEN"] {
		t.Errorf("rows %v", rows)
	}
}
