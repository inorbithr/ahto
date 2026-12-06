package query

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/apache/arrow-go/v18/arrow/array"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/selectlimits"
	"github.com/inorbithr/ahto/src/runs"
)

// The questions of the developer workbench boards (atlas/prd/0002, atlas/rfc/0005 section
// of 2026-11-23): the files of a commit with their history counts (the code city), the
// authors of a path and whether it is still kept up, and read-only SQL.

// StatsQuery is every file of the tree of commit under path (all when empty), by path,
// with its blob facts and its history along the first-parent chain up to commit. The
// columns are path, kind, size, lines, language, commits, authors, last_commit,
// last_time (the author time of the last change, Unix seconds) and role (src/filerole,
// from file_versions or, for a lake crawled before the column, file_role(); NULL for a
// gitlink). A path that is not valid
// UTF-8 is left out; size and lines are NULL for a gitlink or a blob the lake does not
// describe, commits 0 for a file whose changes are out of the lake.
func (r *Repo) StatsQuery(ctx context.Context, commit git.OID, path string) (Named, error) {
	path, err := cleanPath(path)
	if err != nil {
		return Named{}, err
	}
	from, files, err := r.filesOf(ctx, commit)
	if err != nil {
		return Named{}, err
	}
	ch, start, release, err := r.chain(ctx, commit)
	if err != nil {
		return Named{}, err
	}
	fcond, fargs := pathFilter("f.path", path)
	xcond, xargs := pathFilter("x.path", path)
	ckey, err := r.authorKey(ctx, "c")
	if err != nil {
		return Named{}, err
	}
	xkey, err := r.authorKey(ctx, "x")
	if err != nil {
		return Named{}, err
	}
	// h counts the changes of each path once per first-parent position: a commit the lake
	// holds twice counts once.
	h := `SELECT x.path, count(DISTINCT ch.pos) AS commits,
  count(DISTINCT ` + ckey + `) AS authors,
  arg_min(c.commit_oid, ch.pos) AS last_commit, arg_min(c.author_ts, ch.pos) FILTER (WHERE ` + PlausibleSQL("c.author_ts") + `) AS last_time
FROM changes x JOIN fp_chain ch ON ch.commit_oid = x.commit_oid JOIN commits c ON c.commit_oid = x.commit_oid
WHERE ch.chain = ? AND ch.pos >= ? AND ` + xcond + ` GROUP BY x.path`
	if r.e.derived {
		h = `SELECT x.path, count(DISTINCT ch.pos) AS commits,
  count(DISTINCT ` + xkey + `) AS authors,
  arg_min(x.commit_oid, ch.pos) AS last_commit, arg_min(x.author_ts, ch.pos) FILTER (WHERE ` + PlausibleSQL("x.author_ts") + `) AS last_time
FROM path_changes x JOIN fp_chain ch ON ch.commit_oid = x.commit_oid
WHERE ch.chain = ? AND ch.pos >= ? AND ` + xcond + ` GROUP BY x.path`
	}
	q := `WITH f AS (SELECT path, kind, mode, oid FROM ` + from + `),
h AS (` + h + `)
SELECT DISTINCT ON (f.path) f.path, f.kind, b.size, b.line_count AS lines, v.language,
  coalesce(h.commits, 0) AS commits, coalesce(h.authors, 0) AS authors, h.last_commit, h.last_time,
  CASE WHEN f.kind IN ('file', 'exec', 'symlink') THEN
    coalesce(v.role, file_role(f.path, coalesce(v.language, ''), coalesce(v.is_generated, false))) END AS role
FROM f
LEFT JOIN blobs b ON f.kind IN ('file', 'exec', 'symlink') AND b.blob_oid = f.oid
LEFT JOIN file_versions v ON v.path = f.path AND v.blob_oid = f.oid AND v.mode = f.mode
LEFT JOIN h ON h.path = f.path
WHERE f.path IS NOT NULL AND ` + fcond + `
ORDER BY f.path, v.language NULLS LAST, v.role NULLS LAST, b.size NULLS LAST, b.line_count NULLS LAST`
	args := append(append(files, ch.id, start), xargs...)
	return Named{SQL: q, Args: append(args, fargs...), Release: release, Empty: r.requireIfEmpty(commit, path)}, nil
}

