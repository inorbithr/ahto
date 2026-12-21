package identity

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// workloadRow is one workload (a service principal) as the log describes it, kept by
// netIndex next to the persons. Its key is the peer id's bytes, as the log names it.
type workloadRow struct {
	peer, name string
	owner      string // the person whose credential signed the admit, "" when unknown
	seq        uint64 // position of the admit entry, from 1
	adm        [32]byte
	created    int64
	exp        uint64
	live       bool
	tr         uint64 // transport roles, bits of p2p.Roles
	grants     []grantRow
}

// trackWorkload folds e into the workloads: an admit with no person, and the grants and
// revokes that name one. owner is the person behind the entry's signer.
func (x *netIndex) trackWorkload(e p2p.EntryV2, seq uint64, h [32]byte, owner string) {
	if len(e.F) < 2 {
		return
	}
	f0 := e.F[0]
	switch e.Kind {
	case p2p.KindAdmit:
		if len(e.F) > 2 && len(e.F[2]) == 0 {
			x.workloads[string(f0)] = &workloadRow{
				peer: string(f0), name: string(e.F[1]), owner: owner, seq: seq, adm: h, live: true,
				created: int64(e.Time), exp: e.Expires, tr: e.Arg, //nolint:gosec // unix seconds of a verified entry
			}
		}
	case p2p.KindGrant:
		if w := x.workloads[string(f0)]; w != nil {
			w.grants = addGrant(w.grants, h, string(e.F[1]), e.Arg, x.grantEnd(e))
		}
	case p2p.KindUngrant:
		if w := x.workloads[string(f0)]; w != nil {
			w.grants = dropGrant(w.grants, e.F[1])
		}
	case p2p.KindRevokeNode:
		if w := x.workloads[string(f0)]; w != nil && bytes.Equal(w.adm[:], e.F[1]) {
			w.live = false
		}
	}
}

// transportPB is the API's transport role for an admit entry's bits of p2p.Roles: the
// lowest set bit names it, member when none is set.
func transportPB(tr uint64) identityv1.TransportRole {
	for i := range p2p.Roles {
		if tr&(1<<i) != 0 {
			return identityv1.TransportRole(i + 1) //nolint:gosec // at most len(p2p.Roles)
		}
	}
	return identityv1.TransportRole_TRANSPORT_ROLE_MEMBER
}

// transportsPB is every transport role in the admit entry's bits, in the order of the enum:
// the several roles a node holds, such as bootstrap, relay and member together.
func transportsPB(tr uint64) []identityv1.TransportRole {
	var out []identityv1.TransportRole
	for i := range p2p.Roles {
		if tr&(1<<i) != 0 {
			out = append(out, identityv1.TransportRole(i+1)) //nolint:gosec // at most len(p2p.Roles)
		}
	}
	return out
}

// transportBits is the admit entry's bits for the roles a request names: the old single
// field and the list together, member when neither names one. client is a phone that
// only dials out, which Policy treats apart (a relay or a member is never a client), so
// it is refused beside any other role.
func transportBits(one identityv1.TransportRole, list []identityv1.TransportRole) (uint64, error) {
	var bits uint64
	add := func(r identityv1.TransportRole) error {
		if r <= 0 || int(r) > len(p2p.Roles) {
			return status.Error(codes.InvalidArgument, "an unknown transport role")
		}
		bits |= 1 << (r - 1)
		return nil
	}
	if one != identityv1.TransportRole_TRANSPORT_ROLE_UNSPECIFIED {
		if err := add(one); err != nil {
			return 0, err
		}
	}
	for _, r := range list {
		if err := add(r); err != nil {
			return 0, err
		}
	}
	client := uint64(1) << (identityv1.TransportRole_TRANSPORT_ROLE_CLIENT - 1)
	switch {
	case bits == 0:
		return 1, nil // member
	case bits&client != 0 && bits != client:
		return 0, status.Error(codes.InvalidArgument, "the client role is for a node that only dials out: it cannot be given with another transport role")
	}
	return bits, nil
}

// workloadPB is the API's workload for w at unix time now.
func workloadPB(w *workloadRow, now int64) *identityv1.Workload {
	id := principalID([]byte(w.peer))
	return &identityv1.Workload{
		Id: id, PeerId: id, Name: w.name, TransportRole: transportPB(w.tr), TransportRoles: transportsPB(w.tr), OwnerPersonId: w.owner,
		State: stateOf(w.live, w.exp, now), CreatedAt: stamp(time.Unix(w.created, 0)), Grants: grantsPB(w.grants, id),
	}
}

// workloadList is the workloads in the order the log admitted them.
func (x *netIndex) workloadList(log *p2p.LogV2, now int64) []*identityv1.Workload {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.read(log)
	rows := make([]*workloadRow, 0, len(x.workloads))
	for _, w := range x.workloads {
		rows = append(rows, w)
	}
	slices.SortFunc(rows, func(a, b *workloadRow) int { return cmp.Compare(a.seq, b.seq) })
	out := make([]*identityv1.Workload, len(rows))
	for i, w := range rows {
		out[i] = workloadPB(w, now)
	}
	return out
}

// workload is the workload with peer id, nil when the log has none.
func (x *netIndex) workload(log *p2p.LogV2, id peer.ID, now int64) *identityv1.Workload {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.read(log)
	if w := x.workloads[string(id)]; w != nil {
		return workloadPB(w, now)
	}
	return nil
}

