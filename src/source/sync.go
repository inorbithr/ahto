package source

import (
	"context"
	"errors"
	"slices"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/syncer"
)

// The sync RPCs hand the work to the server's syncer (src/syncer): adding and syncing are
// jobs, answered at once with the job; GetSyncJob and ListSyncJobs say how they went.

// AddRepository crawls a git URL or, when the server allows it, a folder on its machine.
func (s *Server) AddRepository(_ context.Context, req *sourcev1.AddRepositoryRequest) (*sourcev1.AddRepositoryResponse, error) {
	r := syncer.AddRequest{URL: req.GetUrl(), Depth: int(req.GetDepth()), Branches: req.GetBranches(), Tags: req.GetTags(),
		AllBranches: req.GetAllBranches()}
	if req.SyncIntervalSeconds != nil {
		d := time.Duration(req.GetSyncIntervalSeconds()) * time.Second
		r.Interval = &d
	}
	j, err := s.sync.Add(r)
	if err != nil {
		return nil, StatusOf(err)
	}
	return &sourcev1.AddRepositoryResponse{Job: syncJob(j)}, nil
}

// maxSyncWait is the longest SyncRepository waits for its job.
const maxSyncWait = 600 * time.Second

// SyncRepository fetches a repository again now; a sync already waiting or running is
// returned instead of a second one. With wait_seconds it answers once the job finished,
// or as it is when the wait ends, and a finished job's rows are what the next read sees.
func (s *Server) SyncRepository(ctx context.Context, req *sourcev1.SyncRepositoryRequest) (*sourcev1.SyncRepositoryResponse, error) {
	j, err := s.sync.Sync(ctx, req.GetRepo())
	if err != nil {
		return nil, StatusOf(err)
	}
	if w := min(time.Duration(req.GetWaitSeconds())*time.Second, maxSyncWait); w > 0 {
		j = s.waitJob(ctx, j, w)
		if j.State == syncer.StateDone {
			_ = s.refresh(ctx)
		}
	}
	return &sourcev1.SyncRepositoryResponse{Job: syncJob(j)}, nil
}

// waitJob waits up to d for j to finish and answers it as it is then.
func (s *Server) waitJob(ctx context.Context, j syncer.Job, d time.Duration) syncer.Job {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		// Changed is taken before Job, so a change between the two wakes the next round.
		changed := s.sync.Changed()
		cur, ok := s.sync.Job(j.ID)
		if !ok {
			return j
		}
		if j = cur; !j.Active() {
			return j
		}
		select {
		case <-changed:
		case <-t.C:
			return j
		case <-ctx.Done():
			return j
		case <-s.ctx.Done():
			return j
		}
	}
}

// RemoveRepository takes a repository out of the lake and drops its schedule.
func (s *Server) RemoveRepository(ctx context.Context, req *sourcev1.RemoveRepositoryRequest) (*sourcev1.RemoveRepositoryResponse, error) {
	repo, err := s.sync.Remove(ctx, req.GetRepo())
	if err != nil {
		return nil, StatusOf(err)
	}
	_ = s.refresh(ctx)
	return &sourcev1.RemoveRepositoryResponse{Id: repo.RepoID, Name: repo.DisplayName}, nil
}

// SetSyncSchedule sets how often a repository is synced; 0 turns the schedule off.
func (s *Server) SetSyncSchedule(ctx context.Context, req *sourcev1.SetSyncScheduleRequest) (*sourcev1.SetSyncScheduleResponse, error) {
	row, err := s.sync.SetInterval(ctx, req.GetRepo(), time.Duration(req.GetIntervalSeconds())*time.Second)
	if err != nil {
		return nil, StatusOf(err)
	}
	var st *state
	if cur, release, err := s.acquire(ctx); err == nil {
		defer release()
		st = cur
	}
	repo, err := s.repository(ctx, st, row)
	if err != nil {
		return nil, StatusOf(err)
	}
	return &sourcev1.SetSyncScheduleResponse{Repository: repo}, nil
}

// GetSyncJob returns one job the server remembers.
func (s *Server) GetSyncJob(_ context.Context, req *sourcev1.GetSyncJobRequest) (*sourcev1.GetSyncJobResponse, error) {
	j, ok := s.sync.Job(req.GetId())
	if !ok {
		return nil, status.Errorf(codes.NotFound, "no sync job %q (the server keeps the last jobs since it started)", req.GetId())
	}
	return &sourcev1.GetSyncJobResponse{Job: syncJob(j)}, nil
}

// ListSyncJobs lists the jobs the server remembers, newest first, of one repository when
// repo is set.
func (s *Server) ListSyncJobs(ctx context.Context, req *sourcev1.ListSyncJobsRequest) (*sourcev1.ListSyncJobsResponse, error) {
	id, err := s.jobsRepo(ctx, req.GetRepo())
	if err != nil {
		return nil, err
	}
	out := &sourcev1.ListSyncJobsResponse{}
	for _, j := range syncer.Recent(s.sync.Jobs(id), int(req.GetPerRepo())) {
		out.Jobs = append(out.Jobs, syncJob(j))
	}
	return out, nil
}

