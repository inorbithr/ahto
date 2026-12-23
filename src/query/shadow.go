package query

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	driver "github.com/duckdb/duckdb-go/v2"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/runs"
)

// Client SQL never reads an email address (atlas/adr/0028). Hiding them in the answer
// alone is not enough: reverse(author_email) or hex(text) is no longer an address when
// the answer is checked. So client SQL runs over a shadow of each view it reads (shadow):
// an email column becomes the first 16 hex characters of its address's salted SHA-256,
// the same for the same address in every table, so a client can still count, group and
// join authors; every other column whose type may hold text (file contents, paths, ref
// names, urls, messages, raw bytes) passes through masked before the client's SQL sees
// it. Numbers, dates, booleans and ids (isID) pass as they are.

// shadowed are the email columns the shadow hashes, by table. author_logins' is already
// trimmed and lowercase, so its hash is the one of commits.
var shadowed = map[string][]string{
	lake.TableCommits:      {"author_email", "committer_email"},
	lake.TableTags:         {"tagger_email"},
	lake.TablePathChanges:  {"author_email"},
	lake.TableAuthorLogins: {"author_email"},
}

// column is a column of a view and its DuckDB type, as DESCRIBE writes it.
type column struct{ name, typ string }

// columns are the columns of view, described once per engine: a run view's from
// runs.Views, so describing it asks no gate; a lake view's with DESCRIBE.
func (e *Engine) columns(ctx context.Context, view string) ([]column, error) {
	if c, ok := e.shapes.Load(view); ok {
		return c.([]column), nil
	}
	if view == headWalkName {
		return headWalkColumns, nil // the table may not be made yet (makeMacros)
	}
	var cols []column
	if i := slices.IndexFunc(runs.Views, func(v runs.View) bool { return v.Name == view }); i >= 0 {
		for _, c := range runs.Views[i].Columns {
			typ := "VARCHAR"
			switch c.Type {
			case driver.TYPE_VARCHAR:
			case driver.TYPE_BOOLEAN:
				typ = "BOOLEAN"
			case driver.TYPE_INTEGER:
				typ = "INTEGER"
			case driver.TYPE_BIGINT:
				typ = "BIGINT"
			case driver.TYPE_DOUBLE:
				typ = "DOUBLE"
			case driver.TYPE_TIMESTAMP_TZ:
				typ = "TIMESTAMP WITH TIME ZONE"
			default:
				typ = "?" // not plain: masked makes it NULL when its text holds an address
			}
			if c.List {
				typ += "[]"
			}
			cols = append(cols, column{c.Name, typ})
		}
	} else {
		res, err := e.SQL(ctx, "DESCRIBE SELECT * FROM "+duckdb.QuoteName(view))
		if err != nil {
			return nil, fmt.Errorf("query: the columns of %s: %w", view, err)
		}
		for _, r := range res.Rows {
			name, _ := r[0].(string)
			typ, _ := r[1].(string)
			cols = append(cols, column{name, typ})
		}
	}
	e.shapes.Store(view, cols)
	return cols, nil
}

// shadow is the WITH clause that puts the shadow of each view in reads in place of the
// view for the SELECT after it: its email columns hashed and its other columns masked,
// for each view with a column that is not plain. Its CTEs are NOT MATERIALIZED, so
// DuckDB still pushes the columns read into the scan, and a filter on a plain column
// into the files. It holds the salt: no error or log may carry it.
func (e *Engine) shadow(ctx context.Context, reads []string) (string, error) {
	var ctes []string
	for _, t := range reads {
		cols, err := e.columns(ctx, t)
		if err != nil {
			return "", err
		}
		var items []string
		for _, c := range cols {
			col := duckdb.QuoteName(c.name)
			switch {
			case slices.Contains(shadowed[t], c.name):
				items = append(items, hashEmailSQL(col))
			case !plainType.MatchString(c.typ) && !isID(c.name):
				items = append(items, masked(col, c.typ))
			}
		}
		if len(items) == 0 {
			continue
		}
		name := duckdb.QuoteName(t)
		ctes = append(ctes, fmt.Sprintf("%s AS NOT MATERIALIZED (SELECT * REPLACE (%s) FROM %s)", name, strings.Join(items, ", "), name))
	}
	if len(ctes) == 0 {
		return "", nil
	}
	return "WITH " + strings.Join(ctes, ",\n") + "\n", nil
}

