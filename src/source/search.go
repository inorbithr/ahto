package source

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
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
	// grepBudget is how long git grep may run in one repository when the caller gives no
	// timeout: long enough that an agent or a script gets the whole answer from one call.
	// The UI's search field sends its own 150 ms, since it searches while someone types; a
	// slow grep then answers what it found and says there is more.
	grepBudget = 2 * time.Second
	// grepMaxBudget is the longest a caller may give git grep with SearchRequest.timeout;
	// a longer one is taken as this.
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

// nameOf is a name that finds exactly this repository: its display name, or its id when another
// repository is shown by the same one.
func (st *state) nameOf(r lake.RepositoryRow) string {
	if f, err := st.catalog.Find(r.DisplayName); err != nil || f.RepoID != r.RepoID {
		return r.RepoID
	}
	return r.DisplayName
}

// searchPath is the path a search is limited to ("" for none) and the kinds it answers.
func searchPath(req *sourcev1.SearchRequest, kinds []sourcev1.SearchKind) (string, []sourcev1.SearchKind, error) {
	if p := strings.Trim(req.GetPath(), "/"); p == "" || p == "." {
		return "", kinds, nil
	}
	p, err := query.CleanPath(req.GetPath())
	if err != nil {
		return "", nil, StatusOf(err)
	}
	history := func(k sourcev1.SearchKind) bool {
		return k == sourcev1.SearchKind_SEARCH_KIND_COMMIT || k == sourcev1.SearchKind_SEARCH_KIND_PERSON
	}
	if slices.ContainsFunc(req.GetKinds(), history) {
		return "", nil, status.Error(codes.InvalidArgument, "path limits files, symbols and code, so leave commits and people out of kinds or give no path")
	}
	return p, slices.DeleteFunc(slices.Clone(kinds), history), nil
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
	path, kinds, err := searchPath(req, kinds)
	if err != nil {
		return nil, err
	}
	words, readAs := query.SearchWords(req.GetText())
	tr := &callTrace{method: "Search", start: time.Now(), search: &searchTimings{Kind: map[sourcev1.SearchKind]time.Duration{}}}
	defer tr.log(s)
	once := func(turn *grepTurn) (*sourcev1.SearchResponse, error) {
		return s.searchOnce(ctx, req, tr, words, readAs, path, kinds, limit, budget, turn)
	}
	out, err := once(nil)
	if !errors.Is(err, errGrepTurn) {
		return out, err
	}
	timed := req.GetTimeout() != nil
	turn, err := s.waitGrep(ctx, timed, budget)
	if errors.Is(err, errGrepBusy) && (timed || len(kinds) > 1) { // the other kinds need no turn, and the code is partial
		turn, err = &grepTurn{done: func() {}}, nil
	}
	if err != nil {
		return nil, err
	}
	defer turn.done()
	return once(turn) // from the state of now: the index may be there by now, and is used then
}

// errGrepTurn says that a search needs git grep and has no turn for it.
var errGrepTurn = errors.New("source: the search needs a turn for git grep")

// grepTurn is one search's place among those that run git grep (Server.greps), which it holds until done. Its repositories
// take the turn one after the other until its end: what is left then is partial. With the zero until the search got no
// place, and its code is partial at once.
type grepTurn struct {
	each  time.Duration // of a caller that gave a timeout, else 0
	until time.Time
	done  func()
}

// start makes the turn of a caller that gave a timeout no longer than searchWorkers of its n repositories at once would take.
func (t *grepTurn) start(n int) {
	if t.each > 0 {
		if u := time.Now().Add(t.each * time.Duration((n+searchWorkers-1)/searchWorkers)); u.Before(t.until) {
			t.until = u
		}
	}
}

