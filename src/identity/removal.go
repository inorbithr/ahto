package identity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// removalCap is how long a receipt waits for the connected peers before it says
	// DONE_PARTIAL (RFC 0059, section 4.4).
	removalCap = 10 * time.Second
	// keptReceipts is how many receipts a node keeps in memory, the oldest dropped first. A
	// receipt is a few events; GetRemoval answers an older removal from the log alone.
	keptReceipts = 256
)

type step = identityv1.WatchRemovalResponse_Step

// receipt is one removal as this node saw it: the events, in order, and who is still to
// confirm. Events are appended under mu and never changed, so a watcher reads them by index.
type receipt struct {
	mu         sync.Mutex
	id         string
	person     string
	reason     string
	by         string
	at         time.Time // first sight on this node: the zero of since_commit_ms
	events     []*identityv1.WatchRemovalResponse
	watchers   []chan struct{} // one wake per watcher, capacity 1
	expect     map[string]struct{}
	claimed    bool // the authority that wrote the entry asked for the confirmations
	selfCut    bool // this node's own cut is done
	done       bool
	partial    bool
	unconfirm  []string
	offline    []string
	timer      *time.Timer
	suspension *identityv1.Suspension
	slowest    int64
}

// receipts is a node's removals by id, newest last.
type receipts struct {
	mu    sync.Mutex
	by    map[string]*receipt
	order []string
	susp  map[string]string // person -> id of the receipt of their standing suspension
}

// ensure is the receipt id, made at now when this node has none.
func (rs *receipts) ensure(id string, now time.Time) *receipt {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if r := rs.by[id]; r != nil {
		return r
	}
	if rs.by == nil {
		rs.by, rs.susp = map[string]*receipt{}, map[string]string{}
	}
	if len(rs.order) >= keptReceipts {
		if old := rs.by[rs.order[0]]; old != nil {
			old.stop()
		}
		delete(rs.by, rs.order[0])
		rs.order = rs.order[1:]
	}
	r := &receipt{id: id, at: now}
	rs.by[id] = r
	rs.order = append(rs.order, id)
	return r
}

func (rs *receipts) get(id string) *receipt {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.by[id]
}

// stop ends the receipt's timer and wakes its watchers for good.
func (r *receipt) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timer != nil {
		r.timer.Stop()
	}
	r.done = true
	r.wake()
}

// wake tells every watcher there is something new. The caller holds mu.
func (r *receipt) wake() {
	for _, w := range r.watchers {
		select {
		case w <- struct{}{}:
		default:
		}
	}
}

// add appends an event at now and returns it. The caller holds mu.
func (r *receipt) add(now time.Time, st step, peerID string, n int, localMs int64, ok bool, errMsg string) *identityv1.WatchRemovalResponse {
	ev := &identityv1.WatchRemovalResponse{
		RemovalId: r.id, Step: st, PeerId: peerID, N: int32(n), //nolint:gosec // a count of sessions or streams
		SinceCommitMs: now.Sub(r.at).Milliseconds(), PeerLocalMs: localMs, Ok: ok, Error: errMsg,
	}
	r.events = append(r.events, ev)
	if st == identityv1.WatchRemovalResponse_STEP_PEER_CUT && ev.SinceCommitMs > r.slowest {
		r.slowest = ev.SinceCommitMs
	}
	r.wake()
	return ev
}

// peerCut records that peerID holds the entry and has cut, and finishes the receipt when it
// was the last one waited for.
func (r *receipt) peerCut(s *Service, now time.Time, peerID string, n int, localMs int64) {
	r.mu.Lock()
	r.add(now, identityv1.WatchRemovalResponse_STEP_PEER_APPLIED, peerID, 0, localMs, true, "")
	r.add(now, identityv1.WatchRemovalResponse_STEP_PEER_CUT, peerID, n, localMs, true, "")
	delete(r.expect, peerID)
	r.selfCut = r.selfCut || peerID == s.Self
	finished := r.finish(now, false)
	r.mu.Unlock()
	if finished {
		s.noteRemoved(r)
	}
}

// finish appends DONE when the claimed receipt waits for no one, or DONE_PARTIAL when partial
// says the cap passed. It reports whether it finished the receipt now. The caller holds mu.
func (r *receipt) finish(now time.Time, partial bool) bool {
	if r.done || !r.claimed || !r.selfCut || (!partial && len(r.expect) > 0) {
		return false
	}
	r.done = true
	if r.timer != nil {
		r.timer.Stop()
	}
	if partial {
		r.partial = true
		r.unconfirm = r.unconfirm[:0]
		for p := range r.expect {
			r.unconfirm = append(r.unconfirm, p)
		}
		slices.Sort(r.unconfirm)
		r.add(now, identityv1.WatchRemovalResponse_STEP_DONE_PARTIAL, "", len(r.unconfirm), 0, false, "peers did not confirm in time")
		return true
	}
	r.add(now, identityv1.WatchRemovalResponse_STEP_DONE, "", 0, 0, true, "")
	return true
}