// FileStat is a row of StatsQuery.
type FileStat struct {
	Path             string
	Kind             string
	Size, Lines      *int64
	Language         *string
	Commits, Authors int64
	LastCommit       *string
	LastTime         *int64
	Role             string
}

// FileStats is the first limit rows of StatsQuery and how many there are in all.
func (r *Repo) FileStats(ctx context.Context, commit git.OID, path string, limit int) ([]FileStat, int64, error) {
	var out []FileStat
	var total int64
	err := r.EachFileStat(ctx, commit, path, limit, func(f FileStat, n int64) error {
		out, total = append(out, f), n
		return nil
	})
	return out, total, err
}

// EachFileStat hands fn the rows of StatsQuery one at a time, by path, each with how many
// rows there are in all: the first limit of them, every one when limit is 0.
func (r *Repo) EachFileStat(ctx context.Context, commit git.OID, path string, limit int, fn func(f FileStat, total int64) error) error {
	n, err := r.StatsQuery(ctx, commit, path)
	if err != nil {
		return err
	}
	defer n.Release()
	q, args := `SELECT *, count(*) OVER () FROM (`+n.SQL+`) ORDER BY path`, n.Args
	if limit > 0 {
		q, args = q+" LIMIT ?", append(args, limit)
	}
	rows := 0
	err = r.e.Each(ctx, q, args, func(row []any) error {
		rows++
		return fn(fileStatRow(row), row[10].(int64))
	})
	if err == nil && rows == 0 {
		err = n.Empty(ctx)
	}
	return err
}

// fileStatRow reads the ten columns of StatsQuery at the start of row.
func fileStatRow(row []any) FileStat {
	return FileStat{
		Path: row[0].(string), Kind: row[1].(string), Size: integer(row[2]), Lines: integer(row[3]),
		Language: text(row[4]), Commits: row[5].(int64), Authors: row[6].(int64),
		LastCommit: text(row[7]), LastTime: integer(row[8]), Role: str(row[9]),
	}
}

// FileSummary is the totals of the rows of StatsQuery, the same totals per language and
// the top of them by commits.
type FileSummary struct {
	Files, Bytes, Lines, Folders int64
	Languages                    []LanguageCount
	Top                          []FileStat
}

// LanguageCount is how many files of a language there are under a path, at any depth, and
// their lines. Language is empty for the files the lake gives no language.
type LanguageCount struct {
	Language     string
	Files, Lines int64
}

// FileSummary sums up the rows of StatsQuery for commit and path in one query: how many
// files, the sum of their sizes and lines, how many folders hold them below path, and
// the top files by commits, the most first, then by path.
func (r *Repo) FileSummary(ctx context.Context, commit git.OID, path string, top int) (FileSummary, error) {
	clean, err := cleanPath(path)
	if err != nil {
		return FileSummary{}, err
	}
	depth := 0
	if clean != "" {
		depth = strings.Count(clean, "/") + 1
	}
	n, err := r.StatsQuery(ctx, commit, path)
	if err != nil {
		return FileSummary{}, err
	}
	defer n.Release()
	// A folder is a proper prefix of a file's path, deeper than path.
	q := `WITH s AS MATERIALIZED (` + n.SQL + `),
t AS (SELECT count(*) AS files, CAST(coalesce(sum(size), 0) AS BIGINT) AS bytes,
  CAST(coalesce(sum(lines), 0) AS BIGINT) AS lines FROM s),
d AS (SELECT count(DISTINCT array_to_string(parts[1:k], '/')) AS folders
  FROM (SELECT parts, unnest(range(? + 1, len(parts))) AS k FROM (SELECT string_split(path, '/') AS parts FROM s))),
lg AS (SELECT list(language ORDER BY files DESC, language) AS ls, list(files ORDER BY files DESC, language) AS lf,
  list(lines ORDER BY files DESC, language) AS ll
  FROM (SELECT coalesce(language, '') AS language, count(*) AS files, CAST(coalesce(sum(lines), 0) AS BIGINT) AS lines FROM s GROUP BY 1)),
tp AS (SELECT * FROM s ORDER BY commits DESC, path LIMIT ?)
SELECT tp.*, t.files, t.bytes, t.lines, d.folders, lg.ls, lg.lf, lg.ll FROM t CROSS JOIN d CROSS JOIN lg LEFT JOIN tp ON true
ORDER BY tp.commits DESC, tp.path`
	res, err := r.e.SQL(ctx, q, append(n.Args, depth, top)...)
	if err != nil {
		return FileSummary{}, err
	}
	if len(res.Rows) > 0 && res.Rows[0][10].(int64) == 0 {
		if err := n.Empty(ctx); err != nil {
			return FileSummary{}, err
		}
	}
	var out FileSummary
	for i, row := range res.Rows {
		out.Files, out.Bytes, out.Lines, out.Folders = row[10].(int64), row[11].(int64), row[12].(int64), row[13].(int64)
		if i == 0 {
			out.Languages = languageCounts(row[14], row[15], row[16])
		}
		if row[0] != nil {
			out.Top = append(out.Top, fileStatRow(row))
		}
	}
	return out, nil
}

