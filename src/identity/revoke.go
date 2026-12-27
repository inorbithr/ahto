package identity

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Revoke ends a person, a credential, a workload or an open invite. A revoked person's or
// credential's sessions end at their next call. The reason is kept in the log for good, so
// it carries no names or personal data, and is at most p2p.MaxNote bytes. Revoking the
// last admin, or the gateway's own node key, is refused. An admin or a holder is suspended,
// not removed, while the network has a holder set (RFC 0059, D6). The gateway lets only an
// admin call it.
func (s *Service) Revoke(ctx context.Context, req *identityv1.RevokeRequest) (*identityv1.RevokeResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	if !p2p.Text(req.GetReason(), p2p.MaxNote) {
		return nil, status.Errorf(codes.InvalidArgument, "a reason is at most %d bytes of text with no control characters", p2p.MaxNote)
	}
	d, err := s.revoke(req)
	if err != nil {
		return nil, err
	}
	owner, _ := s.log.Snapshot().Credential(d.F[0]) // whose key a revoke of a credential ends
	s.writing.Add(1)                                // until the receipt is claimed: the cut of this entry must not end it as a foreign one
	defer s.writing.Add(-1)
	raw, err := s.write(d, cur.cred, req.GetReason())
	switch {
	case errors.Is(err, errRateLimited), errors.Is(err, errNeedsApproval):
		return s.refusedRemoval(req.GetPersonId(), err), nil
	case err != nil:
		return nil, err
	}
	e, err := p2p.ParseV2(raw)
	if err != nil {
		return nil, status.Error(codes.Internal, "the committed entry does not parse")
	}
	resp := &identityv1.RevokeResponse{Seq: e.Index, Outcome: identityv1.RevokeResponse_OUTCOME_REMOVED}
	if e.Kind == p2p.KindSuspend || e.Kind == p2p.KindRevokePerson {
		s.receipt(resp, raw, e)
		resp.ClosedSessions, resp.ClosedConnections = s.closed(ctx, resp.RemovalId)
	}
	// An invite left open here admits nobody, and GrantRole tries again.
	switch e.Kind {
	case p2p.KindRevokePerson:
		_ = s.closeInvites(string(e.F[0]))
	case p2p.KindRevokeCredential:
		_ = s.closeInvites(owner.Person) // only when it was the last key of an admin
	}
	switch e.Kind {
	case p2p.KindRevokePerson, p2p.KindSuspend:
		s.staying(resp, string(e.F[0]))
	case p2p.KindRevokeCredential:
		if owner.Person != "" && !hasCredential(s.log.Snapshot(), owner.Person) {
			s.staying(resp, owner.Person)
		}
	}
	return resp, nil
}

// hasCredential says whether person can still sign in with a credential.
func hasCredential(snap *p2p.Snapshot, person string) bool {
	for _, g := range snap.Credentials() {
		if g.Person == person {
			return true
		}
	}
	return false
}

// maxStaying is the most workloads an answer of Revoke lists.
const maxStaying = 50

// staying fills in what is left after person is out: the workloads still admitted, since
// nothing in the log ties a phone to the person who carries it, and the invites that rest.
func (s *Service) staying(resp *identityv1.RevokeResponse, person string) {
	now := s.now()
	all := slices.DeleteFunc(s.audit.workloadList(s.log, now.Unix()), func(w *identityv1.Workload) bool { return w.GetState() != identityv1.State_STATE_ACTIVE })
	rank := func(w *identityv1.Workload) (n int) {
		if w.GetTransportRole() != identityv1.TransportRole_TRANSPORT_ROLE_CLIENT {
			n = 2
		}
		if w.GetOwnerPersonId() != person {
			n++
		}
		return n
	}
	slices.SortStableFunc(all, func(a, b *identityv1.Workload) int { return cmp.Compare(rank(a), rank(b)) })
	resp.StayingWorkloadsTotal = int32(len(all)) //nolint:gosec // far under 2^31 members
	resp.StayingWorkloads = all[:min(len(all), maxStaying)]
	for _, inv := range s.log.Snapshot().Invites() {
		if inv.By != person {
			continue
		}
		if pb := s.invitePB(inv); pb.GetPhase() == identityv1.Invite_PHASE_RESTING {
			resp.RestingInvites = append(resp.RestingInvites, pb)
		}
	}
}

