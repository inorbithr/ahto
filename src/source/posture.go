package source

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/git"
	lrucache "github.com/inorbithr/ahto/src/internal/lru"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// analysis is query.Analysis with the repository's name. A commit's files never change,
// so it is kept in the state's cache, which a new lake manifest (a crawl or an advisory
// sync) replaces.
type analysis struct {
	*query.Analysis
	repo string
}

// cacheSize estimates the memory of an analysis for the kept cache: its manifests,
// packages, findings and the paths they name, each with a rough fixed cost.
func (a *analysis) cacheSize() int64 {
	if a.Analysis == nil {
		return unknownSize
	}
	n := int64(256 + len(a.repo) + 96*len(a.Manifests))
	for _, p := range a.Packages {
		n += 128 + int64(len(p.Name)+len(p.Version))
		for _, path := range p.Paths {
			n += int64(len(path)) + 16
		}
	}
	n += findingsSize(a.Findings)
	if a.Code != nil {
		n += findingsSize(a.Code.Findings)
	}
	return n
}

// findingsSize estimates the memory of fs, for the kept cache.
func findingsSize(fs []query.Finding) int64 {
	var n int64
	for _, f := range fs {
		n += 600 + int64(len(f.Package))
		for _, path := range f.Paths {
			n += int64(len(path)) + 16
		}
	}
	return n
}

// analyse is the analysis of repo at rev (a full id, a ref, or empty for the default
// branch head), read once per commit and lake manifest and shared by the calls that ask
// at the same time (flight.go). seq is that manifest.
func (x *Security) analyse(ctx context.Context, repo, rev string) (*analysis, int64, error) {
	a, seq, _, err := x.analyseFeeds(ctx, repo, rev, false, false)
	return a, seq, err
}

// analyseFeeds is analyse that, when wantFeeds is set, also reads the feed state from the
// same held lake state, so a posture answer takes the lake once and its grade and feeds
// come from one snapshot. warmUp: see Server.place.
func (x *Security) analyseFeeds(ctx context.Context, repo, rev string, wantFeeds, warmUp bool) (*analysis, int64, feedInfo, error) {
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return nil, 0, feedInfo{}, err
	}
	defer release()
	var fi feedInfo
	if wantFeeds {
		if fi, err = x.feedState(ctx, st, x.s.now()); err != nil {
			return nil, 0, fi, err
		}
	}
	r, err := st.repo(repo)
	if err != nil {
		return nil, 0, fi, err
	}
	commit, err := r.At(ctx, rev, "commit")
	if err != nil {
		return nil, 0, fi, StatusOf(err)
	}
	key := "security.analysis\x00" + r.Row.RepoID + "\x00" + string(commit) + "\x00" + st.feeds
	if v, ok := x.s.kept.get(key); ok {
		return v.(*analysis), st.seq, fi, nil
	}
	st.users.Add(1)
	f, started := x.s.do(fmt.Sprint(key, "\x00", st.seq), func(ctx context.Context, _ *flight) (any, error) {
		defer st.users.Done()
		done, err := x.s.place(ctx, x.s.manifests, warmUp)
		if err != nil {
			return nil, err
		}
		defer done()
		qa, err := r.Analyse(ctx, commit, func(oid git.OID, most int64) ([]byte, error) { return x.s.blobUpTo(ctx, repo, oid, most) })
		if err != nil {
			return nil, StatusOf(err)
		}
		return &analysis{Analysis: qa, repo: r.Row.DisplayName}, nil
	}, func(v any) { x.s.kept.add(key, v) })
	if !started {
		st.users.Done()
	}
	v, err := f.wait(ctx, r.Row.DisplayName+" at "+string(commit)[:12], nil)
	if warmUp && !started && errors.Is(err, errReadBusy) { // it had joined a caller's that got no place
		return x.analyseFeeds(ctx, repo, rev, wantFeeds, warmUp)
	}
	if err != nil {
		return nil, 0, fi, err
	}
	return v.(*analysis), st.seq, fi, nil
}

// keptCode keeps the files of the last code scan of each repository's head, so a new head scans only
// the files that are new in it. Each scan read and scanned every file: 3 to 14 s on three
// processors for the larger repositories of a working gateway, 30 times in 4.6 hours (2026-12-30). A
// repository with more than all of the bytes is not kept and is scanned whole, as before.
var keptCode = lrucache.NewWith(lrucache.Options[*query.CodeFiles]{Entries: 1024, Bytes: query.MaxCodeFilesBytes, MaxValue: query.MaxCodeFilesBytes, Size: (*query.CodeFiles).Size})

