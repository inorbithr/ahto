package query

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"unicode/utf8"

	goarrow "github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"

	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/perf"
)

// The bulk questions of atlas/rfc/0005, chunk 2: find a file in a tree and the activity
// of a path over time. Each is a Named query, so the typed rpc and the /arrow surface of
// the SourceService run the same SQL; the rpc reads a page of it, the surface streams all
// of it as Arrow.

// Named is a query of one repository with its arguments. Release gives back what the
// query holds, such as a first-parent chain; call it once the rows are read.
//
// Empty, when set, is what an answer with no rows means: nil when it is a real empty
// answer, else the error to give instead (a path that is not in the snapshot). It runs
// only for an empty answer, so a non-empty one costs nothing for it.
type Named struct {
	SQL     string
	Args    []any
	Release func()
	Empty   func(ctx context.Context) error
	// Next are queries whose rows, with the same columns, follow the rows of this one. Whoever
	// runs a Named that may have them runs them too; Arrow runs this one alone.
	Next []Named
}

func nothing() {}

// FindQuery is the files of commit's root tree whose path holds text and not exclude,
// ignoring case, by path; an empty text keeps every file and an empty exclude drops none.
// The columns are path, kind, mode and oid, as files_at has them.
func (r *Repo) FindQuery(ctx context.Context, commit git.OID, text, exclude string) (Named, error) {
	if text == "" && exclude == "" {
		for _, t := range r.e.kept.at(r.nearKey(commit)) {
			if t.Table == keptFiles {
				return Named{SQL: "SELECT path, kind, mode, oid FROM " + t.From + " ORDER BY path", Release: nothing}, nil
			}
		}
	}
	from, args, err := r.filesOf(ctx, commit)
	if err != nil {
		return Named{}, err
	}
	return Named{SQL: `SELECT path, kind, mode, oid FROM (SELECT path, kind, mode, oid FROM ` + from + `)
WHERE (? = '' OR contains(lower(path), lower(?))) AND (? = '' OR NOT contains(lower(path), lower(?))) ORDER BY path`,
		Args: append(args, text, text, exclude, exclude), Release: nothing}, nil
}

// filesOf is the FROM clause of the files of commit's root tree, with the columns of
// tree_files, and its arguments.
func (r *Repo) filesOf(ctx context.Context, commit git.OID) (from string, args []any, err error) {
	tree, err := r.commitTree(ctx, commit)
	if err != nil {
		return "", nil, err
	}
	return r.filesIn(ctx, tree)
}

// filesIn is the FROM clause of every file under the root tree tree, with the columns of
// tree_files, and its arguments: tree_files when it has the tree (a head), else the
// files `git ls-tree -r` lists from the repository's mirror, else (no mirror) the
// entries of the directories dirsOf walks to.
//
// It never runs files_at's recursive walk: DuckDB holds that join's whole build side,
// and on torvalds/linux (799 million tree entries) it took more than 5 GB within 5 s at
// v6.0 and the kernel killed the gateway (2026-11-25). Read tree_files alone when it has
// the root, too: files_at plans its walk even then (2.1 s against 0.1 s on golang/go,
// 2026-11-23). The level walk is slow on linux too, 28 s to list v6.1 (a scan of
// tree_entries per level), where git ls-tree takes 1.2 s and 0.5 GB (2026-11-25).
func (r *Repo) filesIn(ctx context.Context, tree string) (string, []any, error) {
	has, ok := r.hasFiles.Get(tree)
	if !ok {
		res, err := r.e.SQL(ctx, `SELECT EXISTS (SELECT 1 FROM tree_files WHERE tree_oid = ?)`, tree)
		if err != nil {
			return "", nil, err
		}
		has = res.Rows[0][0].(bool)
		r.hasFiles.Add(tree, has)
	}
	if has {
		return "tree_files WHERE tree_oid = ?", []any{tree}, nil
	}
	id, ok, err := r.list(ctx, tree)
	if err != nil {
		return "", nil, err
	}
	if ok {
		return "(SELECT path, mode, kind, oid FROM listed_files WHERE list = ?)", []any{id}, nil
	}
	oids, prefixes, err := r.dirsOf(ctx, tree)
	if err != nil {
		return "", nil, err
	}
	return `(SELECT d.prefix || e.name AS path, e.mode, e.kind, e.target_oid AS oid
FROM (SELECT unnest(?::VARCHAR[]) AS tree_oid, unnest(?::VARCHAR[]) AS prefix) d
JOIN tree_entries e ON e.tree_oid = d.tree_oid WHERE e.kind <> 'tree')`, []any{oids, prefixes}, nil
}