// closed is how many sessions and open connections this node closed for the removal id: its receipt
// has them once the node's own cut is done, which follows the commit within moments. It waits for
// that for a few seconds at most and answers what it has, 0 and 0 when the cut did not finish.
func (s *Service) closed(ctx context.Context, id string) (sessions, conns int32) {
	r := s.rcpt.get(id)
	if r == nil {
		return 0, 0
	}
	for deadline := time.Now().Add(closedWait); ; {
		r.mu.Lock()
		cut := r.selfCut
		for _, ev := range r.events {
			switch ev.GetStep() {
			case identityv1.WatchRemovalResponse_STEP_SESSIONS_ENDED:
				sessions = ev.GetN()
			case identityv1.WatchRemovalResponse_STEP_STREAMS_CUT:
				conns = ev.GetN()
			}
		}
		r.mu.Unlock()
		if cut || time.Now().After(deadline) || ctx.Err() != nil {
			return sessions, conns
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// closedWait is how long Revoke waits for the node's own cut to report its counts.
const closedWait = 3 * time.Second

var (
	errRateLimited   = status.Error(codes.ResourceExhausted, "too many removals this hour")
	errNeedsApproval = status.Error(codes.FailedPrecondition, "this removal needs approvals from k holders")
	errHolderFloor   = status.Error(codes.FailedPrecondition, "the network keeps at least k live holders")
)

// receipt starts the receipt of a person's removal or suspension that raw committed, asks the
// connected peers to confirm, and fills the answer's receipt fields. The cutting goroutine may
// have made the receipt already: both reach it by the entry's hash.
func (s *Service) receipt(resp *identityv1.RevokeResponse, raw []byte, e p2p.EntryV2) {
	h := sha256.Sum256(raw)
	id := hex.EncodeToString(h[:])
	r := s.rcpt.ensure(id, time.Now())
	var connected, offline []string
	if s.Peers != nil {
		connected, offline = s.Peers()
	}
	r.claim(s, connected, offline, s.Self)
	r.mu.Lock()
	resp.RemovalId, resp.CommittedAt = id, timestamppb.New(r.at)
	r.mu.Unlock()
	if e.Kind == p2p.KindSuspend {
		resp.Outcome = identityv1.RevokeResponse_OUTCOME_SUSPENDED
		resp.ApprovalsNeeded, resp.ApprovalsHave = s.approvals(string(e.F[0]), [32]byte(e.F[1]))
	}
}

// approvals is k and the approvals now in the log for the final removal of person.
func (s *Service) approvals(person string, adm [32]byte) (needed, have int32) {
	n, h := approvalsOf(s.log.Snapshot(), person, adm)
	return int32(n), int32(h) //nolint:gosec // k is at most 32
}

// refusedRemoval is the answer to a removal the log would not take without approvals: over an
// hour's limit, or the final removal of a suspended admin or holder. With a holder set the way
// on is the holders' quorum path; with none, no one could approve, so the way on is to wait.
func (s *Service) refusedRemoval(person string, err error) *identityv1.RevokeResponse {
	snap := s.log.Snapshot()
	resp := &identityv1.RevokeResponse{Outcome: identityv1.RevokeResponse_OUTCOME_NEEDS_APPROVAL}
	if p, ok := snap.Suspension(person); ok {
		resp.ApprovalsNeeded, resp.ApprovalsHave = s.approvals(person, p.Admission)
	} else {
		resp.ApprovalsNeeded = int32(snap.Cosign().K) //nolint:gosec // k is at most 32
	}
	if errors.Is(err, errRateLimited) && len(snap.Cosign().Holders) == 0 {
		resp.Outcome, resp.RetryAfter = identityv1.RevokeResponse_OUTCOME_WAIT, durationpb.New(time.Hour)
	}
	return resp
}

// revoke is the entry that ends req's target: for a principal, a revoke naming the entry
// that admitted it.
func (s *Service) revoke(req *identityv1.RevokeRequest) (p2p.Draft, error) {
	snap := s.log.Snapshot()
	var kind byte
	var id []byte
	var match func(e p2p.EntryV2) bool
	switch t := req.GetTarget().(type) {
	case *identityv1.RevokeRequest_PersonId:
		id, kind = []byte(t.PersonId), p2p.KindRevokePerson
		// An admin or a holder, while the network has a holder set, is suspended at once; the
		// final removal needs k approvals (RFC 0059, D6). The log decides it by the same
		// predicate on every node, so the entry written here is the one apply takes.
		// A person already suspended is past that step: the final entry follows, which the
		// log answers with ErrNeedsApproval, or takes once k approvals stand.
		if _, held := snap.Suspension(t.PersonId); !held && snap.PersonRemoval(t.PersonId) == p2p.RemovalSuspend {
			kind = p2p.KindSuspend
		}
		match = func(e p2p.EntryV2) bool {
			return e.Kind == p2p.KindPerson && bytes.Equal(e.F[0], id) || e.Kind == p2p.KindJoin && bytes.Equal(e.F[1], id)
		}
	case *identityv1.RevokeRequest_CredentialId:
		id, _ = hex.DecodeString(t.CredentialId)
		if s.Owner != nil && bytes.Equal(id, s.Owner) {
			return p2p.Draft{}, protocol.ReasonStatus(codes.FailedPrecondition, ReasonOwnNodeKey,
				"this credential is the gateway's own node key, which the command line signs in with, and a revoked key can never be bound again: revoke the person, or rotate the node, instead", nil)
		}
		kind = p2p.KindRevokeCredential
		match = func(e p2p.EntryV2) bool {
			return e.Kind == p2p.KindCredential && bytes.Equal(e.F[1], id) || e.Kind == p2p.KindJoin && bytes.Equal(e.F[2], id)
		}
	case *identityv1.RevokeRequest_WorkloadId:
		pid, err := peer.Decode(t.WorkloadId)
		if err != nil {
			return p2p.Draft{}, status.Error(codes.InvalidArgument, "a workload id is a peer id")
		}
		id, kind = []byte(pid), p2p.KindRevokeNode
		match = func(e p2p.EntryV2) bool { return e.Kind == p2p.KindAdmit && bytes.Equal(e.F[0], id) }
	case *identityv1.RevokeRequest_InviteId:
		h, err := hex.DecodeString(t.InviteId)
		if err != nil || len(h) != 32 {
			return p2p.Draft{}, status.Error(codes.InvalidArgument, "an invite id is the hex SHA-256 of its token")
		}
		switch inv, ok := snap.Invite([32]byte(h)); {
		case !ok:
			return p2p.Draft{}, status.Error(codes.NotFound, "no such invite")
		case inv.UsedBy != "" || inv.Revoked:
			return p2p.Draft{}, status.Error(codes.FailedPrecondition, "the invite is used or revoked already")
		}
		return p2p.Draft{Kind: p2p.KindRevokeInvite, F: [][]byte{h}}, nil
	default:
		return p2p.Draft{}, status.Error(codes.InvalidArgument, "a revoke names a person, a credential, a workload or an invite")
	}
	_, h, ok := s.find(func(e p2p.EntryV2, _ [32]byte) bool { return len(id) > 0 && match(e) })
	if !ok {
		return p2p.Draft{}, status.Error(codes.NotFound, "no such principal")
	}
	return p2p.Draft{Kind: kind, F: [][]byte{id, h[:]}}, nil
}
