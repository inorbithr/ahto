package query

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/git"
)

// SearchIndex answers the file, symbol, commit and person kinds of Search from memory:
// the rows their SQL (SearchFiles, SearchSymbols, SearchCommits, SearchPeople) reads for
// one head, read once, and the same match, rank and order over them in microseconds
// instead of a DuckDB statement per call (ADR 0045). Each method gives the rows and the
// total its SQL gives. A SearchIndex is read-only once built.
type SearchIndex struct {
	files   []idxFile
	symbols []idxSymbol
	commits []idxCommit
	people  []idxPerson
	// TooBig marks a head whose rows do not fit the limit of BuildSearchIndex: the caller
	// keeps running the SQL for it, and the mark keeps a later call from reading it again.
	TooBig bool
	size   int64
}

type idxFile struct {
	path, lower, base, lowBase string
	language                   *string
	runes                      int // the length DuckDB orders by: code points
}

type idxSymbol struct {
	name, lowName, lowFull, kind, path string
	blob                               string // shared by the symbols of one blob
	container, signature               *string
	start                              int64 // the declaration line, after any doc comment
	raw                                int64 // start_line, what the order uses
	exported                           int   // 0 exported, 1 not, 2 unknown: NOT exported ascending
}

type idxCommit struct {
	oid, lowMsg, subject string
	author               *string
	ts                   *int64
	hasMsg               bool
}

type idxPerson struct {
	name, lower, noreply string
	commits              int64
	last                 *int64
	emails               []string
}

// CacheSize is the memory the index takes, for a byte bound.
func (x *SearchIndex) CacheSize() int64 { return x.size + 64 }

// errSearchIndexBig stops a build that outgrows its limit.
var errSearchIndexBig = errors.New("search index: the head's rows are larger than the limit")

// sizer counts what a build holds and says when it outgrows limit (0 is no limit).
type sizer struct {
	n, limit int64
	reserve  func(int64) bool
}

// fits is whether n more bytes stay within the limit.
func (s *sizer) fits(n int64) bool { return s.limit <= 0 || s.n+n <= s.limit }

func (s *sizer) add(n int) error {
	s.n += int64(n)
	if s.limit > 0 && s.n > s.limit {
		return errSearchIndexBig
	}
	if s.reserve != nil && !s.reserve(s.n) {
		return errSearchIndexBig
	}
	return nil
}

// SearchIndexStamp names what the rows of the search index of head depend on, apart from head:
// how many symbol and file_versions rows the files of head's tree have, and how many commits its
// first-parent history. The parse step adds the first two after the crawl, with no new snapshot,
// and a crawl that goes deeper into a shallow repository the last, so a repository whose symbols,
// languages or older commits land gets a new stamp. One whose lake files only grew because another
// repository wrote them keeps its own, and so does one that got commits on another branch. It runs
// two counts over the head's files, a share of what a build reads.
func (r *Repo) SearchIndexStamp(ctx context.Context, head git.OID) (string, error) {
	from, args, err := r.filesOf(ctx, head)
	if err != nil {
		return "", err
	}
	files := `(SELECT DISTINCT oid FROM ` + from + `) f`
	q := `SELECT (SELECT count(*) FROM ` + files + ` JOIN symbols s ON s.blob_oid = f.oid),
(SELECT count(*) FROM ` + files + ` JOIN file_versions v ON v.blob_oid = f.oid)`
	res, err := r.e.SQL(ctx, q, append(slices.Clone(args), args...)...)
	if err != nil {
		return "", err
	}
	n, err := r.HistoryLen(ctx, head)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%v.%v.%d", res.Rows[0][0], res.Rows[0][1], n), nil
}

const (
	// symbolBytes is what the index counts for a symbol beside its texts.
	symbolBytes = 176
	// symbolsAtOnce is about how many symbols one query of a build reads: DuckDB holds its whole
	// result and a join over them, 2.8 GB for the 6 million of torvalds/linux.
	symbolsAtOnce = 500_000
)