// isID is whether the column name holds an id the crawl writes, never text from the
// repository: a git object id in hex (parsed and checked as hex) or a repository's UUID.
// It passes as it is, so a filter on it still reaches the files.
func isID(name string) bool { return strings.HasSuffix(name, "_oid") || name == "repo_id" }

// reads are the views the parse tree of client SQL (check passed it) reads, sorted: each
// table it names that is a view, a client CTE of that name included (its body may read
// the view), and the views each macro it calls reads.
func (e *Engine) reads(tree any) []string {
	seen := map[string]bool{}
	var walk func(any)
	walk = func(node any) {
		switch v := node.(type) {
		case []any:
			for _, x := range v {
				walk(x)
			}
		case map[string]any:
			if v["type"] == "BASE_TABLE" {
				if name, ok := v["table_name"].(string); ok {
					seen[strings.ToLower(name)] = true
				}
			}
			if name, ok := v["function_name"].(string); ok {
				for _, t := range macroReads()[strings.ToLower(name)] {
					seen[t] = true
				}
			}
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(tree)
	var out []string
	for t := range seen {
		// head_walk is a table of the engine and no view, but it holds paths as the lake has
		// them: a client reads it masked, through head_files.
		if _, ok := e.views[t]; ok || t == headWalkName {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

// macroReads are the names each macro's SQL holds, those of the macros it calls
// included: the views among them are the ones it reads.
var macroReads = sync.OnceValue(func() map[string][]string {
	word := regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
	words := map[string][]string{}
	for _, m := range macros {
		w := word.FindAllString(strings.ToLower(m), -1)
		words[w[2]] = w[3:] // CREATE MACRO name
	}
	out := map[string][]string{}
	for name := range words {
		seen := map[string]bool{name: true}
		todo := []string{name}
		for len(todo) > 0 {
			n := todo[0]
			todo = todo[1:]
			for _, w := range words[n] {
				if !seen[w] {
					seen[w] = true
					if _, ok := words[w]; ok {
						todo = append(todo, w)
					}
				}
			}
		}
		for w := range seen {
			out[name] = append(out[name], w)
		}
	}
	return out
})

// hashEmailSQL is the SQL item that puts the hash of the address in the column c in its
// place: the first 16 hex characters of the SHA-256 of the salt and the trimmed, lower
// case address. An empty or blank one stays as it is and NULL stays NULL.
func hashEmailSQL(c string) string {
	return fmt.Sprintf("CASE WHEN trim(%s) = '' THEN %s ELSE left(sha256(%s || lower(trim(%s))), 16) END AS %s",
		c, c, duckdb.QuoteText(emailSalt()), c, c)
}

// emailSalt is the secret this install mixes into each email address before it hashes
// it (hashEmailSQL): 64 hex characters from the file private/email-salt in the data
// folder, made on first use, so a hash stays the same across restarts and a client
// cannot hash a guessed address to find it. Without a data folder, when the file cannot
// be made or read, and in tests, it is random for this process: the hashes still hide
// the addresses but change at each start.
var emailSalt = sync.OnceValue(func() string {
	if dir := datadir.Join("private"); dir != "" && !testing.Testing() {
		if s, err := loadSalt(filepath.Join(dir, "email-salt")); err == nil {
			return s
		}
	}
	return newSalt()
})

// EmailSalt is the salt of emailSalt, for a process that runs client SQL for this one
// and must hash addresses the same way (src/source, query worker).
func EmailSalt() string { return emailSalt() }

// SetEmailSalt makes salt the one hashEmailSQL uses, before the first query. The query
// worker takes the salt of the process that started it, so it needs no data folder.
func SetEmailSalt(salt string) { emailSalt = sync.OnceValue(func() string { return salt }) }

func newSalt() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails (Go 1.24)
	return hex.EncodeToString(b)
}

// loadSalt reads the salt in path, writing a new one first when there is none. Its
// folder is made private (datadir.Private). Of two processes that start at once, one
// writes the salt and the other reads it.
func loadSalt(path string) (string, error) {
	if err := datadir.Private(filepath.Dir(path)); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	name := filepath.Base(path)
	if err := atomicfile.WriteOnce(root, name, []byte(newSalt()+"\n")); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	b, err := root.ReadFile(name)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if _, err := hex.DecodeString(s); err != nil || len(s) != 64 {
		return "", errors.New("query: the email salt is not 64 hex characters")
	}
	return s, nil
}
