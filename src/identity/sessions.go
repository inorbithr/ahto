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

// callerSession is the session the caller sent, nil for none, and whether it is stale.
func (s *Service) callerSession(c *protocol.Caller) (*session, bool) {
	if c == nil || !c.HasSession {
		return nil, false
	}
	idle, life := s.limits()
	return s.session(c.Session, idle, life)
}

// SessionError says why the session c sent cannot make a call: the session is unknown or
// ended, its credential is revoked, or it is idle past its limit. A caller that sent no
// session, or a gateway with sign-in off, gets nil (the call decides what such a caller
// may do). An idle session is refused here too (errReauth): idleOK in authorize lets an
// idle session call GetSession and SignOut, but that does not cover MCP, and the 401 makes the
// helper sign in again. protocol.Options.SessionError uses it to answer an MCP request with an HTTP 401,
// which a client that fetches its headers from a command (Claude Code's headersHelper)
// reads as "get new headers"; a tool error in a 200 it never does.
func (s *Service) SessionError(c *protocol.Caller) error {
	if !s.on() || c == nil || !c.HasSession {
		return nil
	}
	cur, stale := s.callerSession(c)
	if cur == nil {
		return errNoSession
	}
	if _, ok := s.log.Snapshot().Credential(cur.cred); !ok {
		_, _ = s.sessions.end(cur.id)
		return errNoSession
	}
	if stale {
		return errReauth
	}
	return nil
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
	size, from, err := paging.Args(req, 50, 200)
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
	resp.NextPageToken = paging.Next(req, from, size, len(all))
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