// waitGrep waits for a turn, else it answers errGrepBusy. The search holds no state and no other place meanwhile. A caller
// that gave a timeout, as the web app does while someone types, waits no longer than that. The place is free again after
// grepMaxBudget at the latest, whatever the search does until then.
func (s *Server) waitGrep(ctx context.Context, timed bool, budget time.Duration) (*grepTurn, error) {
	turn, wait := &grepTurn{}, s.placeWait
	if timed {
		turn.each, wait = budget, budget
	}
	err := takePlace(ctx, s.greps, wait)
	if errors.Is(err, errBusy) {
		err = errGrepBusy
	}
	if err != nil {
		return nil, err
	}
	free := sync.OnceFunc(func() { <-s.greps })
	turn.until = time.Now().Add(grepMaxBudget)
	end := time.AfterFunc(grepMaxBudget, free)
	turn.done = func() { end.Stop(); free() }
	return turn, nil
}

// searchOnce is Search from one state. With no turn it ends with errGrepTurn before it searches anything, when the code of
// a repository is not in an index that answers.
func (s *Server) searchOnce(ctx context.Context, req *sourcev1.SearchRequest, tr *callTrace, words []string, readAs string, path string,
	kinds []sourcev1.SearchKind, limit int, budget time.Duration, turn *grepTurn) (*sourcev1.SearchResponse, error) {
	empty := func() *sourcev1.SearchResponse {
		out := &sourcev1.SearchResponse{}
		for _, k := range kinds {
			out.Groups = append(out.Groups, &sourcev1.SearchGroup{Kind: k})
		}
		return out
	}
	t0 := time.Now()
	st, release, err := s.acquire(ctx)
	tr.acquire += time.Since(t0)
	if err != nil {
		return nil, err
	}
	defer release()
	tr.seq = st.seq
	// HEAD is the head, as no commit is: with no repo it searches every repository.
	rev := req.GetCommit()
	if rev == "HEAD" {
		rev = ""
	}
	var repos []*query.Repo
	if req.GetRepo() != "" || rev != "" {
		r, err := st.repoAt(ctx, req.GetRepo(), rev)
		if err != nil {
			return nil, err
		}
		repos = []*query.Repo{r}
		tr.repo = r.Row.RepoID
	} else {
		var cold bool
		if repos, cold = st.liveRepos(); cold && len(words) > 0 {
			// Search of every repository while some are cold answers stillReading rather than
			// a complete-looking answer from the loaded ones (PartialRepos means a budget cut
			// one short, not that it was never read), and nothing is kept (#1422).
			return nil, stillReading("the repositories")
		}
	}
	if len(words) == 0 {
		return empty(), nil
	}
	key, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return nil, StatusOf(err)
	}
	k := "Search\x00" + st.at + "\x00" + strconv.FormatBool(s.public.Load()) + "\x00" + heldHeads(repos, rev) + "\x00" + string(key)
	if v, ok := st.cache.get(k); ok {
		tr.hit = true
		return v.(*sourcev1.SearchResponse), nil
	}
	tr.search.Repos = len(repos)
	parts, err := s.searchParts(ctx, st, repos, rev, words, path, kinds, limit, budget, turn, tr.search)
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
			g.partial = append(g.partial, st.nameOf(repos[p.repo].Row))
		}
	}
	out := &sourcev1.SearchResponse{ReadAs: readAs}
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

// heldHeads names the heads that a search of repos at rev answers from in place of the newest ones
// (query.Repo.Held), "" for none. A head is held for a time, and the state it is held in can live longer.
func heldHeads(repos []*query.Repo, rev string) string {
	if rev != "" {
		return ""
	}
	var b strings.Builder
	for _, r := range repos {
		if h, ok := r.Held(); ok {
			b.WriteString(r.Row.RepoID + "@" + string(h.Commit) + " ")
		}
	}
	return b.String()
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
	code        *codeIndex    // that answers the code kind; let go of when it is read, as the cache may have dropped it
	grep        bool          // the code kind needs git grep
}

