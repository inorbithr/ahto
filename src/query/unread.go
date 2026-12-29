package query

import (
	"context"
	"time"

	"github.com/inorbithr/ahto/src/git"
	lrucache "github.com/inorbithr/ahto/src/internal/lru"
)

// Held is the head a repository's questions are answered from while files of its newest one are not
// parsed yet: a crawl publishes the commits first and the parse follows, and in between a function
// in a changed file had no definition.
type Held struct {
	Commit git.OID // the last head that was read whole
	Newest git.OID
	Files  int64 // of Newest, not read yet
	until  time.Time
}

// unreadFiles counts files by commit; Repo keeps one for its state of the lake.
type unreadFiles = lrucache.Cache[int64]

// Sources is what the parser reads: a file of one of the languages, or, where no language is
// known, with one of the extensions (parse.Extensions, parse.Languages).
type Sources struct{ Extensions, Languages []string }

// Unread is how many source files of commit the parser has not read yet and will read. A run reads
// what a crawl names (parse's candidates): the files the crawled commits changed and those of the
// heads. In a lake with a cut history (crawl --depth) a file that was replaced since the cut is
// neither: no run ever reads it, so nobody is told to wait for it.
func (r *Repo) Unread(ctx context.Context, commit git.OID, src Sources) (int64, error) {
	if n, ok := r.unread.Get(string(commit)); ok {
		return n, nil
	}
	tree, err := r.commitTree(ctx, commit)
	if err != nil {
		return 0, err
	}
	from, args, err := r.filesIn(ctx, tree)
	if err != nil {
		return 0, err
	}
	// Before the first derive the files of a head are in no table the parser picks from.
	head, err := r.Head(ctx, "commit")
	if err != nil {
		return 0, err
	}
	// file_versions and tree_files are read only for the files left in u, mostly none.
	res, err := r.e.SQL(ctx, `WITH s AS MATERIALIZED (
  SELECT DISTINCT oid FROM (SELECT path, mode, oid FROM `+from+`) WHERE mode IN ('100644', '100755') AND lower(regexp_extract(path, '\.[^./]+$')) IN (`+quotedList(src.Extensions)+`)
), u AS MATERIALIZED (
  SELECT oid FROM s WHERE oid NOT IN (SELECT p.blob_oid FROM parse_status p JOIN s ON s.oid = p.blob_oid)
), v AS MATERIALIZED (
  SELECT v.blob_oid AS oid, bool_or(coalesce(v.language IN (`+quotedList(src.Languages)+`), true)) AS source
  FROM file_versions v JOIN u ON u.oid = v.blob_oid GROUP BY v.blob_oid
) SELECT count(*) FROM u LEFT JOIN v USING (oid)
WHERE coalesce(v.source, ? OR u.oid IN (SELECT t.oid FROM tree_files t JOIN u ON u.oid = t.oid))`, append(args, commit == head)...)
	if err != nil {
		return 0, err
	}
	n := res.Rows[0][0].(int64)
	r.unread.Add(string(commit), n)
	return n, nil
}

// HoldHead makes r answer from the head old answered from while files of r's own head are not
// parsed yet, and at most for limit. old is the repository in the state before.
func (r *Repo) HoldHead(ctx context.Context, old *Repo, src Sources, limit time.Duration) error {
	if old == nil {
		return nil
	}
	head, err := r.Head(ctx, "commit")
	if err != nil {
		return err
	}
	n, err := r.Unread(ctx, head, src)
	if err != nil || n == 0 {
		return err
	}
	h := Held{Newest: head, Files: n, until: time.Now().Add(limit)}
	if was, ok := old.Held(); ok {
		h.Commit, h.until = was.Commit, was.until
	} else if h.Commit, err = old.Head(ctx, "commit"); err != nil {
		return err
	} else if left, err := old.Unread(ctx, h.Commit, src); err != nil || left > 0 {
		return err // it was not read whole either
	}
	// A rewritten branch can leave the commit out of the lake.
	if _, err := r.commitTree(ctx, h.Commit); err != nil || h.Commit == head {
		return err
	}
	r.held = &h
	return nil
}

// Held is the head r answers from in place of its newest one, and whether there is one.
func (r *Repo) Held() (Held, bool) {
	if r.held == nil || time.Now().After(r.held.until) {
		return Held{}, false
	}
	return *r.held, true
}

// Bringing is the commit that a running sync is bringing in, "" for none and when r is known to be at it
// already: a repository crawled with a depth is fetched at every sync. It reads memory only.
func (r *Repo) Bringing() git.OID {
	if r.Coming == nil {
		return ""
	}
	next := r.Coming()
	if head, ok := r.heads.Get("commit"); ok && head == next {
		return ""
	}
	return next
}

// Fetching is the commit that a running sync is bringing in when c is the newest one r has, "" for none.
func (r *Repo) Fetching(ctx context.Context, c git.OID) git.OID {
	next := r.Bringing()
	if next == "" || next == c {
		return ""
	}
	if head, err := r.Head(ctx, "commit"); err != nil || head != c {
		return ""
	}
	return next
}

// AnswerAt is At for a question: a call that names no commit is answered from the held head.
func (r *Repo) AnswerAt(ctx context.Context, rev string) (git.OID, error) {
	if rev == "" || rev == "HEAD" {
		if h, ok := r.Held(); ok {
			return h.Commit, nil
		}
	}
	return r.At(ctx, rev, "commit")
}