// codeScan is the code scan of repo at commit (query.Repo.ScanCode). It is kept across
// manifests, since a commit's files never change, and shared by the calls that ask at the
// same time. emit, when not nil, gets each finding as it is found, those found before the
// call first. cachedOnly returns the kept scan, nil when there is none, and scans nothing. warmUp: see Server.place.
func (x *Security) codeScan(ctx context.Context, repo string, commit git.OID, cachedOnly, warmUp bool, emit func(query.Finding) error) (*query.CodeScan, error) {
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	r, err := st.repo(repo)
	if err != nil {
		return nil, err
	}
	key := "security.code\x00" + r.Row.RepoID + "\x00" + string(commit)
	v, ok := x.s.kept.get(key)
	if !ok {
		v, ok = x.s.bigScan.get(key)
	}
	if ok {
		cs := v.(*query.CodeScan)
		for _, f := range cs.Findings {
			if emit == nil {
				break
			}
			if err := emit(f); err != nil {
				return nil, err
			}
		}
		return cs, nil
	}
	if cachedOnly {
		return nil, nil
	}
	st.users.Add(1)
	f, started := x.s.do(key, func(ctx context.Context, f *flight) (any, error) {
		defer st.users.Done()
		done, err := x.s.place(ctx, x.s.codeScans, warmUp)
		if err != nil {
			return nil, err
		}
		defer done()
		old, _ := keptCode.Get(r.Row.RepoID)
		cs, files, err := r.ScanCodeFrom(ctx, commit, old, func(oid git.OID) ([]byte, error) { return x.s.blob(ctx, repo, oid) },
			func(q query.Finding) error { return f.emit(q) })
		if err != nil {
			return nil, StatusOf(err)
		}
		// Only the head's files are kept: the next head is close to it, an old commit someone opens is not.
		if head, err := r.Head(ctx, "commit"); files != nil && err == nil && head == commit {
			keptCode.Add(r.Row.RepoID, files)
		}
		return cs, nil
	}, func(v any) {
		x.s.kept.add(key, v)
		if _, ok := x.s.kept.get(key); !ok {
			x.s.bigScan.add(key, v)
		}
	})
	if !started {
		st.users.Done()
	}
	var follow func(any) error
	if emit != nil {
		follow = func(v any) error { return emit(v.(query.Finding)) }
	}
	v, err = f.wait(ctx, r.Row.DisplayName+" at "+string(commit)[:12], follow)
	if warmUp && !started && errors.Is(err, errReadBusy) {
		return x.codeScan(ctx, repo, commit, cachedOnly, warmUp, emit)
	}
	if err != nil {
		return nil, err
	}
	return v.(*query.CodeScan), nil
}

// warmPage reads what else the page of the repository id opens with: its root folder and the stats of
// its files. A snapshot is read once.
func (s *Server) warmPage(st *state, id string) {
	r, ok := st.repos[id]
	if !ok || st.warmOf(id, "") != nil {
		return
	}
	done := "page\x00" + id + "\x00" + r.Version()
	if _, ok := s.kept.get(done); ok {
		return
	}
	_, err := s.tree(s.ctx, st, r, &sourcev1.GetTreeRequest{Repo: id})
	if err == nil {
		err = s.warmStats(s.ctx, r)
	}
	if err != nil {
		s.logger.Warn().Err(err).Str("repo", r.Row.DisplayName).Msg("source: page warm-up")
		return
	}
	s.kept.add(done, true)
}