// BuildSearchIndex reads the files, symbols and first-parent commits of head. When the rows
// hold more than limit bytes (0 is no limit), or when reserve (nil is none) refuses the bytes
// held so far, it returns an index with TooBig set.
func (r *Repo) BuildSearchIndex(ctx context.Context, head git.OID, limit int64, reserve func(int64) bool) (*SearchIndex, error) {
	sz := &sizer{limit: limit, reserve: reserve}
	x := &SearchIndex{}
	err := r.buildFiles(ctx, x, head, sz)
	if err == nil {
		err = r.buildSymbols(ctx, x, head, sz, symbolsAtOnce)
	}
	if err == nil {
		err = r.buildHistory(ctx, x, head, sz)
	}
	if errors.Is(err, errSearchIndexBig) {
		return &SearchIndex{TooBig: true}, nil
	}
	if err != nil {
		return nil, err
	}
	x.size = sz.n
	return x, nil
}

func (r *Repo) buildFiles(ctx context.Context, x *SearchIndex, head git.OID, sz *sizer) error {
	from, args, err := r.filesOf(ctx, head)
	if err != nil {
		return err
	}
	q := `SELECT path, (SELECT any_value(v.language) FROM file_versions v WHERE v.path = f.path AND v.blob_oid = f.oid AND v.mode = f.mode)
FROM (SELECT path, oid, mode, kind FROM ` + from + `) f WHERE kind IN ('file', 'exec', 'symlink') AND path IS NOT NULL`
	return r.e.Each(ctx, q, args, func(row []any) error {
		p := row[0].(string)
		base := p[strings.LastIndexByte(p, '/')+1:]
		x.files = append(x.files, idxFile{path: p, lower: lowerSQL(p), base: base, lowBase: lowerSQL(base), language: text(row[1]),
			runes: utf8.RuneCountInString(p)})
		return sz.add(2*len(p) + 2*len(base) + 120)
	})
}

func (r *Repo) buildSymbols(ctx context.Context, x *SearchIndex, head git.OID, sz *sizer, atOnce int64) error {
	from, args, err := r.filesOf(ctx, head)
	if err != nil {
		return err
	}
	exp, err := r.ExportedSQL(ctx, head, "s", "f.path")
	if err != nil {
		return err
	}
	joined := `(SELECT DISTINCT path, oid FROM ` + from + `) f JOIN symbols s ON s.blob_oid = f.oid WHERE f.path IS NOT NULL`
	res, err := r.e.SQL(ctx, "SELECT count(*) FROM "+joined, args...)
	if err != nil {
		return err
	}
	n := res.Rows[0][0].(int64)
	if !sz.fits(n * symbolBytes) {
		return errSearchIndexBig // seen from the count, before the symbols go through memory
	}
	buckets := 1
	for buckets < MaxBlobBuckets && n > int64(buckets)*atOnce {
		buckets *= 2
	}
	// The end of a doc comment is read only for a symbol without name_line (an older parse).
	q := func(b BlobRange) string {
		return `WITH m AS (SELECT s.name, s.kind, s.container, f.path, s.start_line, s.name_line, s.signature, ` + exp + ` AS exported, s.blob_oid, s.idx
  FROM ` + joined + ` AND ` + b.SQL("s.blob_oid") + `)
SELECT name, kind, container, path, start_line, signature, exported, ` + DeclLineFromSQL("m", "dc.l") + `, m.blob_oid
FROM m LEFT JOIN (` + DocEndSQL("SELECT blob_oid, idx FROM m WHERE name_line IS NULL") + `) dc ON dc.blob_oid = m.blob_oid AND dc.symbol_idx = m.idx`
	}
	blobs := map[string]string{}
	add := func(row []any) error {
		s := idxSymbol{name: row[0].(string), kind: row[1].(string), container: text(row[2]), path: row[3].(string), signature: text(row[5]), exported: 2}
		blob := row[8].(string)
		if b, ok := blobs[blob]; ok {
			s.blob = b
		} else {
			s.blob, blobs[blob] = blob, blob
		}
		if v := integer(row[4]); v != nil {
			s.raw = *v
		}
		if b, ok := row[6].(bool); ok {
			s.exported = 1
			if b {
				s.exported = 0
			}
		}
		s.start = *integer(row[7])
		s.lowName = lowerSQL(s.name)
		s.lowFull = s.lowName
		if s.container != nil {
			s.lowFull = lowerSQL(*s.container+".") + s.lowName
		}
		x.symbols = append(x.symbols, s)
		return sz.add(len(s.name)*2 + len(s.lowFull) + len(s.kind) + len(s.path) + len(deref(s.container)) + len(deref(s.signature)) + symbolBytes)
	}
	for _, b := range BlobBuckets(buckets) {
		if err := r.e.Each(ctx, q(b), args, add); err != nil {
			return err
		}
	}
	return nil
}

