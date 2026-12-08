package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"iter"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var errLastAdmin = status.Error(codes.FailedPrecondition, "the network keeps at least one admin: grant admin to another person first")

// roleBits is the role bit the API's role names: admin or member.
func roleBits(r identityv1.Role) (p2p.RoleSet, bool) {
	switch r {
	case identityv1.Role_ROLE_ADMIN:
		return RoleAdmin, true
	case identityv1.Role_ROLE_MEMBER:
		return RoleMember, true
	}
	return 0, false
}

// grantSet is the role set a request names: its role, its grants by name, or both
// together (atlas/rfc/0047). It is an InvalidArgument when neither names a grant.
func grantSet(r identityv1.Role, names []string, what string) (p2p.RoleSet, error) {
	set, err := grantBits(names)
	if err != nil {
		return 0, err
	}
	if b, ok := roleBits(r); ok {
		set |= b
	} else if r != identityv1.Role_ROLE_UNSPECIFIED || set == 0 {
		return 0, status.Errorf(codes.InvalidArgument, "%s names the role admin or member, or grants by name", what)
	}
	return set, nil
}

// rolePB is the role the API shows for roles: admin when it holds admin, member when it
// holds read, and none for write grants alone, which `grants` names (atlas/rfc/0047, P5).
func rolePB(roles p2p.RoleSet) identityv1.Role {
	switch {
	case roles&RoleAdmin != 0:
		return identityv1.Role_ROLE_ADMIN
	case roles&RoleMember != 0:
		return identityv1.Role_ROLE_MEMBER
	}
	return identityv1.Role_ROLE_UNSPECIFIED
}

// principal is how the log names the principal id: a workload by its peer id's bytes, a
// person by the id as it is.
func principal(id string) []byte {
	if pid, err := peer.Decode(id); err == nil {
		return []byte(pid)
	}
	return []byte(id)
}

// logEntry is one entry of the log as a walker sees it: its bytes, its hash, and the parse
// of it, nil when the bytes do not parse.
type logEntry struct {
	raw []byte
	h   [sha256.Size]byte
	e   p2p.EntryV2
	err error
}

// walkLog is the entries of log from index n on, in order: the one walker of the log, shared by
// find and the audit index (netIndex.read).
func walkLog(log *p2p.LogV2, n uint64) iter.Seq[logEntry] {
	return func(yield func(logEntry) bool) {
		for _, raw := range log.Since(n) {
			e, err := p2p.ParseV2(raw)
			if !yield(logEntry{raw: raw, h: sha256.Sum256(raw), e: e, err: err}) {
				return
			}
		}
	}
}

// find is the last entry of the log that match takes, with its hash. An admin call reads
// the whole log; nothing on a request path does.
func (s *Service) find(match func(e p2p.EntryV2, h [32]byte) bool) (p2p.EntryV2, [32]byte, bool) {
	var found p2p.EntryV2
	var fh [32]byte
	ok := false
	for w := range walkLog(s.log, 0) {
		if w.err == nil && match(w.e, w.h) {
			found, fh, ok = w.e, w.h, true
		}
	}
	return found, fh, ok
}

// GrantRole gives a person or a workload a role, network-wide or on the resources a glob
// matches. The gateway lets only an admin call it.
func (s *Service) GrantRole(ctx context.Context, req *identityv1.GrantRoleRequest) (*identityv1.GrantRoleResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	if req.GetPrincipalId() == "" {
		return nil, status.Error(codes.InvalidArgument, "a grant names a principal")
	}
	roles, err := grantSet(req.GetRole(), req.GetGrants(), "a grant")
	if err != nil {
		return nil, err
	}
	if roles&(RoleTasksWrite|RoleRunsDispatch) != 0 && req.GetResource() != "" {
		// A task or an agent request names no repository, so a scoped grant of either would
		// allow nothing (atlas/rfc/0047, D3).
		return nil, status.Error(codes.InvalidArgument, "tasks.write and runs.dispatch are network-wide: leave resource empty")
	}
	raw, err := s.write(p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(roles), F: [][]byte{principal(req.GetPrincipalId()), []byte(req.GetResource())}}, cur.cred, "")
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(raw)
	return &identityv1.GrantRoleResponse{Grant: &identityv1.Grant{
		Id: hex.EncodeToString(h[:]), PrincipalId: req.GetPrincipalId(), Role: rolePB(roles), Resource: req.GetResource(), Grants: grantNames(roles),
	}}, nil
}

// RevokeRole takes back one grant, by the grant's id; roles another grant gives stay. Admin taken from the
// last person who holds it is refused when the entry applies. The gateway lets only an
// admin call it.
func (s *Service) RevokeRole(ctx context.Context, req *identityv1.RevokeRoleRequest) (*identityv1.RevokeRoleResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	d, err := s.ungrant(req.GetGrantId())
	if err != nil {
		return nil, err
	}
	if _, err := s.write(d, cur.cred, ""); err != nil {
		return nil, err
	}
	return &identityv1.RevokeRoleResponse{}, nil
}

// ungrant is the entry that takes back the grant whose id is grantID.
func (s *Service) ungrant(grantID string) (p2p.Draft, error) {
	id, err := hex.DecodeString(grantID)
	if err != nil || len(id) != sha256.Size {
		return p2p.Draft{}, status.Error(codes.InvalidArgument, "a grant id is the hex SHA-256 of its entry")
	}
	g, _, ok := s.find(func(e p2p.EntryV2, h [32]byte) bool { return e.Kind == p2p.KindGrant && h == [32]byte(id) })
	if !ok {
		return p2p.Draft{}, status.Error(codes.NotFound, "no such grant")
	}
	return p2p.Draft{Kind: p2p.KindUngrant, F: [][]byte{g.F[0], id}}, nil
}
