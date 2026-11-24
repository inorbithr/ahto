package source

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/0x19/ahto/src/lake"
	sourcev1 "github.com/0x19/ahto/src/pb/ahto/source/v1"
	"github.com/0x19/ahto/src/syncer"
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
		return nil, grpcError(err)
	}
	return &sourcev1.AddRepositoryResponse{Job: syncJob(j)}, nil
}

// SyncRepository fetches a repository again now; a sync already waiting or running is
// returned instead of a second one.
func (s *Server) SyncRepository(ctx context.Context, req *sourcev1.SyncRepositoryRequest) (*sourcev1.SyncRepositoryResponse, error) {
	j, err := s.sync.Sync(ctx, req.GetRepo())
	if err != nil {
		return nil, grpcError(err)
	}
	return &sourcev1.SyncRepositoryResponse{Job: syncJob(j)}, nil
}

// RemoveRepository takes a repository out of the lake and drops its schedule.
func (s *Server) RemoveRepository(ctx context.Context, req *sourcev1.RemoveRepositoryRequest) (*sourcev1.RemoveRepositoryResponse, error) {
	repo, err := s.sync.Remove(ctx, req.GetRepo())
	if err != nil {
		return nil, grpcError(err)
	}
	_ = s.refresh(ctx)
	return &sourcev1.RemoveRepositoryResponse{Id: repo.RepoID, Name: repo.DisplayName}, nil
}

// SetSyncSchedule sets how often a repository is synced; 0 turns the schedule off.
func (s *Server) SetSyncSchedule(ctx context.Context, req *sourcev1.SetSyncScheduleRequest) (*sourcev1.SetSyncScheduleResponse, error) {
	row, err := s.sync.SetInterval(ctx, req.GetRepo(), time.Duration(req.GetIntervalSeconds())*time.Second)
	if err != nil {
		return nil, grpcError(err)
	}
	var st *state
	if cur, release, err := s.acquire(ctx); err == nil {
		defer release()
		st = cur
	}
	repo, err := s.repository(ctx, st, row)
	if err != nil {
		return nil, grpcError(err)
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
	id := req.GetRepo()
	if id != "" {
		row, err := s.sync.Find(ctx, id)
		switch {
		case err == nil:
			id = row.RepoID
		case !errors.Is(err, syncer.ErrNotFound):
			return nil, grpcError(err)
		}
	}
	out := &sourcev1.ListSyncJobsResponse{}
	for _, j := range s.sync.Jobs(id) {
		out.Jobs = append(out.Jobs, syncJob(j))
	}
	return out, nil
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
			var err error
			if repo.DefaultBranch, err = r.DefaultBranch(ctx); err != nil {
				return nil, err
			}
		}
		if run, ok := st.last[row.RepoID]; ok {
			last = run
			repo.LastSyncTime, repo.LastSyncStatus = micros(run.FinishedTS), run.Status
		}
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
	out := &sourcev1.SyncJob{Id: j.ID, Kind: j.Kind, Trigger: j.Trigger, Input: j.Input, Repo: j.Repo, RepoName: j.RepoName,
		State: j.State, Stage: j.Stage, QueueTime: stamp(j.Queued), StartTime: stamp(j.Started), FinishTime: stamp(j.Finished), Error: j.Error}
	if st := j.Step; st != nil {
		out.Step = &sourcev1.SyncStep{Name: st.Name, Done: st.Done, Total: st.Total, Detail: st.Detail, StartTime: stamp(st.Started)}
	}
	if r := j.Result; r != nil {
		out.Result = &sourcev1.SyncResult{RunId: r.RunID, SnapshotId: r.SnapshotID, Status: r.Status, RefsSelected: lake.Int32(r.RefsSelected),
			NewCommits: r.NewCommits, NewTrees: r.NewTrees, NewBlobs: r.NewBlobs, NewTags: r.NewTags, NewChanges: r.NewChanges,
			NewFileVersions: r.NewFileVersions, Warning: r.Warning}
	}
	return out
}

// stamp is t as a Timestamp; the zero time is nil.
func stamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

// micros is a crawl_runs time (Unix microseconds) as a Timestamp; zero is nil.
func micros(us int64) *timestamppb.Timestamp {
	if us == 0 {
		return nil
	}
	return timestamppb.New(time.UnixMicro(us))
}
