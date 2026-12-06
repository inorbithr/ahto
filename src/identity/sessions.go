package identity

import (
	"context"
	"encoding/hex"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

var errNoSession = status.Error(codes.Unauthenticated, "sign in first")

// signedIn is the caller's live session, or why there is none.
func (s *Service) signedIn(ctx context.Context) (*session, error) {
	if !s.on() {
		return nil, errOff
	}
	if cur, _ := s.current(ctx); cur != nil {
		return cur, nil
	}
	return nil, errNoSession
}

// GetSession is the caller's own session and person.
func (s *Service) GetSession(ctx context.Context, _ *identityv1.GetSessionRequest) (*identityv1.GetSessionResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	return &identityv1.GetSessionResponse{Session: s.sessionPB(cur, true), Person: s.personPB(cur.person)}, nil
}

// ListSessions is a person's sessions, newest first: the caller's own for an empty
// person_id. The gateway lets only an admin name another person.
func (s *Service) ListSessions(ctx context.Context, req *identityv1.ListSessionsRequest) (*identityv1.ListSessionsResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	size, from, err := paging.Args(req.GetPageSize(), req.GetPageToken(), 50, 200, paging.Of(req))
	if err != nil {
		return nil, err
	}
	person := req.GetPersonId()
	if person == "" {
		person = cur.person
	}
	all := s.sessions.of(person)
	resp := &identityv1.ListSessionsResponse{TotalSize: int64(len(all))}
	for _, one := range paging.Slice(all, from, size) {
		resp.Sessions = append(resp.Sessions, s.sessionPB(one, one == cur))
	}
	resp.NextPageToken = paging.Next(from, size, len(all), paging.Of(req))
	return resp, nil
}

// RevokeSession ends a session by its id. The gateway lets a member end only its own.
func (s *Service) RevokeSession(ctx context.Context, req *identityv1.RevokeSessionRequest) (*identityv1.RevokeSessionResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	id, ok := parseID(req.GetId())
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "id is a session id")
	}
	ended, err := s.sessions.end(id)
	switch {
	case err != nil:
		err = status.Error(codes.Internal, "the sessions were not stored")
	case !ended:
		err = status.Error(codes.NotFound, "no such session")
	}
	s.note("session.revoke", cur.person, hex.EncodeToString(cur.cred), hex.EncodeToString(id[:]), err)
	if err != nil {
		return nil, err
	}
	return &identityv1.RevokeSessionResponse{}, nil
}

// SignOut ends the caller's session and tells the gateway to clear its secret.
func (s *Service) SignOut(ctx context.Context, _ *identityv1.SignOutRequest) (*identityv1.SignOutResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.sessions.end(cur.id); err != nil {
		err = status.Error(codes.Internal, "the sessions were not stored")
		s.note("session.sign_out", cur.person, hex.EncodeToString(cur.cred), hex.EncodeToString(cur.id[:]), err)
		return nil, err
	}
	s.note("session.sign_out", cur.person, hex.EncodeToString(cur.cred), hex.EncodeToString(cur.id[:]), nil)
	_ = grpc.SetHeader(ctx, metadata.Pairs(protocol.MDSetSession, ""))
	return &identityv1.SignOutResponse{}, nil
}