// languageCounts zips the three lists of FileSummary's lg into LanguageCounts.
func languageCounts(names, files, lines any) []LanguageCount {
	ns, _ := names.([]any)
	fs, _ := files.([]any)
	ls, _ := lines.([]any)
	out := make([]LanguageCount, 0, len(ns))
	for i := range ns {
		if i >= len(fs) || i >= len(ls) {
			break
		}
		c := LanguageCount{Language: str(ns[i])}
		if n := integer(fs[i]); n != nil {
			c.Files = *n
		}
		if n := integer(ls[i]); n != nil {
			c.Lines = *n
		}
		out = append(out, c)
	}
	return out
}

// Authors is every author of the commits reachable from commit that change path (a file
// or a directory; the whole repository when empty), merges left out, as git log
// --no-merges --full-history counts them: the most commits first, with the author times of
// their first and last such commit.
func (r *Repo) Authors(ctx context.Context, commit git.OID, path string) ([]Owner, error) {
	return r.AuthorsIn(ctx, commit, path, Range{})
}

// Upkeep is the Upkeep of path at asOf from the history up to commit, as Authors. Only
// the changes authored at or before asOf count, so an asOf before the commit sees the path
// as it was then.
func (r *Repo) Upkeep(ctx context.Context, commit git.OID, path string, asOf time.Time) (Upkeep, error) {
	authors, err := r.AuthorsIn(ctx, commit, path, Range{Until: time.Unix(asOf.Unix()+1, 0)})
	if err != nil {
		return Upkeep{}, err
	}
	return UpkeepOf(authors, asOf), nil
}

// AuthorsIn is Authors with only the commits whose author time is in rg.
func (r *Repo) AuthorsIn(ctx context.Context, commit git.OID, path string, rg Range) ([]Owner, error) {
	path, err := cleanPath(path)
	if err != nil {
		return nil, err
	}
	if _, err := r.commitTree(ctx, commit); err != nil {
		return nil, err
	}
	out, err := r.owners(ctx, commit, path, 0, rg)
	if err == nil && len(out) == 0 && path != "" {
		err = r.requireHistory(ctx, commit, path)
	}
	return out, err
}

// Upkeep is whether a path is still kept up at a moment, from Authors.
type Upkeep struct {
	// Last is the author time of the last change, Unix seconds; nil when no commit of the
	// lake changes the path.
	Last *int64
	// MonthsIdle is the whole calendar months from Last to the moment, 0 without Last.
	MonthsIdle int
	// Active is the authors, the most commits first, whose last change is in the twelve months before the moment.
	Active []Owner
	// Authors is how many authors changed the path in all.
	Authors int
}

// UpkeepOf is the Upkeep at asOf of a path whose Authors are authors. A person who
// committed under several emails is one author here: authors with the same name are
// merged (see ByName).
func UpkeepOf(authors []Owner, asOf time.Time) Upkeep {
	authors = ByName(authors)
	u := Upkeep{Active: []Owner{}, Authors: len(authors)}
	since := asOf.AddDate(-1, 0, 0).Unix()
	for _, a := range authors {
		if a.Last == nil {
			continue
		}
		if u.Last == nil || *a.Last > *u.Last {
			u.Last = a.Last
		}
		if *a.Last >= since {
			u.Active = append(u.Active, a)
		}
	}
	if u.Last != nil {
		u.MonthsIdle = monthsBetween(time.Unix(*u.Last, 0).UTC(), asOf.UTC())
	}
	return u
}

