package identity

import (
	"context"
	"strconv"

	identityv1 "github.com/0x19/ahto/src/pb/ahto/identity/v1"
	"github.com/0x19/ahto/src/protocol"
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
	if cur := s.current(ctx); cur != nil {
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
	return &identityv1.GetSessionResponse{Session: s.sessionPB(cur, true), Person: &identityv1.Person{Id: cur.person}}, nil
}

// ListSessions is a person's sessions, newest first: the caller's own for an empty
// person_id. The gateway lets only an admin name another person.
func (s *Service) ListSessions(ctx context.Context, req *identityv1.ListSessionsRequest) (*identityv1.ListSessionsResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	size := int(req.GetPageSize())
	switch {
	case size == 0:
		size = 50
	case size < 0 || size > 200:
		return nil, status.Error(codes.InvalidArgument, "page_size is 1 to 200")
	}
	from := 0
	if t := req.GetPageToken(); t != "" {
		if from, err = strconv.Atoi(t); err != nil || from < 0 {
			return nil, status.Error(codes.InvalidArgument, "page_token is not one this node gave")
		}
	}
	person := req.GetPersonId()
	if person == "" {
		person = cur.person
	}
	all := s.sessions.of(person)
	resp := &identityv1.ListSessionsResponse{TotalSize: int64(len(all))}
	for i := from; i < len(all) && i < from+size; i++ {
		resp.Sessions = append(resp.Sessions, s.sessionPB(all[i], all[i] == cur))
	}
	if from+size < len(all) {
		resp.NextPageToken = strconv.Itoa(from + size)
	}
	return resp, nil
}

// RevokeSession ends a session by its id. The gateway lets a member end only its own.
func (s *Service) RevokeSession(ctx context.Context, req *identityv1.RevokeSessionRequest) (*identityv1.RevokeSessionResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	id, ok := parseID(req.GetId())
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "id is a session id")
	}
	ended, err := s.sessions.end(id)
	switch {
	case err != nil:
		return nil, status.Error(codes.Internal, "the sessions were not stored")
	case !ended:
		return nil, status.Error(codes.NotFound, "no such session")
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
		return nil, status.Error(codes.Internal, "the sessions were not stored")
	}
	_ = grpc.SetHeader(ctx, metadata.Pairs(protocol.MDSetSession, ""))
	return &identityv1.SignOutResponse{}, nil
}
