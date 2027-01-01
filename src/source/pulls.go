package source

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/internal/repoglob"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/safego"
)

const (
	pullsEvery = time.Minute     // between two reads of a repository
	pullsFresh = 5 * time.Second // a read younger than this is not repeated for a new caller
	// maxPullListeners is the most streams and GetPulls calls at once.
	maxPullListeners = 100
	// maxPullNumbers is the most numbers one request names; maxPullAsked the most the
	// listeners of one repository name together, so that one read stays one query.
	maxPullNumbers = 50
	maxPullAsked   = 200
)

// Settings is the source section of the config.
type Settings struct {
	Pulls PullsSettings `yaml:"pulls"`
}

// PullsSettings says for which repositories GetPulls and WatchPulls ask GitHub.
type PullsSettings struct {
	// Repos are globs over host/path, as tasks.issues.repos; empty asks for none.
	Repos []string `yaml:"repos"`
}

// Validate checks the source section.
func (s Settings) Validate() error {
	for i, g := range s.Pulls.Repos {
		if !repoglob.Valid(g) {
			return fmt.Errorf("source.pulls.repos[%d]: %q is not a host/path glob", i, g)
		}
	}
	return nil
}

var (
	errPullsNotFound = notFoundStatus(query.RepositoryNotFound, "repository not found; GetPulls and WatchPulls answer for the repositories source.pulls.repos lists", nil)
	errPullListeners = grpcstatus.Errorf(codes.ResourceExhausted, "too many listen for pull requests; the most is %d", maxPullListeners)
	errPullAsked     = grpcstatus.Errorf(codes.ResourceExhausted, "too many pull requests of this repository are named by its listeners; the most is %d", maxPullAsked)
)

// pullReads is what reads the pull requests: *forge.Client, or a test's.
type pullReads interface {
	PullStates(ctx context.Context, owner, repo string, list bool, numbers []int, now time.Time) (forge.PullList, error)
}

// pullHub holds one reader for each repository somebody listens for.
type pullHub struct {
	ctx    context.Context // ends every reader
	repos  []string
	client pullReads
	// visible says whether the caller of ctx may be shown the repository named key (nil: may).
	// now is what GitHub calls it, or empty before a read: a renamed one answers to both.
	visible func(ctx context.Context, key, now string) bool

	mu        sync.Mutex
	readers   map[string]*pullReader // by lower-case key
	listeners int
	notBefore time.Time // GitHub's limit: no read before it
	limit     string    // the problem said until then
	wg        sync.WaitGroup
}

// pullReader reads one repository while it has listeners. Its last read stays after they
// left, so that a call just after does not read again. Every field is guarded by pullHub.mu.
type pullReader struct {
	owner, repo, key string

	listeners map[*pullAsk]struct{}
	stop      context.CancelFunc // nil while nothing runs
	wake      chan struct{}

	seq     uint64        // counts the reads that ended
	changed chan struct{} // closed and replaced as one ends
	// The last read, successful or not: when it started, what it asked and why it failed.
	at       time.Time
	last     pullAsked
	problem  string
	notFound bool
	// The last read that succeeded, and what it asked.
	readAt time.Time
	good   pullAsked
	name   string // what GitHub calls the repository now, host/owner/repo
	listed []int32
	pulls  map[int32]*sourcev1.Pull // never edited once stored
}

// pullAsk is what one listener asks: the named numbers, or with none the list.
type pullAsk struct{ numbers []int }

// SetPulls turns GetPulls and WatchPulls on for the repositories the globs repos match, read
// by client. visible says whether the caller of ctx may be shown a repository, now being the
// name GitHub gives it once it was read. Call it before
// the server serves.
func (s *Server) SetPulls(repos []string, client *forge.Client, visible func(ctx context.Context, repo, now string) bool) {
	s.pulls.repos, s.pulls.client, s.pulls.visible = repos, client, visible
}

func (h *pullHub) start(ctx context.Context) {
	h.ctx, h.readers = ctx, map[string]*pullReader{}
}

// close waits for the readers; the context given to start must have ended, under mu.
func (h *pullHub) close(cancel context.CancelFunc) {
	h.mu.Lock()
	cancel() // join reads ctx under mu, so no reader starts after this
	h.mu.Unlock()
	h.wg.Wait()
}