// noteRemoved writes the one audit line of a finished removal: who, which, how long.
func (s *Service) noteRemoved(r *receipt) {
	r.mu.Lock()
	person, id, slowest, partial := r.person, r.id, r.slowest, r.partial
	r.mu.Unlock()
	rec := record{Action: "person.removed", Person: person, Target: id, Outcome: "ok", Reason: fmt.Sprintf("slowest_ms=%d", slowest)}
	if partial {
		rec.Outcome = "partial"
	}
	s.journal.note(s.now(), rec)
}

// claim is the authority's ask that the connected peers confirm: the receipt waits for each
// of them, until removalCap. A peer that confirmed before the claim is not waited for.
func (r *receipt) claim(s *Service, connected, offline []string, self string) {
	r.mu.Lock()
	if r.claimed {
		r.mu.Unlock()
		return
	}
	r.claimed, r.offline = true, offline
	r.expect = make(map[string]struct{}, len(connected))
	for _, p := range connected {
		if p != self && !r.confirmed(p) {
			r.expect[p] = struct{}{}
		}
	}
	for _, p := range offline {
		r.add(time.Now(), identityv1.WatchRemovalResponse_STEP_PEER_OFFLINE, p, 0, 0, true, "")
	}
	finished := r.finish(time.Now(), false)
	if !finished && !r.done {
		r.timer = time.AfterFunc(s.removalWait(), func() {
			r.mu.Lock()
			f := r.finish(time.Now(), true)
			r.mu.Unlock()
			if f {
				s.noteRemoved(r)
			}
		})
	}
	r.mu.Unlock()
	if finished {
		s.noteRemoved(r)
	}
}

// endOwn ends a receipt this node did not write, with this node's own result: the authority
// that wrote the entry claims the receipt and waits for the peers, and no one claims it here,
// so a watcher would wait until it left. A claimed receipt is left alone.
func (r *receipt) endOwn(s *Service, now time.Time) {
	r.mu.Lock()
	if r.claimed {
		r.mu.Unlock()
		return
	}
	r.claimed = true
	finished := r.finish(now, false)
	r.mu.Unlock()
	if finished {
		s.noteRemoved(r)
	}
}

// confirmed reports whether peerID has a PEER_CUT event. The caller holds mu.
func (r *receipt) confirmed(peerID string) bool {
	return slices.ContainsFunc(r.events, func(e *identityv1.WatchRemovalResponse) bool {
		return e.GetStep() == identityv1.WatchRemovalResponse_STEP_PEER_CUT && e.GetPeerId() == peerID
	})
}

func (s *Service) removalWait() time.Duration {
	if s.waitCap > 0 {
		return s.waitCap
	}
	return removalCap
}

// startCuts starts the goroutine that cuts a removed person's sessions and streams, and tells
// the receipts: it wakes on every new snapshot (the OnChange hook only signals) and reads the
// entries it has not read. A node that starts reads from the log's end, so a restart cuts
// nothing twice and the log's old entries cost nothing.
func (s *Service) startCuts() {
	s.wake = make(chan struct{}, 1)
	s.quit = make(chan struct{})
	s.seen = s.log.Len()
	s.unhook = s.log.OnChange(func() {
		select {
		case s.wake <- struct{}{}:
		default: // one pass is due, and it reads every entry that is new
		}
	})
	s.cuts.Go(func() {
		// The same goroutine sweeps the records of ended invites, so they go within an hour of their
		// grace even on a node nobody lists invites on (ADR 0092).
		tick := time.NewTicker(invitePruneEvery)
		defer tick.Stop()
		for {
			select {
			case <-s.quit:
				return
			case <-s.wake:
				s.cutNew()
			case <-tick.C:
				s.pruneInvites()
			}
		}
	})
}

// stopCuts takes the hook off the log and waits for the goroutine.
func (s *Service) stopCuts() {
	s.stopOnce.Do(func() {
		if s.quit == nil {
			return
		}
		s.unhook()
		close(s.quit)
		s.cuts.Wait()
		s.rcpt.mu.Lock()
		defer s.rcpt.mu.Unlock()
		for _, r := range s.rcpt.by {
			r.stop()
		}
	})
}

