package query

import (
	"bytes"
	"context"
	"errors"
	"iter"
	"math/bits"
	"os"
	"regexp"
	"slices"
	"strconv"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
)

// The queries here answer over every commit reachable from a head, side branches
// included, as git log <head> walks them, where History, Activity and StatsQuery follow
// the first-parent chain. A merge is never counted: its change against its first parent
// repeats its side branch's commits, and git log leaves merges out of -S and --no-merges.

// walked is the reachable non-merge commits of head that change path (every one at the
// root), as ids in g; none when the lake does not have head.
func (r *Repo) walked(ctx context.Context, head git.OID, path string) (*graph, []int32, error) {
	g, s, err := r.reach(ctx, head)
	if err != nil || s == nil {
		return g, nil, err
	}
	in := s.bits
	if !isRoot(path) {
		if in, err = r.changing(ctx, g, s, path); err != nil {
			return nil, nil, err
		}
	}
	var out []int32
	for w, word := range in {
		for word != 0 {
			id := int32(w<<6 | bits.TrailingZeros64(word))
			word &= word - 1
			if g.more[id] == nil {
				out = append(out, id)
			}
		}
	}
	return g, out, nil
}

// walkedSince is walked less the commits reachable from not, as git log --no-merges
// not..head -- path walks them; not "" keeps all. A not the lake does not have is an error.
func (r *Repo) walkedSince(ctx context.Context, head, not git.OID, path string) (*graph, []int32, error) {
	g, ids, err := r.walked(ctx, head, path)
	if err != nil || not == "" {
		return g, ids, err
	}
	_, ex, err := r.reach(ctx, not)
	if err != nil {
		return nil, nil, err
	}
	if ex == nil {
		return nil, nil, notFound("commit %s is not in the lake of %s", not, r.Row.DisplayName)
	}
	return g, slices.DeleteFunc(ids, ex.has), nil
}

// oidsOf is the commit ids of ids in g.
func oidsOf(g *graph, ids []int32) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = g.oids[id]
	}
	return out
}

// CoChangesQuery is the files that change in the same commits as path, a file or a
// directory, as git log --no-merges --full-diff --name-only <head> -- path lists them:
// one row per other path with commits (how many of path's commits changed it) and
// path_commits (how many commits changed path), the most first, then by path. A rename
// is a delete and an add, so a renamed file shows under both names. limit 0 is every row.
func (r *Repo) CoChangesQuery(ctx context.Context, head git.OID, path string, limit int) (Named, error) {
	path, err := CleanPath(path)
	if err != nil {
		return Named{}, err
	}
	if isRoot(path) {
		return Named{}, invalid("co-changes need a path")
	}
	g, ids, err := r.walked(ctx, head, path)
	if err != nil {
		return Named{}, err
	}
	if len(ids) == 0 {
		return Named{SQL: `SELECT NULL::VARCHAR AS path, 0::BIGINT AS commits, 0::BIGINT AS path_commits WHERE false`, Release: nothing}, nil
	}
	changes, err := r.ownRows(ctx, lake.TableChanges)
	if err != nil {
		return Named{}, err
	}
	cond, cargs := pathFilter("path", path)
	q := `SELECT path, count(DISTINCT commit_oid) AS commits, ?::BIGINT AS path_commits
FROM (SELECT DISTINCT commit_oid, path FROM ` + changes + ` ch
  WHERE commit_oid IN (SELECT unnest(?::VARCHAR[])) AND coalesce(parent_idx, 0) = 0 AND path IS NOT NULL AND NOT ` + cond + `)
GROUP BY path ORDER BY commits DESC, path`
	args := append([]any{int64(len(ids)), oidsOf(g, ids)}, cargs...)
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	return Named{SQL: q, Args: args, Release: nothing}, nil
}