// WatchSyncJobs streams the jobs ListSyncJobs lists, then what changes in them: each
// message has the jobs that are new or changed and the ids of the jobs the server forgot.
func (s *Server) WatchSyncJobs(req *sourcev1.WatchSyncJobsRequest, stream grpc.ServerStreamingServer[sourcev1.WatchSyncJobsResponse]) error {
	ctx := stream.Context()
	id, err := s.jobsRepo(ctx, req.GetRepo())
	if err != nil {
		return err
	}
	var seen map[string]*sourcev1.SyncJob
	for {
		// Changed is taken before Jobs, so a change between the two wakes the next round.
		changed := s.sync.Changed()
		jobs := syncer.Recent(s.sync.Jobs(id), int(req.GetPerRepo()))
		msg := &sourcev1.WatchSyncJobsResponse{Reset_: seen == nil}
		now := make(map[string]*sourcev1.SyncJob, len(jobs))
		for _, j := range jobs {
			p := syncJob(j)
			now[j.ID] = p
			if msg.Reset_ || !proto.Equal(seen[j.ID], p) {
				msg.Jobs = append(msg.Jobs, p)
			}
		}
		for old := range seen {
			if _, ok := now[old]; !ok {
				msg.Removed = append(msg.Removed, old)
			}
		}
		slices.Sort(msg.Removed)
		seen = now
		if msg.Reset_ || len(msg.Jobs) > 0 || len(msg.Removed) > 0 {
			if err := stream.Send(msg); err != nil {
				return err
			}
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil
		case <-s.ctx.Done():
			return nil
		}
	}
}

// jobsRepo is the repository id the jobs of repo are kept under: repo itself when it is
// empty or names no repository (an add job has no repository until its crawl starts).
func (s *Server) jobsRepo(ctx context.Context, repo string) (string, error) {
	if repo == "" {
		return "", nil
	}
	row, err := s.sync.Find(ctx, repo)
	switch {
	case err == nil:
		return row.RepoID, nil
	case errors.Is(err, syncer.ErrNotFound):
		return repo, nil
	}
	return "", StatusOf(err)
}

// repository is a repository row with what the state and the syncer know of it; st may be
// nil when the lake is not readable.
func (s *Server) repository(ctx context.Context, st *state, row lake.RepositoryRow) (*sourcev1.Repository, error) {
	repo := &sourcev1.Repository{Id: row.RepoID, Name: row.DisplayName, IdentityKey: row.IdentityKey, ObjectFormat: row.ObjectFormat,
		SyncIntervalSeconds: int64(s.sync.Interval(row.RepoID) / time.Second)}
	var last lake.CrawlRunRow
	if st != nil {
		if r, ok := st.repos[row.RepoID]; ok {
			repo.LastSnapshot = r.Snapshot
			// A head still loading after a start is not read here: the board lists it
			// without its default branch until it is in.
			if st.warmOf(row.RepoID, "") == nil {
				var err error
				if repo.DefaultBranch, err = r.DefaultBranch(ctx); err != nil {
					return nil, err
				}
			}
		}
		if run, ok := st.last[row.RepoID]; ok {
			last = run
			repo.LastSyncTime, repo.LastSyncStatus = micros(run.FinishedTS), run.Status
		}
	}
	// A scheduled sync that found nothing new wrote no run; it is still the last sync.
	if at, ok := s.sync.Checked(row.RepoID); ok && (repo.LastSyncTime == nil || at.After(repo.LastSyncTime.AsTime())) {
		repo.LastSyncTime, repo.LastSyncStatus = timestamppb.New(at), crawl.StatusUnchanged
	}
	if next := s.sync.Next(row.RepoID, last); !next.IsZero() {
		repo.NextSyncTime = timestamppb.New(next)
	}
	if j, ok := s.sync.ActiveJob(row.RepoID); ok {
		repo.SyncJob = syncJob(j)
	}
	return repo, nil
}

func syncJob(j syncer.Job) *sourcev1.SyncJob {
	out := &sourcev1.SyncJob{Id: j.ID, Kind: j.Kind, Trigger: j.Trigger, Input: j.Input, IdentityKey: j.IdentityKey, Repo: j.Repo, RepoName: j.RepoName,
		State: j.State, Stage: j.Stage, QueueTime: protocol.Stamp(j.Queued), StartTime: protocol.Stamp(j.Started), FinishTime: protocol.Stamp(j.Finished), Error: j.Error}
	if st := j.Step; st != nil {
		out.Step = &sourcev1.SyncStep{Name: st.Name, Done: st.Done, Total: st.Total, Detail: st.Detail, StartTime: protocol.Stamp(st.Started)}
	}
	if r := j.Result; r != nil {
		out.Result = &sourcev1.SyncResult{RunId: r.RunID, SnapshotId: r.SnapshotID, Status: r.Status, RefsSelected: lake.Int32(r.RefsSelected),
			NewCommits: r.NewCommits, NewTrees: r.NewTrees, NewBlobs: r.NewBlobs, NewTags: r.NewTags, NewChanges: r.NewChanges,
			NewFileVersions: r.NewFileVersions, Warning: r.Warning}
	}
	return out
}

// micros is a crawl_runs time (Unix microseconds) as a Timestamp; zero is nil.
func micros(us int64) *timestamppb.Timestamp {
	if us == 0 {
		return nil
	}
	return timestamppb.New(time.UnixMicro(us))
}
