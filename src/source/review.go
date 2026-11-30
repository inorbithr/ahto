package source

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
)

// GetReview asks the forge for the review that landed a commit. The answer is cached
// like the other answers of a manifest; a forge that fails is not cached.
func (s *Server) GetReview(ctx context.Context, req *sourcev1.GetReviewRequest) (*sourcev1.GetReviewResponse, error) {
	return cached(ctx, s, "GetReview", req.GetRepo(), req, func(_ *state, r *query.Repo) (*sourcev1.GetReviewResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		c, err := r.Commit(ctx, commit)
		if err != nil {
			return nil, err
		}
		rv, err := s.forge.Find(ctx, r.Row.DisplayName, string(commit), deref(c.Message))
		switch {
		case errors.Is(err, forge.ErrRateLimited):
			return nil, status.Error(codes.Unavailable, "the forge's rate limit is spent; try again later (a server with GH_TOKEN set has a higher limit)")
		case errors.Is(err, forge.ErrNotFound):
			return &sourcev1.GetReviewResponse{}, nil
		case err != nil:
			if ctx.Err() == nil {
				s.logger.Warn().Err(err).Str("repo", r.Row.DisplayName).Msg("source: review lookup failed")
			}
			return nil, status.Error(codes.Unavailable, "the forge did not answer")
		case rv == nil:
			return &sourcev1.GetReviewResponse{}, nil
		}
		return &sourcev1.GetReviewResponse{Review: reviewOf(rv, s.public.Load(), time.Now())}, nil
	})
}

func reviewOf(rv *forge.Review, hide bool, now time.Time) *sourcev1.Review {
	out := &sourcev1.Review{Kind: rv.Kind, Number: rv.Number, Url: rv.URL, Title: hidden(rv.Title, hide),
		State: rv.State, Author: hidden(rv.Author, hide), Fetched: timestamppb.New(now)}
	for _, p := range rv.Reviewers {
		out.Reviewers = append(out.Reviewers, &sourcev1.Reviewer{Name: hidden(p.Name, hide), Verdict: p.Verdict})
	}
	for _, m := range rv.Messages {
		out.Messages = append(out.Messages, &sourcev1.ReviewMessage{Author: hidden(m.Author, hide),
			Time: protocol.Stamp(m.Time), Body: hidden(m.Body, hide)})
	}
	for _, m := range rv.Comments {
		out.Comments = append(out.Comments, &sourcev1.ReviewComment{Author: hidden(m.Author, hide),
			Time: protocol.Stamp(m.Time), Path: m.Path, Line: lake.Int32(m.Line), Side: m.Side, Body: hidden(m.Body, hide)})
	}
	return out
}