// noreplyAddr is whether email is a forge noreply address (GitHub or GitLab), the one
// SearchPeople shows a profile for.
func noreplyAddr(email string) bool {
	return strings.HasSuffix(email, "@users.noreply.github.com") || strings.HasSuffix(email, "@users.noreply.gitlab.com")
}

// buildHistory reads the first-parent chain of head once, for the commit kind and the
// person kind (author names, counted over the same commits).
func (r *Repo) buildHistory(ctx context.Context, x *SearchIndex, head git.OID, sz *sizer) error {
	ch, start, release, err := r.chain(ctx, head)
	if err != nil {
		return err
	}
	defer release()
	q := `SELECT DISTINCT ON (ch.pos) c.commit_oid, c.message, c.author_name, c.author_ts, c.author_email, ch.pos
FROM fp_chain ch JOIN commits c ON c.commit_oid = ch.commit_oid
WHERE ch.chain = ? AND ch.pos >= ?
ORDER BY ch.pos`
	byName := map[string]int{}
	return r.e.Each(ctx, q, []any{ch.id, start}, func(row []any) error {
		c := idxCommit{oid: row[0].(string), author: text(row[2]), ts: integer(row[3])}
		if m, ok := row[1].(string); ok {
			c.hasMsg = true
			c.lowMsg = lowerSQL(m)
			c.subject, _, _ = strings.Cut(m, "\n")
		}
		x.commits = append(x.commits, c)
		n := len(c.oid) + len(c.lowMsg) + len(c.subject) + len(deref(c.author)) + 120
		if c.author != nil {
			i, ok := byName[*c.author]
			if !ok {
				i = len(x.people)
				byName[*c.author] = i
				x.people = append(x.people, idxPerson{name: *c.author, lower: lowerSQL(*c.author)})
				n += 2*len(*c.author) + 100
			}
			p := &x.people[i]
			p.commits++
			if c.ts != nil && Plausible(*c.ts) && (p.last == nil || *c.ts > *p.last) {
				p.last = c.ts
			}
			if email, ok := row[4].(string); ok {
				if noreplyAddr(email) && email > p.noreply {
					p.noreply = email
				}
				if e := lowerSQL(strings.TrimSpace(email)); !slices.Contains(p.emails, e) {
					p.emails = append(p.emails, e)
					n += len(e) + 16
				}
			}
		}
		return sz.add(n)
	})
}

// lowerSQL is s in lower case, as DuckDB's lower gives it.
func lowerSQL(s string) string { return strings.ToLower(s) }

