package source

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

const (
	// searchLimit and searchMaxLimit bound the hits of each kind.
	searchLimit    = 8
	searchMaxLimit = 100
	// grepLines is the most lines git grep reads in one repository. More than that and the
	// group says there are more.
	grepLines = 1000
	// grepBudget is how long git grep may run in one repository. The UI searches while
	// someone types, so a slow grep answers what it found and says there is more.
	grepBudget = 150 * time.Millisecond
	// grepMaxBudget is the longest a caller may give git grep with SearchRequest.timeout.
	grepMaxBudget = 10 * time.Second
	// codeWidth is the most code points of a line a CodeHit carries.
	codeWidth = 400
)

// searchKinds are every kind, in the order of SearchKind.
var searchKinds = []sourcev1.SearchKind{
	sourcev1.SearchKind_SEARCH_KIND_FILE, sourcev1.SearchKind_SEARCH_KIND_SYMBOL, sourcev1.SearchKind_SEARCH_KIND_COMMIT,
	sourcev1.SearchKind_SEARCH_KIND_PERSON, sourcev1.SearchKind_SEARCH_KIND_CODE,
}

// found is one hit of one repository before the repositories are merged: rank, then pos
// (its place in its repository's answer, or minus its author time for a commit).
type found struct {
	rank int
	pos  int64
	repo int
	hit  *sourcev1.SearchHit
}

// group is what one kind found so far across repositories.
type group struct {
	total   int64
	more    bool
	hits    []found
	partial []string // the repositories whose git grep ran out of time
}

// Search finds what holds every word of the text in one repository or in all of them. It
// is cached per snapshot like the other reads, except an answer git grep cut short.
func (s *Server) Search(ctx context.Context, req *sourcev1.SearchRequest) (*sourcev1.SearchResponse, error) {
	limit, err := paging.Size("limit", req.GetLimit(), searchLimit, searchMaxLimit)
	if err != nil {
		return nil, err
	}
	budget, err := budgetArg(req.GetTimeout())
	if err != nil {
		return nil, err
	}
	kinds := searchKinds
	if len(req.GetKinds()) > 0 {
		kinds = nil
		for _, k := range searchKinds {
			if slices.Contains(req.GetKinds(), k) {
				kinds = append(kinds, k)
			}
		}
		for _, k := range req.GetKinds() {
			if !slices.Contains(searchKinds, k) {
				return nil, status.Errorf(codes.InvalidArgument, "kind %s is not one Search finds", k)
			}
		}
	}
	words := query.Words(req.GetText())
	empty := func() *sourcev1.SearchResponse {
		out := &sourcev1.SearchResponse{}
		for _, k := range kinds {
			out.Groups = append(out.Groups, &sourcev1.SearchGroup{Kind: k})
		}
		return out
	}
	tr := &callTrace{method: "Search", start: time.Now(), search: &searchTimings{Kind: map[sourcev1.SearchKind]time.Duration{}}}
	defer tr.log(s)
	st, release, err := s.acquire(ctx)
	tr.acquire = time.Since(tr.start)
	if err != nil {
		return nil, err
	}
	defer release()
	tr.seq = st.seq
	var repos []*query.Repo
	if req.GetRepo() != "" {
		r, err := st.repo(req.GetRepo())
		if err != nil {
			return nil, err
		}
		repos = []*query.Repo{r}
		tr.repo = r.Row.RepoID
	} else {
		for _, row := range st.live {
			if r, ok := st.repos[row.RepoID]; ok {
				repos = append(repos, r)
			}
		}
	}
	if len(words) == 0 {
		return empty(), nil
	}
	key, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return nil, grpcError(err)
	}
	k := "Search\x00" + strconv.FormatBool(s.public.Load()) + "\x00" + string(key)
	if v, ok := st.cache.get(k); ok {
		tr.hit = true
		return v.(*sourcev1.SearchResponse), nil
	}
	tr.search.Repos = len(repos)
	parts, err := s.searchParts(ctx, st, repos, words, kinds, limit, budget, tr.search)
	if err != nil {
		return nil, err
	}
	groups := map[sourcev1.SearchKind]*group{}
	for _, kind := range kinds {
		groups[kind] = &group{}
	}
	cut := false
	for _, p := range parts {
		g := groups[p.kind]
		g.total += p.total
		g.more = g.more || p.more
		g.hits = append(g.hits, p.hits...)
		if p.short {
			cut = true
			tr.search.Partial = true
			g.partial = append(g.partial, repos[p.repo].Row.DisplayName)
		}
	}
	out := &sourcev1.SearchResponse{}
	for _, kind := range kinds {
		g := groups[kind]
		slices.SortStableFunc(g.hits, func(a, b found) int {
			return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.pos, b.pos), cmp.Compare(a.repo, b.repo))
		})
		slices.Sort(g.partial)
		sg := &sourcev1.SearchGroup{Kind: kind, Total: g.total, More: g.more, Partial: len(g.partial) > 0, PartialRepos: g.partial}
		for _, f := range g.hits[:min(limit, len(g.hits))] {
			sg.Hits = append(sg.Hits, f.hit)
		}
		out.Groups = append(out.Groups, sg)
	}
	if !cut {
		st.cache.add(k, out)
	}
	return out, nil
}