// cutNew reads the entries since the last pass and cuts for the ones that end access.
func (s *Service) cutNew() {
	start := time.Now()
	for w := range walkLog(s.log, s.seen) {
		s.seen++
		if w.err != nil || len(w.e.F) < 2 {
			continue
		}
		switch w.e.Kind {
		case p2p.KindSuspend:
			s.cutPerson(w, start)
		case p2p.KindRevokePerson:
			// A revoke that names an admission since replaced ended nothing (apply): the new
			// admission's sessions and streams stay.
			if s.log.Snapshot().RevokeStands(string(w.e.F[0]), w.e.F[1]) {
				s.cutPerson(w, start)
				s.eraseInvites(string(w.e.F[0])) // what the node kept of their invite goes with them
			}
		case p2p.KindRevokeCredential:
			s.cutCredential(w.e.F[0])
		case p2p.KindLift:
			s.lifted(string(w.e.F[0]), start)
		}
	}
}

// cutPerson ends everything a person holds on this node, in the order the receipt shows, and
// confirms to the authority. It is the one place a removal reaches sessions and streams.
func (s *Service) cutPerson(w logEntry, start time.Time) {
	person, id := string(w.e.F[0]), hex.EncodeToString(w.h[:])
	r := s.rcpt.ensure(id, start)
	by := s.audit.personOf(s.log, actor(w.e))
	creds, grants := s.audit.holds(s.log, person)
	suspended, why := w.e.Kind == p2p.KindSuspend, endPersonRemoved
	if suspended {
		why = endSuspended
	}
	n, err := s.sessions.endWhere(why, func(x *session) bool { return x.person == person })
	kicked := 0
	if s.Kick != nil {
		kicked = s.Kick(person)
	}
	cut := 0
	if s.CutDevices != nil {
		cut = s.CutDevices()
	}
	now := time.Now()
	local := now.Sub(start).Milliseconds()
	r.mu.Lock()
	r.person, r.reason, r.by = person, string(w.e.Note()), by
	if r.by == "" {
		r.by = "sso"
	}
	r.add(r.at, identityv1.WatchRemovalResponse_STEP_COMMITTED, "", 0, 0, true, "")
	if suspended {
		r.add(now, identityv1.WatchRemovalResponse_STEP_SUSPENDED, "", 0, 0, true, "")
	}
	r.add(now, identityv1.WatchRemovalResponse_STEP_SESSIONS_ENDED, s.Self, n, 0, err == nil, errText(err))
	r.add(now, identityv1.WatchRemovalResponse_STEP_STREAMS_CUT, s.Self, kicked, 0, true, "")
	r.add(now, identityv1.WatchRemovalResponse_STEP_KEYS_REVOKED, "", creds, 0, true, "")
	r.add(now, identityv1.WatchRemovalResponse_STEP_GRANTS_DROPPED, "", grants, 0, true, "")
	if suspended {
		r.suspension = &identityv1.Suspension{Since: timestamppb.New(time.Unix(int64(w.e.Time), 0)), By: r.by, RemovalId: id} //nolint:gosec // unix seconds
	}
	r.mu.Unlock()
	if suspended {
		s.rcpt.mu.Lock()
		s.rcpt.susp[person] = id
		s.rcpt.mu.Unlock()
	}
	r.peerCut(s, now, s.Self, cut, local)
	if s.writing.Load() == 0 {
		r.endOwn(s, now) // no removal of this node is in flight: the writer was another node
	}
	if s.SendAck != nil {
		head, _ := s.log.HeadAt(s.seen)
		s.SendAck(p2p.RemovalAck{ID: w.h, Head: head, AppliedMs: start.UnixMilli(), CutMs: now.UnixMilli(), LocalMs: local})
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return "the sessions were not stored"
}

// cutCredential ends the sessions signed in with a revoked credential and the streams of its
// person, which the recheck keeps open only while some credential still stands.
func (s *Service) cutCredential(cred []byte) {
	_, _ = s.sessions.endWhere(endKeyRemoved, func(x *session) bool { return bytes.Equal(x.cred, cred) })
	if s.Kick != nil {
		if person := s.audit.personOf(s.log, cred); person != "" {
			s.Kick(person)
		}
	}
}

// lifted marks the receipt of a suspension the log has lifted.
func (s *Service) lifted(person string, now time.Time) {
	s.rcpt.mu.Lock()
	id := s.rcpt.susp[person]
	delete(s.rcpt.susp, person)
	s.rcpt.mu.Unlock()
	if r := s.rcpt.get(id); r != nil {
		r.mu.Lock()
		if r.suspension != nil {
			r.suspension.LiftedAt = timestamppb.New(now)
		}
		r.mu.Unlock()
	}
}

// Acked takes a peer's removal ack, from the stream p2p's OnRemovalAck verified: the peer's
// own cut, in its own milliseconds, goes into the receipt of the removal.
func (s *Service) Acked(from peer.ID, a p2p.RemovalAck) {
	if !s.on() {
		return
	}
	r := s.rcpt.ensure(hex.EncodeToString(a.ID[:]), time.Now())
	r.peerCut(s, time.Now(), from.String(), 0, a.LocalMs)
}

// receiptOf is the receipt of removal id as this node holds it, or, for a removal it did not
// see happen, the one the log alone gives: who, why and when, with no peer steps.
func (s *Service) receiptOf(id string) (*identityv1.RemovalReceipt, error) {
	raw, err := hex.DecodeString(id)
	if err != nil || len(raw) != 32 {
		return nil, status.Error(codes.InvalidArgument, "a removal id is 64 hex digits")
	}
	if r := s.rcpt.get(id); r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.person != "" {
			out := r.pb(s.at(r))
			if out.Suspension != nil {
				out.Suspension = s.suspensionOf(r.person, id, r.by, out.Suspension.Since, out.Suspension.LiftedAt)
			}
			return out, nil
		}
	}
	e, _, ok := s.find(func(e p2p.EntryV2, h [32]byte) bool {
		return (e.Kind == p2p.KindSuspend || e.Kind == p2p.KindRevokePerson) && bytes.Equal(h[:], raw)
	})
	if !ok {
		return nil, status.Error(codes.NotFound, "no such removal")
	}
	by := s.audit.personOf(s.log, actor(e))
	if by == "" {
		by = "sso"
	}
	at := timestamppb.New(time.Unix(int64(e.Time), 0)) //nolint:gosec // unix seconds
	out := &identityv1.RemovalReceipt{
		RemovalId: id, PersonId: string(e.F[0]), Reason: string(e.Note()), RemovedBy: by, RequestedAt: at, CommittedAt: at,
	}
	if e.Kind == p2p.KindSuspend {
		out.Suspension = s.suspensionOf(string(e.F[0]), id, by, at, nil)
	}
	return out, nil
}

