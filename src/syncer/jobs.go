package syncer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/broadcast"
	"github.com/inorbithr/ahto/src/internal/tick"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/safego"
)

// Job states.
const (
	StateQueued  = "queued"
	StateRunning = "running"
	StateDone    = "done"
	StateFailed  = "failed"
)

// Job kinds and triggers.
const (
	KindAdd         = "add"
	KindSync        = "sync"
	TriggerManual   = "manual"
	TriggerSchedule = "schedule"
	// TriggerWebhook is a push, tag or release GitHub told the server about (Pushed).
	TriggerWebhook = "webhook"
	// TriggerChange is a new commit, branch or tag in a folder of this machine (watch.go).
	TriggerChange = "change"
)

// Errors a caller maps to its own codes.
var (
	// ErrInvalid is a request that can never succeed as given.
	ErrInvalid = errors.New("invalid")
	// ErrNotFound is a repository or job that is not there.
	ErrNotFound = errors.New("not found")
	// ErrLocalRefused is a folder path while the gateway listens beyond this machine.
	ErrLocalRefused = errors.New("adding a folder on the server is off while the gateway accepts remote clients (protocol.allow_remote); give a git URL")
	// ErrBusy is a lake another process is writing.
	ErrBusy = errBusy
	// ErrQueueFull is a queue with too many jobs waiting.
	ErrQueueFull = errors.New("too many sync jobs are waiting; try again later")
)

// Job is one add or sync of a repository, as the caller sees it.
type Job struct {
	ID string `json:"id"`
	// Kind is "add" or "sync"; Trigger is "manual", "schedule", "webhook" or "change".
	Kind    string `json:"kind"`
	Trigger string `json:"trigger"`
	// Input is the URL or folder, without credentials.
	Input string `json:"input"`
	// IdentityKey is the repository's identity key (git.Normalized). Unlike Repo it is known
	// before an add has made the repository, and stays when the repository is gone.
	IdentityKey string `json:"identity_key,omitempty"`
	// Repo and RepoName are empty until an add finds or makes the repository.
	Repo     string `json:"repo,omitempty"`
	RepoName string `json:"repo_name,omitempty"`
	// State is queued, running, done or failed. Stage is the step of a running job:
	// waiting (for the lake's write lock), crawling, deriving or parsing.
	State    string        `json:"state"`
	Stage    string        `json:"stage,omitempty"`
	Queued   time.Time     `json:"queued"`
	Started  time.Time     `json:"started,omitzero"`
	Finished time.Time     `json:"finished,omitzero"`
	Error    string        `json:"error,omitempty"`
	Result   *crawl.Result `json:"result,omitempty"`
	// Step is the running job's current crawl step with its counts; nil when the job
	// is not running or has not started a step.
	Step *Step `json:"step,omitempty"`
}

// Step is the step a running job is on: one of the crawl.Stage values, Done of Total
// (Total 0 when not known), what is happening in words, and when the step started.
type Step struct {
	Name    string    `json:"name"`
	Done    int64     `json:"done"`
	Total   int64     `json:"total"`
	Detail  string    `json:"detail,omitempty"`
	Started time.Time `json:"started"`
}

// Active is whether the job is queued or running.
func (j Job) Active() bool { return j.State == StateQueued || j.State == StateRunning }

// job is a Job with what running it needs.
type job struct {
	Job
	in       crawl.Input
	opt      crawl.Options
	interval *time.Duration // the schedule an add sets once the repository exists
	// resume is a job whose parse gave the lake back between slices and waits at the back
	// of the queue: it parses what is left and does not crawl again. res is the crawl it
	// did, and base the parse blobs done so far, for the step's counts.
	resume bool
	// recrawl is a resume job a push or change reached: it crawls first, then parses what
	// is left.
	recrawl bool
	res     crawl.Result
	base    int64
}

