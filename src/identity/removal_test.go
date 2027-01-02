package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"slices"
	"sort"
	"testing"
	"time"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"github.com/inorbithr/ahto/src/testwait"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var watchStatus = &transcode.Rpc{Backend: protocol.BaseBackend, Method: basev1.File_ahto_base_v1_base_proto.Services().ByName("BaseService").Methods().ByName("WatchStatus"), Bindings: []transcode.Binding{{Verb: http.MethodGet}}}

// A call and an open stream are refused right after a suspension: the credential stops
// counting in the snapshot, so Authorize and the stream's recheck both say no with no help
// from the cut (the reviewer's condition on the suspend kinds).
func TestSuspendRefusesCallAndStream(t *testing.T) {
	h := newHolderNet(t)
	g, _ := h.gateway(t)
	ping, _ := g.Lookup("base.Ping")
	c := caller(t, h.session(t, h.keys["p2"]))
	if _, err := h.svc.Authorize(c, ping, nil); err != nil {
		t.Fatalf("before: %v", err)
	}
	if err := h.svc.Reauthorize(c, watchStatus, nil); err != nil {
		t.Fatalf("stream before: %v", err)
	}
	as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
	if _, err := h.client.Revoke(as, revokePerson("p2")); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.log.Snapshot().Suspension("p2"); !ok {
		t.Fatal("not suspended")
	}
	if _, err := h.svc.Authorize(c, ping, nil); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("a live call of a suspended admin: %v", err)
	}
	if err := h.svc.Reauthorize(c, watchStatus, nil); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("an open stream of a suspended admin: %v", err)
	}
}

