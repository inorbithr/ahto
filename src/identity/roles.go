package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/0x19/ahto/src/p2p"
	identityv1 "github.com/0x19/ahto/src/pb/ahto/identity/v1"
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

// rolePB is the role the API shows for roles: admin when it holds admin.
func rolePB(roles p2p.RoleSet) identityv1.Role {
	if roles&RoleAdmin != 0 {
		return identityv1.Role_ROLE_ADMIN
	}
	return identityv1.Role_ROLE_MEMBER
}

// principal is how the log names the principal id: a workload by its peer id's bytes, a
// person by the id as it is.
func principal(id string) []byte {
	if pid, err := peer.Decode(id); err == nil {
		return []byte(pid)
	}
	return []byte(id)
}

// find is the last entry of the log that match takes, with its hash. An admin call reads
// the whole log; nothing on a request path does.
func (s *Service) find(match func(e p2p.EntryV2, h [32]byte) bool) (p2p.EntryV2, [32]byte, bool) {
	var found p2p.EntryV2
	var fh [32]byte
	ok := false
	for _, raw := range s.log.Since(0) {
		e, err := p2p.ParseV2(raw)
		if h := sha256.Sum256(raw); err == nil && match(e, h) {
			found, fh, ok = e, h, true
		}
	}
	return found, fh, ok
}

// lastAdmin reports whether taking admin from person, or ending the credential key, leaves
// no live credential holding admin network-wide.
func lastAdmin(snap *p2p.Snapshot, person, key string) bool {
	held, left := false, false
	for k, g := range snap.Credentials() {
		switch {
		case g.Roles&RoleAdmin == 0:
		case g.Person == person || k == key:
			held = true
		default:
			left = true
		}
	}
	return held && !left
}

// GrantRole gives a person or a workload a role, network-wide or on the resources a glob
// matches. The gateway lets only an admin call it.
func (s *Service) GrantRole(ctx context.Context, req *identityv1.GrantRoleRequest) (*identityv1.GrantRoleResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	roles, ok := roleBits(req.GetRole())
	if !ok || req.GetPrincipalId() == "" {
		return nil, status.Error(codes.InvalidArgument, "a grant names a principal and the role admin or member")
	}
	raw, err := s.write(p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(roles), F: [][]byte{principal(req.GetPrincipalId()), []byte(req.GetResource())}}, cur.cred, "")
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(raw)
	return &identityv1.GrantRoleResponse{Grant: &identityv1.Grant{
		Id: hex.EncodeToString(h[:]), PrincipalId: req.GetPrincipalId(), Role: req.GetRole(), Resource: req.GetResource(),
	}}, nil
}

// RevokeRole takes back the roles of one grant, by the grant's id. Admin taken from the
// last person who holds it is refused. The gateway lets only an admin call it.
func (s *Service) RevokeRole(ctx context.Context, req *identityv1.RevokeRoleRequest) (*identityv1.RevokeRoleResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	id, err := hex.DecodeString(req.GetGrantId())
	if err != nil || len(id) != sha256.Size {
		return nil, status.Error(codes.InvalidArgument, "a grant id is the hex SHA-256 of its entry")
	}
	g, _, ok := s.find(func(e p2p.EntryV2, h [32]byte) bool { return e.Kind == p2p.KindGrant && h == [32]byte(id) })
	if !ok {
		return nil, status.Error(codes.NotFound, "no such grant")
	}
	if p2p.RoleSet(g.Arg)&RoleAdmin != 0 && len(g.F[1]) == 0 && lastAdmin(s.log.Snapshot(), string(g.F[0]), "") {
		return nil, errLastAdmin
	}
	if _, err := s.write(p2p.Draft{Kind: p2p.KindUngrant, Arg: g.Arg, F: [][]byte{g.F[0], g.F[1]}}, cur.cred, ""); err != nil {
		return nil, err
	}
	return &identityv1.RevokeRoleResponse{}, nil
}