// Options configure a Syncer.
type Options struct {
	// Version goes into crawl_runs.ahto_version.
	Version string
	Logger  zerolog.Logger
	// AllowLocal lets Add take a folder on the machine the server runs on. Turn it off
	// when the gateway accepts remote clients: a folder path reads the server's disk.
	AllowLocal bool
	// LocalRoots bounds which folders Add may take when AllowLocal is on: a folder must
	// lie within one of these roots. Empty (the default) allows any absolute path, so the
	// behaviour is unchanged unless the operator sets protocol.local_roots.
	LocalRoots []string
	// Tick is how often the schedule is looked at. Default 30 seconds.
	Tick time.Duration
	// LockWait is how long a job waits for another process to release the lake's write
	// lock before it fails. Default two minutes.
	LockWait time.Duration
	// Watch is how often the refs of each folder of the lake are looked at; a change
	// syncs the folder (watch.go). Default 2 seconds; below 0 turns watching off.
	Watch time.Duration
	// ParseSlice is how many blobs a job parses before it gives the lake's write lock back
	// when other jobs wait (parse.RunOptions.Slice). 0 means parse.DefaultSlice.
	ParseSlice int
	// Published, when set, is called after a job's crawl succeeded and before the job reads as done: the
	// gateway takes the new state of the lake in there, so a caller that waits for done can read it.
	Published func(context.Context)
}

// Defaults of Options and the queue.
const (
	defaultTick     = 30 * time.Second
	defaultLockWait = 2 * time.Minute
	defaultWatch    = 2 * time.Second
	lockPoll        = 2 * time.Second
	maxQueued       = 64
	keepJobs        = 200
	// retryAfter caps how soon a failed scheduled sync is tried again.
	retryAfter = 10 * time.Minute
)