// listed is a root tree git listed into listed_files, under the listing id list.
type listed struct {
	tree string
	list int64
}

// keepListed is how many listings a Repo keeps in listed_files, so a search typed letter
// by letter at an old commit lists its tree once; linux v6.1 is 78,700 files. A query
// reads its listing soon after filesIn names it; keeping eight lets seven other trees be
// listed in between before its rows go.
const keepListed = 8

// listedSchema is the columns a listing is built in: those of tree_files.
var listedSchema = goarrow.NewSchema([]goarrow.Field{
	{Name: "path", Type: goarrow.BinaryTypes.String},
	{Name: "mode", Type: goarrow.BinaryTypes.String},
	{Name: "kind", Type: goarrow.BinaryTypes.String},
	{Name: "oid", Type: goarrow.BinaryTypes.String},
}, nil)

// list lists the files under the root tree tree from the repository's bare mirror into
// listed_files and returns the listing id; ok is false when the lake has no mirror of it.
// A path that is not valid UTF-8 is left out, as the views give it no path.
//
// The listing goes from git's output into Arrow columns and from them into DuckDB, with
// no Go string per file: binding the files as four VARCHAR[] arguments instead was 197,000
// of the 652,000 allocations of `files --at` on golang/go (2026-11-25).
func (r *Repo) list(ctx context.Context, tree string) (id int64, ok bool, err error) {
	r.listMu.Lock()
	defer r.listMu.Unlock()
	r.mu.Lock()
	for _, l := range r.listed {
		if l.tree == tree {
			r.mu.Unlock()
			return l.list, true, nil
		}
	}
	r.mu.Unlock()
	dir, ok, err := r.mirror()
	if err != nil || !ok {
		return 0, false, err
	}
	if err := r.e.listedFiles(ctx); err != nil {
		return 0, false, err
	}

	b := array.NewRecordBuilder(memory.DefaultAllocator, listedSchema)
	defer b.Release()
	paths, modes := b.Field(0).(*array.StringBuilder), b.Field(1).(*array.StringBuilder)
	kinds, oids := b.Field(2).(*array.StringBuilder), b.Field(3).(*array.StringBuilder)
	endLs := perf.Span(ctx, "git.ls-tree")
	err = r.e.git.EachListed(ctx, dir, git.OID(tree), func(f git.Listed) error {
		if !utf8.Valid(f.Path) {
			return nil
		}
		paths.BinaryBuilder.Append(f.Path)
		modes.BinaryBuilder.Append(f.Mode)
		kinds.Append(f.Kind())
		oids.BinaryBuilder.Append(f.OID)
		return nil
	})
	endLs()
	if err != nil {
		return 0, false, fmt.Errorf("query: listing tree %s: %w", tree, err)
	}
	rec := b.NewRecordBatch()
	defer rec.Release()

	id = r.e.listSeq.Add(1)
	endIn := perf.Span(ctx, "listed_files.insert")
	err = r.e.insertListing(ctx, id, rec)
	endIn()
	if err != nil {
		_, _ = r.e.db.ExecContext(context.WithoutCancel(ctx), "DELETE FROM listed_files WHERE list = ?", id)
		return 0, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listed = append(r.listed, listed{tree: tree, list: id})
	for len(r.listed) > keepListed {
		if _, err := r.e.db.ExecContext(ctx, "DELETE FROM listed_files WHERE list = ?", r.listed[0].list); err != nil {
			break
		}
		r.listed = slices.Delete(r.listed, 0, 1)
	}
	return id, true, nil
}

// listedFiles creates the listed_files table once per engine.
func (e *Engine) listedFiles(ctx context.Context) error {
	e.listOnce.Do(func() {
		_, e.listErr = e.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS listed_files (list BIGINT, path VARCHAR, mode VARCHAR, kind VARCHAR, oid VARCHAR)")
	})
	return e.listErr
}

// insertListing writes rec's files into listed_files as the listing id: through a view of
// the Arrow batch when the build has DuckDB's Arrow interface, which copies no value in
// Go, else row by row through an appender.
func (e *Engine) insertListing(ctx context.Context, id int64, rec goarrow.RecordBatch) error {
	if !duckdb.ArrowBuilt {
		cols := make([]*array.String, rec.NumCols())
		for i := range cols {
			cols[i] = rec.Column(i).(*array.String)
		}
		rows := make([][]any, rec.NumRows())
		for i := range rows {
			rows[i] = []any{id, cols[0].Value(i), cols[1].Value(i), cols[2].Value(i), cols[3].Value(i)}
		}
		_, err := e.db.AppendRows(ctx, "", "listed_files", rows)
		return err
	}
	a, err := e.db.Arrow(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()
	rr, err := array.NewRecordReader(listedSchema, []goarrow.RecordBatch{rec})
	if err != nil {
		return err
	}
	defer rr.Release()
	view := "listed_files_" + strconv.FormatInt(id, 10)
	release, err := a.RegisterView(rr, view)
	if err != nil {
		return err
	}
	defer release()
	_, err = a.Conn().ExecContext(ctx, `INSERT INTO listed_files SELECT ?, path, mode, kind, oid FROM "`+view+`"`, id)
	// The view is a temporary one of this connection; it goes before the connection
	// goes back to the pool.
	_, derr := a.Conn().ExecContext(context.WithoutCancel(ctx), `DROP VIEW IF EXISTS "`+view+`"`)
	return errors.Join(err, derr)
}

// MaxDirs is the most directories dirsOf walks to under one root tree; torvalds/linux
// has about 5,000.
const MaxDirs = 200_000

// dirsOf is every directory under the root tree root, itself included, as its tree and
// its path with a trailing slash ("" for the root), one query per level. Each level is a
// short list joined to tree_entries, which DuckDB turns into a filter on the scan
// (dynamic_or_filter_threshold, set in Open): 0.86 s for the 603 trees of level three of
// linux v6.0, against 2.8 s without (2026-11-25). A directory whose name is not valid
// UTF-8 has no path, so the files below it are left out.
func (r *Repo) dirsOf(ctx context.Context, root string) (oids, prefixes []string, err error) {
	oids, prefixes = []string{root}, []string{""}
	for lo := 0; lo < len(oids); {
		hi := len(oids)
		res, err := r.e.SQL(ctx, `SELECT e.target_oid, d.prefix || e.name || '/'
FROM (SELECT unnest(?::VARCHAR[]) AS tree_oid, unnest(?::VARCHAR[]) AS prefix) d
JOIN tree_entries e ON e.tree_oid = d.tree_oid
WHERE e.kind = 'tree' AND e.name IS NOT NULL`, oids[lo:hi], prefixes[lo:hi])
		if err != nil {
			return nil, nil, err
		}
		for _, row := range res.Rows {
			oids, prefixes = append(oids, row[0].(string)), append(prefixes, row[1].(string))
		}
		if len(oids) > MaxDirs {
			return nil, nil, fmt.Errorf("query: tree %s has more than %d directories: %w", root, MaxDirs, ErrInvalid)
		}
		lo = hi
	}
	return oids, prefixes, nil
}

// Match is a file FindFiles found.
type Match struct {
	Path *string
	Kind string
	Mode string
	OID  string
}

// FindFiles is the first limit files of FindQuery and how many there are in all.
func (r *Repo) FindFiles(ctx context.Context, commit git.OID, find, exclude string, limit int) ([]Match, int64, error) {
	n, err := r.FindQuery(ctx, commit, find, exclude)
	if err != nil {
		return nil, 0, err
	}
	defer n.Release()
	res, err := r.e.SQL(ctx, `SELECT path, kind, mode, oid, count(*) OVER () FROM (`+n.SQL+`) ORDER BY path LIMIT ?`, append(n.Args, limit)...)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	out := make([]Match, 0, len(res.Rows))
	for _, row := range res.Rows {
		out = append(out, Match{Path: text(row[0]), Kind: row[1].(string), Mode: row[2].(string), OID: row[3].(string)})
		total = row[4].(int64)
	}
	return out, total, nil
}

// Buckets are the spans Activity counts by. Weeks start on Monday; every bucket is in UTC.
var Buckets = []string{"hour", "day", "week", "month", "year"}

// ActivityQuery is the commits of the first-parent chain from head that change path (every
// commit when path is empty) and their distinct authors (as ListAuthors tells them apart), per bucket of author time,
// oldest first. The columns are start (the bucket's first second, Unix seconds), commits,
// authors, commit and author_ts (the newest commit of the bucket and its author time, Unix
// seconds) and first_commit (the oldest). The newest is the first commit ListHistory gives
// for the bucket's window, so a client opens a bucket without reading its history. bucket
// is one of Buckets; empty is month. Only commits whose author time is in rg count.
func (r *Repo) ActivityQuery(ctx context.Context, head git.OID, path, bucket string, rg Range) (Named, error) {
	t, args, release, err := r.bucketed(ctx, head, path, bucket, rg)
	if err != nil {
		return Named{}, err
	}
	return Named{SQL: `SELECT start, count(*) AS commits, count(DISTINCT author_key) AS authors,
  arg_min(commit_oid, pos) AS commit, arg_min(author_ts, pos) AS author_ts, arg_max(commit_oid, pos) AS first_commit
FROM (` + t + `) GROUP BY 1 ORDER BY 1`, Args: args, Release: release,
		Empty: func(ctx context.Context) error { return r.requireHistory(ctx, head, path) }}, nil
}

// bucketed is the query of the commits of the first-parent chain from head that change
// path, with an author time in rg, each with the start of its bucket: the columns are
// start (Unix seconds), commit_oid, pos (larger is older), author_key and author_ts. ActivityQuery
// counts it and TimeLapseQuery reads it, so their buckets agree. release gives back the
// chain.
func (r *Repo) bucketed(ctx context.Context, head git.OID, path, bucket string, rg Range) (string, []any, func(), error) {
	if bucket == "" {
		bucket = "month"
	}
	if !slices.Contains(Buckets, bucket) {
		return "", nil, nil, invalid("bucket %q is not hour, day, week, month or year", bucket)
	}
	q, args, release, err := r.chainIn(ctx, head, path, rg)
	if err != nil {
		return "", nil, nil, err
	}
	key, err := r.authorKey(ctx, "t")
	if err != nil {
		release()
		return "", nil, nil, err
	}
	return `SELECT epoch(date_trunc(?, make_timestamp(t.author_ts * 1000000)))::BIGINT AS start,
  t.commit_oid, t.pos, ` + key + ` AS author_key, t.author_ts
FROM (` + q + `) t
WHERE t.author_ts IS NOT NULL`, append([]any{bucket}, args...), release, nil
}

// chainIn is the query of the commits of the first-parent chain from head that change
// path, with an author time in rg, one row per position: the columns are commit_oid,
// author_ts, author_name, subject, pos (larger is older) and author_email, the commit's raw
// email: bucketed turns it into the author key (after the .mailmap), this column is not one.
// release gives back the chain.
func (r *Repo) chainIn(ctx context.Context, head git.OID, path string, rg Range) (string, []any, func(), error) {
	if err := rg.check(); err != nil {
		return "", nil, nil, err
	}
	path, err := CleanPath(path)
	if err != nil {
		return "", nil, nil, err
	}
	if _, err := r.commitTree(ctx, head); err != nil {
		return "", nil, nil, err
	}
	ch, start, release, err := r.chain(ctx, head)
	if err != nil {
		return "", nil, nil, err
	}
	q, args := r.touchingIn(ch, start-1, path, rg)
	return `SELECT * FROM (` + q + `) t(commit_oid, author_ts, author_name, subject, pos, author_email)`, args, release, nil
}

// HeatmapZones are the clocks HeatmapQuery reads a commit's time on: the author's own
// time zone, or UTC.
var HeatmapZones = []string{"author", "utc"}

// HeatmapQuery is the commits of the first-parent chain from head that change path (every
// commit when path is empty), with an author time in rg, per day of the week and hour of
// the day of their author time on the clock zone names (HeatmapZones; empty is author).
// The columns are dow (0 is Sunday, 6 Saturday), hour (0 to 23) and commits; only the
// slots that have a commit are rows, by dow then hour. Every step is BIGINT: author_tz is
// a SMALLINT of minutes, so a product in its own type overflows past 546 hours.
func (r *Repo) HeatmapQuery(ctx context.Context, head git.OID, path, zone string, rg Range) (Named, error) {
	if zone == "" {
		zone = "author"
	}
	if !slices.Contains(HeatmapZones, zone) {
		return Named{}, invalid("tz %q is not author or utc", zone)
	}
	q, args, release, err := r.chainIn(ctx, head, path, rg)
	if err != nil {
		return Named{}, err
	}
	// The commits table may hold a commit more than once (one row per crawl that found
	// it); any_value keeps one offset each. 1970-01-01 was a Thursday, day 4.
	return Named{SQL: `WITH t AS (` + q + `),
z AS (SELECT commit_oid, any_value(author_tz) AS tz FROM commits WHERE commit_oid IN (SELECT commit_oid FROM t) GROUP BY 1),
l AS (SELECT t.author_ts::BIGINT + CASE WHEN ? = 'utc' THEN 0::BIGINT ELSE coalesce(z.tz, 0)::BIGINT * 60::BIGINT END AS s
  FROM t LEFT JOIN z USING (commit_oid) WHERE t.author_ts IS NOT NULL),
d AS (SELECT s, ((s % 86400::BIGINT) + 86400::BIGINT) % 86400::BIGINT AS sec FROM l)
SELECT ((((s - sec) // 86400::BIGINT + 4::BIGINT) % 7::BIGINT) + 7::BIGINT) % 7::BIGINT AS dow,
  sec // 3600::BIGINT AS hour, count(*) AS commits
FROM d GROUP BY 1, 2 ORDER BY 1, 2`, Args: append(args, zone), Release: release}, nil
}

// Bucket is the activity of one bucket.
type Bucket struct {
	// Start is the bucket's first second, Unix seconds.
	Start   int64
	Commits int64
	Authors int64
	// Commit is the newest commit of the bucket and AuthorTime its author time (Unix
	// seconds); FirstCommit is the oldest.
	Commit      string
	AuthorTime  int64
	FirstCommit string
}

// Activity is the rows of ActivityQuery.
func (r *Repo) Activity(ctx context.Context, head git.OID, path, bucket string, rg Range) ([]Bucket, error) {
	n, err := r.ActivityQuery(ctx, head, path, bucket, rg)
	if err != nil {
		return nil, err
	}
	defer n.Release()
	res, err := r.e.SQL(ctx, n.SQL, n.Args...)
	if err != nil {
		return nil, err
	}
	out := make([]Bucket, 0, len(res.Rows))
	for _, row := range res.Rows {
		out = append(out, Bucket{Start: row[0].(int64), Commits: row[1].(int64), Authors: row[2].(int64),
			Commit: row[3].(string), AuthorTime: row[4].(int64), FirstCommit: row[5].(string)})
	}
	if len(out) == 0 {
		return out, n.Empty(ctx)
	}
	return out, nil
}

// TimeLapseQuery is the time-lapse of path (a file or a directory; the whole tree when
// empty) along the first-parent chain from head: one row per bucket of ActivityQuery and
// path the bucket changed under path, oldest bucket first, then by path. The columns are
// start, commit (the newest commit of the bucket), commits, authors, frame (from 1),
// frames, then the change: path, status, size, lines, language and role. A bucket whose
// changes all cancel out has one row with a NULL path.
//
// The status is the net change over the bucket: A when the path did not exist before it,
// D when it does not exist at its end, M when it was deleted and added back, else the
// last change (M or T). A path added and deleted inside one bucket is left out. size,
// lines, language and role are those of the blob at the bucket's end, as StatsQuery
// gives them; a deleted path has only a role, from its path.
func (r *Repo) TimeLapseQuery(ctx context.Context, head git.OID, path, bucket string, rg Range, fr Frames) (Named, error) {
	t, args, release, err := r.bucketed(ctx, head, path, bucket, rg)
	if err != nil {
		return Named{}, err
	}
	changes, err := r.ownRows(ctx, lake.TableChanges)
	if err != nil {
		release()
		return Named{}, err
	}
	path, _ = CleanPath(path)
	cond, cargs := pathFilter("path", path)
	// c drops the rows the lake holds twice; a commit changes a path once against its
	// first parent, so first and last are well defined per bucket. c, b and v read only the
	// rows of the commits in t and the blobs in y: without the IN filters DuckDB reads and
	// deduplicates every changes row of every repository first (6.3 s against 1.3 s for
	// golang/go by month, measured 2026-11-24), and c reads only the repository's own lake
	// files (scope.go). p is the frames asked for; frame and frames count all of them.
	q := `WITH t AS (` + t + `),
s AS (SELECT start, arg_min(commit_oid, pos) AS commit, count(*) AS commits, count(DISTINCT author_key) AS authors,
  row_number() OVER (ORDER BY start) AS frame, count(*) OVER () AS frames FROM t GROUP BY start),
p AS (SELECT * FROM s WHERE frame >= ? AND (? = 0 OR frame <= ?)),
c AS (SELECT DISTINCT commit_oid, status, path, new_oid, new_mode FROM ` + changes + ` ch
  WHERE commit_oid IN (SELECT commit_oid FROM t WHERE start IN (SELECT start FROM p)) AND path IS NOT NULL AND ` + cond + `),
x AS (SELECT t.start, c.path, arg_max(c.status, t.pos) AS first, arg_min(c.status, t.pos) AS last,
  arg_min(c.new_oid, t.pos) AS oid, arg_min(c.new_mode, t.pos) AS mode
  FROM c JOIN t ON t.commit_oid = c.commit_oid GROUP BY t.start, c.path),
y AS (SELECT start, path, oid, mode,
  CASE WHEN last = 'D' THEN 'D' WHEN first = 'A' THEN 'A' WHEN last = 'A' THEN 'M' ELSE last END AS status
  FROM x WHERE NOT (first = 'A' AND last = 'D'))
SELECT DISTINCT ON (s.start, y.path) s.start, s.commit, s.commits, s.authors, s.frame, s.frames,
  y.path, y.status, b.size, b.line_count, v.language,
  CASE WHEN y.status = 'D' THEN file_role(y.path, '', false)
    WHEN y.mode <> '160000' THEN coalesce(v.role, file_role(y.path, coalesce(v.language, ''), coalesce(v.is_generated, false))) END
FROM p s LEFT JOIN y ON y.start = s.start
LEFT JOIN (SELECT * FROM blobs WHERE blob_oid IN (SELECT oid FROM y)) b ON y.status <> 'D' AND y.mode <> '160000' AND b.blob_oid = y.oid
LEFT JOIN (SELECT * FROM file_versions WHERE blob_oid IN (SELECT oid FROM y)) v ON y.status <> 'D' AND v.path = y.path AND v.blob_oid = y.oid AND v.mode = y.mode
ORDER BY s.start, y.path`
	args = append(args, max(fr.First, 1), fr.Last, fr.Last)
	return Named{SQL: q, Args: append(args, cargs...), Release: release}, nil
}

// Frames is the frames of a time-lapse to read, First to Last, counted from 1. A zero
// First is 1 and a zero Last is the last frame. A window of frames reads the changes of
// its buckets only, so the first frames of a long history arrive before the rest is read.
type Frames struct {
	First, Last int64
}

// TimeLapseRow is a row of TimeLapseQuery.
type TimeLapseRow struct {
	// Start is the bucket's first second, Unix seconds.
	Start, Commits, Authors, Frame, Frames int64
	Commit                                 string
	// Change is nil for a bucket whose changes all cancel out.
	Change *LapseChange
}

// LapseChange is one path a time-lapse bucket changed.
type LapseChange struct {
	Path, Status   string
	Size, Lines    *int64
	Language, Role string
}

// EachTimeLapse hands fn the rows of TimeLapseQuery one at a time, in its order.
func (r *Repo) EachTimeLapse(ctx context.Context, head git.OID, path, bucket string, rg Range, fr Frames, fn func(TimeLapseRow) error) error {
	n, err := r.TimeLapseQuery(ctx, head, path, bucket, rg, fr)
	if err != nil {
		return err
	}
	defer n.Release()
	return r.e.Each(ctx, n.SQL, n.Args, func(row []any) error {
		out := TimeLapseRow{Start: row[0].(int64), Commit: row[1].(string), Commits: row[2].(int64),
			Authors: row[3].(int64), Frame: row[4].(int64), Frames: row[5].(int64)}
		if p, ok := row[6].(string); ok {
			out.Change = &LapseChange{Path: p, Status: row[7].(string), Size: integer(row[8]), Lines: integer(row[9]),
				Language: str(row[10]), Role: str(row[11])}
		}
		return fn(out)
	})
}

// QueryArrow runs q and returns its rows as Arrow record batches; the caller releases the
// reader. It fails with duckdb.ErrArrowNotBuilt unless ahto is built with
// -tags=duckdb_arrow, as scripts/build.sh and the mise tasks build it.
func (e *Engine) QueryArrow(ctx context.Context, q string, args ...any) (array.RecordReader, error) {
	if err := e.withMacros(ctx, q); err != nil {
		return nil, err
	}
	r, err := e.db.QueryArrow(ctx, q, args...)
	return r, dbError(err)
}

// Arrow runs a Named query of the repository and returns its rows as Arrow record
// batches, as QueryArrow does. The caller releases the reader, then the Named.
func (r *Repo) Arrow(ctx context.Context, n Named) (array.RecordReader, error) {
	rr, err := r.e.QueryArrow(ctx, n.SQL, n.Args...)
	if err != nil || n.Empty == nil {
		return rr, err
	}
	// Read to the first row: an answer with none is checked by n.Empty.
	var head goarrow.RecordBatch
	for rr.Next() {
		if b := rr.RecordBatch(); b.NumRows() > 0 {
			b.Retain()
			head = b
			break
		}
	}
	if head == nil {
		err := rr.Err()
		if err == nil {
			err = n.Empty(ctx)
		}
		if err != nil {
			rr.Release()
			return nil, err
		}
	}
	return &headReader{RecordReader: rr, head: head}, nil
}

// headReader is a RecordReader whose first batch was read ahead.
type headReader struct {
	array.RecordReader
	head   goarrow.RecordBatch
	served bool
	cur    goarrow.RecordBatch
}

func (h *headReader) Next() bool {
	if h.head != nil && !h.served {
		h.served, h.cur = true, h.head
		return true
	}
	h.cur = nil
	return h.RecordReader.Next()
}

func (h *headReader) RecordBatch() goarrow.RecordBatch {
	if h.cur != nil {
		return h.cur
	}
	return h.RecordReader.RecordBatch()
}

func (h *headReader) Record() goarrow.RecordBatch { return h.RecordBatch() }

func (h *headReader) Release() {
	if h.head != nil {
		h.head.Release()
		h.head = nil
	}
	h.RecordReader.Release()
}

// FormatArrow is the Arrow IPC stream format of Export, next to duckdb.ExportFormats.
const FormatArrow = "arrow"

// ExportFormats are the formats Export writes.
var ExportFormats = append(slices.Clone(duckdb.ExportFormats), FormatArrow)

// exportArrow writes the rows of q to path as one Arrow IPC stream, replacing the file
// only when every row is written.
func (e *Engine) exportArrow(ctx context.Context, q, path string) (n int64, err error) {
	r, err := e.QueryArrow(ctx, q)
	if err != nil {
		return 0, err
	}
	defer r.Release()
	err = atomicfile.WriteFunc(path, func(w io.Writer) (err error) {
		n, err = arrow.WriteIPC(w, r)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}
