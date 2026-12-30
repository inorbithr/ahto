package query

import (
	"context"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
)

// ChangesQuery is the changes of the first-parent chain from head: one row per commit of
// the chain and valid UTF-8 path it changes, at or under path (every path when empty).
// The columns are commit_oid, pos (0 is head, larger is older), path, at_path (the path in that
// commit, another one only in ChangesOfFilesQuery), status (A, D, M or T), new_oid (NULL when deleted), author_name, author_email, author_ts (Unix seconds)
// and subject. A commit the lake holds twice counts once.
//
// The agent tools that join history to the parse tables read it (symbol_history,
// explain_symbol, impact), so they agree on what "changed along the branch" means with
// StatsQuery and File's co-changes.
func (r *Repo) ChangesQuery(ctx context.Context, head git.OID, path string) (Named, error) {
	path, err := CleanPath(path)
	if err != nil {
		return Named{}, err
	}
	cond, args := pathFilter("x.path", path)
	return r.changesQuery(ctx, head, cond, args)
}

// ChangesOfPathsQuery is ChangesQuery for exactly the paths given, none when it is empty.
// The paths are bound values of the filter, so the scan of the changes, sorted by path in
// the derived lake, reads only their row groups: a join or a subquery on the paths would
// read every change of the history first (ADR 0061).
func (r *Repo) ChangesOfPathsQuery(ctx context.Context, head git.OID, paths []string) (Named, error) {
	cond, args := "false", []any{}
	if len(paths) > 0 {
		cond = "x.path IN (?" + strings.Repeat(", ?", len(paths)-1) + ")"
		for _, p := range paths {
			args = append(args, p)
		}
	}
	return r.changesQuery(ctx, head, cond, args)
}

// ChangesOfFilesQuery is ChangesOfPathsQuery, going on at the path a file had before a commit moved it without an
// edit (spans): its rows have the path at head as path and the one of their commit as at_path.
func (r *Repo) ChangesOfFilesQuery(ctx context.Context, head git.OID, paths []string) (Named, error) {
	spans, err := r.spans(ctx, head, paths)
	if err != nil {
		return Named{}, err
	}
	if len(spans) == len(paths) { // nothing moved
		return r.ChangesOfPathsQuery(ctx, head, paths)
	}
	at := make([]string, len(spans))
	for i, s := range spans {
		at[i] = s.at
	}
	slices.Sort(at)
	h, err := r.ChangesOfPathsQuery(ctx, head, slices.Compact(at))
	if err != nil {
		return Named{}, err
	}
	vals := make([]string, len(spans))
	for i, s := range spans {
		vals[i] = "(?::VARCHAR, ?::VARCHAR, ?::BIGINT, ?::BIGINT)"
		h.Args = append(h.Args, s.head, s.at, s.from, s.until)
	}
	h.SQL = `SELECT h.* REPLACE (s.head AS path) FROM (` + h.SQL + `) h
JOIN (VALUES ` + strings.Join(vals, ", ") + `) s(head, path, since, until) ON s.path = h.path AND h.pos >= s.since AND (s.until < 0 OR h.pos <= s.until)`
	return h, nil
}

// ChangedPathsSQL is the SQL of the paths each commit of commits (a query of commit_oid)
// changes, as commit_oid and path, read from the changes of the lake alone: the commits are
// already known, so no chain is joined.
func (r *Repo) ChangedPathsSQL(commits string) string {
	return `SELECT commit_oid, path FROM ` + r.changesTable() + ` WHERE path IS NOT NULL AND commit_oid IN (` + commits + `)`
}

// changesTable is the table of the changes: path_changes in a derived lake, which holds the
// commit's author as well and is sorted by path, else changes.
func (r *Repo) changesTable() string {
	if r.e.derived {
		return lake.TablePathChanges
	}
	return lake.TableChanges
}

// changesQuery is ChangesQuery with the path condition cond on x.path and its args.
func (r *Repo) changesQuery(ctx context.Context, head git.OID, cond string, args []any) (Named, error) {
	if _, err := r.commitTree(ctx, head); err != nil {
		return Named{}, err
	}
	ch, start, release, err := r.chain(ctx, head)
	if err != nil {
		return Named{}, err
	}
	q := `SELECT DISTINCT ON (ch.pos, x.path) x.commit_oid, (ch.pos - ?)::BIGINT AS pos, x.path, x.path AS at_path, x.status, x.new_oid,
  c.author_name, c.author_email, c.author_ts, split_part(c.message, chr(10), 1) AS subject
FROM changes x JOIN fp_chain ch ON ch.commit_oid = x.commit_oid JOIN commits c ON c.commit_oid = x.commit_oid
WHERE ch.chain = ? AND ch.pos >= ? AND x.path IS NOT NULL AND ` + cond
	if r.e.derived {
		// path_changes holds the commit's author and subject, and is sorted by path.
		q = `SELECT DISTINCT ON (ch.pos, x.path) x.commit_oid, (ch.pos - ?)::BIGINT AS pos, x.path, x.path AS at_path, x.status, x.new_oid,
  x.author_name, x.author_email, x.author_ts, x.subject
FROM path_changes x JOIN fp_chain ch ON ch.commit_oid = x.commit_oid
WHERE ch.chain = ? AND ch.pos >= ? AND x.path IS NOT NULL AND ` + cond
	}
	return Named{SQL: q, Args: append([]any{start, ch.id, start}, args...), Release: release}, nil
}
