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
	suspend  bool       // not live because a KindSuspend ended access; a lift brings it back
	suspAt   int64      // the log time of that KindSuspend, unix seconds
	suspBy   string     // the person who wrote it, "" for the authority's own key
	suspH    [32]byte   // its hash: the removal id of the suspension
	grants   []grantRow // in log order
}

// grantRow is one grant a person holds: its entry's hash, the glob ("" network-wide) and
// the roles it gives.
type grantRow struct {
	h     [32]byte
	glob  string
	roles p2p.RoleSet
	exp   uint64 // unix seconds the grant ends, 0 never; counts from reader 7 only, as in p2p apply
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
		roles, access := p2p.SplitInviteArg(e.Arg)
		x.invites[[32]byte(f0)] = invite{roles: roles, access: access}
	case p2p.KindJoin:
		p := &personRow{id: string(f1), seq: seq, adm: h, created: int64(e.Time), exp: e.Expires, live: true} //nolint:gosec // as above
		inv := x.invites[[32]byte(f0)]
		g := grantRow{h: h, roles: inv.roles}
		if inv.access != 0 && x.reader >= p2p.ExpiryReader {
			g.exp = e.Time + inv.access // a role that ends is a timed grant, counted from the join
		}
		p.grants = []grantRow{g}
		x.persons[p.id] = p
	case p2p.KindMinReader:
		x.reader = max(x.reader, e.Arg)
	case p2p.KindGrant:
		if p := x.persons[string(f0)]; p != nil {
			p.grants = addGrant(p.grants, h, string(f1), e.Arg, x.grantEnd(e))
		}
	case p2p.KindUngrant:
		if p := x.persons[string(f0)]; p != nil {
			p.grants = dropGrant(p.grants, f1)
		}
	case p2p.KindRevokePerson:
		if p := x.persons[string(f0)]; p != nil && bytes.Equal(p.adm[:], f1) {
			p.live, p.suspend = false, false
		}
	case p2p.KindSuspend:
		// As p2p's apply: the person stays in the table but counts as not live, until a lift.
		if p := x.persons[string(f0)]; p != nil && p.live && bytes.Equal(p.adm[:], f1) {
			p.live, p.suspend = false, true
			p.suspAt, p.suspH, p.suspBy = int64(e.Time), h, x.people[string(actor(e))] //nolint:gosec // unix seconds of a verified entry
		}
	case p2p.KindLift:
		if p := x.persons[string(f0)]; p != nil && p.suspend && bytes.Equal(p.adm[:], f1) {
			p.live, p.suspend = true, false
		}
	}
}

// grantEnd is when the grant entry e ends, unix seconds, 0 for never: its expires field once
// the log's minimum reader is 7, as p2p's apply reads it, and never before.
func (x *netIndex) grantEnd(e p2p.EntryV2) uint64 {
	if x.reader >= p2p.ExpiryReader {
		return e.Expires
	}
	return 0
}

// addGrant is gs with the grant h (a glob, role bits arg) at its end.
func addGrant(gs []grantRow, h [32]byte, glob string, arg, exp uint64) []grantRow {
	return append(gs, grantRow{h: h, glob: glob, roles: p2p.RoleSet(arg), exp: exp})
}

// dropGrant is gs without the grant whose entry hash is h.
func dropGrant(gs []grantRow, h []byte) []grantRow {
	return slices.DeleteFunc(gs, func(g grantRow) bool { return bytes.Equal(g.h[:], h) })
}

// sources is the entries that give the person id roles now, in log order: its grants and, for
// a person who joined by an invite, the join (the row whose hash is adm, the admission's).
// False when the log has no such person. The rows are a copy.
func (x *netIndex) sources(log *p2p.LogV2, id string) (rows []grantRow, adm [32]byte, ok bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.read(log)
	p := x.persons[id]
	if p == nil {
		return nil, adm, false
	}
	return slices.Clone(p.grants), p.adm, true
}

// grantsPB is gs as the API's grants of the principal id.
func grantsPB(gs []grantRow, id string) (out []*identityv1.Grant) {
	for _, g := range gs {
		pb := &identityv1.Grant{Id: hex.EncodeToString(g.h[:]), PrincipalId: id, Role: rolePB(g.roles), Resource: g.glob, Grants: grantNames(g.roles)}
		if g.exp != 0 {
			pb.ExpiresAt = stamp(time.Unix(int64(g.exp), 0)) //nolint:gosec // unix seconds, checked at apply
		}
		out = append(out, pb)
	}
	return out
}

// stateOf is the state of a principal that is live or revoked, with an expiry exp (unix
// seconds, 0 never), at unix time now.
func stateOf(live bool, exp uint64, now int64) identityv1.State {
	switch {
	case !live:
		return identityv1.State_STATE_REVOKED
	case exp != 0 && uint64(now) >= exp: //nolint:gosec // now is after 1970
		return identityv1.State_STATE_EXPIRED
	}
	return identityv1.State_STATE_ACTIVE
}

// pb is the API's person for p at unix time now.
func (x *netIndex) pb(log *p2p.LogV2, p *personRow, now int64) *identityv1.Person {
	out := &identityv1.Person{
		Id: p.id, Owner: p.id == x.owner && p.live, State: stateOf(p.live, p.exp, now),
		CreatedAt: stamp(time.Unix(p.created, 0)), Grants: grantsPB(p.grants, p.id),
	}
	if p.name != p.id {
		out.DisplayName = p.name // the founding person's name is its id; a join has none
	}
	if p.suspend {
		needed, have := approvalsOf(log.Snapshot(), p.id, p.adm)
		out.Suspended = &identityv1.Suspension{
			Since: stamp(time.Unix(p.suspAt, 0)), By: p.suspBy, RemovalId: hex.EncodeToString(p.suspH[:]),
			ApprovalsNeeded: int32(needed), ApprovalsHave: int32(have), //nolint:gosec // k is at most 32
		}
	}
	return out
}

// person is the person id as the log has it now, nil when it has none.
func (x *netIndex) person(log *p2p.LogV2, id string, now int64) *identityv1.Person {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.read(log)
	if p := x.persons[id]; p != nil {
		return x.pb(log, p, now)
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
		out[i] = x.pb(log, p, now)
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
	size, from, err := paging.Args(req, 50, 200)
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
		Persons: paging.Slice(all, from, size), TotalSize: int64(len(all)), NextPageToken: paging.Next(req, from, size, len(all)),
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

// personOf is the person the credential key belongs to, "" when the log names none.
func (x *netIndex) personOf(log *p2p.LogV2, key []byte) string {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.read(log)
	return x.people[string(key)]
}

// holds is how many credentials and grants the person has in the log, which a removal stops
// counting at once.
func (x *netIndex) holds(log *p2p.LogV2, person string) (creds, grants int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.read(log)
	for _, who := range x.people {
		if who == person {
			creds++
		}
	}
	if p := x.persons[person]; p != nil {
		grants = len(p.grants)
	}
	return creds, grants
}