// HotWindowQuery is the files under path changed by the reachable non-merge commits of
// head whose commit time is in rg, as git log --no-merges --name-only --since --until
// <head> counts them: one row per path with commits, authors (distinct emails, or names
// when the email is empty) and last_time (the newest author time of those commits, Unix
// seconds), in no order. A path deleted since is counted too. last > 0 keeps only the
// newest last of those commits by commit time, as git log --no-merges -n last does. A
// not (a commit id) leaves out the commits reachable from it, as git log not..head does.
func (r *Repo) HotWindowQuery(ctx context.Context, head, not git.OID, path string, rg Range, last int) (Named, error) {
	if err := rg.check(); err != nil {
		return Named{}, err
	}
	path, err := CleanPath(path)
	if err != nil {
		return Named{}, err
	}
	g, ids, err := r.walkedSince(ctx, head, not, path)
	if err != nil {
		return Named{}, err
	}
	commits, err := r.ownRows(ctx, lake.TableCommits)
	if err != nil {
		return Named{}, err
	}
	walked := make(map[string]bool, len(ids))
	for _, id := range ids {
		walked[g.oids[id]] = true
	}
	var in []string
	win, wargs := rg.cond("committer_ts")
	err = r.e.Each(ctx, `SELECT DISTINCT commit_oid, committer_ts FROM `+commits+` c WHERE true`+win+
		` ORDER BY committer_ts DESC, commit_oid`, wargs, func(row []any) error {
		if o := row[0].(string); walked[o] && (last <= 0 || len(in) < last) {
			in = append(in, o)
		}
		return nil
	})
	if err != nil {
		return Named{}, err
	}
	if len(in) == 0 {
		return Named{SQL: `SELECT NULL::VARCHAR AS path, 0::BIGINT AS commits, 0::BIGINT AS authors, NULL::BIGINT AS last_time WHERE false`, Release: nothing}, nil
	}
	changes, err := r.ownRows(ctx, lake.TableChanges)
	if err != nil {
		return Named{}, err
	}
	cond, cargs := pathFilter("path", path)
	key, err := r.authorKey(ctx, "c")
	if err != nil {
		return Named{}, err
	}
	q := `SELECT ch.path, count(DISTINCT ch.commit_oid) AS commits,
  count(DISTINCT ` + key + `) AS authors, max(c.author_ts) FILTER (WHERE ` + PlausibleSQL("c.author_ts") + `) AS last_time
FROM (SELECT DISTINCT commit_oid, path FROM ` + changes + ` ch
  WHERE commit_oid IN (SELECT unnest(?::VARCHAR[])) AND coalesce(parent_idx, 0) = 0 AND path IS NOT NULL AND ` + cond + `) ch
JOIN (SELECT DISTINCT commit_oid, author_email, author_name, author_ts FROM ` + commits + ` c
  WHERE commit_oid IN (SELECT unnest(?::VARCHAR[]))) c ON c.commit_oid = ch.commit_oid
GROUP BY ch.path`
	args := append(append([]any{in}, cargs...), in)
	return Named{SQL: q, Args: args, Release: nothing}, nil
}

// BodyCap is the most characters of a commit body the agent tools answer; a longer body
// ends with BodyCut.
const (
	BodyCap = 2048
	BodyCut = "…"
)

// BodySQL is the SQL of a commits query that answers each commit's body (bodies and
// commit_oid columns) for the commits in whereIn, a SQL list of commit ids: the message
// after the subject line, trimmed, emails hidden, at most n characters (BodyCut marks a
// cut). A commit with no body answers the empty text. A commit the lake holds twice
// answers once.
func BodySQL(whereIn string, n int) string {
	return `SELECT commit_oid, CASE WHEN length(t) > ` + strconv.Itoa(n) + ` THEN left(t, ` + strconv.Itoa(n) + `) || '` + BodyCut + `' ELSE t END AS body
FROM (SELECT DISTINCT ON (commit_oid) commit_oid, ` + HideEmailsSQL(`CASE WHEN strpos(coalesce(message, ''), chr(10)) = 0 THEN '' ELSE
  trim(substr(message, strpos(message, chr(10)) + 1), chr(10) || chr(13) || chr(9) || ' ') END`) + ` AS t
  FROM commits WHERE commit_oid IN (` + whereIn + `) ORDER BY commit_oid)`
}

// sinceCols is the columns of SinceQuery, for the empty answer.
const sinceEmpty = `SELECT NULL::VARCHAR AS commit_oid, NULL::BIGINT AS time, NULL::VARCHAR AS author, NULL::VARCHAR AS subject,
  NULL::VARCHAR AS body, NULL::BIGINT AS files, NULL::VARCHAR AS paths WHERE false`

// sinceMaxPaths is how many changed paths a SinceQuery row lists; files counts them all.
const sinceMaxPaths = 20

