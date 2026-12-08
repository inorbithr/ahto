package query

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/perf"
)

// part is one lake of an engine over several (OpenLakes).
type part struct {
	l   *lake.Lake
	dir string // absolute
	m   lake.Manifest
}

// ownerKey is, for a table whose rows are git objects or facts about them, the columns
// that name what a row is about. Two lakes that crawled the same commit both hold its
// rows; an engine over several lakes keeps them from the first lake that has the key
// (OpenLakes). The parse tables are keyed by blob_oid against parse_status, so all of a
// blob's parse comes from one lake.
var ownerKey = map[string][]string{
	lake.TableCommits:       {"commit_oid"},
	lake.TableCommitParents: {"commit_oid"},
	lake.TableChanges:       {"commit_oid"},
	lake.TablePathChanges:   {"commit_oid"},
	lake.TableTags:          {"tag_oid"},
	lake.TableTrees:         {"tree_oid"},
	lake.TableTreeEntries:   {"tree_oid"},
	lake.TableTreeFiles:     {"tree_oid"},
	lake.TableBlobs:         {"blob_oid"},
	lake.TableBlobContents:  {"blob_oid"},
	lake.TableFileVersions:  {"path", "path_raw", "blob_oid", "mode"},
	lake.TableSubmodules:    {"gitmodules_blob_oid"},
	lake.TableLanguages:     {"language"},
}

// nullableKey are the key columns that may be NULL, compared with IS NOT DISTINCT FROM.
var nullableKey = []string{"path", "path_raw"}

// OpenLakes opens one engine over several lakes, the first being the default lake and the
// rest the lake locations in the order of the settings (atlas/rfc/0004, "Reading several
// lakes"). With one lake it is Open. Every table reads every lake:
//
//   - A repository's rows (repositories, remotes, crawl_runs, ref_updates, repo_commits,
//     author_logins) come from the lake that owns it (lake.OwnersOf), the first where it
//     is not removed; one removed in every lake is hidden, as Open hides it, and so is
//     one a later lake holds under another id.
//   - A git object's rows (ownerKey) come from the first lake that has the object.
//   - A feed (advisories, package versions) comes from the first lake that has its files.
//   - snapshots, refs and the derived fn_ tables are the rows of every lake.
func OpenLakes(ctx context.Context, ls []*lake.Lake) (*Engine, error) {
	if len(ls) == 1 {
		return Open(ctx, ls[0])
	}
	if len(ls) == 0 {
		return nil, fmt.Errorf("query: no lake")
	}
	defer perf.Span(ctx, "engine.open")()
	parts := make([]part, len(ls))
	for i, l := range ls {
		dir, err := filepath.Abs(l.Dir())
		if err != nil {
			return nil, err
		}
		parts[i] = part{l: l, dir: dir, m: l.Current()}
	}
	owner, err := lake.Owners(ls)
	if err != nil {
		return nil, err
	}
	repos := states(parts, owner)
	views, err := partViews(parts, owner)
	if err != nil {
		return nil, err
	}
	e, err := openViews(ctx, views, ls[0].Settings().Limits, ls[0].Settings().Limits.QueryLimit(lake.HostMemory()), "", ls[0].TmpDir())
	if err != nil {
		return nil, err
	}
	e.m, e.dir, e.others, e.owner, e.l = parts[0].m, parts[0].dir, parts[1:], owner, ls[0]
	e.snapshot = lake.Position(ls...)
	e.m.Repos = repos
	e.derived = true
	for _, p := range parts {
		e.derived = e.derived && ReadModelsCurrent(p.m)
	}
	return e, nil
}

// states are the repositories' states as the engine reads them: the owner's
// (lake.Owners), else, for one removed in every lake, the first lake's. A repository a
// later lake holds under another id is left out.
func states(parts []part, owner map[string]int) map[string]lake.RepoState {
	repos := map[string]lake.RepoState{}
	for i, p := range parts {
		for id, st := range p.m.Repos {
			o, owned := owner[id]
			if _, seen := repos[id]; owned && o == i || !owned && !seen && st.Removed {
				repos[id] = st
			}
		}
	}
	return repos
}

// partViews are the views of an engine over parts, as OpenLakes says.
func partViews(parts []part, owner map[string]int) (map[string]*lazyView, error) {
	// hidden[i] are the repositories lake i holds rows of that another lake owns, or that
	// no lake does.
	hidden := make([][]string, len(parts))
	for i, p := range parts {
		for id := range p.m.Repos {
			if o, ok := owner[id]; !ok || o != i {
				hidden[i] = append(hidden[i], duckdb.QuoteText(id))
			}
		}
		slices.Sort(hidden[i])
	}
	// Each select is made on the view's first use, as lakeViews has it.
	views := make(map[string]*lazyView, len(lake.Tables)+1)
	for _, t := range lake.Tables {
		views[t] = lazy(func() (string, error) { return partView(t, parts, hidden) })
	}
	views["syntax_tree"] = lazy(func() (string, error) {
		if slices.ContainsFunc(parts, func(p part) bool { return len(p.m.Files(lake.TableSyntaxNodes)) > 0 }) {
			src, err := unionOf(lake.TableSyntaxNodes, parts, hidden, true)
			return parseSelect(src), err
		}
		return parseView(parts[0].dir, parts[0].m), nil
	})
	derived := map[string][]string{}
	for _, p := range parts {
		for _, t := range p.m.Derived() {
			derived[t] = append(derived[t], absPaths(p.dir, p.m.Files(t))...)
		}
	}
	for t, paths := range derived {
		views[t] = lazy(func() (string, error) { return "SELECT * FROM " + readParquetOf(paths, false), nil })
	}
	return views, nil
}