// searchWorkers is how many parts of a search (one kind in one repository) run at once.
const searchWorkers = 8

// part is what one kind found in one repository: short says git grep was cut short by
// the search's budget.
type part struct {
	kind        sourcev1.SearchKind
	repo        int
	total       int64
	more, short bool
	hits        []found
	err         error
	took        time.Duration // how long searchPart ran, once it had a worker
}

// searchParts runs every kind in every repository at once, at most searchWorkers at a
// time. In a search of all repositories one that cannot answer is left out; with one
// repository, or once ctx ends, its error is the answer.
func (s *Server) searchParts(ctx context.Context, st *state, repos []*query.Repo, words []string, kinds []sourcev1.SearchKind, limit int, budget time.Duration, tm *searchTimings) ([]part, error) {
	m := newCodeMatcher(words)
	t0 := time.Now()
	parts := make([]part, 0, len(repos)*len(kinds))
	heads := make([]git.OID, len(repos))
	failed := map[int]error{}
	for i, r := range repos {
		head, err := r.Head(ctx, "commit")
		if err != nil {
			failed[i] = err
			continue
		}
		heads[i] = head
		for _, kind := range kinds {
			parts = append(parts, part{kind: kind, repo: i})
		}
	}
	tm.Head = time.Since(t0)
	var wg sync.WaitGroup
	sem := make(chan struct{}, searchWorkers)
	for i := range parts {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			p := &parts[i]
			t := time.Now()
			defer func() { p.took = time.Since(t) }()
			p.err = s.searchPart(ctx, st, repos[p.repo], heads[p.repo], words, m, limit, budget, p)
		})
	}
	wg.Wait()
	for _, p := range parts {
		tm.Kind[p.kind] = max(tm.Kind[p.kind], p.took)
		if p.err != nil && failed[p.repo] == nil {
			failed[p.repo] = p.err
		}
	}
	for i, err := range failed {
		if ctx.Err() != nil || len(repos) == 1 {
			return nil, grpcError(err)
		}
		// One repository that cannot answer does not fail a search of all of them.
		s.logger.Warn().Err(err).Str("repo", repos[i].Row.RepoID).Msg("source: search skipped a repository")
	}
	return slices.DeleteFunc(parts, func(p part) bool { return failed[p.repo] != nil }), nil
}

