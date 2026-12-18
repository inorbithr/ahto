package identity

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"iter"
	"os"
	"slices"
	"sync"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ListAuditEvents is the network's audit events and this node's, newest first, the ones
// the filters take. The gateway lets only an admin call it.
func (s *Service) ListAuditEvents(ctx context.Context, req *identityv1.ListAuditEventsRequest) (*identityv1.ListAuditEventsResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	size, from, err := paging.Args(req, 50, 200)
	if err != nil {
		return nil, err
	}
	net, node, rd, err := s.rows(span(req.GetSince(), req.GetUntil()))
	if err != nil {
		return nil, err
	}
	defer rd.close()
	var page []*auditRow
	total := 0
	for r := range walk(net, node, true) {
		if (req.GetAction() == "" || r.action == req.GetAction()) && (req.GetPersonId() == "" || r.person == req.GetPersonId()) {
			if total >= from && total < from+size {
				page = append(page, r)
			}
			total++
		}
	}
	events := make([]*identityv1.AuditEvent, len(page))
	for i, r := range page {
		if events[i], err = rd.event(r); err != nil {
			return nil, errJournal
		}
	}
	return &identityv1.ListAuditEventsResponse{
		Events: events, NextPageToken: paging.Next(req, from, size, total), TotalSize: int64(total),
	}, nil
}

// ExportAuditEvents streams the audit events of a time range, oldest first. The gateway
// lets only an admin call it.
func (s *Service) ExportAuditEvents(req *identityv1.ExportAuditEventsRequest, stream identityv1.IdentityService_ExportAuditEventsServer) error {
	if _, err := s.signedIn(stream.Context()); err != nil {
		return err
	}
	net, node, rd, err := s.rows(span(req.GetSince(), req.GetUntil()))
	if err != nil {
		return err
	}
	defer rd.close()
	for r := range walk(net, node, false) {
		ev, err := rd.event(r)
		if err != nil {
			return errJournal
		}
		if err := stream.Send(&identityv1.ExportAuditEventsResponse{Event: ev}); err != nil {
			return err
		}
	}
	return nil
}

var errJournal = status.Error(codes.Internal, "the audit journal could not be read")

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

// auditRow is one audit event as an index keeps it: its time, what a filter reads, and
// where the event is. A network row holds its log entry, a node row its journal line.
type auditRow struct {
	t              int64  // unix seconds, never less than the row before it in its index
	seq            uint64 // a network row's position in the log from 1, a node row's journal sequence
	action, person string
	raw            []byte // a network row's entry, the log's own
	day, n         int    // a node row's file, as an index into the journal's names, and length
	at             int64  // a node row's offset in its file
}

// invite is what a join through an invite entry gives: its roles, and for how long (0 for no end).
type invite struct {
	roles  p2p.RoleSet
	access uint64 // seconds from the join
}

// netIndex is the log's entries as audit rows. Each call reads only the entries appended
// since the last, and starts over when the log is no longer the one it read.
type netIndex struct {
	mu     sync.Mutex
	n      uint64            // entries read
	head   [sha256.Size]byte // the log's head after them
	rows   []auditRow
	people map[string]string // credential key to person id

	persons map[string]*personRow // person id to what the log says of them (persons.go)
	invites map[[32]byte]invite   // invite entry hash to what a join through it gets
	owner   string                // the first person the log admits
	reader  uint64                // the log's minimum reader so far, which says whether a grant's expiry counts

	workloads map[string]*workloadRow // peer id bytes to the workload the log admitted (workloads.go)
}

// update reads the entries appended to log since the last call and returns every row.
// Rows are only appended, so the slice returned stays as it is.
func (x *netIndex) update(log *p2p.LogV2) []auditRow {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.read(log)
	return x.rows[:len(x.rows):len(x.rows)]
}

// read takes in the entries appended to log since the last read. The caller holds mu.
func (x *netIndex) read(log *p2p.LogV2) {
	if h, ok := log.HeadAt(x.n); !ok || h != x.head || x.people == nil {
		x.n, x.head, x.rows, x.people = 0, [sha256.Size]byte{}, nil, map[string]string{}
		x.persons, x.invites, x.owner, x.reader = map[string]*personRow{}, map[[32]byte]invite{}, "", 0
		x.workloads = map[string]*workloadRow{}
	}
	for w := range walkLog(log, x.n) {
		x.n, x.head = x.n+1, w.h
		if w.err != nil {
			continue
		}
		e, h, raw := w.e, w.h, w.raw
		switch e.Kind {
		case p2p.KindCredential:
			x.people[string(e.F[1])] = string(e.F[0])
		case p2p.KindJoin:
			x.people[string(e.F[2])] = string(e.F[1])
		}
		x.track(e, x.n, h)
		x.trackWorkload(e, x.n, h, x.people[string(actor(e))])
		action, _ := audited(e)
		t := int64(e.Time) //nolint:gosec // unix seconds of a verified entry
		if k := len(x.rows); k > 0 {
			t = max(t, x.rows[k-1].t)
		}
		x.rows = append(x.rows, auditRow{t: t, seq: x.n, action: action, person: x.people[string(actor(e))], raw: raw})
	}
}