// target is the listed GitHub repository the request's repo names, for a caller who may see it.
func (s *Server) pullTarget(ctx context.Context, name string) (owner, repo, key string, err error) {
	if name == "" {
		return "", "", "", grpcstatus.Error(codes.InvalidArgument, "repo: name a repository, github.com/<owner>/<repo>")
	}
	key = name
	if _, _, ok := forge.GitHubRepo(name); !ok {
		// An id of the lake (authorization sends one) or a short name.
		if _, k, ok := s.ResolveRepo(name); ok {
			key = k
		}
	}
	owner, repo, ok := forge.GitHubRepo(key)
	key = "github.com/" + owner + "/" + repo
	if !ok || !repoglob.AllowAny(s.pulls.repos, key) || s.pulls.visible != nil && !s.pulls.visible(ctx, key, "") {
		return "", "", "", errPullsNotFound
	}
	return owner, repo, key, nil
}

func pullNumbers(in []int32) ([]int, error) {
	if len(in) > maxPullNumbers {
		return nil, grpcstatus.Errorf(codes.InvalidArgument, "numbers: at most %d", maxPullNumbers)
	}
	out := make([]int, 0, len(in))
	for _, n := range in {
		if n <= 0 {
			return nil, grpcstatus.Errorf(codes.InvalidArgument, "numbers: %d is not a pull request number", n)
		}
		out = append(out, int(n))
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// pullAsked is what one read asked: the list, and the numbers in order.
type pullAsked struct {
	list    bool
	numbers []int
}

// covers says whether the read asked everything a asks.
func (q pullAsked) covers(a *pullAsk) bool {
	if len(a.numbers) == 0 {
		return q.list
	}
	return !slices.ContainsFunc(a.numbers, func(n int) bool {
		_, ok := slices.BinarySearch(q.numbers, n)
		return !ok
	})
}

// wanted is what the listeners ask together.
func (r *pullReader) wanted() (list bool, numbers []int) {
	for a := range r.listeners {
		list = list || len(a.numbers) == 0
		numbers = append(numbers, a.numbers...)
	}
	slices.Sort(numbers)
	return list, slices.Compact(numbers)
}

// join adds a listener, starting the reader of the repository with the first. It answers the
// reads to skip: all that ended before now, unless the last one still answers a.
func (h *pullHub) join(owner, repo, key string, a *pullAsk) (r *pullReader, seen uint64, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil {
		return nil, 0, grpcstatus.Error(codes.Unavailable, "the server is closing")
	}
	if h.listeners >= maxPullListeners {
		return nil, 0, errPullListeners
	}
	low := strings.ToLower(key)
	for k, o := range h.readers { // forget what nobody reads and no longer answers anyone
		if k != low && o.stop == nil && time.Since(o.at) >= pullsFresh {
			delete(h.readers, k)
		}
	}
	r = h.readers[low]
	if r == nil {
		r = &pullReader{owner: owner, repo: repo, key: key, listeners: map[*pullAsk]struct{}{}, wake: make(chan struct{}, 1), changed: make(chan struct{})}
		h.readers[low] = r
	}
	if _, numbers := r.wanted(); len(a.numbers) > 0 {
		numbers = append(numbers, a.numbers...)
		slices.Sort(numbers)
		if len(slices.Compact(numbers)) > maxPullAsked {
			return nil, 0, errPullAsked
		}
	}
	h.listeners++
	r.listeners[a] = struct{}{}
	seen = r.seq
	if r.seq > 0 && time.Since(r.at) < pullsFresh && r.last.covers(a) {
		seen = r.seq - 1
	}
	switch {
	case r.stop == nil:
		ctx, cancel := context.WithCancel(h.ctx)
		r.stop = cancel
		first := time.Duration(0)
		if seen != r.seq {
			first = pullsEvery - time.Since(r.at)
		}
		h.wg.Add(1)
		safego.Go("source.pulls", func() {
			defer h.wg.Done()
			h.run(ctx, r, first)
		})
	case seen == r.seq:
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
	return r, seen, nil
}

// leave takes a listener off; the reader ends with the last.
func (h *pullHub) leave(r *pullReader, a *pullAsk) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.listeners--
	delete(r.listeners, a)
	if len(r.listeners) == 0 && r.stop != nil {
		r.stop()
		r.stop = nil
	}
}

// run reads r after first, then every pullsEvery, and at once when a listener asks for what
// the last read did not.
func (h *pullHub) run(ctx context.Context, r *pullReader, first time.Duration) {
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-r.wake:
			if h.answered(r) {
				continue
			}
		}
		t.Reset(h.read(ctx, r))
	}
}