// searchPart fills p with what p.kind finds in r's head.
func (s *Server) searchPart(ctx context.Context, st *state, r *query.Repo, head git.OID, words []string, m *codeMatcher, limit int, budget time.Duration, p *part) error {
	hide := s.public.Load()
	name, commit := r.Row.DisplayName, string(head)
	add := func(rank int, pos int64, hit *sourcev1.SearchHit) {
		hit.Repo, hit.Commit = name, commit
		if c := hit.GetCommitHit(); c != nil {
			// A commit hit names its own commit: one id, not the head beside it.
			hit.Commit = c.GetOid()
		}
		p.hits = append(p.hits, found{rank: rank, pos: pos, repo: p.repo, hit: hit})
	}
	switch p.kind {
	case sourcev1.SearchKind_SEARCH_KIND_FILE:
		hits, total, err := r.SearchFiles(ctx, head, words, limit)
		if err != nil {
			return err
		}
		p.total = total
		for i, h := range hits {
			add(h.Rank, int64(i), &sourcev1.SearchHit{Hit: &sourcev1.SearchHit_File{File: &sourcev1.FileHit{
				Path: h.Path, Language: deref(h.Language)}}})
		}
	case sourcev1.SearchKind_SEARCH_KIND_SYMBOL:
		hits, total, err := r.SearchSymbols(ctx, head, words, limit)
		if err != nil {
			return err
		}
		p.total = total
		for i, h := range hits {
			add(h.Rank, int64(i), &sourcev1.SearchHit{Hit: &sourcev1.SearchHit_Symbol{Symbol: &sourcev1.SymbolHit{
				Name: h.Name, Kind: h.Kind, Container: deref(h.Container), Path: h.Path, StartLine: lake.Int32(int(h.StartLine)),
				Signature: deref(h.Signature)}}})
		}
	case sourcev1.SearchKind_SEARCH_KIND_COMMIT:
		hits, total, err := r.SearchCommits(ctx, head, words, limit)
		if err != nil {
			return err
		}
		p.total = total
		for _, h := range hits {
			var ts int64
			if h.AuthorTS != nil {
				ts = *h.AuthorTS
			}
			add(h.Rank, -ts, &sourcev1.SearchHit{Hit: &sourcev1.SearchHit_CommitHit{CommitHit: &sourcev1.CommitHit{
				Oid: h.OID, Subject: hidden(deref(h.Subject), hide), AuthorName: hidden(deref(h.Author), hide), AuthorTime: unixTime(h.AuthorTS)}}})
		}
	case sourcev1.SearchKind_SEARCH_KIND_PERSON:
		hits, total, err := r.SearchPeople(ctx, head, words, limit)
		if err != nil {
			return err
		}
		p.total = total
		for i, h := range hits {
			add(h.Rank, int64(i), &sourcev1.SearchHit{Hit: &sourcev1.SearchHit_Person{Person: &sourcev1.PersonHit{
				Name: hidden(h.Name, hide), Commits: h.Commits, LastTime: unixTime(h.LastTS), Profile: profileOf(h.Name, h.Noreply, h.Account)}}})
		}
	case sourcev1.SearchKind_SEARCH_KIND_CODE:
		lines, more, short, err := s.grep(ctx, st, r, head, words, budget)
		if err != nil {
			return err
		}
		p.total, p.more, p.short = int64(len(lines)), more, short
		// Every line is ranked; only the best limit are cut and marked, as no more of
		// this repository can be in the answer.
		type ranked struct {
			rank, pos int
		}
		order := make([]ranked, len(lines))
		for i, l := range lines {
			order[i] = ranked{m.rank(l.Text), i}
		}
		slices.SortStableFunc(order, func(a, b ranked) int { return cmp.Compare(a.rank, b.rank) })
		for _, o := range order[:min(limit, len(order))] {
			add(o.rank, int64(o.pos), &sourcev1.SearchHit{Hit: &sourcev1.SearchHit_Code{Code: m.hit(lines[o.pos])}})
		}
	}
	return nil
}

// grep finds the lines of r's head that hold every word: from the code index when it is
// built (codeindex.go), else by git grep on r's mirror within budget, starting the index
// for the next call. more says there are more lines than it returned; short says that is
// because the budget ran out.
func (s *Server) grep(ctx context.Context, st *state, r *query.Repo, head git.OID, words []string, budget time.Duration) (lines []git.GrepLine, more, short bool, err error) {
	if x, _ := s.codeIndex(ctx, st, r, head, false); x != nil {
		if lines, more, ok := x.grep(ctx, words, grepLines); ok {
			if ctx.Err() != nil {
				return nil, false, false, ctx.Err()
			}
			return lines, more, false, nil
		}
	}
	dir, err := st.engine.MirrorDir(r.Row.RepoID)
	if err != nil {
		return nil, false, false, err
	}
	gctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	lines, full, err := s.runner.Grep(gctx, dir, head, words, grepLines)
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, false, false, ctx.Err()
	case err != nil && errors.Is(gctx.Err(), context.DeadlineExceeded):
		return lines, true, true, nil
	case err != nil:
		// The git error names the mirror's directory: the log has it, the client not.
		s.logger.Warn().Err(err).Str("repo", r.Row.RepoID).Msg("source: git grep failed")
		return nil, false, false, status.Errorf(codes.Internal, "git grep of %s failed on the mirror", r.Row.DisplayName)
	}
	return lines, full, false, nil
}

// budgetArg is how long git grep may run per repository: grepBudget when d is unset,
// at most grepMaxBudget.
func budgetArg(d *durationpb.Duration) (time.Duration, error) {
	if d == nil {
		return grepBudget, nil
	}
	if err := d.CheckValid(); err != nil {
		return 0, status.Errorf(codes.InvalidArgument, "timeout: %v", err)
	}
	t := d.AsDuration()
	if t <= 0 || t > grepMaxBudget {
		return 0, status.Errorf(codes.InvalidArgument, "timeout %s is not between 0 and %s", t, grepMaxBudget)
	}
	return t, nil
}