// searchParts runs every kind in every repository at once, at most searchWorkers at a
// time. In a search of all repositories one that cannot answer is left out; with one
// repository, or once ctx ends, its error is the answer. rev, when set, is the commit to
// search at instead of the head; it is given with one repository only. A repository whose
// commit does not have path is left out, and a search whose repositories all lack it is
// NotFound.
func (s *Server) searchParts(ctx context.Context, st *state, repos []*query.Repo, rev string, words []string, path string, kinds []sourcev1.SearchKind, limit int, budget time.Duration, turn *grepTurn, tm *searchTimings) ([]part, error) {
	m := newCodeMatcher(words)
	t0 := time.Now()
	parts := make([]part, 0, len(repos)*len(kinds))
	heads := make([]git.OID, len(repos))
	// atHead is false for a commit other than the head: it is read from the lake and git
	// grep, since building an index for one question's commit costs more than it saves.
	atHead := make([]bool, len(repos))
	failed := map[int]error{}
	greps := 0 // the repositories that need git grep
	// One batch for every head; a repository it leaves out is resolved by Head below,
	// which says why it fails.
	_ = st.engine.ResolveHeads(ctx, repos)
	for i, r := range repos {
		head, err := r.Head(ctx, "commit")
		if err != nil {
			failed[i] = err
			continue
		}
		heads[i], atHead[i] = head, true
		at, err := r.AnswerAt(ctx, rev)
		if err != nil {
			failed[i] = err
			continue
		}
		heads[i], atHead[i] = at, at == head
		for _, kind := range kinds {
			p := part{kind: kind, repo: i}
			if kind == sourcev1.SearchKind_SEARCH_KIND_CODE {
				if atHead[i] {
					p.code, _ = s.codeIndex(ctx, st, r, at, false) // starts it for the next call when there is none
				}
				if p.grep = !p.code.answers(words); p.grep {
					greps++
					p.code = nil // it waits for the turn of the others
				}
			}
			parts = append(parts, p)
		}
	}
	tm.Head = time.Since(t0)
	if greps > 0 && turn == nil {
		return nil, errGrepTurn
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, searchWorkers)
	run := func(p *part) {
		t := time.Now()
		defer func() { p.took = time.Since(t) }()
		p.err = s.searchPart(ctx, st, repos[p.repo], heads[p.repo], atHead[p.repo], words, path, m, limit, budget, turn, p)
	}
	if turn != nil {
		turn.start(greps)
		wg.Go(func() { // one git grep after the other, and the place is free before the other kinds are done
			defer turn.done()
			for i := range parts {
				if parts[i].grep {
					run(&parts[i])
				}
			}
		})
	}
	for i := range parts {
		if parts[i].grep {
			continue
		}
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			run(&parts[i])
		})
	}
	wg.Wait()
	for _, p := range parts {
		tm.Kind[p.kind] = max(tm.Kind[p.kind], p.took)
		if p.err != nil && failed[p.repo] == nil {
			failed[p.repo] = p.err
		}
	}
	if path != "" {
		// A repository that found nothing is asked whether it has the path at all, so an
		// answer with no line never hides a path that is not there.
		hit := make([]bool, len(repos))
		for _, p := range parts {
			hit[p.repo] = hit[p.repo] || p.total > 0 || p.more
		}
		for i, r := range repos {
			if !hit[i] && failed[i] == nil {
				if err := r.RequirePath(ctx, heads[i], path); err != nil {
					failed[i] = err
				}
			}
		}
	}
	missing := 0
	var gaps []part
	for i, err := range failed {
		if ctx.Err() != nil || len(repos) == 1 {
			if lacksMemory(err) { // a search changes nothing, so it may be asked again
				s.logger.Warn().Err(err).Str("repo", repos[i].Row.RepoID).Msg("source: a search ran out of memory")
				return nil, errQueryMemory
			}
			return nil, StatusOf(err)
		}
		var pe query.PathError
		if errors.As(err, &pe) {
			missing++
			continue
		}
		// One repository that cannot answer does not fail a search of all of them. The answer
		// names it, unless it has no commit to search, and is not kept.
		if !query.NoCommit(err) {
			for _, kind := range kinds {
				gaps = append(gaps, part{kind: kind, repo: i, short: true})
			}
		}
		s.logger.Warn().Err(err).Str("repo", repos[i].Row.RepoID).Msg("source: search skipped a repository")
	}
	if missing > 0 && missing == len(repos) {
		return nil, notFoundStatus(query.PathNotFound, fmt.Sprintf("path %q is in no repository", path), map[string]string{"path": path})
	}
	return append(slices.DeleteFunc(parts, func(p part) bool { return failed[p.repo] != nil }), gaps...), nil
}