// SinceQuery is what changed from not up to head, as git log --no-merges not..head --
// path lists it: the non-merge commits reachable from head and not from not, newest
// commit time first, at most limit (0 is all). One row per commit: commit_oid, time and
// author (the author's name, emails hidden), subject, body (BodySQL), files (how many
// files under path it changed) and paths (the first of them, comma separated).
func (r *Repo) SinceQuery(ctx context.Context, head, not git.OID, path string, limit int) (Named, error) {
	path, err := CleanPath(path)
	if err != nil {
		return Named{}, err
	}
	g, ids, err := r.walkedSince(ctx, head, not, path)
	if err != nil {
		return Named{}, err
	}
	if len(ids) == 0 {
		return Named{SQL: sinceEmpty, Release: nothing}, nil
	}
	changes, err := r.ownRows(ctx, lake.TableChanges)
	if err != nil {
		return Named{}, err
	}
	commits, err := r.ownRows(ctx, lake.TableCommits)
	if err != nil {
		return Named{}, err
	}
	cond, cargs := pathFilter("path", path)
	lim := ""
	args := []any{oidsOf(g, ids)}
	if limit > 0 {
		lim = ` LIMIT ?`
		args = append(args, int64(limit))
	}
	args = append(args, cargs...)
	q := `WITH top AS (SELECT DISTINCT ON (commit_oid) commit_oid, author_name, author_ts, committer_ts, message FROM ` + commits + ` c
  WHERE commit_oid IN (SELECT unnest(?::VARCHAR[])) ORDER BY committer_ts DESC, commit_oid` + lim + `),
f AS (SELECT commit_oid, count(*)::BIGINT AS files, array_to_string((list(path ORDER BY path))[1:` + strconv.Itoa(sinceMaxPaths) + `], ', ') AS paths
  FROM (SELECT DISTINCT commit_oid, path FROM ` + changes + ` ch WHERE commit_oid IN (SELECT commit_oid FROM top)
    AND coalesce(parent_idx, 0) = 0 AND path IS NOT NULL AND ` + cond + `) GROUP BY commit_oid),
b AS (` + BodySQL("SELECT commit_oid FROM top", BodyCap) + `)
SELECT t.commit_oid, t.author_ts::BIGINT AS time, ` + HideEmailsSQL("t.author_name") + ` AS author,
  left(` + HideEmailsSQL("split_part(t.message, chr(10), 1)") + `, 200) AS subject, coalesce(b.body, '') AS body,
  coalesce(f.files, 0)::BIGINT AS files, coalesce(f.paths, '') AS paths
FROM top t LEFT JOIN f USING (commit_oid) LEFT JOIN b USING (commit_oid)
ORDER BY t.committer_ts DESC, t.commit_oid`
	return Named{SQL: q, Args: args, Release: nothing}, nil
}

// pickaxeChunk is how many commits IntroducedByQuery reads the blobs of at a time; it
// stops at the chunk that holds the last match it needs.
const pickaxeChunk = 200

// maxPickaxeRegex is the longest regular expression introduced_by takes.
const maxPickaxeRegex = 1000