// warm reads the stats of every repository (the Repositories board) and its page (warmPage), then the security
// analysis and the code scan of every repository's head, on a new manifest, one repository
// at a time, so the first visitor finds them done. A repository whose snapshot an earlier
// manifest already warmed is skipped: a scheduled sync that finds nothing new still
// publishes a manifest, and all three answers live in Server.kept. It stops when a newer
// manifest replaces st; that one warms itself. The first state of a start waits until its heads are
// in: before that a page and a security analysis answer stillReading, and nothing here asks again. The security
// work waits for the uses index of st (waitSymbols).
func (s *Server) warm(st *state) {
	if st.cold.Load() {
		select {
		case <-s.warmed:
		case <-st.gone:
			return
		case <-s.ctx.Done():
			return
		}
	}
	// Every repository's head first, in two queries for all of them: a read or a search
	// with no repository then starts from resolved heads (#644).
	if s.hold(st) {
		if err := st.engine.ResolveHeads(s.ctx, st.reposOf()); err != nil {
			s.logger.Warn().Err(err).Int64("manifest_seq", st.seq).Msg("source: heads not warmed")
		}
		st.users.Done()
	}
	for _, row := range st.live {
		select {
		case <-st.gone:
			return
		case <-s.ctx.Done():
			return
		default:
		}
		// warm runs beside the calls, not in one: it must hold st, or a newer manifest
		// retires st and closes its engine in the middle of the read.
		if !s.hold(st) {
			return
		}
		s.repoStats(s.ctx, st, row.RepoID)
		s.warmPage(st, row.RepoID)
		st.users.Done()
	}
	// The uses index first: until it is there every question about a symbol reads whole tables. It is built in one
	// go, and both want the heavy slot, which the first repository's scan mostly took before it (2026-12-30:
	// the index was there 2 s later in 25 of 27 starts). Only in the first seconds of a server. st is not held
	// meanwhile, so a newer manifest can replace it.
	if !s.waitSymbols(st) {
		return
	}
	x := &Security{s: s}
	for _, row := range st.live {
		select {
		case <-st.gone:
			return
		case <-s.ctx.Done():
			return
		default:
		}
		r, ok := st.repos[row.RepoID]
		if !ok {
			continue
		}
		done := "warm\x00" + row.RepoID + "\x00" + r.Version() + "\x00" + st.feeds
		if _, ok := s.kept.get(done); ok {
			continue
		}
		// One repository at a time across every warm, and never beside an index build: the
		// scan of a large repository and an index build each hold their working set.
		var start time.Time
		var err error
		if s.withHeavy(s.ctx, func() error {
			start = time.Now()
			a, _, _, aerr := x.analyseFeeds(s.ctx, row.RepoID, "", false, true)
			if aerr == nil {
				_, aerr = x.codeScan(s.ctx, row.RepoID, a.Commit, false, true, nil)
			}
			if aerr == nil {
				_, aerr = x.upkeep(s.ctx, row.RepoID, a.Commit) // the posture's maintenance and ownership checks
			}
			err = aerr
			return nil
		}) != nil {
			return
		}
		if err == nil {
			s.kept.add(done, true)
		}
		ev := s.logger.Info()
		if err != nil {
			ev = s.logger.Warn().Err(err)
		}
		ev.Str("repo", row.DisplayName).Int64("manifest_seq", st.seq).Dur("took", time.Since(start)).Msg("source: security warmed")
	}
	// The search indexes last, one at a time: a search finds its indexes ready instead
	// of running git grep and SQL while the first ones build (ADR 0045).
	for _, row := range st.live {
		select {
		case <-st.gone:
			return
		case <-s.ctx.Done():
			return
		default:
		}
		r, ok := st.repos[row.RepoID]
		if !ok || s.codeIndexes == nil {
			continue
		}
		if !s.hold(st) {
			return
		}
		head, err := r.Head(s.ctx, "commit")
		if err == nil {
			_, err = s.codeIndex(s.ctx, st, r, head, true)
		}
		if err == nil {
			_, err = s.searchIndex(s.ctx, st, r, head, true)
		}
		st.users.Done()
		if s.ctx.Err() == nil {
			// The builds recorded their own failure (and spill cap hit): this only repeats it.
			s.builds.RecordRepeat("warm_search_indexes", row.DisplayName, err)
		}
		if err != nil {
			s.logger.Warn().Err(err).Str("repo", row.DisplayName).Msg("source: search indexes not warmed")
		}
	}
}

// feedsOf names the advisory, KEV and EPSS files of the manifests, the tables a security
// analysis matches dependencies against: a hash of their paths, which change with every
// write.
func feedsOf(ms ...lake.Manifest) string {
	return filesOf(func(t string) bool { return strings.HasPrefix(t, "advisor") || t == "kev" || t == "epss" }, ms...)
}

// loginsOf names the author_logins files of the manifests: the GitHub accounts a file's
// owners and last change show, which a sync adds without a new snapshot (ResolveLogins).
func loginsOf(ms ...lake.Manifest) string {
	return filesOf(func(t string) bool { return t == lake.TableAuthorLogins }, ms...)
}

