package source

import (
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/0x19/ahto/src/pb/ahto/source/v1"
	"github.com/0x19/ahto/src/query"
)

// The streaming rpcs of the boards (owner, 2026-11-24: "stream the bytes, build on the
// fly"). Each sends its answer in chunks as the lake reads it, so a client draws the
// first chunk while the rest is still read, and each ends with a message that has done
// set. The unary rpcs they mirror stay.

// chunkArg is the size of a chunk: def for 0, at most max.
func chunkArg(chunk int32, def, max int) (int, error) {
	switch {
	case chunk == 0:
		return def, nil
	case chunk < 0 || int(chunk) > max:
		return 0, status.Errorf(codes.InvalidArgument, "chunk %d is outside 0 to %d", chunk, max)
	}
	return int(chunk), nil
}

// StreamFileStats streams the files of a commit with their history counts.
func (s *Server) StreamFileStats(req *sourcev1.StreamFileStatsRequest, stream grpc.ServerStreamingServer[sourcev1.StreamFileStatsResponse]) error {
	chunk, err := chunkArg(req.GetChunk(), 2000, 5000)
	if err != nil {
		return err
	}
	commit, err := commitArg(req.GetCommit())
	if err != nil {
		return err
	}
	ctx := stream.Context()
	st, release, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	r, err := st.repo(req.GetRepo())
	if err != nil {
		return err
	}
	msg := &sourcev1.StreamFileStatsResponse{}
	err = r.EachFileStat(ctx, commit, req.GetPath(), 0, func(f query.FileStat, total int64) error {
		msg.Files = append(msg.Files, fileStat(f))
		msg.Sent++
		msg.Total = total
		if len(msg.Files) < chunk {
			return nil
		}
		if err := stream.Send(msg); err != nil {
			return err
		}
		msg = &sourcev1.StreamFileStatsResponse{Sent: msg.Sent, Total: msg.Total}
		return s.ctx.Err()
	})
	if err != nil {
		return grpcError(err)
	}
	msg.Done = true
	return stream.Send(msg)
}

// StreamHistory streams the first-parent commits that change a path, each with how much
// it changed.
func (s *Server) StreamHistory(req *sourcev1.StreamHistoryRequest, stream grpc.ServerStreamingServer[sourcev1.StreamHistoryResponse]) error {
	chunk, err := chunkArg(req.GetChunk(), 500, 2000)
	if err != nil {
		return err
	}
	commit, err := commitArg(req.GetCommit())
	if err != nil {
		return err
	}
	rg, err := rangeArg(req.GetSince(), req.GetUntil())
	if err != nil {
		return err
	}
	ctx := stream.Context()
	st, release, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	r, err := st.repo(req.GetRepo())
	if err != nil {
		return err
	}
	hide := s.public.Load()
	var sent int64
	after := ""
	for {
		if err := s.ctx.Err(); err != nil {
			return grpcError(err)
		}
		commits, next, err := r.History(ctx, commit, req.GetPath(), after, chunk, rg)
		if err != nil {
			return grpcError(err)
		}
		ids := make([]string, len(commits))
		for i := range commits {
			ids[i] = commits[i].Commit
		}
		counts, err := r.ChangeCounts(ctx, ids)
		if err != nil {
			return grpcError(err)
		}
		msg := &sourcev1.StreamHistoryResponse{Commits: make([]*sourcev1.HistoryCommit, 0, len(commits)), Done: next == ""}
		for i := range commits {
			n := counts[commits[i].Commit]
			msg.Commits = append(msg.Commits, &sourcev1.HistoryCommit{Commit: commitSummary(&commits[i], hide),
				Changed: n.Changed, Added: n.Added, Deleted: n.Deleted})
		}
		sent += int64(len(commits))
		msg.Sent = sent
		if err := stream.Send(msg); err != nil {
			return err
		}
		if msg.Done {
			return nil
		}
		after = next
	}
}

// fileStat is the answer form of a file of FileStats; ListFileStats and StreamFileStats
// share it.
func fileStat(f query.FileStat) *sourcev1.FileStat {
	return &sourcev1.FileStat{Path: f.Path, Kind: f.Kind, Size: f.Size, Lines: f.Lines,
		Language: deref(f.Language), Commits: f.Commits, Authors: f.Authors, LastCommit: deref(f.LastCommit),
		LastTime: unixTime(f.LastTime), Role: f.Role}
}