// at is when the receipt's first sight was, as a time on the authority's clock.
func (s *Service) at(r *receipt) time.Time { return r.at }

// suspensionOf is the standing suspension of person, from the log, for a receipt.
func (s *Service) suspensionOf(person, id, by string, since, lifted *timestamppb.Timestamp) *identityv1.Suspension {
	snap := s.log.Snapshot()
	out := &identityv1.Suspension{Since: since, By: by, RemovalId: id, LiftedAt: lifted}
	if held, ok := snap.Suspension(person); ok {
		n, h := approvalsOf(snap, person, held.Admission)
		out.ApprovalsNeeded, out.ApprovalsHave = int32(n), int32(h) //nolint:gosec // k is at most 32
	}
	return out
}

// pb is the receipt as the API gives it. The caller holds mu.
func (r *receipt) pb(at time.Time) *identityv1.RemovalReceipt {
	t := timestamppb.New(at)
	out := &identityv1.RemovalReceipt{
		RemovalId: r.id, PersonId: r.person, Reason: r.reason, RemovedBy: r.by, RequestedAt: t, CommittedAt: t,
		SlowestConnectedMs: r.slowest, OfflinePeers: slices.Clone(r.offline), UnconfirmedPeers: slices.Clone(r.unconfirm),
		Partial: r.partial,
	}
	for _, e := range r.events {
		out.Events = append(out.Events, proto.Clone(e).(*identityv1.WatchRemovalResponse))
	}
	if r.suspension != nil {
		out.Suspension = proto.Clone(r.suspension).(*identityv1.Suspension)
	}
	return out
}

// GetRemoval is the receipt of a removal or a suspension. The gateway lets only an admin call it.
func (s *Service) GetRemoval(ctx context.Context, req *identityv1.GetRemovalRequest) (*identityv1.GetRemovalResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	rc, err := s.receiptOf(req.GetRemovalId())
	if err != nil {
		return nil, err
	}
	return &identityv1.GetRemovalResponse{Receipt: rc}, nil
}