// ByName merges the authors that share a name: commits summed, the earliest first and
// the latest last change, and the email of the one with the most commits. An author
// without a name stays as it is. The most commits first, then by name.
func ByName(authors []Owner) []Owner {
	out := make([]Owner, 0, len(authors))
	at := map[string]int{}
	for _, a := range authors {
		name := ""
		if a.Name != nil {
			name = strings.TrimSpace(*a.Name)
		}
		i, ok := at[name]
		if name == "" || !ok {
			if name != "" {
				at[name] = len(out)
			}
			out = append(out, Owner{Name: a.Name, Email: a.Email, NameFrom: a.NameFrom})
			out[len(out)-1].add(a) // its own times, so a later add does not write into authors
			continue
		}
		m := &out[i]
		if a.Commits > m.Commits {
			m.Email = a.Email
		}
		m.add(a)
	}
	slices.SortStableFunc(out, func(a, b Owner) int {
		return cmp.Or(cmp.Compare(b.Commits, a.Commits), cmp.Compare(deref(a.Name), deref(b.Name)))
	})
	return out
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// monthsBetween is the whole calendar months from a to b, 0 when b is not after a.
func monthsBetween(a, b time.Time) int {
	if !b.After(a) {
		return 0
	}
	m := (b.Year()-a.Year())*12 + int(b.Month()) - int(a.Month())
	if a.AddDate(0, m, 0).After(b) {
		m--
	}
	return max(m, 0)
}

// Row limits and the default timeout of Select, for SQL a client sends (selectlimits).
const (
	DefaultSelectRows = selectlimits.DefaultRows
	MaxSelectRows     = selectlimits.MaxRows
	DefaultSelectTime = selectlimits.DefaultTime
	MaxSelectTime     = selectlimits.MaxTime
)

// sqlInString is why client SQL may not call query, query_table or
// json_execute_serialized_sql: json_serialize_sql never parses the SQL held in their
// string, so readOnly would see neither a recursive query nor a refused function inside.
const sqlInString = "the query calls %s: client SQL does not run SQL held in a string"

// refused are the functions client SQL may not call, by the name DuckDB writes in lower
// case in the JSON however the SQL spells it, and why: files_at, whose tree walk is
// recursive, the ones that run SQL held in a string, and current_query, whose text holds
// the shadow and its salt (atlas/adr/0028).
var refused = map[string]string{
	"files_at":                    "the query calls files_at: client SQL does not run its tree walk; use head_files(repo_id) or the files API at a commit",
	"query":                       sqlInString,
	"query_table":                 sqlInString,
	"json_execute_serialized_sql": sqlInString,
	"current_query":               "the query calls current_query: client SQL does not read the text it runs as",
}

// lockedFunctions are the table functions client SQL may call on an engine LockDown
// locked: the macros and the ones that read no file. The others (read_parquet,
// read_csv, glob, ...) would read the lake's files around the shadow, and a run view's
// (run_changes()) its rows (atlas/adr/0028).
var lockedFunctions = map[string]bool{
	"commits_of": true, "head_files": true,
	"range": true, "generate_series": true, "unnest": true, "json_each": true, "json_tree": true,
}

// readOnly is sql when it is one SELECT statement (a WITH, VALUES, set operation or
// FROM-first query included), without its trailing semicolons, that reads only the
// views of the lake and its own CTEs (check). DuckDB's parser decides: json_serialize_sql
// serializes SELECT statements only. An error never holds the SQL.
func (e *Engine) readOnly(ctx context.Context, sql string) (clientSQL, error) {
	c := clientSQL{sent: sql}
	body := strings.TrimLeftFunc(sql, unicode.IsSpace)
	c.lead = len(sql) - len(body)
	body = strings.TrimRight(body, "; \t\r\n")
	c.n = len(body)
	if body == "" {
		return c, invalid("the query is empty")
	}
	res, err := e.SQL(ctx, `SELECT coalesce((j->>'error')::BOOLEAN, false), coalesce(j->>'error_type', ''),
  coalesce(json_array_length(j->'statements'), 0), coalesce(j->>'error_message', ''),
  coalesce(j->>'position', ''), coalesce(j->>'location', ''), j::VARCHAR
FROM (SELECT json_serialize_sql(?::VARCHAR) AS j)`, body)
	if err != nil {
		return c, err
	}
	r := res.Rows[0]
	failed, kind, n := r[0].(bool), r[1].(string), r[2].(uint64)
	switch {
	case failed && kind == "not implemented":
		return c, invalid("the query is not a SELECT: only one SELECT or WITH statement runs")
	case failed:
		at, length := duckdb.Location(r[4].(string), r[5].(string))
		return c, c.err(0, &duckdb.SQLError{Kind: kind, Message: r[3].(string), Position: at, Length: length})
	case n != 1:
		return c, invalid("the query holds %d statements: only one SELECT or WITH statement runs", n)
	}
	d := json.NewDecoder(strings.NewReader(r[6].(string)))
	d.UseNumber() // "no location" is 2^64-1
	var tree any
	if err := d.Decode(&tree); err != nil {
		return c, fmt.Errorf("query: the parse of client SQL: %w", err)
	}
	if err := e.check(c, tree, nil); err != nil {
		return c, err
	}
	c.reads = e.reads(tree)
	return c, nil
}

// check is nil when the parse tree node (json_serialize_sql's, decoded with UseNumber)
// reads only the views of the lake and the CTEs in scope or its own, and calls no refused
// function; else why not. A JSON string literal is a string here, so text in the SQL
// never matches a node.
func (e *Engine) check(c clientSQL, node any, scope map[string]bool) error {
	switch v := node.(type) {
	case []any:
		for _, x := range v {
			if err := e.check(c, x, scope); err != nil {
				return err
			}
		}
	case map[string]any:
		if m, ok := v["cte_map"].(map[string]any); ok {
			if items, ok := m["map"].([]any); ok && len(items) > 0 {
				scope = maps.Clone(scope)
				if scope == nil {
					scope = map[string]bool{}
				}
				for _, it := range items {
					if kv, ok := it.(map[string]any); ok {
						if k, ok := kv["key"].(string); ok {
							scope[strings.ToLower(k)] = true
						}
					}
				}
			}
		}
		if err := e.refuseNode(c, v, scope); err != nil {
			return err
		}
		for _, x := range v {
			if err := e.check(c, x, scope); err != nil {
				return err
			}
		}
	}
	return nil
}

// refuseNode is why client SQL may not hold the parse tree node v, nil when it may.
func (e *Engine) refuseNode(c clientSQL, v map[string]any, scope map[string]bool) error {
	if name, ok := v["function_name"].(string); ok {
		if why, ok := refused[name]; ok {
			if strings.Contains(why, "%s") {
				return invalid(why, name)
			}
			return invalid("%s", why)
		}
	}
	switch v["type"] {
	case "RECURSIVE_CTE_NODE":
		// DuckDB does not hold a recursive join to memory_limit: files_at's walk took more
		// than 5 GB in 5 s on a linux v6.0 tree (2026-11-25) and the kernel stopped the
		// service.
		return invalid("the query holds WITH RECURSIVE: client SQL does not run recursive queries")
	case "SHOW_REF":
		// SUMMARIZE and DESCRIBE read a table around the shadow.
		return invalid("the query holds SUMMARIZE or DESCRIBE: client SQL reads tables with SELECT; the schema API describes them")
	case "BASE_TABLE":
		name, _ := v["table_name"].(string)
		if jsonText(v, "schema_name") != "" || jsonText(v, "catalog_name") != "" {
			return invalid("the query reads %s with a schema or catalog: client SQL names the lake's tables alone", duckdb.QuoteName(name))
		}
		lower := strings.ToLower(name)
		if _, ok := e.views[lower]; ok || scope[lower] || !e.locked.Load() {
			return nil
		}
		at, length := -1, 0
		if p, ok := v["query_location"].(json.Number); ok {
			if i, err := p.Int64(); err == nil {
				at, length = int(i), int(number(v["query_location_length"]))
			}
		}
		return c.err(0, &duckdb.SQLError{Kind: "catalog", Message: "Table with name " + name + " does not exist", Position: at, Length: length})
	case "TABLE_FUNCTION":
		f, _ := v["function"].(map[string]any)
		name, _ := f["function_name"].(string)
		if jsonText(f, "schema") != "" || jsonText(f, "catalog") != "" {
			return invalid("the query calls %s with a schema or catalog: client SQL names functions alone", duckdb.QuoteName(name))
		}
		if _, ok := e.views[name]; ok && e.locked.Load() {
			// The call reads the run view around its shadow.
			return invalid("the query calls %s(): client SQL reads it as the table %s", name, name)
		}
		if lockedFunctions[name] || !e.locked.Load() {
			return nil
		}
		return invalid("the query calls %s: client SQL reads the lake's tables, not its files", name)
	}
	return nil
}

// jsonText is the string at key k of the JSON object v, "" when it is none.
func jsonText(v map[string]any, k string) string {
	s, _ := v[k].(string)
	return s
}

// number is the integer in the JSON number x, 0 when it is none.
func number(x any) int64 {
	n, _ := x.(json.Number)
	i, _ := n.Int64()
	return i
}

// body is the client's SQL without its leading space and trailing semicolons.
func (c clientSQL) body() string { return c.sent[c.lead : c.lead+c.n] }

// clientSQL is the SQL a client sent (sent) and where its body (what readOnly keeps)
// starts in it (lead) and how long it is (n).
type clientSQL struct {
	sent    string
	lead, n int
	// reads are the views it reads, which limited puts the shadow of in their place.
	reads []string
}

// QueryError is DuckDB's error for SQL a client sent: its kind ("parser", "binder",
// "catalog", "conversion", ...), its message, and where it points in the SQL as sent.
// It is an ErrInvalid.
type QueryError struct {
	Kind, Message string
	// Position is the offset in the SQL as sent, in UTF-16 code units (a JavaScript
	// string index), -1 when DuckDB names none; Length is how many units it points at.
	Position, Length int
}

func (e *QueryError) Error() string { return e.Kind + " error: " + e.Message }
func (e *QueryError) Unwrap() error { return ErrInvalid }

// err is err of a statement that holds the client's body at byte offset at, as a
// QueryError when DuckDB's, with a position when DuckDB's points inside the body.
func (c clientSQL) err(at int, err error) error {
	se, ok := duckdb.AsSQLError(err)
	if !ok {
		return err
	}
	out := &QueryError{Kind: se.Kind, Message: se.Message, Position: -1}
	if p := se.Position - at; se.Position >= 0 && p >= 0 && p <= c.n {
		from, to := c.lead+p, c.lead+min(p+se.Length, c.n)
		out.Position, out.Length = utf16Len(c.sent[:from]), utf16Len(c.sent[from:to])
	}
	return out
}

// utf16Len is the length of s in UTF-16 code units.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// SelectArgs are the row limit (DefaultSelectRows when 0, at most MaxSelectRows) and the
// timeout (DefaultSelectTime when 0, at most MaxSelectTime) of Select.
func SelectArgs(rows int, timeout time.Duration) (int, time.Duration, error) {
	rows, timeout, err := selectlimits.Check(rows, timeout)
	if err != nil {
		return 0, 0, invalid("%s", err)
	}
	return rows, timeout, nil
}

// limited is the read-only sql over the shadow of the lake (shadow) cut to its first rows
// rows, with email addresses hidden (masked), and at, where the body of sql
// starts in it. Select, SelectArrow and every SQL a client sends go through it.
func (e *Engine) limited(ctx context.Context, sql string, rows int) (string, clientSQL, int, error) {
	c, err := e.readOnly(ctx, sql)
	if err != nil {
		return "", c, 0, err
	}
	// The newline ends a trailing line comment of sql. shadow puts the shadow of each
	// view sql reads in its place (atlas/adr/0028).
	from := fmt.Sprintf("FROM (\n%s\n)", c.body())
	shadow, err := e.shadow(ctx, c.reads)
	if err != nil {
		return "", c, 0, err
	}
	describe := "DESCRIBE " + shadow + "SELECT * "
	// DESCRIBE binds every table sql reads, so a run view it may not read fails here.
	pctx, gate := probe(ctx)
	cols, err := e.SQL(pctx, describe+from)
	if err != nil && gate.wasDenied() {
		return "", c, 0, gate.refusal()
	}
	if err != nil {
		return "", c, 0, c.err(len(describe+"FROM (\n"), err)
	}
	sel := make([]string, len(cols.Rows))
	for i, r := range cols.Rows {
		name, _ := r[0].(string)
		typ, _ := r[1].(string)
		sel[i] = masked(duckdb.QuoteName(name), typ)
	}
	if len(sel) == 0 {
		sel = []string{"*"}
	}
	head := fmt.Sprintf("%sSELECT %s ", shadow, strings.Join(sel, ", "))
	return fmt.Sprintf("%s%s LIMIT %d", head, from, rows), c, len(head + "FROM (\n"), nil
}

// HiddenEmail is what an email address in an answer to client SQL becomes.
const HiddenEmail = "[email hidden]"

// emailPattern is an email address, the RE2 form of the UI's mask. emailRE is it as a
// SQL string literal for client SQL; HideEmails applies it in Go. Neither part holds a
// '/', and the local part holds something other than '*', so the redacted userinfo of a
// URL ("https://***@example.com/r.git") keeps its host and path. emailDomain is its
// part from the '@': text it does not match holds no address, and RE2 finds it fast,
// from the '@'.
const (
	emailDomain  = `@[^\s<>()"',;:@/]+\.[A-Za-z]{2,}`
	emailPattern = `[^\s<>()"',;:@/]*[^\s<>()"',;:@/*][^\s<>()"',;:@/]*` + emailDomain
)

var (
	emailRE       = "'" + strings.ReplaceAll(emailPattern, "'", "''") + "'"
	emailDomainRE = "'" + strings.ReplaceAll(emailDomain, "'", "''") + "'"
	emailGo       = regexp.MustCompile(emailPattern)
)

// HideEmails is s with every email address replaced by HiddenEmail, as client SQL gets
// it. Public mode sends commit messages and subjects through it (src/source).
func HideEmails(s string) string {
	if !strings.Contains(s, "@") {
		return s
	}
	return emailGo.ReplaceAllString(s, HiddenEmail)
}

// HideEmailsSQL is the SQL of text expression col with every email address replaced by
// HiddenEmail: HideEmails in SQL, for client SQL and for every built-in and agent tool
// that answers text. It calls the engine's macro hide_emails (hideEmailsMacro).
func HideEmailsSQL(col string) string { return "hide_emails(" + col + ")" }

// hideEmailsMacro makes hide_emails(s), HideEmails in SQL. Its slow regular expression
// runs only on text that holds an '@' with a domain after it (emailDomain, which RE2
// finds fast from the '@'): most file contents, paths and names hold no '@', and a
// decorator or an npm scope holds no domain.
var hideEmailsMacro = fmt.Sprintf("CREATE MACRO hide_emails(s) AS CASE WHEN regexp_matches(s, %s) THEN regexp_replace(s, %s, '%s', 'g') ELSE s END",
	emailDomainRE, emailRE, HiddenEmail)

// plainType holds the DuckDB types that cannot hold an email address.
var plainType = regexp.MustCompile(`^(BOOLEAN|U?(TINY|SMALL|BIG|HUGE)?INT(EGER)?|FLOAT|DOUBLE|DECIMAL\(.*\)|DATE|` +
	`TIME( WITH TIME ZONE)?|TIME_NS|TIMESTAMP(_S|_MS|_NS)?( WITH TIME ZONE)?|INTERVAL|UUID|"NULL"|NULL)$`)

// masked is the select expression of column c (quoted) of type typ with every email
// address hidden: text has each address replaced by HiddenEmail, a list of text has it
// in each item, a blob (a raw person such as author_raw) that holds an '@' is NULL, and
// any other value whose text holds an address (a struct, a map, a JSON) is NULL.
func masked(c, typ string) string {
	switch {
	case plainType.MatchString(typ):
		return c
	case typ == "VARCHAR":
		return HideEmailsSQL(c) + " AS " + c
	case typ == "VARCHAR[]":
		return fmt.Sprintf("list_transform(%s, lambda x: %s) AS %s", c, HideEmailsSQL("x"), c)
	case typ == "BLOB":
		// A blob as text keeps each printable byte and writes the others \xNN, so it
		// holds '@' when the blob holds the byte 0x40.
		return fmt.Sprintf("CASE WHEN contains(CAST(%s AS VARCHAR), '@') THEN NULL ELSE %s END AS %s", c, c, c)
	}
	return fmt.Sprintf("CASE WHEN regexp_matches(CAST(%s AS VARCHAR), %s) THEN NULL ELSE %s END AS %s", c, emailRE, c, c)
}

// Select runs sql, one read-only SELECT over the views of the lake, and returns its first
// rows rows; truncated is whether it has more. The caller bounds ctx (SelectArgs). A
// failure of sql itself is a *QueryError.
func (e *Engine) Select(ctx context.Context, sql string, rows int) (res Result, truncated bool, err error) {
	q, c, at, err := e.limited(ctx, sql, rows+1)
	if err != nil {
		return Result{}, false, err
	}
	if res, err = e.SQL(ctx, q); err != nil {
		return Result{}, false, c.err(at, err)
	}
	if len(res.Rows) > rows {
		res.Rows, truncated = res.Rows[:rows], true
	}
	return res, truncated, nil
}

// SelectEach runs sql as Select checks it and hands head the column names and types, then fn each of
// its first rows rows in order, keeping none, so a stream sends the first rows before
// DuckDB has read the last; truncated is whether sql has more. An error from head or fn
// stops the query and is returned as it is; a failure of sql itself is a *QueryError.
func (e *Engine) SelectEach(ctx context.Context, sql string, rows int, head func(cols, types []string) error, fn func(row []any) error) (truncated bool, err error) {
	q, c, at, err := e.limited(ctx, sql, rows+1)
	if err != nil {
		return false, err
	}
	if err := e.withMacros(ctx, q); err != nil {
		return false, err
	}
	res, err := e.db.QueryContext(ctx, q)
	if err != nil {
		return false, c.err(at, dbError(err))
	}
	defer func() { _ = res.Close() }()
	var n int
	var ours error
	_, _, err = scan(res, func(cols, types []string) error { ours = head(cols, types); return ours }, func(row []any) error {
		if n++; n > rows {
			truncated = true
			return errEnough
		}
		ours = fn(row)
		return ours
	})
	switch {
	case err == nil, errors.Is(err, errEnough):
		return truncated, nil
	case ours != nil:
		return false, ours
	}
	return false, c.err(at, dbError(err))
}

// errEnough stops SelectEach at the row after its limit.
var errEnough = errors.New("enough rows")

// SelectArrow is the first rows rows of sql, as Select checks it, as Arrow record
// batches; the caller releases the reader.
func (e *Engine) SelectArrow(ctx context.Context, sql string, rows int) (array.RecordReader, error) {
	q, c, at, err := e.limited(ctx, sql, rows)
	if err != nil {
		return nil, err
	}
	r, err := e.QueryArrow(ctx, q)
	if err != nil {
		return nil, c.err(at, err)
	}
	return r, nil
}

// str is a nullable VARCHAR cell, empty when NULL.
func str(v any) string {
	s, _ := v.(string)
	return s
}

// ReadsRuns is whether the client SQL sql reads a run view (runs.Views), which only the
// process that holds the live run store can answer. The error is the one Select would
// give for SQL that is not one read-only SELECT. It is how src/source decides whether a
// client query may run in a process of its own (atlas/rfc/0004, Client SQL).
func (e *Engine) ReadsRuns(ctx context.Context, sql string) (bool, error) {
	c, err := e.readOnly(ctx, sql)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(c.reads, func(t string) bool {
		return slices.ContainsFunc(runs.Views, func(v runs.View) bool { return v.Name == t })
	}), nil
}

// HasLake is whether the engine reads a lake, not the run views alone (OpenRuns).
func (e *Engine) HasLake() bool { return e.dir != "" }

// Snapshot is the position (lake.Position) of the data the engine reads: it changes when a
// crawl publishes and the lake is opened again. Empty for the run views alone.
func (e *Engine) Snapshot() string { return e.snapshot }

// Position is the position (lake.Position) of the data r reads, as its engine's Snapshot: the
// lake and its manifest's sequence, which every write moves, a parse included. Repo.Snapshot,
// a hash of the refs, is the same in two lakes of one repository and across a parse.
func (r *Repo) Position() string { return r.e.snapshot }