// liveWorkload is the name, expiry and grants (a copy, the ones that have not ended) of the
// workload with peer id when it is admitted and in force at unix time now.
func (x *netIndex) liveWorkload(log *p2p.LogV2, id peer.ID, now int64) (name string, exp uint64, grants []grantRow, ok bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.read(log)
	w := x.workloads[string(id)]
	if w == nil || stateOf(w.live, w.exp, now) != identityv1.State_STATE_ACTIVE {
		return "", 0, nil, false
	}
	grants = slices.DeleteFunc(slices.Clone(w.grants), func(g grantRow) bool { return g.exp != 0 && uint64(now) >= g.exp }) //nolint:gosec // now is after 1970
	return w.name, w.exp, grants, true
}

// ListWorkloads is the network's workloads in the order they were admitted, revoked ones
// included with their state. The gateway lets only an admin call it.
func (s *Service) ListWorkloads(ctx context.Context, req *identityv1.ListWorkloadsRequest) (*identityv1.ListWorkloadsResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	size, from, err := paging.Args(req, 50, 200)
	if err != nil {
		return nil, err
	}
	all := s.audit.workloadList(s.log, s.now().Unix())
	return &identityv1.ListWorkloadsResponse{
		Workloads: paging.Slice(all, from, size), TotalSize: int64(len(all)), NextPageToken: paging.Next(req, from, size, len(all)),
	}, nil
}

// AdmitWorkload admits a service principal by its peer id: an admit entry with no person,
// so it holds no role until GrantRole gives it one. The name is 1 to p2p.MaxNote bytes of
// text. It holds the transport roles of transport_role and transport_roles together
// (member alone when neither names one), several at once such as bootstrap, relay and
// member; client is refused beside another. FAILED_PRECONDITION when the peer is admitted
// already, except with replace: that is the one way to change the roles of a workload
// that is admitted, the log refusing an admit of a live peer, so it writes the revoke of
// the admission and then the admit with the new roles, the same name (the request's name
// when it gives one) and expiry, and writes its role grants again after the admit; a
// failure there names the ones not restored. A failure
// between the two entries says that the workload is revoked and must be admitted again.
// The gateway lets only an admin call it.
func (s *Service) AdmitWorkload(ctx context.Context, req *identityv1.AdmitWorkloadRequest) (*identityv1.AdmitWorkloadResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	pid, err := peer.Decode(req.GetPeerId())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "a peer id is a libp2p peer id")
	}
	name := req.GetName()
	now := s.now().Unix()
	var exp uint64
	var keep []grantRow // the grants a replace writes again
	if req.GetReplace() {
		old, e, grants, ok := s.audit.liveWorkload(s.log, pid, now)
		if !ok {
			return nil, status.Error(codes.FailedPrecondition, "the peer is not an admitted workload: replace changes the roles of one that is")
		}
		if name == "" {
			name = old
		}
		exp, keep = e, grants
	}
	if name == "" || !p2p.Text(name, p2p.MaxNote) {
		return nil, status.Errorf(codes.InvalidArgument, "a name is 1 to %d bytes of text with no control characters", p2p.MaxNote)
	}
	roles := req.GetTransportRoles()
	if slices.Contains(roles, identityv1.TransportRole_TRANSPORT_ROLE_UNSPECIFIED) {
		return nil, status.Error(codes.InvalidArgument, "a transport role in the list is a real one")
	}
	bits, err := transportBits(req.GetTransportRole(), roles)
	if err != nil {
		return nil, err
	}
	if !req.GetReplace() {
		if w := s.audit.workload(s.log, pid, now); w != nil && w.GetState() == identityv1.State_STATE_ACTIVE {
			return nil, status.Error(codes.FailedPrecondition, "the peer is admitted already")
		}
		// A peer that is live as a person's device would be rebound to a workload by an admit
		// with no person (p2p apply), so it is refused here.
		if g, ok := s.log.Snapshot().Lookup(pid); ok && g.Live {
			return nil, status.Error(codes.FailedPrecondition, "the peer is admitted already")
		}
	}
	// The log refuses an admit of a live peer from reader 5 on (p2p apply), so the check
	// above is only the better message and the log is the guard once the entry is written.
	if s.log.Snapshot().Rotation().MinReader < p2p.AdmitReader {
		if _, err := s.write(p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.AdmitReader}, cur.cred, "needed by the workload admit guard"); err != nil {
			return nil, err
		}
	}
	if req.GetReplace() {
		d, err := s.revoke(&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_WorkloadId{WorkloadId: pid.String()}})
		if err != nil {
			return nil, err
		}
		if _, err := s.write(d, cur.cred, "roles changed"); err != nil {
			return nil, err
		}
	}
	d := p2p.Draft{Kind: p2p.KindAdmit, Arg: bits, Expires: exp, F: [][]byte{[]byte(pid), []byte(name), nil}}
	if _, err := s.write(d, cur.cred, ""); err != nil {
		if req.GetReplace() {
			return nil, status.Errorf(status.Code(err), "the workload's old admission is revoked and the admit with the new roles failed, so it is not admitted now: admit it again (%s)", status.Convert(err).Message())
		}
		return nil, err
	}
	// The grants hung on the old admission, which the revoke ended: they are written again
	// against the new one.
	for i, g := range keep {
		gd := p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(g.roles), Expires: g.exp, F: [][]byte{[]byte(pid), []byte(g.glob)}}
		if _, err := s.write(gd, cur.cred, ""); err != nil {
			var lost []string
			for _, l := range keep[i:] {
				lost = append(lost, fmt.Sprintf("roles %d on %q", uint64(l.roles), l.glob))
			}
			return nil, status.Errorf(status.Code(err), "the workload's roles changed, but its grants were not all restored (not restored: %s): give them again with GrantRole (%s)", strings.Join(lost, ", "), status.Convert(err).Message())
		}
	}
	return &identityv1.AdmitWorkloadResponse{Workload: s.audit.workload(s.log, pid, now)}, nil
}