// IntroducedByQuery is the commits that change how many times text occurs in a file
// under path, oldest commit time first, as git log --reverse -S text <head> -- path
// finds them: the exact text, case and whitespace included, counted in each file before
// and after the commit. A commit that only moves text within a file does not count. The
// columns are commit, path (the first file whose count changed), before, after, author,
// time (author time), commit_time and subject. It stops after limit commits; 0 is all.
// With regex the text is a regular expression (RE2, linear time, as git log -S
// --pickaxe-regex counts matches) and a commit counts when the number of matches in a
// file changes. A pattern that does not compile, is over maxPickaxeRegex bytes or
// matches the empty string is invalid_argument.
func (r *Repo) IntroducedByQuery(ctx context.Context, head git.OID, path, text string, regex bool, limit int) (Named, error) {
	if text == "" {
		return Named{}, invalid("introduced_by needs a text")
	}
	countIn := func(data []byte) int64 { return int64(bytes.Count(data, []byte(text))) }
	if regex {
		if len(text) > maxPickaxeRegex {
			return Named{}, invalid("introduced_by regex is over %d bytes", maxPickaxeRegex)
		}
		re, err := regexp.Compile(text)
		if err != nil {
			return Named{}, invalid("introduced_by regex does not compile: %v", err)
		}
		if re.Match(nil) {
			return Named{}, invalid("introduced_by regex matches the empty string; every commit would count")
		}
		countIn = func(data []byte) (n int64) { // without a list of the matches, which takes many times the file
			re.ReplaceAllFunc(data, func([]byte) []byte { n++; return nil })
			return n
		}
	}
	path, err := CleanPath(path)
	if err != nil {
		return Named{}, err
	}
	g, ids, err := r.walked(ctx, head, path)
	if err != nil {
		return Named{}, err
	}
	empty := Named{SQL: `SELECT NULL::VARCHAR AS commit, NULL::VARCHAR AS path, 0::BIGINT AS before, 0::BIGINT AS after,
  NULL::VARCHAR AS author, NULL::BIGINT AS time, NULL::BIGINT AS commit_time, NULL::VARCHAR AS subject WHERE false`, Release: nothing}
	if len(ids) == 0 {
		return empty, nil
	}
	changes, err := r.ownRows(ctx, lake.TableChanges)
	if err != nil {
		return Named{}, err
	}
	commits, err := r.ownRows(ctx, lake.TableCommits)
	if err != nil {
		return Named{}, err
	}
	type change struct{ path, before, after string }
	type step struct {
		oid     string
		changes []change
	}
	var steps []step
	cond, cargs := pathFilter("ch.path", path)
	blob := func(oid, mode any) string {
		o, _ := oid.(string)
		if m, _ := mode.(string); m == "160000" {
			return "" // a submodule's commit, not text
		}
		return o
	}
	err = r.e.Each(ctx, `SELECT ch.commit_oid, ch.path, ch.old_oid, ch.old_mode, ch.new_oid, ch.new_mode
FROM (SELECT DISTINCT commit_oid, path, old_oid, old_mode, new_oid, new_mode FROM `+changes+` ch
  WHERE commit_oid IN (SELECT unnest(?::VARCHAR[])) AND coalesce(parent_idx, 0) = 0 AND path IS NOT NULL AND `+cond+`) ch
JOIN (SELECT DISTINCT commit_oid, committer_ts FROM `+commits+` c WHERE commit_oid IN (SELECT unnest(?::VARCHAR[]))) c
  ON c.commit_oid = ch.commit_oid
ORDER BY c.committer_ts, ch.commit_oid, ch.path`, append(append([]any{oidsOf(g, ids)}, cargs...), oidsOf(g, ids)), func(row []any) error {
		o := row[0].(string)
		if len(steps) == 0 || steps[len(steps)-1].oid != o {
			steps = append(steps, step{oid: o})
		}
		st := &steps[len(steps)-1]
		st.changes = append(st.changes, change{row[1].(string), blob(row[2], row[3]), blob(row[4], row[5])})
		return nil
	})
	if err != nil {
		return Named{}, err
	}

	stream, err := r.openStream(ctx)
	if err != nil {
		return Named{}, err
	}
	defer func() { _ = stream.Close() }()
	var found, paths []string
	var before, after, pos []int64
	for start := 0; start < len(steps) && (limit <= 0 || len(found) < limit); start += pickaxeChunk {
		chunk := steps[start:min(start+pickaxeChunk, len(steps))]
		count := map[string]int64{}
		var oids []git.OID
		for _, st := range chunk {
			for _, c := range st.changes {
				for _, o := range []string{c.before, c.after} {
					if _, ok := count[o]; o != "" && !ok {
						count[o] = 0
						oids = append(oids, git.OID(o))
					}
				}
			}
		}
		seq := iter.Seq[git.OID](func(yield func(git.OID) bool) {
			for _, o := range oids {
				if !yield(o) {
					return
				}
			}
		})
		err := stream.Each(ctx, seq, func(info git.ObjectInfo) bool { return info.Type == "blob" }, func(info git.ObjectInfo, data []byte) error {
			count[string(info.OID)] = countIn(data)
			return ctx.Err()
		})
		if err != nil {
			return Named{}, err
		}
		for _, st := range chunk {
			for _, c := range st.changes {
				b, a := count[c.before], count[c.after] // an absent side counts 0
				if b != a {
					found = append(found, st.oid)
					paths = append(paths, c.path)
					before, after = append(before, b), append(after, a)
					pos = append(pos, int64(len(pos)))
					break
				}
			}
			if limit > 0 && len(found) >= limit {
				break
			}
		}
	}
	if len(found) == 0 {
		return empty, nil
	}
	q := `SELECT m.commit_oid AS commit, m.path, m.before, m.after, c.author_name AS author, c.author_ts AS time,
  c.committer_ts AS commit_time, split_part(c.message, chr(10), 1) AS subject
FROM (SELECT unnest(?::VARCHAR[]) AS commit_oid, unnest(?::VARCHAR[]) AS path, unnest(?::BIGINT[]) AS before,
  unnest(?::BIGINT[]) AS after, unnest(?::BIGINT[]) AS pos) m
JOIN (SELECT DISTINCT ON (commit_oid) commit_oid, author_name, author_ts, committer_ts, message FROM ` + commits + ` c
  WHERE commit_oid IN (SELECT unnest(?::VARCHAR[]))) c ON c.commit_oid = m.commit_oid
ORDER BY m.pos`
	return Named{SQL: q, Args: []any{found, paths, before, after, pos, found}, Release: nothing}, nil
}

// openStream starts a cat-file stream on the repository's git mirror.
func (r *Repo) openStream(ctx context.Context) (*git.Stream, error) {
	dir, ok, err := r.mirror()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, notFound("%s has no git mirror to read file contents from", r.Row.RepoID)
	}
	return r.e.git.OpenStream(ctx, dir)
}

// mirror is the repository's git mirror directory with the engine's git runner ready;
// ok is false when the repository has no mirror on disk.
func (r *Repo) mirror() (dir string, ok bool, err error) {
	if dir, err = r.e.MirrorDir(r.Row.RepoID); err != nil {
		return "", false, err
	}
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	r.e.gitOnce.Do(func() { r.e.git, r.e.gitErr = git.NewRunner(r.e.l.Settings().Git, git.Target{}) })
	if r.e.gitErr != nil {
		return "", false, r.e.gitErr
	}
	return dir, true, nil
}