// codeMatcher finds the words of a search in the lines git grep found. It matches as
// query.WordStart and (?i) on each word would, with Unicode simple case folding, without
// compiling a regexp per search: two Unicode-class regexps per word took longer than the
// whole search from the code index (ADR 0045).
type codeMatcher struct {
	words [][][]rune // per word, per rune, the runes it matches ignoring case
	upper []rune     // per word, the upper case of its first rune when that differs, else -1
}

func newCodeMatcher(words []string) *codeMatcher {
	m := &codeMatcher{}
	for _, w := range words {
		var fw [][]rune
		for _, r := range w {
			orbit := []rune{r}
			for c := unicode.SimpleFold(r); c != r; c = unicode.SimpleFold(c) {
				orbit = append(orbit, c)
			}
			fw = append(fw, orbit)
		}
		up := rune(-1)
		if r, _ := utf8.DecodeRuneInString(w); unicode.IsLetter(r) && unicode.ToUpper(r) != r {
			up = unicode.ToUpper(r)
		}
		m.words = append(m.words, fw)
		m.upper = append(m.upper, up)
	}
	return m
}

// foldAt is where w ends when it starts at byte p of text, ignoring case, or -1.
func foldAt(text string, p int, w [][]rune) int {
	for _, orbit := range w {
		if p >= len(text) {
			return -1
		}
		r, n := utf8.DecodeRuneInString(text[p:])
		if !slices.Contains(orbit, r) {
			return -1
		}
		p += n
	}
	return p
}

// startsWord says whether word i of m starts a word of text: after the start or a rune
// that is not a letter or a digit, or as its upper case after a lower case letter or a
// digit (the Conn of openConn).
func (m *codeMatcher) startsWord(text string, i int) bool {
	w, up := m.words[i], m.upper[i]
	prev := rune(-1)
	for p := 0; p < len(text); {
		r, n := utf8.DecodeRuneInString(text[p:])
		if (prev < 0 || !unicode.IsLetter(prev) && !unicode.IsNumber(prev)) && foldAt(text, p, w) >= 0 {
			return true
		}
		if up >= 0 && prev >= 0 && (unicode.IsLower(prev) || unicode.IsNumber(prev)) && r == up && foldAt(text, p+n, w[1:]) >= 0 {
			return true
		}
		prev, p = r, p+n
	}
	return false
}

// rank is RankWord when every word starts a word of text, RankAny otherwise.
func (m *codeMatcher) rank(text string) int {
	for i := range m.words {
		if !m.startsWord(text, i) {
			return query.RankAny
		}
	}
	return query.RankWord
}

// hit is a line git grep found, with the ranges of the words in code points, cut to
// codeWidth code points around the first match.
func (m *codeMatcher) hit(l git.GrepLine) *sourcev1.CodeHit {
	text := strings.ToValidUTF8(l.Text, "\uFFFD")
	var ranges [][2]int
	for _, w := range m.words {
		for p := 0; p < len(text); {
			if e := foldAt(text, p, w); e >= 0 {
				ranges = append(ranges, [2]int{utf8.RuneCountInString(text[:p]), utf8.RuneCountInString(text[:e])})
				p = e
				continue
			}
			_, n := utf8.DecodeRuneInString(text[p:])
			p += n
		}
	}
	ranges = mergeRanges(ranges)
	hit := &sourcev1.CodeHit{Path: strings.ToValidUTF8(l.Path, "\uFFFD"), Line: lake.Int32(l.Line)}
	runes := []rune(text)
	lo, hi := 0, len(runes)
	if hi > codeWidth {
		first := 0
		if len(ranges) > 0 {
			first = ranges[0][0]
		}
		lo = max(0, min(first-codeWidth/4, len(runes)-codeWidth))
		hi = lo + codeWidth
		hit.Cut = true
	}
	hit.Text = string(runes[lo:hi])
	for _, r := range ranges {
		a, b := max(r[0], lo)-lo, min(r[1], hi)-lo
		if a < b {
			hit.Ranges = append(hit.Ranges, &sourcev1.TextRange{Start: lake.Int32(a), End: lake.Int32(b)})
		}
	}
	return hit
}

// mergeRanges sorts ranges and joins those that overlap or touch.
func mergeRanges(ranges [][2]int) [][2]int {
	slices.SortFunc(ranges, func(a, b [2]int) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1])) })
	var out [][2]int
	for _, r := range ranges {
		if n := len(out); n > 0 && r[0] <= out[n-1][1] {
			out[n-1][1] = max(out[n-1][1], r[1])
			continue
		}
		out = append(out, r)
	}
	return out
}
