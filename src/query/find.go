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
	if bucket == "" {
		bucket = "month"
	}
	if !slices.Contains(Buckets, bucket) {
		return Named{}, invalid("bucket %q is not hour, day, week, month or year", bucket)
	}
	if err := rg.check(); err != nil {
		return Named{}, err
	}
	if _, err := cleanPath(path); err != nil {
		return Named{}, err
	}
	if _, err := r.commitTree(ctx, head); err != nil {
		return Named{}, err
	}
	ch, start, release, err := r.chain(ctx, head)
	if err != nil {
		return Named{}, err
	}
	q, args := r.touchingIn(ch, start-1, path, rg)
	return Named{SQL: `SELECT epoch(date_trunc(?, make_timestamp(t.author_ts * 1000000)))::BIGINT AS start,
count(*) AS commits, count(DISTINCT t.author_email) AS authors
FROM (` + q + `) t(commit_oid, author_ts, author_name, subject, pos, author_email)
WHERE t.author_ts IS NOT NULL GROUP BY 1 ORDER BY 1`, Args: append([]any{bucket}, args...), Release: release}, nil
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