// matchAll is whether lower holds every word; alt says that words have alternatives.
func matchAll(lower string, words []string, alt bool) bool {
	for _, w := range words {
		if !alt {
			if !strings.Contains(lower, w) {
				return false
			}
			continue
		}
		found := false
		for a := range strings.SplitSeq(w, Alt) {
			if found = strings.Contains(lower, a); found {
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// under is whether p is path or lies under it; every p is under "".
func under(p, path string) bool {
	return path == "" || strings.HasPrefix(p, path) && (len(p) == len(path) || p[len(path)] == '/')
}

// top sorts the matches with less and returns the first limit.
func top[T any](all []T, limit int, less func(a, b T) int) []T {
	slices.SortStableFunc(all, less)
	return all[:min(limit, len(all))]
}

// Files is SearchFiles from memory.
func (x *SearchIndex) Files(words []string, path string, limit int) ([]FileHit, int64) {
	m, alt := NewMatcher(words), hasAlt(words)
	type hit struct {
		f    *idxFile
		rank int
	}
	var all []hit
	for i := range x.files {
		if f := &x.files[i]; under(f.path, path) && matchAll(f.lower, words, alt) {
			all = append(all, hit{f, m.Rank(f.base, f.lowBase, f.lower)})
		}
	}
	total := int64(len(all))
	out := []FileHit{}
	for _, h := range top(all, limit, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.f.runes, b.f.runes), strings.Compare(a.f.path, b.f.path))
	}) {
		out = append(out, FileHit{Path: h.f.path, Language: h.f.language, Rank: h.rank})
	}
	return out, total
}

// Symbols is SearchSymbols from memory.
func (x *SearchIndex) Symbols(words []string, path string, limit int) ([]SymbolHit, int64) {
	m, alt := NewMatcher(words), hasAlt(words)
	type hit struct {
		s    *idxSymbol
		rank int
	}
	var all []hit
	for i := range x.symbols {
		if s := &x.symbols[i]; under(s.path, path) && matchAll(s.lowFull, words, alt) {
			all = append(all, hit{s, m.Rank(s.name, s.lowName, s.lowFull)})
		}
	}
	total := int64(len(all))
	out := []SymbolHit{}
	for _, h := range top(all, limit, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.s.exported, b.s.exported), strings.Compare(a.s.name, b.s.name),
			strings.Compare(a.s.path, b.s.path), cmp.Compare(a.s.raw, b.s.raw))
	}) {
		out = append(out, SymbolHit{Name: h.s.name, Kind: h.s.kind, Container: h.s.container, Path: h.s.path, StartLine: h.s.start,
			Signature: h.s.signature, Rank: h.rank, Blob: h.s.blob})
	}
	return out, total
}

// Commits is SearchCommits from memory.
func (x *SearchIndex) Commits(words []string, limit int) ([]CommitHit, int64) {
	hex := ""
	if len(words) == 1 && hexID.MatchString(words[0]) {
		hex = words[0]
	}
	alt := hasAlt(words)
	type hit struct {
		c    *idxCommit
		rank int
		pos  int
	}
	var all []hit
	for i := range x.commits {
		c := &x.commits[i]
		switch {
		case hex != "" && strings.HasPrefix(c.oid, hex):
			all = append(all, hit{c, 0, i})
		case c.hasMsg && matchAll(c.lowMsg, words, alt):
			all = append(all, hit{c, 3, i})
		}
	}
	total := int64(len(all))
	out := []CommitHit{}
	for _, h := range top(all, limit, func(a, b hit) int { return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.pos, b.pos)) }) {
		var s *string
		if h.c.hasMsg {
			s = &h.c.subject
		}
		out = append(out, CommitHit{OID: h.c.oid, Subject: s, Author: h.c.author, AuthorTS: h.c.ts, Rank: h.rank})
	}
	return out, total
}

// People is SearchPeople from memory; lg gives each name the account of its emails.
func (x *SearchIndex) People(words []string, limit int, lg Logins) ([]PersonHit, int64) {
	m, alt := NewMatcher(words), hasAlt(words)
	type hit struct {
		p    *idxPerson
		rank int
	}
	var all []hit
	for i := range x.people {
		if p := &x.people[i]; matchAll(p.lower, words, alt) {
			all = append(all, hit{p, m.Rank(p.name, p.lower, p.lower)})
		}
	}
	total := int64(len(all))
	out := []PersonHit{}
	for _, h := range top(all, limit, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(b.p.commits, a.p.commits), strings.Compare(a.p.name, b.p.name))
	}) {
		ph := PersonHit{Name: h.p.name, Commits: h.p.commits, LastTS: h.p.last, Rank: h.rank, Noreply: h.p.noreply}
		for _, e := range slices.Sorted(slices.Values(h.p.emails)) {
			ph.Account.add(lg.Of(e))
		}
		out = append(out, ph)
	}
	return out, total
}
