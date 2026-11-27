package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/0x19/ahto/src/internal/paging"
	"github.com/0x19/ahto/src/p2p"
	identityv1 "github.com/0x19/ahto/src/pb/ahto/identity/v1"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ListAuditEvents is the membership log as audit events, newest first, the ones the
// filters take. The gateway lets only an admin call it.
func (s *Service) ListAuditEvents(ctx context.Context, req *identityv1.ListAuditEventsRequest) (*identityv1.ListAuditEventsResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	size, from, err := paging.Args(req.GetPageSize(), req.GetPageToken(), 50, 200)
	if err != nil {
		return nil, err
	}
	since, until := span(req.GetSince(), req.GetUntil())
	all := s.audit(func(ev *identityv1.AuditEvent) bool {
		return (req.GetAction() == "" || ev.GetAction() == req.GetAction()) &&
			(req.GetPersonId() == "" || ev.GetActorPersonId() == req.GetPersonId()) && in(ev, since, until)
	})
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	return &identityv1.ListAuditEventsResponse{
		Events: paging.Slice(all, from, size), NextPageToken: paging.Next(from, size, len(all)), TotalSize: int64(len(all)),
	}, nil
}

// ExportAuditEvents streams the audit events of a time range, oldest first. The gateway
// lets only an admin call it.
func (s *Service) ExportAuditEvents(req *identityv1.ExportAuditEventsRequest, stream identityv1.IdentityService_ExportAuditEventsServer) error {
	if _, err := s.signedIn(stream.Context()); err != nil {
		return err
	}
	since, until := span(req.GetSince(), req.GetUntil())
	for _, ev := range s.audit(func(ev *identityv1.AuditEvent) bool { return in(ev, since, until) }) {
		if err := stream.Send(&identityv1.ExportAuditEventsResponse{Event: ev}); err != nil {
			return err
		}
	}
	return nil
}

// span is a request's time range in unix seconds; until 0 is up to now.
func span(since, until *timestamppb.Timestamp) (int64, int64) {
	var a, b int64
	if since != nil {
		a = since.GetSeconds()
	}
	if until != nil {
		b = until.GetSeconds()
	}
	return a, b
}

// in reports whether ev falls in [since, until).
func in(ev *identityv1.AuditEvent, since, until int64) bool {
	t := ev.GetTime().GetSeconds()
	return t >= since && (until == 0 || t < until)
}

// audit is the log's entries as audit events, oldest first, the ones keep takes: who,
// what, when and the outcome, and the reason the actor gave. Never a name, a token or
// other content; an invite is named by its token's hash, as ListInvites names it. An
// admin call reads the whole log; nothing on a request path does.
func (s *Service) audit(keep func(*identityv1.AuditEvent) bool) []*identityv1.AuditEvent {
	people := map[string]string{} // credential key to person id
	var out []*identityv1.AuditEvent
	for _, raw := range s.log.Since(0) {
		e, err := p2p.ParseV2(raw)
		if err != nil {
			continue
		}
		switch e.Kind {
		case p2p.KindCredential:
			people[string(e.F[1])] = string(e.F[0])
		case p2p.KindJoin:
			people[string(e.F[2])] = string(e.F[1])
		}
		actor := e.Actor()
		if actor == nil {
			actor = e.Signer
		}
		action, target := audited(e)
		h := sha256.Sum256(raw)
		ev := &identityv1.AuditEvent{
			Seq: e.Index, Time: stamp(time.Unix(int64(e.Time), 0)), Action: action, //nolint:gosec // unix seconds of a verified entry
			ActorPersonId: people[string(actor)], ActorCredentialId: hex.EncodeToString(actor), Target: target,
			Outcome: identityv1.AuditEvent_OUTCOME_OK, Scope: identityv1.AuditEvent_SCOPE_NETWORK, EntryHash: h[:],
			Reason: string(e.Note()),
		}
		if keep(ev) {
			out = append(out, ev)
		}
	}
	return out
}

// audited is the action an entry records and the id it is about.
func audited(e p2p.EntryV2) (action, target string) {
	f0, f1 := e.F[0], e.F[1]
	switch e.Kind {
	case p2p.KindGenesis:
		return "network.found", ""
	case p2p.KindAdmit:
		if len(e.F[2]) == 0 {
			return "workload.admit", principalID(f0)
		}
		return "node.admit", principalID(f0)
	case p2p.KindPerson:
		return "person.add", string(f0)
	case p2p.KindCredential:
		return "credential.add", hex.EncodeToString(f1)
	case p2p.KindGrant:
		return "role.grant", principalID(f0)
	case p2p.KindUngrant:
		return "role.revoke", principalID(f0)
	case p2p.KindRevokePerson:
		return "person.revoke", string(f0)
	case p2p.KindRevokeCredential:
		return "credential.revoke", hex.EncodeToString(f0)
	case p2p.KindRevokeNode:
		return "workload.revoke", principalID(f0)
	case p2p.KindMinReader:
		return "reader.minimum", ""
	case p2p.KindCheckpoint:
		return "checkpoint", ""
	case p2p.KindPolicy:
		return "policy.set", string(f0)
	case p2p.KindDelegate:
		return "admin_key.delegate", hex.EncodeToString(f0)
	case p2p.KindUndelegate:
		return "admin_key.undelegate", hex.EncodeToString(f0)
	case p2p.KindEpoch:
		return "epoch", ""
	case p2p.KindInvite:
		return "invite.create", hex.EncodeToString(f0)
	case p2p.KindJoin:
		return "invite.accept", string(f1)
	case p2p.KindRevokeInvite:
		return "invite.revoke", hex.EncodeToString(f0)
	case p2p.KindGuardians, p2p.KindRehearsal:
		h := sha256.Sum256(e.Raw)
		if e.Kind == p2p.KindRehearsal {
			return "rehearsal.start", hex.EncodeToString(h[:])
		}
		return "guardians.propose", hex.EncodeToString(h[:])
	case p2p.KindQuorumSign:
		return "quorum.sign", hex.EncodeToString(f0)
	case p2p.KindQuorumCancel:
		return "quorum.cancel", hex.EncodeToString(f0)
	}
	return "unknown", ""
}

// principalID is the id the API shows for a principal the log names: a workload's peer
// id, a person's id as it is. principal is its inverse.
func principalID(b []byte) string {
	if pid, err := peer.IDFromBytes(b); err == nil {
		return pid.String()
	}
	return string(b)
}
