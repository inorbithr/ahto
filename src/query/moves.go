package query

import (
	"context"
	"path"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// span is a stretch of the first-parent history in which the file at head had the path at: the changes of at at
// positions from to until (0 is head, larger is older; until < 0 is without end).
type span struct {
	head, at    string
	from, until int64
}

// maxMoves is how many moves of one file are followed.
const maxMoves = 16

// spans are the paths the files at paths had along the history from head: a file that a commit moved without an
// edit goes on at the path it had before, and ends there with the commit that added it: what stood at that path
// earlier was another file. It reads the changes of the commits that added the files, no blob.
func (r *Repo) spans(ctx context.Context, head git.OID, paths []string) ([]span, error) {
	var done []span
	open := make([]span, 0, len(paths))
	for _, p := range paths {
		open = append(open, span{head: p, at: p, until: -1})
	}
	for n := 0; len(open) > 0; n++ {
		added, err := r.movedFrom(ctx, head, open)
		if err != nil {
			return nil, err
		}
		var next []span
		for i, s := range open {
			m, ok := added[i]
			moved := m.at != "" && n < maxMoves
			if moved {
				next = append(next, span{head: s.head, at: m.at, from: m.from, until: -1})
			}
			if ok && (moved || s.at != s.head) {
				s.until = m.from - 1
			}
			done = append(done, s)
		}
		open = next
	}
	return done, nil
}

// movedFrom is, for each span of open whose path a commit added, the position after that commit and, when it was a
// move, the path before it. A move is a commit that adds the path and deletes one other with the same blob; of several, the
// one with the same file name, and none when that does not leave exactly one (a copy leaves its file in place).
func (r *Repo) movedFrom(ctx context.Context, head git.OID, open []span) (map[int]span, error) {
	at := make([]string, len(open))
	for i, s := range open {
		at[i] = s.at
	}
	ch, err := r.ChangesOfPathsQuery(ctx, head, at)
	if err != nil {
		return nil, err
	}
	defer ch.Release()
	vals := make([]string, len(open))
	args := append([]any{}, ch.Args...)
	for i, s := range open {
		vals[i] = "(?::BIGINT, ?::VARCHAR, ?::BIGINT)"
		args = append(args, int64(i), s.at, s.from)
	}
	rows, err := r.e.SQL(ctx, `WITH h AS (`+ch.SQL+`), o(i, path, since) AS (VALUES `+strings.Join(vals, ", ")+`),
a AS (SELECT o.i, arg_min(h.commit_oid, h.pos) AS commit_oid, arg_min(h.new_oid, h.pos) AS blob, min(h.pos) AS pos
  FROM o JOIN h ON h.path = o.path AND h.pos >= o.since WHERE h.status = 'A' GROUP BY o.i)
SELECT DISTINCT a.i, a.pos, coalesce(d.path, '') FROM a LEFT JOIN (SELECT commit_oid, old_oid, path FROM changes
  WHERE status = 'D' AND commit_oid IN (SELECT commit_oid FROM a)) d ON d.commit_oid = a.commit_oid AND d.old_oid = a.blob
ORDER BY 1, 3`, args...)
	if err != nil {
		return nil, err
	}
	found := map[int][]span{}
	for _, row := range rows.Rows {
		i := int(row[0].(int64))
		found[i] = append(found[i], span{at: row[2].(string), from: row[1].(int64) + 1})
	}
	out := map[int]span{}
	for i, f := range found {
		out[i] = span{from: f[0].from}
		if len(f) > 1 {
			var same []span
			for _, s := range f {
				if path.Base(s.at) == path.Base(open[i].at) {
					same = append(same, s)
				}
			}
			f = same
		}
		if len(f) == 1 {
			out[i] = f[0]
		}
	}
	return out, nil
}

// movesSQL is every move of a file without an edit in the history the lake holds, by the rule of movedFrom: the
// path it had (was) and the one it got (now).
const movesSQL = `WITH gone AS (SELECT DISTINCT commit_oid, old_oid AS blob, path, parse_filename(path, false, 'forward_slash') AS file FROM changes WHERE status = 'D' AND path IS NOT NULL),
del AS (SELECT *, count(*) OVER (PARTITION BY commit_oid, blob) AS n, count(*) OVER (PARTITION BY commit_oid, blob, file) AS same FROM gone)
SELECT DISTINCT d.path AS was, a.path AS now FROM changes a JOIN del d ON d.commit_oid = a.commit_oid AND d.blob = a.new_oid
WHERE a.status = 'A' AND (d.n = 1 OR d.same = 1 AND d.file = parse_filename(a.path, false, 'forward_slash'))`

// PathsSinceSQL is, for the commits of a query of commit_oid, each path they changed and each path a file at it was
// moved to since, as commit_oid and path. It does not ask when a file was at a path, so it can name a commit
// that changed another file there before: whoever reads the history of the path (ChangesOfFilesQuery) finds that out.
func (r *Repo) PathsSinceSQL(commits string) string {
	return `WITH RECURSIVE mv AS MATERIALIZED (` + movesSQL + `), went AS (` + r.ChangedPathsSQL(commits) + `
  UNION SELECT went.commit_oid, mv.now FROM went JOIN mv ON mv.was = went.path)
SELECT commit_oid, path FROM went`
}
