package query

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/apache/arrow-go/v18/arrow/array"

	"github.com/0x19/ahto/src/adapters/arrow"
	"github.com/0x19/ahto/src/adapters/duckdb"
	"github.com/0x19/ahto/src/git"
	"github.com/0x19/ahto/src/lake"
)

// The bulk questions of atlas/rfc/0005, chunk 2: find a file in a tree and the activity
// of a path over time. Each is a Named query, so the typed rpc and the /arrow surface of
// the SourceService run the same SQL; the rpc reads a page of it, the surface streams all
// of it as Arrow.

// Named is a query of one repository with its arguments. Release gives back what the
// query holds, such as a first-parent chain; call it once the rows are read.
type Named struct {
	SQL     string
	Args    []any
	Release func()
}

func nothing() {}

// FindQuery is the files of commit's root tree whose path holds text, ignoring case, by
// path; every file when text is empty. The columns are path, kind, mode and oid, as
// files_at has them.
func (r *Repo) FindQuery(ctx context.Context, commit git.OID, text string) (Named, error) {
	tree, from, err := r.filesOf(ctx, commit)
	if err != nil {
		return Named{}, err
	}
	return Named{SQL: `SELECT path, kind, mode, oid FROM (SELECT path, kind, mode, oid FROM ` + from + `)
WHERE ? = '' OR contains(lower(path), lower(?)) ORDER BY path`, Args: []any{tree, text, text}, Release: nothing}, nil
}

// filesOf is the root tree of commit and the FROM clause of its files, with the columns
// of tree_files and the tree as its one argument.
func (r *Repo) filesOf(ctx context.Context, commit git.OID) (tree, from string, err error) {
	if tree, err = r.commitTree(ctx, commit); err != nil {
		return "", "", err
	}
	// files_at plans its walk of tree_entries even when tree_files has the root, and that
	// scan of every tree entry is most of its time (2.1 s of 2.1 s on golang/go,
	// 2026-11-23): read tree_files alone when it has the root (0.1 s).
	res, err := r.e.SQL(ctx, `SELECT EXISTS (SELECT 1 FROM tree_files WHERE tree_oid = ?)`, tree)
	if err != nil {
		return "", "", err
	}
	if res.Rows[0][0].(bool) {
		return tree, "tree_files WHERE tree_oid = ?", nil
	}
	return tree, "files_at(?)", nil
}

// Match is a file FindFiles found.
type Match struct {
	Path *string
	Kind string
	Mode string
	OID  string
}

// FindFiles is the first limit files of FindQuery and how many there are in all.
func (r *Repo) FindFiles(ctx context.Context, commit git.OID, find string, limit int) ([]Match, int64, error) {
	n, err := r.FindQuery(ctx, commit, find)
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
// commit when path is empty) and their distinct author emails, per bucket of author time,
// oldest first. The columns are start (the bucket's first second, Unix seconds), commits
// and authors. bucket is one of Buckets; empty is month. Only commits whose author time
// is in rg count.
func (r *Repo) ActivityQuery(ctx context.Context, head git.OID, path, bucket string, rg Range) (Named, error) {
	t, args, release, err := r.bucketed(ctx, head, path, bucket, rg)
	if err != nil {
		return Named{}, err
	}
	return Named{SQL: `SELECT start, count(*) AS commits, count(DISTINCT author_email) AS authors
FROM (` + t + `) GROUP BY 1 ORDER BY 1`, Args: args, Release: release}, nil
}

// bucketed is the query of the commits of the first-parent chain from head that change
// path, with an author time in rg, each with the start of its bucket: the columns are
// start (Unix seconds), commit_oid, pos (larger is older) and author_email. ActivityQuery
// counts it and TimeLapseQuery reads it, so their buckets agree. release gives back the
// chain.
func (r *Repo) bucketed(ctx context.Context, head git.OID, path, bucket string, rg Range) (string, []any, func(), error) {
	if bucket == "" {
		bucket = "month"
	}
	if !slices.Contains(Buckets, bucket) {
		return "", nil, nil, invalid("bucket %q is not hour, day, week, month or year", bucket)
	}
	if err := rg.check(); err != nil {
		return "", nil, nil, err
	}
	path, err := cleanPath(path)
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
	return `SELECT epoch(date_trunc(?, make_timestamp(t.author_ts * 1000000)))::BIGINT AS start,
  t.commit_oid, t.pos, t.author_email
FROM (` + q + `) t(commit_oid, author_ts, author_name, subject, pos, author_email)
WHERE t.author_ts IS NOT NULL`, append([]any{bucket}, args...), release, nil
}

// Bucket is the activity of one bucket.
type Bucket struct {
	// Start is the bucket's first second, Unix seconds.
	Start   int64
	Commits int64
	Authors int64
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
		out = append(out, Bucket{Start: row[0].(int64), Commits: row[1].(int64), Authors: row[2].(int64)})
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
	path, _ = cleanPath(path)
	cond, cargs := pathFilter("path", path)
	// c drops the rows the lake holds twice; a commit changes a path once against its
	// first parent, so first and last are well defined per bucket. c, b and v read only the
	// rows of the commits in t and the blobs in y: without the IN filters DuckDB reads and
	// deduplicates every changes row of every repository first (6.3 s against 1.3 s for
	// golang/go by month, measured 2026-11-24), and c reads only the repository's own lake
	// files (scope.go). p is the frames asked for; frame and frames count all of them.
	q := `WITH t AS (` + t + `),
s AS (SELECT start, arg_min(commit_oid, pos) AS commit, count(*) AS commits, count(DISTINCT author_email) AS authors,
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
	r, err := e.db.QueryArrow(ctx, q, args...)
	return r, dbError(err)
}

// Arrow runs a Named query of the repository and returns its rows as Arrow record
// batches, as QueryArrow does. The caller releases the reader, then the Named.
func (r *Repo) Arrow(ctx context.Context, n Named) (array.RecordReader, error) {
	return r.e.QueryArrow(ctx, n.SQL, n.Args...)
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
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	n, err = arrow.WriteIPC(f, r)
	if err = errors.Join(err, f.Close()); err != nil {
		return 0, err
	}
	return n, os.Rename(f.Name(), path)
}