// Syncer runs add and sync jobs one at a time, the only writer of the lake inside the
// server, and starts the scheduled syncs. Jobs live in memory: a restart forgets them,
// and the schedule in ScheduleFile picks up where it was.
type Syncer struct {
	settings   lake.Settings
	opt        Options
	sched      *schedule
	allowLocal atomic.Bool
	localRoots atomic.Pointer[[]string]

	mu     sync.Mutex
	jobs   map[string]*job
	order  []string             // job ids, oldest first
	failed map[string]time.Time // repository id: the last scheduled sync that failed
	// checked maps a repository id to the last scheduled sync that found nothing new. Such
	// a sync writes no crawl_runs row (crawl.Options.SkipUnchanged), so Next counts from
	// whichever is later. It is lost on a restart, which costs one fetch per repository.
	checked    map[string]time.Time
	coming     map[string]coming // by repository id
	afterSlice func()            // set by tests only: called after each published parse slice
	marks      ParseMarks        // the snapshots whose parse finished
	queue      chan string
	write      chan struct{} // the write slot: jobs and Remove take it in turn
	waiting    atomic.Int32  // callers of OpenWrite that wait for the write slot
	// changed is closed, and replaced, each time a job is added, changes or is forgotten.
	changed broadcast.Signal

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New returns a Syncer over the lake of s. It runs nothing until Start.
func New(s lake.Settings, o Options) (*Syncer, error) {
	if o.Tick <= 0 {
		o.Tick = defaultTick
	}
	if o.LockWait <= 0 {
		o.LockWait = defaultLockWait
	}
	if o.Watch == 0 {
		o.Watch = defaultWatch
	}
	sched, err := loadSchedule(s.Dir, s.SyncInterval)
	if err != nil {
		return nil, err
	}
	// The server's crawls, from AddRepository and SyncRepository, reach the host they name
	// and follow no redirect to another (issue #1239); git's own default would.
	s.Git.NoRedirects = true
	ctx, cancel := context.WithCancel(context.Background())
	y := &Syncer{settings: s, opt: o, sched: sched, jobs: map[string]*job{}, failed: map[string]time.Time{}, checked: map[string]time.Time{}, coming: map[string]coming{},
		queue: make(chan string, maxQueued), write: make(chan struct{}, 1), ctx: ctx, cancel: cancel}
	y.allowLocal.Store(o.AllowLocal)
	y.SetLocalRoots(o.LocalRoots)
	return y, nil
}

// AllowLocal turns Options.AllowLocal on or off.
func (y *Syncer) AllowLocal(on bool) { y.allowLocal.Store(on) }

// LocalAllowed says whether Add takes a folder on this machine.
func (y *Syncer) LocalAllowed() bool { return y.allowLocal.Load() }

// SetLocalRoots bounds which folders Add may take (Options.LocalRoots). Empty allows any.
func (y *Syncer) SetLocalRoots(roots []string) {
	cp := append([]string(nil), roots...)
	y.localRoots.Store(&cp)
}

// LocalRoots is the roots a local folder must lie within; empty means any.
func (y *Syncer) LocalRoots() []string {
	if p := y.localRoots.Load(); p != nil {
		return *p
	}
	return nil
}

// Start runs the jobs and the schedule until Close.
func (y *Syncer) Start() {
	y.wg.Add(2)
	safego.Go("syncer jobs", func() {
		defer y.wg.Done()
		for {
			select {
			case <-y.ctx.Done():
				return
			case id := <-y.queue:
				y.run(id)
			}
		}
	})
	safego.Go("syncer schedule", func() {
		defer y.wg.Done()
		y.tick(time.Now())
		tick.Every(y.ctx, y.opt.Tick, func(context.Context) { y.tick(time.Now()) })
	})
	if y.opt.Watch > 0 {
		y.wg.Add(1)
		safego.Go("syncer folder watch", func() {
			defer y.wg.Done()
			y.watchFolders()
		})
	}
}

// Close stops the schedule, cancels the running job and waits for it.
func (y *Syncer) Close() {
	y.cancel()
	y.wg.Wait()
}

// AddRequest is what Add crawls.
type AddRequest struct {
	// URL is a git URL or a folder on this machine; a folder is an absolute path or
	// starts with "~/".
	URL string
	// Depth limits history to that many commits per ref; 0 is the whole history.
	Depth int
	// Branches, Tags and AllBranches select refs as the crawl flags do; none selects
	// the default branch.
	Branches, Tags []string
	AllBranches    bool
	// Interval, when set, is the schedule of the repository once it is in the lake.
	Interval *time.Duration
}

// Add queues the crawl of a new repository. A URL the lake already has syncs that
// repository. The URL is checked before the job is queued.
func (y *Syncer) Add(req AddRequest) (Job, error) {
	raw := strings.TrimSpace(req.URL)
	if raw == "" {
		return Job{}, fmt.Errorf("%w: give a git URL or a folder", ErrInvalid)
	}
	if req.Depth < 0 {
		return Job{}, fmt.Errorf("%w: depth %d is below 0", ErrInvalid, req.Depth)
	}
	if req.Interval != nil {
		if err := CheckInterval(*req.Interval); err != nil {
			return Job{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	n, err := git.NormalizeURL(raw)
	if err != nil {
		return Job{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if n.Scheme == "file" {
		if !y.allowLocal.Load() {
			return Job{}, ErrLocalRefused
		}
		if raw, err = config.LocalFolder(raw, y.LocalRoots()); err != nil {
			return Job{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	in, err := crawl.ResolveInput(y.settings, raw)
	if err != nil {
		return Job{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	j := &job{Job: Job{Kind: KindAdd, Trigger: TriggerManual, Input: in.Arg, IdentityKey: in.Remote.IdentityKey}, in: in, interval: req.Interval,
		opt: crawl.Options{Depth: req.Depth, AhtoVersion: y.opt.Version,
			Selection: crawl.Selection{Branches: req.Branches, Tags: req.Tags, AllBranches: req.AllBranches}}}
	return y.enqueue(j)
}

// Sync queues a crawl of a repository of the lake, as its last run did. A repository
// that already has a job waiting or running gets that job back.
func (y *Syncer) Sync(ctx context.Context, name string) (Job, error) {
	repo, err := y.Find(ctx, name)
	if err != nil {
		return Job{}, err
	}
	return y.sync(repo, TriggerManual)
}

func (y *Syncer) sync(repo lake.RepositoryRow, trigger string) (Job, error) {
	if j, ok := y.ActiveJob(repo.RepoID); ok {
		return j, nil
	}
	return y.enqueue(&job{Job: Job{Kind: KindSync, Trigger: trigger, Input: repo.IdentityKey, IdentityKey: repo.IdentityKey, Repo: repo.RepoID, RepoName: repo.DisplayName}})
}

// follow is sync for a change the source says happened now: a running job may have
// read the refs before it, so only a queued job is taken back, and else a new one
// waits behind the running one.
func (y *Syncer) follow(repo lake.RepositoryRow, trigger string) (Job, error) {
	y.mu.Lock()
	for _, id := range y.order {
		if j := y.jobs[id]; j.Repo == repo.RepoID && j.State == StateQueued {
			// A job that waits to continue its parse crawls first now: the push is new.
			j.recrawl = j.resume
			out := j.Job // copied under the lock: run changes the job's state under it
			y.mu.Unlock()
			return out, nil
		}
	}
	y.mu.Unlock()
	return y.enqueue(&job{Job: Job{Kind: KindSync, Trigger: trigger, Input: repo.IdentityKey, IdentityKey: repo.IdentityKey, Repo: repo.RepoID, RepoName: repo.DisplayName}})
}

// Pushed queues a sync of the repository of the lake whose identity key (git.Normalized)
// is one of keys, after the job it may be running: its source says it has new commits,
// branches or tags. ErrNotFound when the lake has none of them.
func (y *Syncer) Pushed(ctx context.Context, trigger string, keys ...string) (Job, error) {
	l, err := lake.Open(ctx, y.settings, lake.Read)
	if errors.Is(err, lake.ErrNoLake) {
		return Job{}, fmt.Errorf("%w: the lake has no repositories yet", ErrNotFound)
	}
	if err != nil {
		return Job{}, err
	}
	c, err := crawl.LoadCatalog(l)
	_ = l.Close()
	if err != nil {
		return Job{}, err
	}
	for _, repo := range c.Repos() {
		if repo.RemovedRun == nil && slices.Contains(keys, repo.IdentityKey) {
			return y.follow(repo, trigger)
		}
	}
	return Job{}, fmt.Errorf("%w: no repository of the lake is %s", ErrNotFound, strings.Join(keys, " or "))
}

// Find returns the repository name names, not removed.
func (y *Syncer) Find(ctx context.Context, name string) (lake.RepositoryRow, error) {
	if strings.TrimSpace(name) == "" {
		return lake.RepositoryRow{}, fmt.Errorf("%w: name a repository", ErrInvalid)
	}
	l, err := lake.Open(ctx, y.settings, lake.Read)
	if errors.Is(err, lake.ErrNoLake) {
		return lake.RepositoryRow{}, fmt.Errorf("%w: the lake has no repositories yet", ErrNotFound)
	}
	if err != nil {
		return lake.RepositoryRow{}, err
	}
	defer func() { _ = l.Close() }()
	return findIn(l, name)
}

func findIn(l *lake.Lake, name string) (lake.RepositoryRow, error) {
	c, err := crawl.LoadCatalog(l)
	if err != nil {
		return lake.RepositoryRow{}, err
	}
	repo, err := c.Find(name)
	if err != nil {
		return repo, fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	if repo.RemovedRun != nil {
		return repo, fmt.Errorf("%w: repository %s was removed", ErrNotFound, repo.RepoID)
	}
	return repo, nil
}

func (y *Syncer) enqueue(j *job) (Job, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	j.ID, j.State, j.Queued = uuid.Must(uuid.NewV7()).String(), StateQueued, time.Now().UTC()
	select {
	case y.queue <- j.ID:
	default:
		return Job{}, ErrQueueFull
	}
	y.jobs[j.ID] = j
	y.order = append(y.order, j.ID)
	y.prune()
	y.notify()
	return j.Job, nil
}

// notify wakes every Changed waiter. y.mu is held.
func (y *Syncer) notify() { y.changed.Notify() }

// Changed is closed the next time a job is added, changes or is forgotten; a watcher
// takes it, reads Jobs, and waits on it.
func (y *Syncer) Changed() <-chan struct{} {
	return y.changed.C()
}

// prune forgets the oldest finished jobs beyond keepJobs. y.mu is held.
func (y *Syncer) prune() {
	for len(y.order) > keepJobs {
		i := slices.IndexFunc(y.order, func(id string) bool { return !y.jobs[id].Active() })
		if i < 0 {
			return
		}
		delete(y.jobs, y.order[i])
		y.order = slices.Delete(y.order, i, i+1)
	}
}

// update changes a job under the lock.
func (y *Syncer) update(j *job, f func(*job)) {
	y.mu.Lock()
	defer y.mu.Unlock()
	f(j)
	y.notify()
}

// run takes the write slot and the lake's write lock, crawls and refreshes.
func (y *Syncer) run(id string) {
	y.mu.Lock()
	j, ok := y.jobs[id]
	y.mu.Unlock()
	if !ok || j.State != StateQueued {
		return
	}
	y.update(j, func(j *job) {
		j.State, j.Stage = StateRunning, "waiting"
		if j.Started.IsZero() {
			j.Started = time.Now().UTC()
		}
	})
	res, err := y.crawl(j)
	if errors.Is(err, ErrYielded) {
		// The lake is free; the rest of the parse goes behind the jobs that wait. The same
		// job stays, queued, with its step's counts, so the repository has one job.
		y.update(j, func(j *job) {
			j.State, j.Stage, j.resume, j.recrawl, j.res = StateQueued, "waiting", true, false, res
			// An add has no repository until its crawl publishes: the queued job must be
			// found by follow and ActiveJob now.
			if res.RepoID != "" {
				j.Repo, j.RepoName = res.RepoID, res.Repository
			}
			if j.Step != nil && j.Step.Name == crawl.StageParse {
				j.base = j.Step.Done
			}
		})
		y.opt.Logger.Info().Str("job", id).Str("repository", j.RepoName).Msg("sync: job gave the lake back between parse slices")
		y.requeue(id)
		return
	}
	stopped := y.stoppedBy(err)
	// The schedule is saved before the job reads as done, so a caller that waits for done sees it.
	if err == nil && j.interval != nil && res.RepoID != "" {
		if err := y.sched.set(res.RepoID, *j.interval); err != nil {
			y.opt.Logger.Warn().Err(err).Str("repository", res.Repository).Msg("sync: the schedule was not saved")
		}
	}
	if err == nil && y.opt.Published != nil {
		y.opt.Published(y.ctx)
	}
	y.update(j, func(j *job) {
		j.Finished, j.Stage, j.Step = time.Now().UTC(), "", nil
		if c, ok := y.coming[j.Repo]; ok && err == nil && c.until.IsZero() {
			y.coming[j.Repo] = coming{c.commit, j.Finished.Add(comingFor)}
		} else if err != nil {
			delete(y.coming, j.Repo)
		}
		if res.RepoID != "" {
			j.Repo, j.RepoName = res.RepoID, res.Repository
		}
		if stopped {
			// The gateway is stopping. The job has no state of its own for that: it ends
			// as failed, with its own error, but it is not a failure of the repository, so
			// it sets no retry delay and the next sync continues the work.
			j.State, j.Error = StateFailed, stoppedText(err)
			return
		}
		if err != nil {
			j.State, j.Error = StateFailed, err.Error()
			if j.Trigger == TriggerSchedule {
				y.failed[j.Repo] = j.Finished
			}
			return
		}
		j.State, j.Result = StateDone, &res
		delete(y.failed, j.Repo)
		if res.Status == crawl.StatusUnchanged && res.RunID == "" {
			y.checked[j.Repo] = j.Finished
		}
	})
	ev := y.opt.Logger.Info()
	if err != nil {
		ev = y.opt.Logger.Warn().Err(err)
	}
	ev.Str("job", id).Str("kind", j.Kind).Str("trigger", j.Trigger).Str("repository", j.RepoName).Str("status", res.Status).Msg("sync: job finished")
}

// stoppedBy says whether err is the gateway's shutdown cutting a job short. A git child the
// cancel kills reports its stderr or "signal: killed" in a plain error that does not wrap
// context.Canceled, so once the syncer's context is done any error counts: the job could
// not have finished anyway, and the next process syncs the repository again.
func (y *Syncer) stoppedBy(err error) bool { return err != nil && y.ctx.Err() != nil }

// stoppedText is the error of a stopped job: ErrStopped alone when the error is the cancel (wrapped, or
// a git child's text ending in it), else ErrStopped with the cause after it, so a real failure (a full disk, a bad ref)
// that came just before the cancel is not lost. The run also logs the cause at warn.
func stoppedText(err error) string {
	if errors.Is(err, context.Canceled) || strings.HasSuffix(err.Error(), context.Canceled.Error()) {
		return ErrStopped.Error()
	}
	return ErrStopped.Error() + ": " + err.Error()
}

// IsStopped says whether a job's error text is a stop (ErrStopped, with or without a cause).
func IsStopped(msg string) bool { return strings.HasPrefix(msg, ErrStopped.Error()) }

// coming is the commit a repository's default branch is at on its remote while a job brings it in. until is
// zero while the job runs.
type coming struct {
	commit git.OID
	until  time.Time
}

// comingFor is how long after its job a commit still counts as coming: the gateway opens the lake again
// a moment later.
const comingFor = 5 * time.Second

// Coming is the commit a job found on the remote's default branch of repo and is bringing in, "" for none.
// The state a gateway answers from may hold it already.
func (y *Syncer) Coming(repo string) git.OID {
	y.mu.Lock()
	defer y.mu.Unlock()
	c := y.coming[repo]
	if !c.until.IsZero() && time.Now().After(c.until) {
		return ""
	}
	return c.commit
}

// requeue puts a job that yielded at the back of the queue.
func (y *Syncer) requeue(id string) {
	select {
	case y.queue <- id:
	default:
		// Full: the jobs behind it are the point; wait for room off the loop.
		go func() {
			select {
			case y.queue <- id:
			case <-y.ctx.Done():
			}
		}()
	}
}

// yield is RefreshOptions.Yield: asked after each published slice, it first calls the
// hook a test sets to act at the slice boundary.
func (y *Syncer) yield() bool {
	if y.afterSlice != nil {
		y.afterSlice()
	}
	return y.othersWait()
}

// othersWait is whether a job or a caller of OpenWrite waits for the lake: the running
// parse gives it back between slices then.
func (y *Syncer) othersWait() bool { return len(y.queue) > 0 || y.waiting.Load() > 0 }

func (y *Syncer) crawl(j *job) (crawl.Result, error) {
	l, release, err := y.OpenWrite(y.ctx)
	if err != nil {
		return crawl.Result{}, err
	}
	defer release()
	y.mu.Lock()
	resumed, base, prev := j.resume, j.base, j.res
	resume := resumed && !j.recrawl
	var started time.Time
	if j.Step != nil {
		started = j.Step.Started
	}
	y.mu.Unlock()
	in, o := j.in, j.opt
	if !resume && j.Kind == KindSync {
		if _, in, o, err = Again(l, j.Repo, y.opt.Version); err != nil {
			return crawl.Result{}, err
		}
		o.SkipUnchanged = j.Trigger == TriggerSchedule
	}
	y.update(j, func(j *job) { j.Stage = "crawling" })
	// The job's stage keeps its three values (SyncJob.stage); the crawl's own stages are
	// all "crawling".
	// Step carries the crawl's own stage and counts; the reports come at most every
	// 100 ms per stage, so each one is kept.
	progress := func(p crawl.Progress) {
		s := "crawling"
		switch p.Stage {
		case crawl.StageDerive:
			s = "deriving"
		case crawl.StageParse:
			s = "parsing"
		}
		y.update(j, func(j *job) {
			if p.Newest != "" && j.Repo != "" {
				y.coming[j.Repo] = coming{commit: p.Newest}
			}
			if j.Step == nil || j.Step.Name != p.Stage {
				started = time.Now().UTC()
			}
			// A new Step each time: Jobs hands out copies that share the pointer.
			j.Stage = s
			j.Step = &Step{Name: p.Stage, Done: p.Done, Total: p.Total, Detail: p.Detail, Started: started}
		})
	}
	ro := RefreshOptions{Progress: progress, Slice: y.opt.ParseSlice, Yield: y.yield, Marks: &y.marks}
	if resume {
		ro.ParseOnly, ro.ParseBase, ro.Repos = true, base, []string{prev.RepoID}
		yielded, err := refreshMarked(y.ctx, l, ro, prev, y.opt.Logger)
		if err != nil {
			return prev, err
		}
		if yielded {
			return prev, ErrYielded
		}
		return prev, nil
	}
	if resumed {
		// A push while the continuation waited: the parse base keeps the counts going.
		ro.ParseBase = base
	}
	res, err := Run(y.ctx, l, in, o, ro, y.opt.Logger)
	if resumed && (err == nil || errors.Is(err, ErrYielded)) && res.Status == crawl.StatusUnchanged {
		// Nothing new: Run only parsed what was left, and the first pass's result stands.
		res = prev
	}
	return res, err
}

// OpenWrite opens the lake for writing: it takes the write slot, then the lake's write
// lock, waiting up to LockWait for another process that holds it. Jobs outside the
// syncer, such as an advisory sync, use it to wait their turn with the crawls.
func (y *Syncer) OpenWrite(ctx context.Context) (*lake.Lake, func(), error) {
	y.waiting.Add(1)
	defer y.waiting.Add(-1)
	select {
	case y.write <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	deadline := time.Now().Add(y.opt.LockWait)
	for {
		l, err := lake.Open(ctx, y.settings, lake.Write)
		if err == nil {
			return l, func() { _ = l.Close(); <-y.write }, nil
		}
		if !errors.Is(err, lake.ErrLocked) || time.Now().After(deadline) {
			<-y.write
			if errors.Is(err, lake.ErrLocked) {
				err = ErrBusy
			}
			return nil, nil, err
		}
		if err := tick.Sleep(ctx, lockPoll); err != nil {
			<-y.write
			return nil, nil, err
		}
	}
}

// Remove removes a repository from the lake, as `ahto repo rm` does, and drops its
// schedule. It waits for the running job. Jobs of the repository still queued fail when
// they start.
func (y *Syncer) Remove(ctx context.Context, name string) (lake.RepositoryRow, error) {
	l, release, err := y.OpenWrite(ctx)
	if errors.Is(err, lake.ErrNoLake) {
		return lake.RepositoryRow{}, fmt.Errorf("%w: the lake has no repositories yet", ErrNotFound)
	}
	if err != nil {
		return lake.RepositoryRow{}, err
	}
	defer release()
	repo, err := findIn(l, name)
	if err != nil {
		return repo, err
	}
	if repo, err = crawl.Remove(ctx, l, repo.RepoID); err != nil {
		return repo, err
	}
	y.marks.Forget(repo.RepoID)
	if err := y.sched.drop(repo.RepoID); err != nil {
		y.opt.Logger.Warn().Err(err).Str("repository", repo.DisplayName).Msg("sync: the schedule of a removed repository was not dropped")
	}
	return repo, nil
}

// SetInterval sets how often a repository syncs while the server runs; 0 turns it off.
func (y *Syncer) SetInterval(ctx context.Context, name string, d time.Duration) (lake.RepositoryRow, error) {
	if err := CheckInterval(d); err != nil {
		return lake.RepositoryRow{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	repo, err := y.Find(ctx, name)
	if err != nil {
		return repo, err
	}
	return repo, y.sched.set(repo.RepoID, d)
}

// Interval is the sync interval of a repository: its own, else lake.sync_interval; 0 is off.
func (y *Syncer) Interval(repoID string) time.Duration { return y.sched.interval(repoID) }

// Job returns a job by id.
func (y *Syncer) Job(id string) (Job, bool) {
	y.mu.Lock()
	defer y.mu.Unlock()
	j, ok := y.jobs[id]
	if !ok {
		return Job{}, false
	}
	return j.Job, true
}

// Jobs lists the jobs the server remembers, newest first; repo, when set, keeps the jobs
// of that repository id.
func (y *Syncer) Jobs(repo string) []Job {
	y.mu.Lock()
	defer y.mu.Unlock()
	out := []Job{}
	for i := len(y.order) - 1; i >= 0; i-- {
		if j := y.jobs[y.order[i]]; repo == "" || j.Repo == repo {
			out = append(out, j.Job)
		}
	}
	return out
}

// Recent keeps of jobs, newest first as Jobs gives them, the active ones and the last n
// finished ones of each repository; an add with no repository yet counts under its input.
// n of 0 or less keeps them all.
func Recent(jobs []Job, n int) []Job {
	if n <= 0 {
		return jobs
	}
	done := map[string]int{}
	out := make([]Job, 0, len(jobs))
	for _, j := range jobs {
		key := j.Repo
		if key == "" {
			key = "\x00" + j.Input
		}
		if !j.Active() {
			if done[key] >= n {
				continue
			}
			done[key]++
		}
		out = append(out, j)
	}
	return out
}

// ActiveJob is the job waiting or running for a repository id.
func (y *Syncer) ActiveJob(repoID string) (Job, bool) {
	y.mu.Lock()
	defer y.mu.Unlock()
	for _, id := range y.order {
		if j := y.jobs[id]; j.Repo == repoID && j.Active() {
			return j.Job, true
		}
	}
	return Job{}, false
}

// Checked is when the last scheduled sync of a repository found nothing new and so wrote
// no crawl run, since this process started; false when none has.
func (y *Syncer) Checked(repoID string) (time.Time, bool) {
	y.mu.Lock()
	defer y.mu.Unlock()
	t, ok := y.checked[repoID]
	return t, ok
}

// Next is when the schedule syncs a repository next, given its last crawl run or the
// last scheduled sync that found nothing new (Checked), whichever is later; zero when
// it has no schedule. A scheduled sync that failed is tried again after the interval or
// retryAfter, whichever is shorter.
func (y *Syncer) Next(repoID string, last lake.CrawlRunRow) time.Time {
	d := y.sched.interval(repoID)
	if d == 0 {
		return time.Time{}
	}
	from := micros(last.FinishedTS)
	y.mu.Lock()
	failed, ok := y.failed[repoID]
	if checked := y.checked[repoID]; checked.After(from) {
		from = checked
	}
	y.mu.Unlock()
	next := from.Add(d)
	if retry := failed.Add(min(d, retryAfter)); ok && retry.After(next) {
		next = retry
	}
	return next
}

// tick queues the scheduled syncs that are due.
func (y *Syncer) tick(now time.Time) {
	if !y.sched.active() {
		return
	}
	l, err := lake.Open(y.ctx, y.settings, lake.Read)
	if err != nil {
		return
	}
	defer func() { _ = l.Close() }()
	c, err := crawl.LoadCatalog(l)
	if err != nil {
		return
	}
	last, err := LastRuns(l)
	if err != nil {
		return
	}
	for _, repo := range c.Repos() {
		if y.sched.interval(repo.RepoID) == 0 || repo.RemovedRun != nil {
			continue
		}
		if next := y.Next(repo.RepoID, last[repo.RepoID]); now.Before(next) {
			continue
		}
		if _, err := y.sync(repo, TriggerSchedule); err != nil {
			y.opt.Logger.Warn().Err(err).Str("repository", repo.DisplayName).Msg("sync: the scheduled sync was not queued")
		}
	}
}
