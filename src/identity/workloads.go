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
			w.grants = append(w.grants, grantRow{h: h, glob: string(e.F[1]), roles: p2p.RoleSet(e.Arg)})
		}
	case p2p.KindUngrant:
		if w := x.workloads[string(f0)]; w != nil {
			w.grants = slices.DeleteFunc(w.grants, func(g grantRow) bool { return bytes.Equal(g.h[:], e.F[1]) })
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

// workloadPB is the API's workload for w at unix time now.
func workloadPB(w *workloadRow, now int64) *identityv1.Workload {
	id := principalID([]byte(w.peer))
	out := &identityv1.Workload{
		Id: id, PeerId: id, Name: w.name, TransportRole: transportPB(w.tr), OwnerPersonId: w.owner,
		State: identityv1.State_STATE_ACTIVE, CreatedAt: stamp(time.Unix(w.created, 0)),
	}
	switch {
	case !w.live:
		out.State = identityv1.State_STATE_REVOKED
	case w.exp != 0 && uint64(now) >= w.exp: //nolint:gosec // now is after 1970
		out.State = identityv1.State_STATE_EXPIRED
	}
	for _, g := range w.grants {
		out.Grants = append(out.Grants, &identityv1.Grant{
			Id: hex.EncodeToString(g.h[:]), PrincipalId: id, Role: rolePB(g.roles), Resource: g.glob,
		})
	}
	return out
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

// ListWorkloads is the network's workloads in the order they were admitted, revoked ones
// included with their state. The gateway lets only an admin call it.
func (s *Service) ListWorkloads(ctx context.Context, req *identityv1.ListWorkloadsRequest) (*identityv1.ListWorkloadsResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	size, from, err := paging.Args(req.GetPageSize(), req.GetPageToken(), 50, 200)
	if err != nil {
		return nil, err
	}
	all := s.audit.workloadList(s.log, s.now().Unix())
	return &identityv1.ListWorkloadsResponse{
		Workloads: paging.Slice(all, from, size), TotalSize: int64(len(all)), NextPageToken: paging.Next(from, size, len(all)),
	}, nil
}

// AdmitWorkload admits a service principal by its peer id: an admit entry with no person,
// so it holds no role until GrantRole gives it one. The name is 1 to p2p.MaxNote bytes of
// text. FAILED_PRECONDITION when the peer is admitted already. The gateway lets only an
// admin call it.
func (s *Service) AdmitWorkload(ctx context.Context, req *identityv1.AdmitWorkloadRequest) (*identityv1.AdmitWorkloadResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	pid, err := peer.Decode(req.GetPeerId())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "a peer id is a libp2p peer id")
	}
	if req.GetName() == "" || !p2p.Text(req.GetName(), p2p.MaxNote) {
		return nil, status.Errorf(codes.InvalidArgument, "a name is 1 to %d bytes of text with no control characters", p2p.MaxNote)
	}
	tr := req.GetTransportRole()
	if tr == identityv1.TransportRole_TRANSPORT_ROLE_UNSPECIFIED {
		tr = identityv1.TransportRole_TRANSPORT_ROLE_MEMBER
	}
	if tr < 0 || int(tr) > len(p2p.Roles) {
		return nil, status.Error(codes.InvalidArgument, "an unknown transport role")
	}
	now := s.now().Unix()
	if w := s.audit.workload(s.log, pid, now); w != nil && w.GetState() == identityv1.State_STATE_ACTIVE {
		return nil, status.Error(codes.FailedPrecondition, "the peer is admitted already")
	}
	d := p2p.Draft{Kind: p2p.KindAdmit, Arg: 1 << (tr - 1), F: [][]byte{[]byte(pid), []byte(req.GetName()), nil}}
	if _, err := s.write(d, cur.cred, ""); err != nil {
		return nil, err
	}
	return &identityv1.AdmitWorkloadResponse{Workload: s.audit.workload(s.log, pid, now)}, nil
}
