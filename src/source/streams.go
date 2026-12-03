package source

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/query"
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
	commit, err := commitArg(ctx, r, req.GetCommit())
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
	commit, err := commitArg(ctx, r, req.GetCommit())
	if err != nil {
		return err
	}
	lg, err := r.Logins(ctx)
	if err != nil {
		return grpcError(err)
	}
	hide := s.public.Load()
	var sent int64
	after := ""
	for {
		if err := s.ctx.Err(); err != nil {
			return grpcError(err)
		}
		commits, next, err := r.History(ctx, commit, req.GetPath(), after, chunk, rg, false)
		if err != nil {
			return grpcError(err)
		}
		ids := make([]string, len(commits))
		for i := range commits {
			ids[i] = commits[i].Commit
		}
		counts, err := r.ChangeCounts(ctx, ids, req.GetPaths(), req.GetPath())
		if err != nil {
			return grpcError(err)
		}
		msg := &sourcev1.StreamHistoryResponse{Commits: make([]*sourcev1.HistoryCommit, 0, len(commits)), Done: next == ""}
		for i := range commits {
			n := counts[commits[i].Commit]
			msg.Commits = append(msg.Commits, &sourcev1.HistoryCommit{Commit: commitSummary(&commits[i], hide, lg),
				Changed: n.Changed, Added: n.Added, Deleted: n.Deleted, Paths: n.Paths, PathsCut: n.Cut})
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

// lapsePart is the most changes a StreamTimeLapse message carries; a bigger frame comes
// in parts. A variable so a test can make parts small.
var lapsePart = 2000

// lapseFirst is how many frames StreamTimeLapse reads before the rest, so the first
// frames of a long history arrive before the rest is read. A variable for the tests.
var lapseFirst int64 = 16

// lapseEntries is how many whole time-lapses a state keeps, and lapseKept the most
// changes one may hold to be kept (golang/go by month has 166,281, 2026-11-25).
const (
	lapseEntries = 16
	lapseKept    = 1_000_000
)

// lapseCall is what both answers of a time-lapse need, StreamTimeLapse and its Arrow
// form (lapse_arrow.go): the state, the repository, the arguments and the key of the
// answer in st.lapses. release gives back the state.
type lapseCall struct {
	st      *state
	release func()
	r       *query.Repo
	commit  git.OID
	rg      query.Range
	key     string
}

// lapseCall reads req for an answer in format. from_commit becomes the start of the
// window, the author time of that commit.
func (s *Server) lapseCall(ctx context.Context, req *sourcev1.StreamTimeLapseRequest, format string) (*lapseCall, error) {
	rg, err := rangeArg(req.GetSince(), req.GetUntil())
	if err != nil {
		return nil, err
	}
	if req.GetFromCommit() != "" && req.GetSince() != nil {
		return nil, status.Error(codes.InvalidArgument, "from_commit and since both start the window; give one")
	}
	key, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return nil, grpcError(err)
	}
	st, release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	r, err := st.repo(req.GetRepo())
	var commit, from git.OID
	if err == nil {
		commit, err = commitArg(ctx, r, req.GetCommit())
	}
	if err == nil && req.GetFromCommit() != "" {
		from, err = commitArg(ctx, r, req.GetFromCommit())
	}
	if err == nil && from != "" {
		var c query.Commit
		if c, err = r.Commit(ctx, from); err != nil {
			err = grpcError(err)
		} else if c.Author.TS == nil {
			err = status.Errorf(codes.InvalidArgument, "from_commit %s has no author time", from)
		} else {
			rg.Since = time.Unix(*c.Author.TS, 0)
		}
	}
	if err != nil {
		release()
		return nil, err
	}
	// lapsePart and lapseFirst are in the key only for the tests, which change them.
	k := fmt.Sprint(format, "\x00", r.Row.RepoID, "\x00", lapsePart, "\x00", lapseFirst, "\x00", string(key))
	return &lapseCall{st: st, release: release, r: r, commit: commit, rg: rg, key: k}, nil
}

// StreamTimeLapse streams the time-lapse of a path: one frame per bucket, oldest first,
// each with what the bucket changed. It reads the first lapseFirst frames, then the rest;
// a time-lapse sent once is kept and sent again from memory for the same manifest.
func (s *Server) StreamTimeLapse(req *sourcev1.StreamTimeLapseRequest, stream grpc.ServerStreamingServer[sourcev1.StreamTimeLapseResponse]) error {
	part := lapsePart
	ctx := stream.Context()
	lc, err := s.lapseCall(ctx, req, "json")
	if err != nil {
		return err
	}
	defer lc.release()
	st, r, commit, rg, k := lc.st, lc.r, lc.commit, lc.rg, lc.key
	if v, ok := st.lapses.get(k); ok {
		for _, msg := range v.([]*sourcev1.StreamTimeLapseResponse) {
			if err := stream.Send(msg); err != nil {
				return err
			}
		}
		return nil
	}
	// msg is the part being filled; it is sent when full, at the end of its frame (then
	// with frame_end set) or at the end. sent keeps every message for the cache.
	var msg *sourcev1.StreamTimeLapseResponse
	var sent []*sourcev1.StreamTimeLapseResponse
	changes := 0
	send := func(end, done bool) error {
		msg.FrameEnd, msg.Done = end, done
		if err := stream.Send(msg); err != nil {
			return err
		}
		if changes <= lapseKept {
			sent = append(sent, msg)
		}
		msg = nil
		return s.ctx.Err()
	}
	var frames int64
	each := func(fr query.Frames) error {
		return r.EachTimeLapse(ctx, commit, req.GetPath(), req.GetBucket(), rg, fr, func(row query.TimeLapseRow) error {
			frames = row.Frames
			if msg != nil && (msg.Frame != row.Frame || len(msg.Changes) == part) {
				if err := send(msg.Frame != row.Frame, false); err != nil {
					return err
				}
			}
			if msg == nil {
				msg = &sourcev1.StreamTimeLapseResponse{Start: timestamppb.New(time.Unix(row.Start, 0)), Commit: row.Commit,
					Commits: row.Commits, Authors: row.Authors, Frame: row.Frame, Frames: row.Frames, Changes: []*sourcev1.TimeLapseChange{}}
			}
			if c := row.Change; c != nil {
				changes++
				msg.Changes = append(msg.Changes, &sourcev1.TimeLapseChange{Path: c.Path, Status: c.Status, Size: c.Size,
					Lines: c.Lines, Language: c.Language, Role: c.Role})
			}
			return nil
		})
	}
	if err := each(query.Frames{Last: lapseFirst}); err != nil {
		return grpcError(err)
	}
	if frames > lapseFirst {
		// The first window ends at a frame's end, so its last frame goes out now.
		if err := send(true, false); err != nil {
			return err
		}
		if err := each(query.Frames{First: lapseFirst + 1}); err != nil {
			return grpcError(err)
		}
	}
	if msg == nil {
		msg = &sourcev1.StreamTimeLapseResponse{}
		if err := send(false, true); err != nil {
			return err
		}
	} else if err := send(true, true); err != nil {
		return err
	}
	if changes <= lapseKept {
		st.lapses.add(k, sent)
	}
	return nil
}

// maxActivityPaths is the most paths one StreamActivity or StreamUpkeep asks for.
const maxActivityPaths = 1000

// streamPaths checks the paths of a stream over several paths; none is the root alone.
func streamPaths(paths []string) ([]string, error) {
	if len(paths) > maxActivityPaths {
		return nil, status.Errorf(codes.InvalidArgument, "%d paths; at most %d", len(paths), maxActivityPaths)
	}
	if len(paths) == 0 {
		return []string{""}, nil
	}
	return paths, nil
}

// StreamActivity streams the activity of several paths, one message per path, each the
// answer GetActivity gives for it (and keeps in its cache).
func (s *Server) StreamActivity(req *sourcev1.StreamActivityRequest, stream grpc.ServerStreamingServer[sourcev1.StreamActivityResponse]) error {
	paths, err := streamPaths(req.GetPaths())
	if err != nil {
		return err
	}
	ctx := stream.Context()
	for i, p := range paths {
		a, err := s.GetActivity(ctx, &sourcev1.GetActivityRequest{Repo: req.GetRepo(), Commit: req.GetCommit(), Path: p,
			Bucket: req.GetBucket(), Since: req.GetSince(), Until: req.GetUntil()})
		if err != nil {
			return err
		}
		if err := stream.Send(&sourcev1.StreamActivityResponse{Path: p, Buckets: a.GetBuckets(), Sent: int64(i + 1),
			Total: int64(len(paths)), Done: i == len(paths)-1}); err != nil {
			return err
		}
		if err := s.ctx.Err(); err != nil {
			return grpcError(err)
		}
	}
	return nil
}

// StreamUpkeep streams the upkeep of several paths, one message per path, each the answer
// GetUpkeep gives for it (and keeps in its cache), all at one moment.
func (s *Server) StreamUpkeep(req *sourcev1.StreamUpkeepRequest, stream grpc.ServerStreamingServer[sourcev1.StreamUpkeepResponse]) error {
	paths, err := streamPaths(req.GetPaths())
	if err != nil {
		return err
	}
	asOf := req.GetAsOf()
	if asOf == nil {
		asOf = timestamppb.New(time.Now().UTC().Truncate(time.Minute))
	}
	ctx := stream.Context()
	for i, p := range paths {
		u, err := s.GetUpkeep(ctx, &sourcev1.GetUpkeepRequest{Repo: req.GetRepo(), Commit: req.GetCommit(), Path: p, AsOf: asOf})
		if err != nil {
			return err
		}
		if err := stream.Send(&sourcev1.StreamUpkeepResponse{Path: p, Upkeep: u, Sent: int64(i + 1),
			Total: int64(len(paths)), Done: i == len(paths)-1}); err != nil {
			return err
		}
		if err := s.ctx.Err(); err != nil {
			return grpcError(err)
		}
	}
	return nil
}

// fileStat is the answer form of a file of FileStats; ListFileStats and StreamFileStats
// share it.
func fileStat(f query.FileStat) *sourcev1.FileStat {
	return &sourcev1.FileStat{Path: f.Path, Kind: f.Kind, Size: f.Size, Lines: f.Lines,
		Language: deref(f.Language), Commits: f.Commits, Authors: f.Authors, LastCommit: deref(f.LastCommit),
		LastTime: unixTime(f.LastTime), Role: f.Role}
}