// actor is the key that made an entry: the one it names, else its signer.
func actor(e p2p.EntryV2) []byte {
	if a := e.Actor(); a != nil {
		return a
	}
	return e.Signer
}

// rows is the network's audit rows and this node's in [since, until), each oldest first,
// and a reader of their events. until 0 is up to now.
func (s *Service) rows(since, until int64) (net, node []auditRow, rd *auditReader, err error) {
	node, names, err := s.journal.index()
	if err != nil {
		return nil, nil, nil, errJournal
	}
	rd = &auditReader{names: names}
	if s.journal != nil {
		rd.root = s.journal.root
	}
	return clip(s.audit.update(s.log), since, until), clip(node, since, until), rd, nil
}

// clip is the rows in [since, until); until 0 is no end.
func clip(rows []auditRow, since, until int64) []auditRow {
	at := func(t int64) int {
		i, _ := slices.BinarySearchFunc(rows, t, func(r auditRow, t int64) int { return cmp.Compare(r.t, t) })
		return i
	}
	lo, hi := at(since), len(rows)
	if until != 0 {
		hi = at(until)
	}
	return rows[lo:max(lo, hi)]
}

// walk is net and node, each oldest first, merged by time: oldest first, or newest first
// when back. On a tie a node row comes before a network one, oldest first: a node's
// sign-in or refusal comes before the network change it let through.
func walk(net, node []auditRow, back bool) iter.Seq[*auditRow] {
	return func(yield func(*auditRow) bool) {
		for len(net) > 0 || len(node) > 0 {
			var r *auditRow
			switch {
			case back && (len(node) == 0 || len(net) > 0 && net[len(net)-1].t >= node[len(node)-1].t):
				r, net = &net[len(net)-1], net[:len(net)-1]
			case back:
				r, node = &node[len(node)-1], node[:len(node)-1]
			case len(net) == 0 || len(node) > 0 && node[0].t <= net[0].t:
				r, node = &node[0], node[1:]
			default:
				r, net = &net[0], net[1:]
			}
			if !yield(r) {
				return
			}
		}
	}
}

// auditReader builds the events of rows, keeping the last journal file it read open.
type auditReader struct {
	root  *os.Root // the audit folder
	names []string // the journal's files, as node rows name them
	day   int
	f     *os.File
	buf   []byte
}

// event is r's audit event: who, what, when and the outcome, and the reason the actor
// gave. Never a name, a token or other content; an invite is named by its token's hash,
// as ListInvites names it.
func (rd *auditReader) event(r *auditRow) (*identityv1.AuditEvent, error) {
	if r.raw == nil {
		if rd.f == nil || rd.day != r.day {
			rd.close()
			f, err := rd.root.Open(rd.names[r.day])
			if err != nil {
				return nil, err
			}
			rd.f, rd.day = f, r.day
		}
		rd.buf = slices.Grow(rd.buf[:0], r.n)[:r.n]
		if _, err := rd.f.ReadAt(rd.buf, r.at); err != nil {
			return nil, err
		}
		return nodeEvent(rd.buf)
	}
	e, err := p2p.ParseV2(r.raw)
	if err != nil {
		return nil, err
	}
	a := actor(e)
	_, target := audited(e)
	h := sha256.Sum256(r.raw)
	return &identityv1.AuditEvent{
		Seq: e.Index, Time: stamp(time.Unix(int64(e.Time), 0)), Action: r.action, //nolint:gosec // unix seconds of a verified entry
		ActorPersonId: r.person, ActorCredentialId: hex.EncodeToString(a), Target: target,
		Outcome: identityv1.AuditEvent_OUTCOME_OK, Scope: identityv1.AuditEvent_SCOPE_NETWORK, EntryHash: h[:],
		Reason: string(e.Note()),
	}, nil
}

// close lets go of the open journal file, if any.
func (rd *auditReader) close() {
	if rd != nil && rd.f != nil {
		_ = rd.f.Close()
		rd.f = nil
	}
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
	case p2p.KindAttestation:
		return "policy.attestation", ""
	case p2p.KindAuthenticators:
		return "policy.authenticators", ""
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
	case p2p.KindRekey:
		h := sha256.Sum256(e.Raw)
		return "ca.rekey", hex.EncodeToString(h[:])
	case p2p.KindRekeyProof:
		return "ca.rekey_proof", hex.EncodeToString(f0)
	case p2p.KindHolders:
		h := sha256.Sum256(e.Raw)
		return "holders.set", hex.EncodeToString(h[:])
	case p2p.KindAction:
		h := sha256.Sum256(e.Raw)
		return "cosign.request", hex.EncodeToString(h[:])
	case p2p.KindApprove:
		return "cosign.approve", hex.EncodeToString(f0)
	case p2p.KindLink:
		return "person.link", string(f0)
	case p2p.KindSsoRules:
		h := sha256.Sum256(e.Raw)
		return "signin_rules.set", hex.EncodeToString(h[:])
	case p2p.KindSuspend:
		return "person.suspend", string(f0)
	case p2p.KindLift:
		return "person.lift", string(f0)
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