// searchPart fills p with what p.kind finds in r at head, the default branch head when
// atHead, else the commit the search named.
func (s *Server) searchPart(ctx context.Context, st *state, r *query.Repo, head git.OID, atHead bool, words []string, path string, m *codeMatcher, limit int, budget time.Duration, turn *grepTurn, p *part) error {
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
	// The kinds but code come from the search index when it is built, else from SQL.
	var x *query.SearchIndex
	if p.kind != sourcev1.SearchKind_SEARCH_KIND_CODE && atHead {
		x, _ = s.searchIndex(ctx, st, r, head, false)
	}
	switch p.kind {
	case sourcev1.SearchKind_SEARCH_KIND_FILE:
		hits, total, err := searchOf(ctx, s, x, func(x *query.SearchIndex) ([]query.FileHit, int64) { return x.Files(words, path, limit) },
			func() ([]query.FileHit, int64, error) { return r.SearchFiles(ctx, head, words, path, limit) })
		if err != nil {
			return err
		}
		p.total = total
		for i, h := range hits {
			add(h.Rank, int64(i), &sourcev1.SearchHit{Hit: &sourcev1.SearchHit_File{File: &sourcev1.FileHit{
				Path: h.Path, Language: deref(h.Language)}}})
		}
	case sourcev1.SearchKind_SEARCH_KIND_SYMBOL:
		hits, total, err := searchOf(ctx, s, x, func(x *query.SearchIndex) ([]query.SymbolHit, int64) { return x.Symbols(words, path, limit) },
			func() ([]query.SymbolHit, int64, error) { return r.SearchSymbols(ctx, head, words, path, limit) })
		if err != nil {
			return err
		}
		p.total = total
		lines := s.declLines(ctx, st, r, head, atHead, hits)
		for i, h := range hits {
			add(h.Rank, int64(i), &sourcev1.SearchHit{Hit: &sourcev1.SearchHit_Symbol{Symbol: &sourcev1.SymbolHit{
				Name: h.Name, Kind: h.Kind, Container: deref(h.Container), Path: h.Path, StartLine: lake.Int32(int(h.StartLine)),
				Signature: deref(h.Signature), Line: lines[i]}}})
		}
	case sourcev1.SearchKind_SEARCH_KIND_COMMIT:
		hits, total, err := searchOf(ctx, s, x, func(x *query.SearchIndex) ([]query.CommitHit, int64) { return x.Commits(words, limit) },
			func() ([]query.CommitHit, int64, error) { return r.SearchCommits(ctx, head, words, limit) })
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
		hits, total, err := s.searchPeople(ctx, r, x, head, words, limit)
		if err != nil {
			return err
		}
		p.total = total
		for i, h := range hits {
			add(h.Rank, int64(i), &sourcev1.SearchHit{Hit: &sourcev1.SearchHit_Person{Person: &sourcev1.PersonHit{
				Name: hidden(h.Name, hide), Commits: h.Commits, LastTime: unixTime(h.LastTS), Profile: profileOf(h.Name, h.Noreply, h.Account)}}})
		}
	case sourcev1.SearchKind_SEARCH_KIND_CODE:
		lines, more, short, err := s.grep(ctx, st, r, head, p, words, path, budget, turn)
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

// searchOf is what the search index finds when it is built, else what the SQL finds, in a turn
// as every other heavy query.
func searchOf[T any](ctx context.Context, s *Server, x *query.SearchIndex, fromIndex func(*query.SearchIndex) ([]T, int64), fromSQL func() ([]T, int64, error)) (hits []T, total int64, err error) {
	if x != nil {
		hits, total = fromIndex(x)
		return hits, total, nil
	}
	err = s.turns.run(ctx, func() (err error) {
		hits, total, err = fromSQL()
		return err
	})
	return hits, total, err
}

// searchPeople is searchOf for the person kind, whose accounts are read when asked: the
// logins change without a new snapshot.
func (s *Server) searchPeople(ctx context.Context, r *query.Repo, x *query.SearchIndex, head git.OID, words []string, limit int) ([]query.PersonHit, int64, error) {
	if x == nil {
		return searchOf(ctx, s, nil, nil, func() ([]query.PersonHit, int64, error) { return r.SearchPeople(ctx, head, words, limit) })
	}
	lg, err := r.Logins(ctx)
	if err != nil {
		return nil, 0, err
	}
	hits, total := x.People(words, limit, lg)
	return hits, total, nil
}

// grep finds the lines of r at commit head, at or under path, that hold every word: from the code index of p (codeindex.go)
// when that answers, else by git grep on r's mirror within budget, in the search's turn.
// more says there are more lines than it returned; short says that is because the budget
// ran out.
func (s *Server) grep(ctx context.Context, st *state, r *query.Repo, head git.OID, p *part, words []string, path string, budget time.Duration, turn *grepTurn) (lines []git.GrepLine, more, short bool, err error) {
	if !p.grep {
		x := p.code
		p.code = nil
		lines, more, _ = x.grep(ctx, words, path, grepLines)
		if ctx.Err() != nil {
			return nil, false, false, ctx.Err()
		}
		return lines, more, false, nil
	}
	if budget = min(budget, time.Until(turn.until)); budget <= 0 {
		return nil, true, true, nil
	}
	dir, err := st.engine.MirrorDir(r.Row.RepoID)
	if err != nil {
		return nil, false, false, err
	}
	gctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	lines, full, err := s.runner.Grep(gctx, dir, head, words, path, grepLines)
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

// budgetArg is how long git grep may run per repository: grepBudget when d is unset, and
// a timeout over grepMaxBudget is grepMaxBudget (coerced like a page size, AIP-158).
func budgetArg(d *durationpb.Duration) (time.Duration, error) {
	if d == nil {
		return grepBudget, nil
	}
	if err := d.CheckValid(); err != nil {
		return 0, status.Errorf(codes.InvalidArgument, "timeout: %v", err)
	}
	t := d.AsDuration()
	if t <= 0 {
		return 0, status.Errorf(codes.InvalidArgument, "timeout %s is not more than 0", t)
	}
	return min(t, grepMaxBudget), nil
}

// codeMatcher finds the words of a search in the lines git grep found (query.Matcher).
type codeMatcher struct{ *query.Matcher }

func newCodeMatcher(words []string) *codeMatcher { return &codeMatcher{query.NewMatcher(words)} }

// rank is RankWord when every word starts a word of text, RankAny otherwise.
func (m *codeMatcher) rank(text string) int {
	if m.StartsAll(text) {
		return query.RankWord
	}
	return query.RankAny
}

// hit is a line git grep found, with the ranges of the words in code points, cut to
// codeWidth code points around the first match.
func (m *codeMatcher) hit(l git.GrepLine) *sourcev1.CodeHit {
	text := strings.ToValidUTF8(l.Text, "\uFFFD")
	var ranges [][2]int
	first := -1 // byte offset of the first match
	for _, w := range m.Words {
		at, points := 0, 0 // the code points before byte at: counted on from match to match, never from the start again
		upTo := func(i int) int {
			points += utf8.RuneCountInString(text[at:i])
			at = i
			return points
		}
		for p := 0; p < len(text); {
			if e := query.FoldAt(text, p, w); e >= 0 {
				if first < 0 || p < first {
					first = p
				}
				ranges = append(ranges, [2]int{upTo(p), upTo(e)})
				p = e
				continue
			}
			_, n := utf8.DecodeRuneInString(text[p:])
			p += n
		}
	}
	ranges = mergeRanges(ranges)
	hit := &sourcev1.CodeHit{Path: strings.ToValidUTF8(l.Path, "\uFFFD"), Line: lake.Int32(l.Line)}
	hit.Comment = first >= 0 && inComment(l.Path, text, first)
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

// lineComments is the line-comment marker of a file extension. Rust's `#[...]` attribute
// is not one, so "#" is listed only for the languages where it starts a comment.
var lineComments = map[string]string{
	".rs": "//", ".go": "//", ".c": "//", ".h": "//", ".cc": "//", ".cpp": "//", ".cxx": "//", ".hh": "//", ".hpp": "//",
	".java": "//", ".js": "//", ".mjs": "//", ".cjs": "//", ".jsx": "//", ".ts": "//", ".tsx": "//", ".mts": "//", ".cts": "//",
	".swift": "//", ".dart": "//", ".kt": "//", ".kts": "//", ".php": "//", ".sol": "//",
	".py": "#", ".pyi": "#", ".rb": "#", ".sh": "#", ".bash": "#", ".zsh": "#", ".yaml": "#", ".yml": "#", ".toml": "#",
	".sql": "--", ".lua": "--", ".hs": "--",
}

// blockComments are the extensions whose block comments start with /* and continue with *.
var blockComments = map[string]bool{
	".rs": true, ".go": true, ".c": true, ".h": true, ".cc": true, ".cpp": true, ".cxx": true, ".hh": true, ".hpp": true,
	".java": true, ".js": true, ".mjs": true, ".cjs": true, ".jsx": true, ".ts": true, ".tsx": true, ".mts": true, ".cts": true,
	".swift": true, ".dart": true, ".kt": true, ".kts": true, ".php": true, ".sol": true,
}

// inComment is whether the match at byte offset at of line sits in a comment: after the
// file's line-comment marker, or on a line that starts with /* or * (C-like languages).
// It reads the one line and the file extension, not a parse, so a marker inside a string
// literal before the match counts as a comment, and a block comment line without a
// leading * does not.
func inComment(file, line string, at int) bool {
	ext := strings.ToLower(path.Ext(file))
	if m, ok := lineComments[ext]; ok {
		if i := strings.Index(line, m); i >= 0 && i < at {
			return true
		}
	}
	if blockComments[ext] {
		t := strings.TrimSpace(line)
		// A lone * or "* ..." continues a block comment; "*p = x" is a dereference.
		return strings.HasPrefix(t, "/*") || t == "*" || strings.HasPrefix(t, "* ") || strings.HasPrefix(t, "*/")
	}
	return false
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

// maxDeclLine bounds the declaration line a symbol hit carries, in bytes.
const maxDeclLine = 200

// declLines is the line each hit is declared on, as written: with it the model need not
// read the file to see the declaration (the History bench, 2026-12-05). A blob that cannot
// be read leaves its hits' lines empty.
func (s *Server) declLines(ctx context.Context, st *state, r *query.Repo, head git.OID, atHead bool, hits []query.SymbolHit) []string {
	out := make([]string, len(hits))
	text := s.blobTexts(ctx, st, r, head, atHead)
	for i, h := range hits {
		if h.StartLine >= 1 {
			out[i] = lineOf(text(h.Path, h.Blob), int(h.StartLine))
		}
	}
	return out
}

// lineOf is line n of data, from 1, trimmed and cut to maxDeclLine bytes on a rune
// boundary; empty past the end or when the line is not UTF-8.
func lineOf(data []byte, n int) string {
	for ; n > 1; n-- {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return ""
		}
		data = data[i+1:]
	}
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		data = data[:i]
	}
	line := strings.TrimSpace(string(data))
	if !utf8.ValidString(line) {
		return ""
	}
	if len(line) > maxDeclLine {
		cut := maxDeclLine
		for cut > 0 && !utf8.RuneStart(line[cut]) {
			cut--
		}
		line = line[:cut]
	}
	return line
}