// filesOf is a hash of the paths of the files of the manifests' tables that keep selects. A
// lake file is never rewritten, so the answers that read those tables change when it does.
func filesOf(keep func(table string) bool, ms ...lake.Manifest) string {
	h := sha256.New()
	for _, m := range ms {
		var names []string
		for t := range m.Tables {
			if keep(t) {
				names = append(names, t)
			}
		}
		slices.Sort(names)
		for _, t := range names {
			h.Write([]byte(t + "\x00"))
			for _, f := range m.Tables[t] {
				h.Write([]byte(f.Path + "\x00"))
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// codeMsg is what a code scan read, nil when none ran.
func codeMsg(cs *query.CodeScan) *securityv1.CodeScan {
	if cs == nil {
		return nil
	}
	out := &securityv1.CodeScan{Files: int64(cs.Files), Skipped: int64(cs.Skipped), Bytes: cs.Bytes, Truncated: cs.Truncated}
	for _, c := range cs.Counted {
		out.Counted = append(out.Counted, &securityv1.CodeCount{RuleId: c.RuleID, Title: c.Title, Cwe: c.CWE,
			Count: int64(c.Count), Documented: int64(c.Documented), InTests: int64(c.InTests)})
	}
	return out
}

// StreamFindings sends the findings ListFindings lists, as they are found: the advisory
// findings first, then each code finding while the files are scanned (or at once from the
// cache), then a last message with the commit and what the scan read.
func (x *Security) StreamFindings(req *securityv1.StreamFindingsRequest, stream grpc.ServerStreamingServer[securityv1.StreamFindingsResponse]) error {
	ctx := stream.Context()
	ff, err := findingFilter(&securityv1.ListFindingsRequest{SeverityMin: req.GetSeverityMin(), KevOnly: req.GetKevOnly(),
		FixableOnly: req.GetFixableOnly(), DirectOnly: req.GetDirectOnly(), Query: req.GetQuery(), Kinds: req.GetKinds(),
		Ecosystem: req.GetEcosystem()})
	if err != nil {
		return err
	}
	a, _, err := x.analyse(ctx, req.GetRepo(), req.GetCommit())
	if err != nil {
		return err
	}
	var sent int64
	send := func(f *query.Finding, phase string) error {
		if !ff.Keep(f) || !ff.KeepKind(f) || (req.GetEcosystem() != "" && !strings.EqualFold(req.GetEcosystem(), f.Ecosystem)) {
			return nil
		}
		sent++
		return stream.Send(&securityv1.StreamFindingsResponse{Finding: findingMsg(f), Phase: phase, Sent: sent})
	}
	for i := range a.Findings {
		if err := send(&a.Findings[i], "advisories"); err != nil {
			return err
		}
	}
	last := &securityv1.StreamFindingsResponse{Phase: "done", Repo: a.repo, Commit: string(a.Commit)}
	if query.WantsCode(ff.Kinds) {
		cs, err := x.codeScan(ctx, req.GetRepo(), a.Commit, false, false, func(f query.Finding) error { return send(&f, "code") })
		if err != nil {
			return err
		}
		last.Code = codeMsg(cs)
	}
	last.Sent = sent
	return stream.Send(last)
}

// grades maps query.Analysis.Grade to the enum.
var grades = map[string]securityv1.Grade{"A": securityv1.Grade_GRADE_A, "B": securityv1.Grade_GRADE_B,
	"C": securityv1.Grade_GRADE_C, "D": securityv1.Grade_GRADE_D, "E": securityv1.Grade_GRADE_E, "F": securityv1.Grade_GRADE_F}

var postureStatus = map[query.PostureStatus]securityv1.PostureStatus{
	query.StatusLooksSafe:      securityv1.PostureStatus_POSTURE_STATUS_LOOKS_SAFE,
	query.StatusNeedsAttention: securityv1.PostureStatus_POSTURE_STATUS_NEEDS_ATTENTION,
	query.StatusNotChecked:     securityv1.PostureStatus_POSTURE_STATUS_NOT_CHECKED,
}

var checkLevels = map[query.CheckLevel]securityv1.CheckLevel{
	query.LevelRisk:      securityv1.CheckLevel_CHECK_LEVEL_RISK,
	query.LevelWatch:     securityv1.CheckLevel_CHECK_LEVEL_WATCH,
	query.LevelGood:      securityv1.CheckLevel_CHECK_LEVEL_GOOD,
	query.LevelUnchecked: securityv1.CheckLevel_CHECK_LEVEL_UNCHECKED,
}

func checkMsgs(cs []query.PostureCheck) []*securityv1.PostureCheck {
	out := make([]*securityv1.PostureCheck, 0, len(cs))
	for _, c := range cs {
		out = append(out, &securityv1.PostureCheck{Key: c.Key, Name: c.Name, Level: checkLevels[c.Level], Answer: c.Answer, Why: c.Why})
	}
	return out
}

// upkeepEntry is the kept author facts of a repository at a commit (every author with the
// first and last change and the commit count, no time window), with their weight for the
// kept cache. The upkeep itself depends on the time, so it is made from these at each answer.
type upkeepEntry struct{ authors []query.Owner }

// cacheSize weighs the authors: a fixed part and each one's name and email.
func (e *upkeepEntry) cacheSize() int64 {
	n := int64(128)
	for _, o := range e.authors {
		n += 96
		if o.Name != nil {
			n += int64(len(*o.Name))
		}
		if o.Email != nil {
			n += int64(len(*o.Email))
		}
	}
	return n
}

// upkeep is the upkeep of the whole repository at commit as of now (Server.now), for the
// maintenance and ownership checks (query.UpkeepOf over the repository's authors, as
// GetUpkeep reads it); nil when it cannot be read (the checks then say so, "Could not ask"),
// so a posture never fails over it, and the reason is logged. Months idle and the 12-month
// active window move with the clock, so only the author facts are kept (upkeepAuthors) and
// UpkeepOf runs at each answer.
func (x *Security) upkeep(ctx context.Context, repo string, commit git.OID) (*query.Upkeep, error) {
	e, err := x.upkeepAuthors(ctx, repo, commit)
	if err != nil || e == nil {
		return nil, err
	}
	u := query.UpkeepOf(e.authors, x.s.now().UTC())
	return &u, nil
}

// upkeepAuthors reads the authors of the whole repository at commit once per snapshot and
// commit, with no hour in the key: a new crawl moves the snapshot and a new commit moves the
// commit, so the request path does not walk the history again each hour. The read is shared
// by callers that ask at once (Server.do), and the answer lives in s.kept like the analysis
// and the code scan, bounded by its entries and bytes (keptEntries, answer_memory;
// upkeepEntry weighs it). The warm-up reads it with them. nil, nil when it cannot be read;
// the error is logged.
func (x *Security) upkeepAuthors(ctx context.Context, repo string, commit git.OID) (*upkeepEntry, error) {
	st, release, err := x.s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	r, err := st.repo(repo)
	if err != nil {
		x.s.logger.Warn().Err(err).Str("repo", repo).Str("commit", string(commit)).Msg("source: upkeep not read, repository not found in the state")
		return nil, nil
	}
	key := strings.Join([]string{"security.upkeep", st.lakeID, r.Row.RepoID, r.Version(), string(commit)}, "\x00")
	if v, ok := x.s.kept.get(key); ok {
		return v.(*upkeepEntry), nil
	}
	st.users.Add(1)
	f, started := x.s.do(key, func(ctx context.Context, _ *flight) (any, error) {
		defer st.users.Done()
		authors, err := r.AuthorsIn(ctx, commit, "", query.Range{})
		if err != nil {
			return nil, err
		}
		return &upkeepEntry{authors: authors}, nil
	}, func(v any) { x.s.kept.add(key, v) })
	if !started {
		st.users.Done()
	}
	v, err := f.wait(ctx, r.Row.DisplayName+" upkeep at "+string(commit)[:12], nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		x.s.logger.Warn().Err(err).Str("repo", r.Row.DisplayName).Str("commit", string(commit)).Msg("source: upkeep not read, posture checks maintenance and ownership as unknown")
		return nil, nil
	}
	return v.(*upkeepEntry), nil
}

// feedInfo is the state of the advisory feeds and when the latest was checked (nil never).
type feedInfo struct {
	state securityv1.FeedState
	at    *timestamppb.Timestamp
	g     query.FeedState // the same state for query.FeedGrade
	t     time.Time
	// failed names the feeds whose last sync failed; n counts the feeds.
	failed []string
	n      int
}

// feedState reads the advisory_sources rows GetSources lists from the held state st and says
// whether any feed has synced, when the latest was checked, and whether that is older than
// lake.security.feed_max_age at now (stale; 0 turns the check off).
func (x *Security) feedState(ctx context.Context, st *state, now time.Time) (feedInfo, error) {
	rows, err := st.engine.AdvisorySources(ctx)
	if err != nil {
		return feedInfo{}, StatusOf(err)
	}
	state, at := query.FeedStateOf(rows, x.s.settings.Security.FeedMaxAge, now)
	fi := feedInfo{g: state, t: at, failed: query.FailedFeeds(rows), n: len(rows)}
	switch state {
	case query.FeedNeverSynced:
		fi.state = securityv1.FeedState_FEED_STATE_NEVER_SYNCED
	case query.FeedStale:
		fi.state, fi.at = securityv1.FeedState_FEED_STATE_STALE, timestamppb.New(at)
	default:
		fi.state, fi.at = securityv1.FeedState_FEED_STATE_SYNCED, timestamppb.New(at)
	}
	return fi, nil
}

// GetPosture is a repository's safety level at a commit.
func (x *Security) GetPosture(ctx context.Context, req *securityv1.GetPostureRequest) (*securityv1.GetPostureResponse, error) {
	a, seq, fi, err := x.analyseFeeds(ctx, req.GetRepo(), req.GetCommit(), true, false)
	if err != nil {
		return nil, err
	}
	cs, err := x.codeScan(ctx, req.GetRepo(), a.Commit, false, false, nil)
	if err != nil {
		return nil, err
	}
	a = &analysis{Analysis: a.WithCode(cs), repo: a.repo}
	out := &securityv1.GetPostureResponse{Code: codeMsg(cs), Repo: a.repo, Commit: string(a.Commit), Findings: int64(len(a.Findings)),
		ManifestsTruncated: a.Truncated, ManifestSeq: seq}
	out.Feeds, out.FeedsSynced = fi.state, fi.at
	up, err := x.upkeep(ctx, req.GetRepo(), a.Commit)
	if err != nil {
		return nil, err
	}
	pst := query.PostureOf(a.Analysis, query.PostureFacts{Feeds: fi.g, FeedsAt: fi.t, FailedFeeds: fi.failed, FeedCount: fi.n,
		Upkeep: up, Now: x.s.now()})
	out.Grade, out.GradeReason = grades[pst.Grade], pst.Reason // "unknown" is not in grades: unspecified
	out.Status, out.StatusCheck, out.Checks = postureStatus[pst.Status], pst.Driver, checkMsgs(pst.Checks)
	// Warnings stand without a VEX file too: the cargo ignore lists name theirs here.
	if a.VEX.Source != "" || len(a.VEX.Warnings) > 0 {
		out.Vex = &securityv1.VexSummary{Source: a.VEX.Source, Error: a.VEX.Error, Warnings: a.VEX.Warnings}
	}
	for _, m := range a.Manifests {
		out.Manifests = append(out.Manifests, &securityv1.Manifest{Path: m.Path, Ecosystem: m.Ecosystem,
			Dependencies: int64(m.Dependencies), Error: m.Error})
	}
	bySev, byKind, byAside, byGraded := map[string]int64{}, map[string]int64{}, map[string]int64{}, map[string]int64{}
	graded := query.FindingFilter{Kinds: query.GradedKinds} // ListFindings' kind rule, so the two agree
	for r, n := range query.AsideByReason(a.Findings) {     // the CLI's posture counts with the same helper
		byAside[r] = int64(n)
		out.Aside += int64(n)
	}
	ids := map[string]bool{}
	var oldest *int64
	devSev := query.DevelopmentBySeverity(a.Findings) // shared with the CLI, like AsideByReason
	byDev := map[string]int64{}
	for sev, n := range devSev {
		byDev[sev] = int64(n)
		out.Development += int64(n)
	}
	out.DevelopmentBySeverity = severityFacets(byDev)
	for _, f := range a.Findings {
		if f.Aside != "" {
			out.Findings-- // set aside: not an issue, not in the counts, listed on request
			continue
		}
		// The VEX summary counts a development finding too: the record did apply.
		if v := f.VEX; v != nil && out.Vex != nil {
			switch {
			case v.Lapsed:
				out.Vex.Lapsed++
			case v.Status == query.VEXAccepted:
				out.Vex.Accepted++
			default:
				out.Vex.NotAffected++
			}
		}
		if f.Development {
			out.Findings-- // counted apart, in development
			continue
		}
		bySev[f.Severity]++
		byKind[f.Kind]++
		if graded.KeepKind(&f) {
			out.GradedFindings++
			byGraded[f.Severity]++
			if f.Fixable() {
				out.GradedFixable++
			}
		}
		if f.ID != "" {
			ids[f.ID] = true
		}
		if f.KEV {
			out.Kev++
		}
		if f.Fixable() {
			out.Fixable++
		}
		if p := f.PublishedTS; p != nil && (oldest == nil || *p < *oldest) {
			oldest = p
		}
	}
	out.BySeverity, out.ByKind, out.AsideByReason = severityFacets(bySev), kindFacets(byKind), countFacets(byAside)
	out.GradedBySeverity = severityFacets(byGraded)
	out.Advisories = int64(len(ids))
	out.OldestOpenPublished = microsOpt(oldest)
	dc := &securityv1.DependencyCounts{Total: int64(len(a.Packages))}
	byEco := map[string]int64{}
	for _, p := range a.Packages {
		if p.Direct {
			dc.Direct++
		}
		byEco[p.Ecosystem]++
	}
	dc.ByEcosystem = countFacets(byEco)
	out.Dependencies = dc
	for _, e := range a.Exposure {
		out.Exposure = append(out.Exposure, &securityv1.Exposure{Ecosystem: e.Ecosystem, Packages: e.Packages,
			Advisories: e.Advisories, BySeverity: facets(e.Severities), Kev: e.KEV})
	}
	return out, nil
}

// ListDependencies lists the packages a repository pins at a commit.
func (x *Security) ListDependencies(ctx context.Context, req *securityv1.ListDependenciesRequest) (*securityv1.ListDependenciesResponse, error) {
	size, offset, err := paging.Args(req, 200, 1000)
	if err != nil {
		return nil, err
	}
	if err := query.CheckEcosystem(req.GetEcosystem()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	a, _, err := x.analyse(ctx, req.GetRepo(), req.GetCommit())
	if err != nil {
		return nil, err
	}
	words := strings.Fields(req.GetQuery())
	out := &securityv1.ListDependenciesResponse{Repo: a.repo, Commit: string(a.Commit)}
	byEco := map[string]int64{}
	var match []*query.Package
	for _, p := range a.Packages {
		if (req.GetDirectOnly() && !p.Direct) || (req.GetVulnerableOnly() && p.Findings == 0) || !query.HasWords(p.Name, words) {
			continue
		}
		byEco[p.Ecosystem]++
		if e := req.GetEcosystem(); e != "" && !strings.EqualFold(e, p.Ecosystem) {
			continue
		}
		match = append(match, p)
	}
	out.Ecosystems = countFacets(byEco)
	out.Total = int64(len(match))
	for _, p := range match {
		if p.Aside != "" {
			out.Aside++
		}
		if p.Aside == "" && p.Findings > 0 && p.DevelopmentFindings == p.Findings {
			out.Development++
		}
	}
	for _, p := range paging.Slice(match, offset, size) {
		m := &securityv1.Dependency{Ecosystem: p.Ecosystem, Name: p.Name, Version: p.Version, Direct: p.Direct,
			Paths: p.Paths, Findings: p.Findings, Kev: p.KEV, Aside: p.Aside,
			Development: p.Development, DevelopmentFindings: p.DevelopmentFindings}
		if p.Worst != "" {
			m.MaxSeverity = severityEnum(p.Worst)
		}
		out.Dependencies = append(out.Dependencies, m)
	}
	out.NextPageToken = paging.Next(req, offset, size, len(match))
	return out, nil
}

// ListFindings lists what is wrong in a repository at a commit.
func (x *Security) ListFindings(ctx context.Context, req *securityv1.ListFindingsRequest) (*securityv1.ListFindingsResponse, error) {
	size, offset, err := paging.Args(req, 100, 500)
	if err != nil {
		return nil, err
	}
	a, seq, err := x.analyse(ctx, req.GetRepo(), req.GetCommit())
	if err != nil {
		return nil, err
	}
	ff, err := findingFilter(req)
	if err != nil {
		return nil, err
	}
	// The code scan reads every file: it runs when a code kind is asked, and otherwise counts
	// in the kind facets only when it is already done.
	cs, err := x.codeScan(ctx, req.GetRepo(), a.Commit, !query.WantsCode(ff.Kinds), false, nil)
	if err != nil {
		return nil, err
	}
	a = &analysis{Analysis: a.WithCode(cs), repo: a.repo}
	out := &securityv1.ListFindingsResponse{Repo: a.repo, Commit: string(a.Commit), ManifestSeq: seq}
	bySev, byEco, byKind, byDir := map[string]int64{}, map[string]int64{}, map[string]int64{}, map[string]int64{}
	var match []query.Finding
	devSev := map[string]int64{}
	uncounted := 0 // rows listed but in no count: shown set-aside ones, and those of development-only packages
	for _, f := range a.Findings {
		ecoOK := req.GetEcosystem() == "" || strings.EqualFold(req.GetEcosystem(), f.Ecosystem)
		side := ff
		side.Aside = f.Aside != "" // the filters apply to either side; Aside says which is listed
		if !side.Keep(&f) {
			continue
		}
		if f.Aside != "" && ecoOK && side.KeepKind(&f) {
			out.Aside++
		}
		if side.Aside != ff.Aside && (ff.Aside || !f.ShownAside()) { // a high set-aside call is in the default list too
			continue
		}
		// A set-aside finding of a graded kind shown in the default list is a row and nothing
		// else, so that the total and every facet stay what the grade counts.
		if !ff.Aside && f.Aside != "" && query.IsGradedKind(f.Kind) {
			if ecoOK && ff.KeepKind(&f) {
				match = append(match, f)
				uncounted++
			}
			continue
		}
		// A development-only finding is a row, counted apart and in no facet.
		if f.InDevelopment() {
			if ecoOK && ff.KeepKind(&f) {
				devSev[f.Severity]++
				out.Development++
				match = append(match, f)
				uncounted++
			}
			continue
		}
		if ff.KeepKind(&f) && f.Ecosystem != "" { // a code finding has none
			byEco[f.Ecosystem]++
		}
		if ecoOK {
			byKind[f.Kind]++
		}
		if !ecoOK || !ff.KeepKind(&f) {
			continue
		}
		bySev[f.Severity]++
		if f.KEV {
			out.Kev++
		}
		if f.Fixable() {
			out.Fixable++
		}
		if dir, ok := topFolder(&f); ok {
			byDir[dir]++
		}
		match = append(match, f)
	}
	sortFindings(match, req.GetOrder())
	out.Severities, out.Ecosystems, out.Kinds, out.Total = severityFacets(bySev), countFacets(byEco), kindFacets(byKind), int64(len(match)-uncounted)
	out.Folders = countFacets(byDir)
	out.DevelopmentBySeverity = severityFacets(devSev)
	for _, f := range paging.Slice(match, offset, size) {
		out.Findings = append(out.Findings, findingMsg(&f))
	}
	out.NextPageToken = paging.Next(req, offset, size, len(match))
	return out, nil
}

// sortFindings orders `match` in place by `order`: the default order is the engine's own (riskiest first).
// Oldest and newest both put a finding with no published date last, so paging through either never starts with them.
func sortFindings(match []query.Finding, order securityv1.FindingOrder) {
	switch order {
	case securityv1.FindingOrder_FINDING_ORDER_EPSS:
		slices.SortStableFunc(match, func(x, y query.Finding) int { return cmpDesc(x.EPSS, y.EPSS) })
	case securityv1.FindingOrder_FINDING_ORDER_PUBLISHED:
		slices.SortStableFunc(match, func(x, y query.Finding) int { return cmpAsc(x.PublishedTS, y.PublishedTS) })
	case securityv1.FindingOrder_FINDING_ORDER_NEWEST:
		slices.SortStableFunc(match, func(x, y query.Finding) int { return cmpDesc(x.PublishedTS, y.PublishedTS) })
	case securityv1.FindingOrder_FINDING_ORDER_PACKAGE:
		slices.SortStableFunc(match, func(x, y query.Finding) int {
			return cmp.Or(strings.Compare(x.Ecosystem, y.Ecosystem), strings.Compare(x.Package, y.Package),
				deps.Compare(x.Ecosystem, x.Version, y.Version))
		})
	}
}

// findingFilter reads the filters ListFindings and StreamFindings share, but the ecosystem.
func findingFilter(req *securityv1.ListFindingsRequest) (query.FindingFilter, error) {
	ff := query.FindingFilter{KEVOnly: req.GetKevOnly(), FixableOnly: req.GetFixableOnly(),
		DirectOnly: req.GetDirectOnly(), Query: req.GetQuery(), Aside: req.GetAside(), AsideReason: req.GetAsideReason()}
	if !ff.Aside {
		ff.AsideReason = "" // a reason picks among the set-aside findings only
	}
	if v := req.GetSeverityMin(); v != securityv1.Severity_SEVERITY_UNSPECIFIED {
		ff.SeverityMin = severityName(v)
	}
	if err := query.CheckKinds(req.GetKinds()); err != nil {
		return ff, status.Error(codes.InvalidArgument, err.Error())
	}
	ff.Kinds = req.GetKinds()
	return ff, nil
}

// findingMsg is a finding as the API sends it, its id from query.Finding.Key.
func findingMsg(f *query.Finding) *securityv1.Finding {
	m := &securityv1.Finding{Id: f.Key(), Kind: f.Kind, Also: f.Also, Ecosystem: f.Ecosystem, Package: f.Package,
		Version: f.Version, Paths: f.Paths, Direct: f.Direct, FixedVersion: f.Fixed, Rule: f.Rule,
		IntroducedCommit: f.Introduced, FixedCommits: f.FixedCommits, Severity: severityEnum(f.Severity),
		Path: f.Path, Line: int32(f.Line), RuleId: f.RuleID, Cwe: f.CWE, Title: f.Title, Fingerprint: f.Fingerprint, Aside: f.Aside, AsideReason: f.AsideReason,
		Development: f.Development}
	if f.ID != "" {
		m.Advisory = advisoryMsg(&f.Advisory)
	}
	for _, r := range f.Records {
		m.Records = append(m.Records, &securityv1.FindingRecord{Id: r.ID, Range: r.Range, Matched: r.Matched})
	}
	if f.Kind == query.KindCommit && len(f.FixedCommits) > 0 {
		m.FixedCommit = f.FixedCommits[0]
	}
	if v := f.VEX; v != nil {
		m.Vex = &securityv1.Vex{Status: v.Status, Justification: v.Justification, Evidence: v.Evidence, Author: v.Author,
			Date: v.Date, Source: v.Source, Lapsed: v.Lapsed}
	}
	return m
}

// kindFacets counts per kind of finding with every kind present, in query.Kinds order.
func kindFacets(m map[string]int64) []*securityv1.Facet {
	out := make([]*securityv1.Facet, len(query.Kinds))
	for i, k := range query.Kinds {
		out[i] = &securityv1.Facet{Value: k, Count: m[k]}
	}
	return out
}

// topFolder is the first folder of a finding's file (a code finding's path, a dependency's
// first manifest), "." for a file at the root; false for a finding without a file.
func topFolder(f *query.Finding) (string, bool) {
	p := f.Path
	if p == "" && len(f.Paths) > 0 {
		p = f.Paths[0]
	}
	if p == "" {
		return "", false
	}
	if dir, _, ok := strings.Cut(strings.TrimPrefix(p, "/"), "/"); ok {
		return dir, true
	}
	return ".", true
}

// cmpAsc compares ascending with a nil (unknown) last, as cmpDesc does descending.
func cmpAsc[T cmp.Ordered](a, b *T) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(*a, *b)
}

// cmpDesc orders known values high to low, absent ones last.
func cmpDesc[T cmp.Ordered](a, b *T) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(*b, *a)
}

// severityFacets counts per severity with every key present, worst first.
func severityFacets(m map[string]int64) []*securityv1.Facet {
	sevs := advisory.Severities()
	out := make([]*securityv1.Facet, len(sevs))
	for i, s := range sevs {
		out[i] = &securityv1.Facet{Value: s, Count: m[s]}
	}
	return out
}

// countFacets is m as facets, the largest first.
func countFacets(m map[string]int64) []*securityv1.Facet {
	out := make([]*securityv1.Facet, 0, len(m))
	for v, n := range m {
		out = append(out, &securityv1.Facet{Value: v, Count: n})
	}
	slices.SortFunc(out, func(a, b *securityv1.Facet) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Value, b.Value))
	})
	return out
}
