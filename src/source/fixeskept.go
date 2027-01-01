package source

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
	lrucache "github.com/inorbithr/ahto/src/internal/lru"
	"github.com/inorbithr/ahto/src/query"
)

// keptFixes keeps the fix commits of a repository's head (fixesSQL over all its commits), so the
// security rows of a symbol are a lookup of the few commits that changed it. Without it each
// question joined every advisory, its references and scores to those few: about 49 ms, most often
// for no row, where a lookup takes 0.3 to 7 (2026-12-29, 320,000 advisories, seven repositories).
var keptFixes = lrucache.NewWith(lrucache.Options[headFixes]{Entries: 1024, Bytes: 32 << 20, Size: func(h headFixes) int64 {
	n := int64(len(h.sql))
	for p, commits := range h.paths {
		n += int64(len(p)) + 64 + 16*int64(len(commits))
	}
	return n
}})

// headFixes is the fix commits of a head.
type headFixes struct {
	sql   string              // a query of them, "" when they were too many to keep
	paths map[string][]string // the ones that changed each path or one its file was moved from, nil when those were too many
}

// maxFixPaths is the most paths kept of a head's fix commits, each commit's counted.
const maxFixPaths = 64 << 10

// maxKeptFixes is the most bytes of fix commits kept for a repository. They are written into the
// query as constants, and reading those takes time too: 39 KB took 7 ms. One with more reads the
// tables as before.
const maxKeptFixes = 128 << 10

// fixesKey names the fix commits of r at head: what the lake holds of its history (how many
// commits its first-parent chain has, which a deeper crawl adds to) and the advisory files.
// "" when they are not kept: an engine over several lakes.
func fixesKey(ctx context.Context, r *query.Repo, head git.OID) (string, error) {
	m, ok := r.OnlyManifest()
	if !ok {
		return "", nil
	}
	n, err := r.HistoryLen(ctx, head)
	if err != nil {
		return "", err
	}
	return strings.Join([]string{m.LakeID, r.Row.RepoID, string(head), strconv.Itoa(n), feedsOf(m)}, "\x00"), nil
}

// keepFixes reads and keeps the fix commits of r's head.
func keepFixes(ctx context.Context, r *query.Repo) error {
	head, err := r.Head(ctx, "commit")
	if err != nil {
		return err
	}
	key, err := fixesKey(ctx, r, head)
	if err != nil || key == "" {
		return err
	}
	if _, ok := keptFixes.Get(key); ok {
		return nil
	}
	var rows []string
	size := 0
	err = r.Each(ctx, `SELECT commit_oid, advisory_id, cve, severity, kev, rank, author_time, subject
FROM (`+fixesSQL("SELECT commit_oid FROM repo_commits WHERE repo_id = ?")+`)`, []any{r.Row.RepoID}, func(row []any) error {
		if size > maxKeptFixes {
			return nil
		}
		vals := make([]string, len(row))
		for i, v := range row {
			switch v := v.(type) {
			case nil:
				vals[i] = "NULL"
			case string:
				if strings.Contains(v, "\x00") {
					size = maxKeptFixes + 1 // no text of SQL holds it
				}
				vals[i] = duckdb.QuoteText(v)
			default:
				vals[i] = fmt.Sprint(v)
			}
		}
		rows = append(rows, "("+strings.Join(vals, ", ")+")")
		size += len(rows[len(rows)-1])
		return nil
	})
	if err != nil {
		return err
	}
	const cols = `SELECT commit_oid::VARCHAR AS commit_oid, advisory_id::VARCHAR AS advisory_id, cve::VARCHAR AS cve, severity::VARCHAR AS severity,
  kev::BOOLEAN AS kev, rank::BIGINT AS rank, author_time::BIGINT AS author_time, subject::VARCHAR AS subject FROM `
	from := cols + `(VALUES ` + strings.Join(rows, ", ") + `) v(commit_oid, advisory_id, cve, severity, kev, rank, author_time, subject)`
	switch {
	case size > maxKeptFixes:
		from = ""
	case len(rows) == 0:
		from = cols + `(SELECT NULL AS commit_oid, NULL AS advisory_id, NULL AS cve, NULL AS severity, NULL AS kev, NULL AS rank, NULL AS author_time, NULL AS subject) WHERE false`
	}
	h := headFixes{sql: from}
	if from != "" {
		h.paths = map[string][]string{}
		if len(rows) > 0 {
			n, ids := 0, map[string]string{} // each commit's id is held once
			err := r.Each(ctx, `SELECT DISTINCT path, commit_oid FROM (`+r.PathsSinceSQL("SELECT commit_oid FROM ("+from+")")+`) LIMIT `+strconv.Itoa(maxFixPaths+1), nil, func(row []any) error {
				n++
				p, _ := row[0].(string)
				c, ok := row[1].(string)
				if !ok {
					return nil
				}
				if _, ok := ids[c]; !ok {
					ids[c] = c
				}
				h.paths[p] = append(h.paths[p], ids[c])
				return nil
			})
			if err != nil {
				return err
			}
			if n > maxFixPaths {
				h.paths = nil
			}
		}
	}
	keptFixes.Add(key, h)
	return nil
}

// fixesIn is the fix commits of the head c that changed one of paths, also before the file was moved
// there, and the paths of these: a symbol defined in none of them has no security rows, and of its history
// in them only these commits can be one. ok is false when they are not known.
func fixesIn(ctx context.Context, r *query.Repo, c git.OID, paths []string) (commits, in []string, ok bool) {
	key, err := fixesKey(ctx, r, c)
	if err != nil || key == "" {
		return nil, nil, false
	}
	h, ok := keptFixes.Get(key)
	if !ok || h.paths == nil {
		return nil, nil, false
	}
	for _, p := range paths {
		if of := h.paths[p]; len(of) > 0 {
			commits, in = append(commits, of...), append(in, p)
		}
	}
	slices.Sort(commits) // the same question writes the same query
	return slices.Compact(commits), in, true
}

// fixesOf is fixesSQL over commits, a query of commit_oid whose rows are in the history of c, from
// the kept fix commits when c is the head they were read for.
func fixesOf(ctx context.Context, r *query.Repo, c git.OID, commits string) string {
	if key, err := fixesKey(ctx, r, c); err == nil && key != "" {
		if h, ok := keptFixes.Get(key); ok && h.sql != "" {
			return `SELECT * FROM (` + h.sql + `) WHERE commit_oid IN (` + commits + `)`
		}
	}
	return fixesSQL(commits)
}