// openStream opens the idle WatchStatus stream of caller c on gateway g and reads its first
// message. The returned channel carries the status the stream ends with.
func openStream(t *testing.T, g *protocol.Gateway, c *protocol.Caller) (*protocol.Stream, chan error) {
	t.Helper()
	s, err := g.Invoke(protocol.WithCaller(t.Context(), c), "test", watchStatus, &basev1.WatchStatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recv(); err != nil {
		t.Fatal(err)
	}
	end := make(chan error, 1)
	go func() { _, err := s.Recv(); end <- err }()
	return s, end
}

// removalRig is the fixture with a gateway whose idle recheck is an hour away, so only the cut
// on the publish ends a stream within the test.
func removalRig(t *testing.T, kick bool) (*holderNet, *protocol.Gateway) {
	t.Helper()
	return removalRigAt(t, kick, time.Now().Truncate(time.Second))
}

func removalRigAt(t *testing.T, kick bool, start time.Time) (*holderNet, *protocol.Gateway) {
	t.Helper()
	h := newHolderNetAt(t, start)
	h.clockOn(t) // the log and the service read one clock, which a test may move an hour on
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{
		Version: "test", Environment: "development", Logger: h.logger, Local: []protocol.Local{h.svc.Local()},
		Identity: protocol.Identity{Authorize: h.svc.Authorize, Recheck: h.svc.Reauthorize}, RecheckEvery: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	if kick {
		h.svc.Kick = g.Kick
	}
	return h, g
}

// A removal ends the person's sessions and open streams at once, on the publish of the
// snapshot: not at the next call and not at the next recheck, an hour away here. With the hook
// removed the same stream stays open, so the test proves the mechanism and not the tick. The
// receipt names each step and ends DONE.
func TestRemovalEndsSessionsAndStreamsAtOnce(t *testing.T) {
	for _, kick := range []bool{true, false} {
		t.Run(fmt.Sprintf("kick=%v", kick), func(t *testing.T) { removalAtOnce(t, kick) })
	}
}

func removalAtOnce(t *testing.T, kick bool) {
	{
		h, g := removalRig(t, kick)
		sec := h.session(t, h.keys["m1"])
		c := caller(t, sec)
		s, end := openStream(t, g, c)
		defer s.Close()
		if n := len(h.svc.sessions.of("m1")); n != 1 {
			t.Fatalf("m1 holds %d sessions", n)
		}
		as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
		resp, err := h.client.Revoke(as, revokePerson("m1"))
		if err != nil {
			t.Fatal(err)
		}
		if resp.GetOutcome() != identityv1.RevokeResponse_OUTCOME_REMOVED || len(resp.GetRemovalId()) != 64 || resp.GetCommittedAt() == nil {
			t.Fatalf("the answer %v", resp)
		}
		if !kick {
			select {
			case err := <-end:
				t.Fatalf("with no Kick the stream ended before its recheck: %v", err)
			case <-time.After(300 * time.Millisecond):
			}
			return
		}
		select {
		case err := <-end:
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("the stream ended with %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the stream was not cut at the publish")
		}
		testwait.Eventually(t, "the sessions end", func() bool { return len(h.svc.sessions.of("m1")) == 0 })
		var got *identityv1.RemovalReceipt
		testwait.Eventually(t, "the receipt is done", func() bool {
			r, err := h.client.GetRemoval(as, &identityv1.GetRemovalRequest{RemovalId: resp.GetRemovalId()})
			got = r.GetReceipt()
			return err == nil && slices.ContainsFunc(got.GetEvents(), func(e *identityv1.WatchRemovalResponse) bool {
				return e.GetStep() == identityv1.WatchRemovalResponse_STEP_DONE
			})
		})
		steps := map[identityv1.WatchRemovalResponse_Step]int32{}
		for _, e := range got.GetEvents() {
			steps[e.GetStep()] = e.GetN()
		}
		if steps[identityv1.WatchRemovalResponse_STEP_SESSIONS_ENDED] != 1 || steps[identityv1.WatchRemovalResponse_STEP_STREAMS_CUT] != 1 || steps[identityv1.WatchRemovalResponse_STEP_KEYS_REVOKED] != 1 {
			t.Fatalf("the receipt counts %v", steps)
		}
		if got.GetPersonId() != "m1" || got.GetRemovedBy() != "p1" || got.GetPartial() {
			t.Fatalf("the receipt %v", got)
		}
		// The audit line of the removal names the slowest time.
		testwait.Eventually(t, "the audit line", func() bool { return slices.Contains(h.svc.journalActions(t), "person.removed") })
	}
}

// journalActions is the actions of this node's audit rows.
func (s *Service) journalActions(t *testing.T) []string {
	t.Helper()
	_, node, _, err := s.rows(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range node {
		out = append(out, r.action)
	}
	return out
}

// A suspended admin's receipt says SUSPENDED and how many approvals the final removal has,
// Person says why the person is out, and a holder's lift brings them back.
func TestSuspendLiftReceipt(t *testing.T) {
	h, _ := removalRig(t, true)
	as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
	resp, err := h.client.Revoke(as, revokePerson("p2"))
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetOutcome() != identityv1.RevokeResponse_OUTCOME_SUSPENDED || resp.GetApprovalsNeeded() != 3 || resp.GetApprovalsHave() != 0 {
		t.Fatalf("the answer %v", resp)
	}
	rc, err := h.client.GetRemoval(as, &identityv1.GetRemovalRequest{RemovalId: resp.GetRemovalId()})
	if err != nil || rc.GetReceipt().GetSuspension().GetBy() != "p1" || rc.GetReceipt().GetSuspension().GetApprovalsNeeded() != 3 {
		t.Fatalf("the receipt %v %v", rc, err)
	}
	list, err := h.client.ListPersons(as, &identityv1.ListPersonsRequest{IncludeRevoked: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list.GetPersons() {
		if (p.GetId() == "p2") != (p.GetSuspended() != nil) {
			t.Fatalf("person %s suspended=%v", p.GetId(), p.GetSuspended())
		}
		if p.GetId() == "p2" && p.GetSuspended().GetRemovalId() != resp.GetRemovalId() {
			t.Fatalf("the person's suspension names receipt %q, want %q", p.GetSuspended().GetRemovalId(), resp.GetRemovalId())
		}
	}

	// A holder lifts: the draft first, then the signature over its payload.
	hs := ctx(origin, sessionID(t, h.session(t, h.keys["h1"])))
	d, err := h.client.LiftSuspension(hs, &identityv1.LiftSuspensionRequest{PersonId: "p2"})
	if err != nil || len(d.GetPayload()) == 0 || d.GetDomain() != p2p.LiftDomain {
		t.Fatalf("the draft %v %v", d, err)
	}
	// A non-holder's signature lifts nothing.
	bad, err := p2p.SignDomain(h.keys["p1"], p2p.LiftDomain, d.GetPayload())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.client.LiftSuspension(as, &identityv1.LiftSuspensionRequest{PersonId: "p2", Signature: bad}); err == nil {
		t.Fatal("a non-holder lifted")
	}
	sig, err := p2p.SignDomain(h.keys["h1"], p2p.LiftDomain, d.GetPayload())
	if err != nil {
		t.Fatal(err)
	}
	lift, err := h.client.LiftSuspension(hs, &identityv1.LiftSuspensionRequest{PersonId: "p2", Reason: "back", Signature: sig})
	if err != nil || lift.GetSeq() == 0 {
		t.Fatalf("the lift %v %v", lift, err)
	}
	if _, ok := h.log.Snapshot().Suspension("p2"); ok {
		t.Fatal("still suspended after the lift")
	}
	if _, err := h.client.LiftSuspension(hs, &identityv1.LiftSuspensionRequest{PersonId: "p2"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a lift of a person who is not suspended: %v", err)
	}
	testwait.Eventually(t, "the receipt shows the lift", func() bool {
		rc, _ := h.client.GetRemoval(as, &identityv1.GetRemovalRequest{RemovalId: resp.GetRemovalId()})
		return rc.GetReceipt().GetSuspension().GetLiftedAt() != nil
	})
}

// WatchRemoval streams the receipt's events and ends at DONE; a peer the authority waits for
// that never confirms ends it DONE_PARTIAL at the cap and is listed; a late ack is taken.
func TestWatchRemovalPartial(t *testing.T) {
	h, _ := removalRig(t, true)
	h.svc.waitCap = 200 * time.Millisecond
	h.svc.Self = "self"
	h.svc.Peers = func() ([]string, []string) { return []string{"peerA", "peerB"}, []string{"gone"} }
	as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
	resp, err := h.client.Revoke(as, revokePerson("m1"))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := h.client.WatchRemoval(as, &identityv1.WatchRemovalRequest{RemovalId: resp.GetRemovalId()})
	if err != nil {
		t.Fatal(err)
	}
	var steps []identityv1.WatchRemovalResponse_Step
	for {
		e, err := ws.Recv()
		if err != nil {
			break
		}
		steps = append(steps, e.GetStep())
	}
	last := steps[len(steps)-1]
	if last != identityv1.WatchRemovalResponse_STEP_DONE_PARTIAL {
		t.Fatalf("the watch ended with %v in %v", last, steps)
	}
	rc, err := h.client.GetRemoval(as, &identityv1.GetRemovalRequest{RemovalId: resp.GetRemovalId()})
	r := rc.GetReceipt()
	if err != nil || !r.GetPartial() || !slices.Equal(r.GetUnconfirmedPeers(), []string{"peerA", "peerB"}) || !slices.Equal(r.GetOfflinePeers(), []string{"gone"}) {
		t.Fatalf("the receipt %v %v", r, err)
	}
	// A client reports the one step only it knows.
	if _, err := h.client.ConfirmRemovalStep(as, &identityv1.ConfirmRemovalStepRequest{RemovalId: resp.GetRemovalId(), Step: identityv1.WatchRemovalResponse_STEP_PEER_CUT}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a client reported a peer step: %v", err)
	}
	if _, err := h.client.ConfirmRemovalStep(as, &identityv1.ConfirmRemovalStepRequest{RemovalId: resp.GetRemovalId(), Step: identityv1.WatchRemovalResponse_STEP_SHARED_SESSIONS_CLOSED}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.client.GetRemoval(as, &identityv1.GetRemovalRequest{RemovalId: "zz"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a malformed id: %v", err)
	}
	if _, err := h.client.GetRemoval(as, &identityv1.GetRemovalRequest{RemovalId: hexKey(make([]byte, 32))}); status.Code(err) != codes.NotFound {
		t.Fatalf("an unknown id: %v", err)
	}
}

// An admin reports the client's step, as only an admin removes a person, and the receipt keeps
// who reported it. A member and a holder who is no admin are refused and add nothing.
func TestConfirmRemovalStepIsAdminOnly(t *testing.T) {
	h, g := removalRig(t, true)
	confirm, ok := g.Lookup("identity.ConfirmRemovalStep")
	if !ok {
		t.Fatal("no identity.ConfirmRemovalStep")
	}
	admin := h.session(t, h.keys["p1"])
	as := ctx(origin, sessionID(t, admin))
	resp, err := h.client.Revoke(as, revokePerson("m1"))
	if err != nil {
		t.Fatal(err)
	}
	req := &identityv1.ConfirmRemovalStepRequest{RemovalId: resp.GetRemovalId(), Step: identityv1.WatchRemovalResponse_STEP_SHARED_SESSIONS_CLOSED, N: 2}
	report := func(person string) error {
		s, err := g.Invoke(protocol.WithCaller(t.Context(), caller(t, h.session(t, h.keys[person]))), "test", confirm, req)
		if err == nil {
			_, err = s.Recv()
		}
		return err
	}
	if err := report("h1"); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a holder who is no admin reported a step: %v", err)
	}
	for _, person := range []string{"p1", "p2"} {
		if err := report(person); err != nil {
			t.Fatalf("admin %s: %v", person, err)
		}
	}
	rc, err := h.client.GetRemoval(as, &identityv1.GetRemovalRequest{RemovalId: resp.GetRemovalId()})
	if err != nil {
		t.Fatal(err)
	}
	var by []string
	for _, e := range rc.GetReceipt().GetEvents() {
		if e.GetStep() == identityv1.WatchRemovalResponse_STEP_SHARED_SESSIONS_CLOSED {
			by = append(by, e.GetReportedBy())
		} else if e.GetReportedBy() != "" {
			t.Fatalf("%v is not a client's report but names %q", e.GetStep(), e.GetReportedBy())
		}
	}
	if !slices.Equal(by, []string{"p1", "p2"}) {
		t.Fatalf("the receipt says the step was reported by %v", by)
	}
}

// With every connected peer's ack in, the receipt says DONE and the slowest time is the
// slowest peer's.
func TestRemovalDoneWhenAllAck(t *testing.T) {
	h, _ := removalRig(t, true)
	h.svc.Self = "self"
	pa := newPeer(t)
	h.svc.Peers = func() ([]string, []string) { return []string{pa.String()}, nil }
	as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
	resp, err := h.client.Revoke(as, revokePerson("m1"))
	if err != nil {
		t.Fatal(err)
	}
	id := resp.GetRemovalId()
	get := func() *identityv1.RemovalReceipt {
		rc, _ := h.client.GetRemoval(as, &identityv1.GetRemovalRequest{RemovalId: id})
		return rc.GetReceipt()
	}
	time.Sleep(50 * time.Millisecond)
	if slices.ContainsFunc(get().GetEvents(), func(e *identityv1.WatchRemovalResponse) bool {
		return e.GetStep() == identityv1.WatchRemovalResponse_STEP_DONE
	}) {
		t.Fatal("DONE before the peer confirmed")
	}
	raw, err := hex.DecodeString(id)
	if err != nil {
		t.Fatal(err)
	}
	h.svc.Acked(pa, p2p.RemovalAck{ID: [32]byte(raw), LocalMs: 7})
	testwait.Eventually(t, "DONE", func() bool {
		return slices.ContainsFunc(get().GetEvents(), func(e *identityv1.WatchRemovalResponse) bool {
			return e.GetStep() == identityv1.WatchRemovalResponse_STEP_DONE
		})
	})
}

// A removal over the hour's limit is answered, not refused: NEEDS_APPROVAL with a holder set,
// WAIT with retry_after without one. The log's own limit is five a signer an hour.
func TestRevokeOverTheLimit(t *testing.T) {
	h := newHolderNet(t)
	as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
	for i := range 5 {
		id := "x" + string(rune('a'+i))
		h.person(t, id, RoleMember, "")
		if resp, err := h.client.Revoke(as, revokePerson(id)); err != nil || resp.GetOutcome() != identityv1.RevokeResponse_OUTCOME_REMOVED {
			t.Fatalf("removal %d: %v %v", i, resp, err)
		}
	}
	dev := h.person(t, "x6", RoleMember, "")
	resp, err := h.client.Revoke(as, revokePerson("x6"))
	if err != nil || resp.GetOutcome() != identityv1.RevokeResponse_OUTCOME_NEEDS_APPROVAL || resp.GetSeq() != 0 || resp.GetApprovalsNeeded() != 3 {
		t.Fatalf("the sixth removal in the hour: %v %v", resp, err)
	}
	key, _ := p2p.KeyV2(dev)
	if _, ok := h.log.Snapshot().Credential(key); !ok {
		t.Fatal("the refused removal took effect")
	}
}

// A soak: a thousand people are signed in, streamed and removed; goroutines come back to where
// they began and the heap is flat after a collection (RFC 0059, section 10, step 5).
func TestRemovalSoak(t *testing.T) {
	h, g := removalRig(t, true)
	as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
	round := func(i int) {
		id := "s" + string(rune('a'+i%26)) + string(rune('a'+i/26%26))
		dev := h.personNow(t, id)
		c := caller(t, h.session(t, dev))
		s, end := openStream(t, g, c)
		if _, err := h.client.Revoke(as, revokePerson(id)); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-end:
			if err == nil {
				t.Fatal("the stream ended with no status")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the stream stayed open")
		}
		s.Close()
	}
	// The hour's limit is five a signer: the log's clock moves an hour on every four removals.
	next := func(i int) {
		if i%4 == 0 {
			h.hourOn()
		}
		round(i)
	}
	for i := range 40 {
		next(i)
	}
	runtime.GC()
	before := runtime.NumGoroutine()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	heap0 := ms.HeapAlloc
	for i := 40; i < 120; i++ {
		next(i)
	}
	testwait.Eventually(t, "goroutines are back", func() bool { return runtime.NumGoroutine() <= before })
	runtime.GC()
	runtime.ReadMemStats(&ms)
	if grow := int64(ms.HeapAlloc) - int64(heap0); grow > 4<<20 {
		t.Fatalf("the heap grew %d bytes over the removals", grow)
	}
}

// The cut is timed on one clock: from the removal's commit to the person's session ended and
// stream closed, 200 removals (RFC 0059, section 7, "sessions on the authority").
func TestRemovalCutBound(t *testing.T) {
	if testing.Short() {
		t.Skip("200 removals")
	}
	h, g := removalRig(t, true)
	as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
	var lat []time.Duration
	for i := range 200 {
		if i%4 == 0 {
			h.hourOn() // the log's limit is five a signer an hour
		}
		id := "r" + string(rune('a'+i%26)) + string(rune('a'+i/26%26))
		dev := h.personNow(t, id)
		s, end := openStream(t, g, caller(t, h.session(t, dev)))
		t0 := time.Now()
		if _, err := h.client.Revoke(as, revokePerson(id)); err != nil {
			t.Fatal(err)
		}
		if err := <-end; err == nil {
			t.Fatal("the stream ended with no status")
		}
		lat = append(lat, time.Since(t0))
		s.Close()
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	t.Logf("commit to the stream cut on the authority, 200 removals: p50 %v p95 %v max %v", lat[99], lat[189], lat[199])
	if lat[189] > time.Second {
		t.Fatalf("p95 %v is over one second", lat[189])
	}
}

// A revoke that names an admission since replaced ends nothing in the log (apply), so it must
// cut nothing: the person's sessions and streams of the new admission stay. The control is a
// revoke of the standing admission, which cuts them. Entries are read in order, so a removal
// of another person after the stale revoke shows the stale one was read first.
func TestStaleRevokeCutsNothing(t *testing.T) {
	h, g := removalRig(t, true)
	stale, err := h.svc.revoke(revokePerson("m1")) // names m1's first admission
	if err != nil {
		t.Fatal(err)
	}
	as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
	if _, err := h.client.Revoke(as, revokePerson("m1")); err != nil {
		t.Fatal(err)
	}
	// m1 is admitted again, as a new principal with a new key.
	key := h.person(t, "m1", RoleMember, "")
	c := caller(t, h.session(t, key))
	s, end := openStream(t, g, c)
	defer s.Close()
	if n := len(h.svc.sessions.of("m1")); n != 1 {
		t.Fatalf("m1 holds %d sessions after the new admission", n)
	}

	// The stale revoke lands, then a removal that does cut: when that one's receipt is done the
	// cutting goroutine has passed the stale entry.
	h.add(t, h.admin, stale)
	h.person(t, "m2", RoleMember, "")
	resp, err := h.client.Revoke(as, revokePerson("m2"))
	if err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "the later removal is done", func() bool {
		r, err := h.client.GetRemoval(as, &identityv1.GetRemovalRequest{RemovalId: resp.GetRemovalId()})
		return err == nil && slices.ContainsFunc(r.GetReceipt().GetEvents(), func(e *identityv1.WatchRemovalResponse) bool {
			return e.GetStep() == identityv1.WatchRemovalResponse_STEP_DONE
		})
	})
	if n := len(h.svc.sessions.of("m1")); n != 1 {
		t.Fatalf("a stale revoke ended m1's session: %d left", n)
	}
	select {
	case err := <-end:
		t.Fatalf("a stale revoke ended m1's stream: %v", err)
	default:
	}

	// Control: a revoke of the standing admission cuts both.
	if _, err := h.client.Revoke(as, revokePerson("m1")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-end:
		if status.Code(err) != codes.Unauthenticated {
			t.Fatalf("the stream ended with %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the revoke of the standing admission did not cut the stream")
	}
	testwait.Eventually(t, "the session ends", func() bool { return len(h.svc.sessions.of("m1")) == 0 })
}

// On a node that did not write the removal no one claims the receipt; the node ends it with
// its own result, and a watcher there is not left waiting. The entry goes into the log as a
// peer's would, with no Revoke call on this node.
func TestWatchRemovalOnANodeThatDidNotWriteIt(t *testing.T) {
	h, _ := removalRig(t, true)
	d, err := h.svc.revoke(revokePerson("m1"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := h.log.Add(h.admin, d)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	id := hex.EncodeToString(sum[:])
	testwait.Eventually(t, "the receipt exists", func() bool { return h.svc.rcpt.get(id) != nil })
	as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
	wc, cancel := context.WithTimeout(as, 3*time.Second)
	defer cancel()
	ws, err := h.client.WatchRemoval(wc, &identityv1.WatchRemovalRequest{RemovalId: id})
	if err != nil {
		t.Fatal(err)
	}
	var last identityv1.WatchRemovalResponse_Step
	for {
		e, err := ws.Recv()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatalf("the watch did not end with this node's result: %v", err)
			}
			break
		}
		last = e.GetStep()
	}
	if last != identityv1.WatchRemovalResponse_STEP_DONE {
		t.Fatalf("the watch ended with %v", last)
	}
}
