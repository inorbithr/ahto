package identity

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"slices"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// personRow is one person as the log describes them, kept by netIndex as it reads the log.
type personRow struct {
	id, name string
	seq      uint64   // position of the entry that admitted them, from 1
	adm      [32]byte // that entry's hash, which a revoke names
	created  int64
	exp      uint64 // unix seconds, 0 never
	live     bool
	grants   []grantRow // in log order
}

// grantRow is one grant a person holds: its entry's hash, the glob ("" network-wide) and
// the roles it gives.
type grantRow struct {
	h     [32]byte
	glob  string
	roles p2p.RoleSet
}

// track folds e, at position seq with hash h, into the persons. It follows p2p's apply for
// the entries that admit, grant and revoke people; the log holds only entries that applied.
func (x *netIndex) track(e p2p.EntryV2, seq uint64, h [32]byte) {
	var f0, f1 []byte // every kind handled below has at least two fields
	if len(e.F) >= 2 {
		f0, f1 = e.F[0], e.F[1]
	}
	switch e.Kind {
	case p2p.KindPerson:
		p := x.persons[string(f0)]
		if p == nil || !p.live {
			p = &personRow{id: string(f0), seq: seq, created: int64(e.Time)} //nolint:gosec // unix seconds of a verified entry
			x.persons[p.id] = p
		}
		p.name, p.adm, p.live, p.exp = string(f1), h, true, e.Expires
		if x.owner == "" {
			x.owner = p.id // the person the network was founded with
		}
	case p2p.KindInvite:
		x.invites[[32]byte(f0)] = p2p.RoleSet(e.Arg)
	case p2p.KindJoin:
		p := &personRow{id: string(f1), seq: seq, adm: h, created: int64(e.Time), exp: e.Expires, live: true} //nolint:gosec // as above
		p.grants = []grantRow{{h: h, roles: x.invites[[32]byte(f0)]}}
		x.persons[p.id] = p
	case p2p.KindGrant:
		if p := x.persons[string(f0)]; p != nil {
			p.grants = append(p.grants, grantRow{h: h, glob: string(f1), roles: p2p.RoleSet(e.Arg)})
		}
	case p2p.KindUngrant:
		if p := x.persons[string(f0)]; p != nil {
			p.grants = slices.DeleteFunc(p.grants, func(g grantRow) bool { return bytes.Equal(g.h[:], f1) })
		}
	case p2p.KindRevokePerson:
		if p := x.persons[string(f0)]; p != nil && bytes.Equal(p.adm[:], f1) {
			p.live = false
		}
	}
}

// pb is the API's person for p at unix time now.
func (x *netIndex) pb(p *personRow, now int64) *identityv1.Person {
	out := &identityv1.Person{
		Id: p.id, Owner: p.id == x.owner && p.live, State: identityv1.State_STATE_ACTIVE,
		CreatedAt: stamp(time.Unix(p.created, 0)),
	}
	if p.name != p.id {
		out.DisplayName = p.name // the founding person's name is its id; a join has none
	}
	switch {
	case !p.live:
		out.State = identityv1.State_STATE_REVOKED
	case p.exp != 0 && uint64(now) >= p.exp: //nolint:gosec // now is after 1970
		out.State = identityv1.State_STATE_EXPIRED
	}
	for _, g := range p.grants {
		out.Grants = append(out.Grants, &identityv1.Grant{
			Id: hex.EncodeToString(g.h[:]), PrincipalId: p.id, Role: rolePB(g.roles), Resource: g.glob,
		})
	}
	return out
}

// person is the person id as the log has it now, nil when it has none.
func (x *netIndex) person(log *p2p.LogV2, id string, now int64) *identityv1.Person {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.read(log)
	if p := x.persons[id]; p != nil {
		return x.pb(p, now)
	}
	return nil
}

// list is the persons in the order the log admitted them, revoked ones only with revoked.
func (x *netIndex) list(log *p2p.LogV2, revoked bool, now int64) []*identityv1.Person {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.read(log)
	rows := make([]*personRow, 0, len(x.persons))
	for _, p := range x.persons {
		if p.live || revoked {
			rows = append(rows, p)
		}
	}
	slices.SortFunc(rows, func(a, b *personRow) int { return cmp.Compare(a.seq, b.seq) })
	out := make([]*identityv1.Person, len(rows))
	for i, p := range rows {
		out[i] = x.pb(p, now)
	}
	return out
}

// personPB is the person a session or a sign-in answers with: the log's view of id, or the
// bare id should the log not name them.
func (s *Service) personPB(id string) *identityv1.Person {
	if p := s.audit.person(s.log, id, s.now().Unix()); p != nil {
		return p
	}
	return &identityv1.Person{Id: id}
}

// isAdmin reports whether the session's credential holds admin network-wide.
func (s *Service) isAdmin(cur *session) bool {
	g, _ := s.log.Snapshot().Credential(cur.cred)
	return g.Roles&RoleAdmin != 0
}

// ListPersons is the network's persons in the order they were admitted, revoked ones with
// include_revoked: every person for an admin, the caller alone for anyone else.
func (s *Service) ListPersons(ctx context.Context, req *identityv1.ListPersonsRequest) (*identityv1.ListPersonsResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	size, from, err := paging.Args(req.GetPageSize(), req.GetPageToken(), 50, 200)
	if err != nil {
		return nil, err
	}
	var all []*identityv1.Person
	if s.isAdmin(cur) {
		all = s.audit.list(s.log, req.GetIncludeRevoked(), s.now().Unix())
	} else {
		all = []*identityv1.Person{s.personPB(cur.person)}
	}
	return &identityv1.ListPersonsResponse{
		Persons: paging.Slice(all, from, size), TotalSize: int64(len(all)), NextPageToken: paging.Next(from, size, len(all)),
	}, nil
}

// GetPerson is one person with their grants. Anyone may read their own; another person's
// needs admin, and is NotFound to anyone else so ids are not probed.
func (s *Service) GetPerson(ctx context.Context, req *identityv1.GetPersonRequest) (*identityv1.GetPersonResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	id := req.GetId()
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "id is a person id")
	}
	var p *identityv1.Person
	if id == cur.person || s.isAdmin(cur) {
		p = s.audit.person(s.log, id, s.now().Unix())
	}
	if p == nil {
		return nil, status.Error(codes.NotFound, "no such person")
	}
	return &identityv1.GetPersonResponse{Person: p}, nil
}