// WatchRemoval streams the events of a removal: those it has, then each as it happens, until
// DONE or DONE_PARTIAL, or until the caller goes. The gateway lets only an admin call it.
func (s *Service) WatchRemoval(req *identityv1.WatchRemovalRequest, stream grpc.ServerStreamingServer[identityv1.WatchRemovalResponse]) error {
	if !s.on() {
		return errOff
	}
	r := s.rcpt.get(req.GetRemovalId())
	if r == nil {
		if _, err := s.receiptOf(req.GetRemovalId()); err != nil {
			return err
		}
		return nil // the log has it, and this node saw no events: GetRemoval has all there is
	}
	wake := make(chan struct{}, 1)
	r.mu.Lock()
	r.watchers = append(r.watchers, wake)
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.watchers = slices.DeleteFunc(r.watchers, func(w chan struct{}) bool { return w == wake })
		r.mu.Unlock()
	}()
	sent := 0
	for {
		r.mu.Lock()
		next, done := r.events[sent:], r.done
		r.mu.Unlock()
		for _, e := range next {
			if err := stream.Send(e); err != nil {
				return err
			}
		}
		sent += len(next)
		if done { // the events were read under the lock that saw done: these are the last
			return nil
		}
		select {
		case <-wake:
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
}

// ConfirmRemovalStep takes the one step only the admin's own client knows: that it closed
// the person's shared sessions. Admins only (NEED_ADMIN, as Revoke); the receipt keeps who
// reported it.
func (s *Service) ConfirmRemovalStep(ctx context.Context, req *identityv1.ConfirmRemovalStepRequest) (*identityv1.ConfirmRemovalStepResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	if req.GetStep() != identityv1.WatchRemovalResponse_STEP_SHARED_SESSIONS_CLOSED {
		return nil, status.Error(codes.InvalidArgument, "only STEP_SHARED_SESSIONS_CLOSED is reported by a client")
	}
	if req.GetN() < 0 || req.GetTookMs() < 0 {
		return nil, status.Error(codes.InvalidArgument, "n and took_ms are not negative")
	}
	r := s.rcpt.get(req.GetRemovalId())
	if r == nil {
		return nil, status.Error(codes.NotFound, "this node holds no receipt of that removal")
	}
	r.mu.Lock()
	r.add(time.Now(), identityv1.WatchRemovalResponse_STEP_SHARED_SESSIONS_CLOSED, "", int(req.GetN()), req.GetTookMs(), true, "").ReportedBy = cur.person
	r.mu.Unlock()
	return &identityv1.ConfirmRemovalStepResponse{}, nil
}

// LiftSuspension ends a person's suspension with a holder's own signature (RFC 0059, D13).
// With no signature it answers the payload to sign; with one it writes the KindLift, which
// the log accepts only from a live holder who is not the person.
func (s *Service) LiftSuspension(ctx context.Context, req *identityv1.LiftSuspensionRequest) (*identityv1.LiftSuspensionResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	if !p2p.Text(req.GetReason(), p2p.MaxNote) {
		return nil, status.Errorf(codes.InvalidArgument, "a reason is at most %d bytes of text with no control characters", p2p.MaxNote)
	}
	susp, ok := s.log.Snapshot().Suspension(req.GetPersonId())
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "the person is not suspended")
	}
	payload := p2p.LiftPayload(s.log.Network(), req.GetPersonId(), susp.Admission, susp.Entry)
	if len(req.GetSignature()) == 0 {
		return &identityv1.LiftSuspensionResponse{Payload: payload, Domain: p2p.LiftDomain}, nil
	}
	raw, err := s.write(p2p.Draft{Kind: p2p.KindLift, F: [][]byte{[]byte(req.GetPersonId()), susp.Admission[:], cur.cred, req.GetSignature()}}, cur.cred, req.GetReason())
	if err != nil {
		return nil, err
	}
	e, err := p2p.ParseV2(raw)
	if err != nil {
		return nil, status.Error(codes.Internal, "the committed entry does not parse")
	}
	return &identityv1.LiftSuspensionResponse{Seq: e.Index}, nil
}

// approvalsOf is k, and the approvals the log holds now for the final removal of person, who
// was admitted by the entry adm: the open action whose operation is that KindRevokePerson.
func approvalsOf(snap *p2p.Snapshot, person string, adm [32]byte) (needed, have int) {
	c := snap.Cosign()
	op := p2p.OpDigest(p2p.KindRevokePerson, []byte(person), adm[:])
	for _, a := range c.Open {
		if a.Op == op {
			have = max(have, len(a.Signers)/sha256.Size)
		}
	}
	return c.K, have
}
