package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"iter"
	"strings"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// grantMax is the longest a grant may be given for.
const grantMax = 365 * 24 * time.Hour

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
	if roles&RoleRunsDispatch != 0 && req.GetResource() != "" {
		// An agent request names no repository, so a scoped grant of it would allow nothing
		// (atlas/rfc/0047, D3). A task request names tasks, which resolve to a repository, so
		// tasks.write may be scoped.
		return nil, status.Error(codes.InvalidArgument, "runs.dispatch is network-wide: leave resource empty")
	}
	if roles&RolePhoneLink != 0 && req.GetResource() != "" {
		// A phone link call names a network, not a repository, so a scoped grant of it would
		// allow nothing (atlas/rfc/0052).
		return nil, status.Error(codes.InvalidArgument, "phone.link is network-wide: leave resource empty")
	}
	var expires time.Time
	if ttl := req.GetTtl().AsDuration(); req.GetTtl() != nil && ttl != 0 {
		if ttl < 0 || ttl > grantMax || roles&RoleAdmin != 0 {
			return nil, status.Errorf(codes.InvalidArgument, "a grant lasts up to %v, and network.admin does not expire", grantMax)
		}
		expires = s.now().Add(ttl)
		// A node that does not read a grant's expiry would keep the grant for ever, so the log
		// is fenced to the reader that does first, once (atlas/rfc/0047, D9).
		if s.log.Snapshot().Rotation().MinReader < p2p.ExpiryReader {
			if _, err := s.write(p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.ExpiryReader}, cur.cred, "needed by a grant with an expiry"); err != nil {
				return nil, err
			}
		}
	}
	d := p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(roles), F: [][]byte{principal(req.GetPrincipalId()), []byte(req.GetResource())}}
	if !expires.IsZero() {
		d.Expires = uint64(expires.Unix()) //nolint:gosec // a future time
	}
	if roles&RoleAdmin != 0 {
		// The invites of an earlier time as admin do not come back with the role.
		if err := s.closeInvites(req.GetPrincipalId()); err != nil {
			return nil, err
		}
	}
	raw, err := s.write(d, cur.cred, "")
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(raw)
	out := &identityv1.Grant{Id: hex.EncodeToString(h[:]), PrincipalId: req.GetPrincipalId(), Role: rolePB(roles), Resource: req.GetResource(), Grants: grantNames(roles)}
	if !expires.IsZero() {
		out.ExpiresAt = stamp(time.Unix(int64(d.Expires), 0)) //nolint:gosec // as above
	}
	return &identityv1.GrantRoleResponse{Grant: out}, nil
}

// RevokeRole takes roles back, by one entry's id or by a person and the grants to take back
// (atlas/rfc/0047, P2); roles another entry gives stay. Admin taken from the last person who
// holds it is refused when the entry applies. The gateway lets only an admin call it.
func (s *Service) RevokeRole(ctx context.Context, req *identityv1.RevokeRoleRequest) (*identityv1.RevokeRoleResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	var steps []revokeStep
	switch byID, byName := req.GetGrantId() != "", req.GetPrincipalId() != "" || len(req.GetGrants()) > 0; {
	case byID == byName:
		return nil, status.Error(codes.InvalidArgument, "name one grant by grant_id, or a person by principal_id with the grants to take back")
	case byID:
		st, err := s.ungrant(req.GetGrantId())
		if err != nil {
			return nil, err
		}
		steps = []revokeStep{st}
	default:
		if steps, err = s.ungrantBits(req.GetPrincipalId(), req.GetGrants()); err != nil {
			return nil, err
		}
	}
	// An ungrant of a join is a rule of reader 6: the log is fenced to it first, once, so a
	// node that does not know it authorizes nothing instead of reading the entry as a grant's.
	for _, st := range steps {
		if st.join && s.log.Snapshot().Rotation().MinReader < p2p.UngrantJoinReader {
			if _, err := s.write(p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.UngrantJoinReader}, cur.cred, "needed by the ungrant of a join"); err != nil {
				return nil, err
			}
			break
		}
	}
	resp := &identityv1.RevokeRoleResponse{}
	for _, st := range steps {
		// The roles an entry gave beyond the ones taken back are granted again first, so
		// that if the ungrant is refused (the last admin) nothing was lost.
		if st.keep != 0 {
			if _, err := s.write(p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(st.keep), Expires: st.exp, F: [][]byte{st.principal, []byte(st.glob)}}, cur.cred, ""); err != nil {
				return nil, err
			}
		}
		if _, err := s.write(st.draft, cur.cred, ""); err != nil {
			return nil, err
		}
		resp.GrantIds = append(resp.GrantIds, st.id)
		_ = s.closeInvites(string(st.draft.F[0])) // one left open admits nobody, and GrantRole tries again
	}
	return resp, nil
}