// partView is the select of the view of table t over parts, as partViews has it.
func partView(t string, parts []part, hidden [][]string) (string, error) {
	if slices.Contains(lake.AdvisoryTables, t) || slices.Contains(lake.DepsTables, t) {
		p := parts[0]
		for _, q := range parts {
			if len(q.m.Files(t)) > 0 {
				p = q
				break
			}
		}
		return view(t, p.dir, p.m.Files(t), nil, false)
	}
	if !slices.ContainsFunc(parts, func(p part) bool { return len(p.m.Files(t)) > 0 }) {
		return view(t, parts[0].dir, nil, nil, false)
	}
	lt, isLatest := latest[t]
	sel, place := "*", false
	if isLatest && lt.order == "" {
		sel, place, lt.order = "* EXCLUDE (filename, file_row_number)", true, "filename DESC, file_row_number DESC"
	}
	src, err := unionOf(t, parts, hidden, place)
	if err != nil {
		return "", err
	}
	stmt := fmt.Sprintf("SELECT %s FROM %s", sel, src)
	if isLatest {
		stmt += fmt.Sprintf(" QUALIFY row_number() OVER (PARTITION BY %s ORDER BY %s) = 1", lt.key, lt.order)
	}
	return stmt, nil
}

// unionOf is the rows of table t in every lake of parts, as a parenthesised select: in
// lake i without the rows of hidden[i], and without the rows whose ownerKey an earlier
// lake has. With place, each row has its file and its place in it, as readParquet has.
func unionOf(t string, parts []part, hidden [][]string, place bool) (string, error) {
	key, keyed := ownerKey[t]
	marker := t
	if slices.Contains(lake.ParseTables, t) {
		key, keyed, marker = []string{"blob_oid"}, true, lake.TableParseStatus
	}
	var sels, earlier []string
	for i, p := range parts {
		files := p.m.Files(t)
		if len(files) > 0 {
			rel, err := relationOf(t, absPaths(p.dir, files), place)
			if err != nil {
				return "", err
			}
			var where []string
			if len(hidden[i]) > 0 && slices.Contains(repoTables, t) {
				where = append(where, "repo_id NOT IN ("+strings.Join(hidden[i], ", ")+")")
			}
			if keyed && len(earlier) > 0 {
				match := make([]string, len(key))
				for j, k := range key {
					op := "="
					if slices.Contains(nullableKey, k) {
						op = "IS NOT DISTINCT FROM"
					}
					match[j] = fmt.Sprintf("o.%s %s t.%s", duckdb.QuoteName(k), op, duckdb.QuoteName(k))
				}
				where = append(where, fmt.Sprintf("NOT EXISTS (SELECT 1 FROM %s AS o WHERE %s)",
					readParquetOf(earlier, false), strings.Join(match, " AND ")))
			}
			sel := "SELECT * FROM " + rel + " AS t"
			if len(where) > 0 {
				sel += " WHERE " + strings.Join(where, " AND ")
			}
			sels = append(sels, sel)
		}
		earlier = append(earlier, absPaths(p.dir, p.m.Files(marker))...)
	}
	if len(sels) == 0 {
		return relationOf(t, nil, false)
	}
	return "(" + strings.Join(sels, " UNION ALL BY NAME ") + ")", nil
}

// MirrorDir is the bare mirror of the repository, in the lake that owns it.
func (e *Engine) MirrorDir(repoID string) (string, error) {
	if i, ok := e.owner[repoID]; ok && i > 0 {
		return e.others[i-1].l.MirrorDir(repoID)
	}
	return e.l.MirrorDir(repoID)
}

// Derived are the derived fn_ tables the engine reads, from every lake, sorted.
func (e *Engine) Derived() []string {
	ms := []lake.Manifest{e.m}
	for _, p := range e.others {
		ms = append(ms, p.m)
	}
	return lake.DerivedOf(ms...)
}

// DerivedColumns is the columns of the derived table name as DuckDB describes them. docs
// maps a column to what it means (the function's manifest); a column it does not name
// gets a generic description.
func (e *Engine) DerivedColumns(ctx context.Context, name string, docs map[string]string) ([]lake.Column, error) {
	cols, err := e.SQL(ctx, "DESCRIBE SELECT * FROM "+duckdb.QuoteName(name))
	if err != nil {
		return nil, err
	}
	out := make([]lake.Column, 0, len(cols.Rows))
	for _, r := range cols.Rows {
		col, _ := r[0].(string)
		typ, _ := r[1].(string)
		desc := docs[col]
		if desc == "" {
			desc = "written by a function of the lake"
		}
		out = append(out, lake.Column{Name: col, Type: typ, Doc: desc})
	}
	return out, nil
}

// dirs are the directories of the engine's lakes, absolute. An engine with no lake
// (OpenRuns) has none, so LockDown lets it read no file: "/" would allow every one.
func (e *Engine) dirs() []string {
	var out []string
	if e.dir != "" {
		out = append(out, e.dir)
	}
	for _, p := range e.others {
		out = append(out, p.dir)
	}
	return out
}