// answered says whether the last read, under pullsFresh old, asked all that is asked now.
func (h *pullHub) answered(r *pullReader) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.seq == 0 || time.Since(r.at) >= pullsFresh {
		return false
	}
	for a := range r.listeners {
		if !r.last.covers(a) {
			return false
		}
	}
	return true
}

// read reads r once for all its listeners and answers how long to wait for the next read.
func (h *pullHub) read(ctx context.Context, r *pullReader) time.Duration {
	h.mu.Lock()
	list, numbers := r.wanted()
	wait, problem := time.Until(h.notBefore), h.limit
	h.mu.Unlock()
	start := time.Now()
	var got forge.PullList
	var err error
	if wait <= 0 {
		got, err = h.client.PullStates(ctx, r.owner, r.repo, list, numbers, start)
		problem = ""
	}
	var pulls map[int32]*sourcev1.Pull
	var listed []int32
	if wait <= 0 && err == nil {
		pulls = make(map[int32]*sourcev1.Pull, len(got.Pulls))
		for n, p := range got.Pulls {
			pulls[int32(n)] = pullMessage(p)
		}
		for _, n := range got.Listed {
			listed = append(listed, int32(n))
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil {
		return 0 // the reader is ending; a cancelled read says nothing
	}
	next := pullsEvery
	r.notFound = false
	switch le := (*forge.LimitError)(nil); {
	case wait > 0:
		next = max(next, wait)
	case errors.As(err, &le):
		problem = le.Error()
		next = max(next, le.Wait)
		h.notBefore, h.limit = start.Add(le.Wait), problem
	case errors.Is(err, forge.ErrNotFound):
		r.notFound = true
	case err != nil:
		problem = err.Error()
	default:
		r.readAt, r.pulls, r.listed, r.good = start, pulls, listed, pullAsked{list, numbers}
		r.name = "github.com/" + got.Repo
	}
	r.at, r.last, r.problem = start, pullAsked{list, numbers}, problem
	r.seq++
	close(r.changed)
	r.changed = make(chan struct{})
	return next
}

// pullView is one read as one listener sees it.
type pullView struct {
	seq     uint64
	name    string // pullReader.name of the read
	readAt  *timestamppb.Timestamp
	pulls   []*sourcev1.Pull
	missing []int32
	problem string
}

// next waits for a read after seen that asked what a asks, and answers it.
func (h *pullHub) next(ctx context.Context, r *pullReader, a *pullAsk, seen uint64) (pullView, error) {
	for {
		h.mu.Lock()
		if r.seq > seen && r.last.covers(a) {
			defer h.mu.Unlock()
			if r.notFound {
				return pullView{}, errPullsNotFound
			}
			return r.view(a), nil
		}
		changed := r.changed
		h.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return pullView{}, grpcstatus.FromContextError(ctx.Err()).Err()
		case <-h.ctx.Done():
			return pullView{}, grpcstatus.Error(codes.Unavailable, "the server is closing")
		}
	}
}

func (r *pullReader) view(a *pullAsk) pullView {
	v := pullView{seq: r.seq, problem: r.problem}
	// An older read that did not ask what a asks says nothing about it.
	if r.readAt.IsZero() || !r.good.covers(a) {
		return v
	}
	v.readAt, v.name = timestamppb.New(r.readAt), r.name
	if len(a.numbers) == 0 {
		for _, n := range r.listed {
			v.pulls = append(v.pulls, r.pulls[n])
		}
		return v
	}
	for _, n := range a.numbers {
		if p := r.pulls[int32(n)]; p != nil {
			v.pulls = append(v.pulls, p)
		} else if r.problem == "" {
			v.missing = append(v.missing, int32(n))
		}
	}
	return v
}

func pullMessage(p forge.PullStatus) *sourcev1.Pull {
	m := &sourcev1.Pull{
		Number: int32(p.Number), Url: p.URL, MergeCommit: p.MergeCommit, Branch: p.Branch, Base: p.Base, Head: p.Head,
		Draft: p.Draft, Conflict: p.Conflict,
		Checks: &sourcev1.PullChecks{Total: int32(p.Checks.Total), Failed: p.Checks.Failed},
	}
	if p.Checks.State != forge.ChecksUnknown {
		m.Checks.Running = proto.Int32(int32(p.Checks.Running))
	}
	switch p.State {
	case forge.PullOpen:
		m.State = sourcev1.PullState_PULL_STATE_OPEN
	case forge.PullMerged:
		m.State = sourcev1.PullState_PULL_STATE_MERGED
	case forge.PullClosed:
		m.State = sourcev1.PullState_PULL_STATE_CLOSED
	}
	switch p.Checks.State {
	case forge.ChecksNone:
		m.Checks.State = sourcev1.ChecksState_CHECKS_STATE_NONE
	case forge.ChecksPending:
		m.Checks.State = sourcev1.ChecksState_CHECKS_STATE_PENDING
	case forge.ChecksPassed:
		m.Checks.State = sourcev1.ChecksState_CHECKS_STATE_PASSED
	case forge.ChecksFailed:
		m.Checks.State = sourcev1.ChecksState_CHECKS_STATE_FAILED
	case forge.ChecksUnknown:
		m.Checks.State = sourcev1.ChecksState_CHECKS_STATE_UNKNOWN
	}
	if !p.EndedAt.IsZero() {
		m.EndedAt = timestamppb.New(p.EndedAt)
	}
	for _, v := range p.Reviews {
		out := &sourcev1.PullReview{Id: v.ID, Person: v.Person, Commit: v.Commit}
		switch v.Verdict {
		case forge.ReviewApproved:
			out.Verdict = sourcev1.ReviewVerdict_REVIEW_VERDICT_APPROVED
		case forge.ReviewChanges:
			out.Verdict = sourcev1.ReviewVerdict_REVIEW_VERDICT_CHANGES_REQUESTED
		case forge.ReviewCommented:
			out.Verdict = sourcev1.ReviewVerdict_REVIEW_VERDICT_COMMENTED
		case forge.ReviewDismissed:
			out.Verdict = sourcev1.ReviewVerdict_REVIEW_VERDICT_DISMISSED
		}
		if !v.At.IsZero() {
			out.At = timestamppb.New(v.At)
		}
		m.Reviews = append(m.Reviews, out)
	}
	return m
}

// GetPulls answers where the pull requests of a repository stand, from a read made now or
// under 5 seconds ago.
func (s *Server) GetPulls(ctx context.Context, req *sourcev1.GetPullsRequest) (*sourcev1.GetPullsResponse, error) {
	owner, repo, key, err := s.pullTarget(ctx, req.GetRepo())
	if err != nil {
		return nil, err
	}
	numbers, err := pullNumbers(req.GetNumbers())
	if err != nil {
		return nil, err
	}
	a := &pullAsk{numbers}
	r, seen, err := s.pulls.join(owner, repo, key, a)
	if err != nil {
		return nil, err
	}
	defer s.pulls.leave(r, a)
	v, err := s.pulls.next(ctx, r, a, seen)
	if err != nil {
		return nil, err
	}
	if s.pulls.visible != nil && !s.pulls.visible(ctx, key, v.name) {
		return nil, errPullsNotFound
	}
	return &sourcev1.GetPullsResponse{Repo: key, ReadAt: v.readAt, Pulls: v.pulls, Problem: v.problem, Missing: v.missing}, nil
}

// WatchPulls sends all the pull requests asked for, then after each read those that differ.
func (s *Server) WatchPulls(req *sourcev1.WatchPullsRequest, stream grpc.ServerStreamingServer[sourcev1.WatchPullsResponse]) error {
	ctx := stream.Context()
	owner, repo, key, err := s.pullTarget(ctx, req.GetRepo())
	if err != nil {
		return err
	}
	numbers, err := pullNumbers(req.GetNumbers())
	if err != nil {
		return err
	}
	a := &pullAsk{numbers}
	r, seen, err := s.pulls.join(owner, repo, key, a)
	if err != nil {
		return err
	}
	defer s.pulls.leave(r, a)
	var sent map[int32]*sourcev1.Pull // nil until a message carried a read
	for {
		v, err := s.pulls.next(ctx, r, a, seen)
		switch {
		case ctx.Err() != nil || s.ctx.Err() != nil:
			return nil
		case err != nil:
			return err
		}
		seen = v.seq
		// never_share may list the repository while the stream is open.
		if s.pulls.visible != nil && !s.pulls.visible(ctx, key, v.name) {
			return errPullsNotFound
		}
		msg := &sourcev1.WatchPullsResponse{Repo: key, ReadAt: v.readAt, Problem: v.problem, Missing: v.missing}
		if v.readAt != nil {
			msg.All = sent == nil
			if sent == nil {
				sent = make(map[int32]*sourcev1.Pull, len(v.pulls))
			}
			for _, p := range v.pulls {
				if old := sent[p.Number]; old == nil || old != p && !proto.Equal(old, p) {
					msg.Pulls = append(msg.Pulls, p)
				}
				sent[p.Number] = p
			}
		}
		if err := stream.Send(msg); err != nil {
			return err
		}
	}
}