// revokeStep is one entry to take back: the ungrant, whether it names a join, and the roles
// of that entry that stay, to be granted again on the same glob.
type revokeStep struct {
	draft     p2p.Draft
	id        string
	join      bool
	principal []byte
	glob      string
	keep      p2p.RoleSet
	exp       uint64 // unix seconds the kept grant ends, 0 never: the re-grant carries the entry's own
}

// ungrant is the step that takes back the entry whose id is grantID: a grant entry, or the
// join that admitted the person with an invite's roles.
func (s *Service) ungrant(grantID string) (revokeStep, error) {
	id, err := hex.DecodeString(grantID)
	if err != nil || len(id) != sha256.Size {
		return revokeStep{}, status.Error(codes.InvalidArgument, "a grant id is the hex SHA-256 of its entry")
	}
	g, _, ok := s.find(func(e p2p.EntryV2, h [32]byte) bool {
		return (e.Kind == p2p.KindGrant || e.Kind == p2p.KindJoin) && h == [32]byte(id)
	})
	if !ok {
		return revokeStep{}, status.Error(codes.NotFound, "no such grant")
	}
	who := g.F[0] // a grant names its principal first; a join names the invite, then the person
	if g.Kind == p2p.KindJoin {
		who = g.F[1]
	}
	return revokeStep{draft: p2p.Draft{Kind: p2p.KindUngrant, F: [][]byte{who, id}}, id: grantID, join: g.Kind == p2p.KindJoin}, nil
}

// ungrantBits is the steps that take the grants named from principalID: one ungrant for
// every entry (a grant or the join) that gives it one of them, each keeping what else that
// entry gave. NotFound when the person holds none.
func (s *Service) ungrantBits(principalID string, names []string) ([]revokeStep, error) {
	if principalID == "" || len(names) == 0 {
		return nil, status.Error(codes.InvalidArgument, "name the person and the grants to take back")
	}
	bits, err := grantBits(names)
	if err != nil {
		return nil, err
	}
	rows, adm, ok := s.audit.sources(s.log, principalID)
	if !ok {
		return nil, status.Error(codes.NotFound, "no such person")
	}
	var steps []revokeStep
	for _, r := range rows {
		if r.roles&bits == 0 {
			continue
		}
		if r.exp != 0 && uint64(s.now().Unix()) >= r.exp { //nolint:gosec // now is after 1970
			continue // already over: it gives nothing now, and a re-grant would bring it back
		}
		steps = append(steps, revokeStep{
			draft: p2p.Draft{Kind: p2p.KindUngrant, F: [][]byte{principal(principalID), r.h[:]}},
			id:    hex.EncodeToString(r.h[:]), join: r.h == adm, principal: principal(principalID), glob: r.glob, keep: r.roles &^ bits, exp: r.exp,
		})
	}
	if len(steps) == 0 {
		return nil, status.Errorf(codes.NotFound, "the person holds none of %s", strings.Join(names, ", "))
	}
	return steps, nil
}
