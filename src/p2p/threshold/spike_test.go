//go:build threshold_spike

package threshold

import (
	"testing"

	"go.dedis.ch/kyber/v4"
	"go.dedis.ch/kyber/v4/share"
	"go.dedis.ch/kyber/v4/sign/tbls"

	"github.com/inorbithr/ahto/src/p2p"
)

func approve(t *testing.T, h *net, req int, a Action, signers []int) [32]byte {
	t.Helper()
	id := h.request(req, a, h.now+1)
	for k, i := range signers {
		h.partial(i, id, h.now+1+int64(k))
	}
	return id
}

func TestDKGAndSign(t *testing.T) {
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	h.dkg(3, idx)
	h.mustNoRefusals()
	h.agree()
	ep := h.ledger().Epoch()
	if ep == nil || ep.Epoch != 1 || ep.T != 3 || len(ep.Holders) != 5 {
		t.Fatalf("epoch state %+v", ep)
	}
	h.derive(idx)

	a := Action{Method: "SourceService.RemoveRepository", Executor: h.nodeHex[4], Expiry: h.now + 3600,
		Operation: digest("op"), Target: digest("repo-1"), Summary: digest("remove repo-1")}
	id := approve(t, h, 0, a, []int{1, 2, 3})
	h.mustNoRefusals()
	if n := len(h.ledger().Counted(id)); n != 3 {
		t.Fatalf("%d partials count, want 3", n)
	}
	// The executor (node 4) aggregates and writes the used-approval entry.
	dr, err := UsedDraft(h.ledger(), id, h.now+10)
	if err != nil {
		t.Fatal(err)
	}
	h.add(4, dr, h.now+10)
	h.mustNoRefusals()
	h.agree()
	if !h.ledger().Used(id) {
		t.Fatal("the approval was not recorded as used")
	}
	// The same approval a second time is refused, on every ledger.
	h.add(4, dr, h.now+11)
	if !refusedWith(h.ledger(), "was used") {
		t.Fatalf("a second use was not refused: %v", h.ledger().Refused)
	}
	h.agree()
}

// groupSign has the nodes idx sign a fresh request by node req and returns the group signature
// and its payload digest.
func groupSign(t *testing.T, h *net, req int, idx []int, a Action) ([]byte, [32]byte, [32]byte) {
	t.Helper()
	id := approve(t, h, req, a, idx)
	pl, _ := h.ledger().Payload(id)
	dg := payloadDigest(pl)
	sig, err := Aggregate(h.ledger().Counted(id), h.ledger().Epoch().T)
	if err != nil {
		t.Fatal(err)
	}
	return sig, dg, id
}

func act(h *net) Action {
	return Action{Method: "IdentityService.Revoke", Expiry: h.now + 3600, Operation: digest("op"), Target: digest("t"), Summary: digest("s")}
}

// Reshare: a holder leaves and one joins; the group key stays, the shares change, the new set
// signs, and an old-epoch partial is refused. The reshare is opened by an approval of that
// exact opening.
func TestReshare(t *testing.T) {
	h := newNet(t, 5)
	h.dkg(3, []int{0, 1, 2, 3})
	h.derive([]int{0, 1, 2, 3})
	old := h.ledger().Epoch()
	oldKey := encodePoint(old.GroupKey)
	oldShare0 := h.nodes[0].Share

	// A request opened in epoch 1 and left pending across the reshare.
	pending := h.request(0, act(h), h.now+1)

	// Node 3 leaves, node 4 joins (a fresh slot); t stays 3.
	sp := h.spec(true, 2, 3, []int{0, 1, 2, 4})
	sp.OldEpoch, sp.OldGroupKey = 1, oldKey
	sp.DealBy, sp.RespondBy, sp.JustifyBy = h.now+500, h.now+600, h.now+700
	target := OpenHash(netName, sp)
	a := act(h)
	a.Method, a.Target = ReshareMethod, target
	id := approve(t, h, 0, a, []int{1, 2, 3})
	pl, _ := h.ledger().Payload(id)
	dg := payloadDigest(pl)
	gsig, err := Aggregate(h.ledger().Counted(id), 3)
	if err != nil || VerifyBLS(old.GroupKey, dg[:], gsig, DST) != nil {
		t.Fatalf("the approval did not aggregate: %v", err)
	}
	dr, err := OpenDraft(sp, append(id[:], gsig...), h.now+1)
	if err != nil {
		t.Fatal(err)
	}
	h.add(0, dr, h.now+1)
	h.mustNoRefusals()
	h.honestRun([]int{0, 1, 2, 3}, []int{0, 1, 2, 4}, nil)
	h.mustNoRefusals()
	h.agree()
	cur := h.ledger().Epoch()
	if cur.Epoch != 2 || !cur.GroupKey.Equal(old.GroupKey) {
		t.Fatalf("epoch %d, group key kept: %v", cur.Epoch, cur.GroupKey.Equal(old.GroupKey))
	}
	if len(cur.Holders) != 4 || cur.PubShares[0].Equal(old.PubShares[0]) {
		t.Fatal("the holder set or the public shares did not change")
	}
	h.derive([]int{0, 1, 2, 4})
	if h.nodes[0].Share.Equal(oldShare0) {
		t.Fatal("a share did not change")
	}

	// The new set signs; the signature verifies under the unchanged group key.
	sig, dg2, _ := groupSign(t, h, 3, []int{0, 1, 4}, act(h))
	if VerifyBLS(old.GroupKey, dg2[:], sig, DST) != nil {
		t.Fatal("the new set's signature does not verify under the old group key")
	}

	// Old epoch: the pending request of epoch 1 takes no partial now, a leaver is not a
	// holder, and an old share's partial under the new epoch does not verify.
	h.partial(0, pending, h.now+5)
	id2 := h.request(3, act(h), h.now+6)
	h.partial(3, id2, h.now+7) // node 3 still has its epoch-1 share
	h.nodes[0].Share = oldShare0
	h.partial(0, id2, h.now+8)
	for _, want := range []string{"old epoch", "not a holder of this epoch", "does not verify"} {
		if !refusedWith(h.ledger(), want) {
			t.Errorf("no refusal containing %q: %v", want, h.ledger().Refused)
		}
	}
	if len(h.ledger().Counted(id2)) != 0 || len(h.ledger().Counted(pending)) != 0 {
		t.Fatal("an old-epoch partial counted")
	}
	h.agree()
}

// An approval of one reshare opening cannot open another, and a used one cannot open twice.
func TestReshareOpenBinding(t *testing.T) {
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	h.dkg(3, idx)
	h.derive(idx)
	old := h.ledger().Epoch()
	mk := func(drop int) *Spec {
		var keep []int
		for _, i := range idx {
			if i != drop {
				keep = append(keep, i)
			}
		}
		sp := h.spec(true, 2, 3, keep)
		sp.OldEpoch, sp.OldGroupKey = 1, encodePoint(old.GroupKey)
		sp.DealBy, sp.RespondBy, sp.JustifyBy = h.now+500, h.now+600, h.now+700
		return sp
	}
	a, b := mk(4), mk(3)
	act := act(h)
	act.Method, act.Target = ReshareMethod, OpenHash(netName, a)
	id := approve(t, h, 0, act, []int{1, 2, 3})
	pl, _ := h.ledger().Payload(id)
	dg := payloadDigest(pl)
	gs, _ := Aggregate(h.ledger().Counted(id), 3)
	appr := append(id[:], gs...)

	drB, _ := OpenDraft(b, appr, 0)
	h.add(0, drB, h.now+1)
	if !refusedWith(h.ledger(), "another ceremony opening") || h.ledger().busy() {
		t.Fatalf("an approval for opening A opened B: %v", h.ledger().Refused)
	}
	// A group signature of another payload does not pass either.
	bad := append(id[:], PartialSign(h.nodes[0].Share, dg[:], DST)...)
	drA, _ := OpenDraft(a, bad, 0)
	h.add(0, drA, h.now+2)
	if !refusedWith(h.ledger(), "group signature") || h.ledger().busy() {
		t.Fatalf("a partial passed for a group signature: %v", h.ledger().Refused)
	}
	drA, _ = OpenDraft(a, appr, 0)
	h.add(0, drA, h.now+3)
	if !h.ledger().busy() {
		t.Fatalf("the approved opening was refused: %v", h.ledger().Refused)
	}
	h.agree()
}

// An offline holder: one that neither deals nor responds is disqualified; the ceremony
// finishes if the bounds hold for the rest and otherwise fails with no change of state.
func TestOfflineHolder(t *testing.T) {
	t.Run("finishes", func(t *testing.T) {
		h := newNet(t, 5)
		idx := []int{0, 1, 2, 3, 4}
		sp := h.spec(false, 1, 3, idx)
		dr, _ := OpenDraft(sp, nil, 0)
		h.addCA(dr, h.now+1)
		h.honestRun(idx, idx, map[int]string{4: "deal resp"})
		h.mustNoRefusals()
		h.agree()
		ep := h.ledger().Epoch()
		if ep == nil || len(ep.Holders) != 4 {
			t.Fatalf("epoch %+v", ep)
		}
		if _, ok := ep.holder(4); ok || h.ledger().Last.Result.Disqual[4] == "" {
			t.Fatal("the offline holder is in the set or not recorded as disqualified")
		}
		h.derive([]int{0, 1, 2, 3})
		groupSign(t, h, 4, []int{0, 1, 2}, act(h))
	})
	t.Run("fails with no state change", func(t *testing.T) {
		h := newNet(t, 4)
		idx := []int{0, 1, 2, 3}
		sp := h.spec(false, 1, 3, idx) // n = 4, t = 3: one holder out leaves n' = 3 = t
		dr, _ := OpenDraft(sp, nil, 0)
		h.addCA(dr, h.now+1)
		h.honestRun(idx, idx, map[int]string{3: "deal resp"})
		h.agree()
		if h.ledger().Epoch() != nil {
			t.Fatal("a ceremony that breaks the bounds changed the state")
		}
		if c := h.ledger().Ceremony(); c.Failed == "" || c.Done {
			t.Fatalf("ceremony not failed: %+v", c)
		}
		if !refusedWith(h.ledger(), "after disqualification") {
			t.Fatalf("finish not refused for the bounds: %v", h.ledger().Refused)
		}
	})
}

// A writer that holds back an honest holder's deal past its deadline gets it disqualified; the
// outcome is the same on every node, the bounds are re-checked at finish, and a failed
// ceremony changes no state. (The RFC states this limit; it does not solve it.)
func TestWithholdingWriter(t *testing.T) {
	run := func(t *testing.T, n, th int) *net {
		h := newNet(t, n)
		var idx []int
		for i := range n {
			idx = append(idx, i)
		}
		sp := h.spec(false, 1, th, idx)
		dr, _ := OpenDraft(sp, nil, 0)
		h.addCA(dr, h.now+1)
		c := h.ledger().Ceremony()
		base := h.now
		for k, i := range idx[:n-1] {
			d, _, _ := h.nodes[i].DealDraft(c, base+int64(k)+2)
			h.add(i, d, base+int64(k)+2)
		}
		// The writer sits on the last holder's deal and appends it after the deadline.
		late, _, _ := h.nodes[n-1].DealDraft(c, 0)
		h.add(n-1, late, c.Spec.DealBy+1)
		h.finish(idx[:n-1], idx, nil, nil)
		h.agree()
		return h
	}
	t.Run("finishes without the withheld dealer", func(t *testing.T) {
		h := run(t, 5, 3)
		ep := h.ledger().Epoch()
		if ep == nil || len(ep.Holders) != 4 || !refusedWith(h.ledger(), "outside the window") {
			t.Fatalf("epoch %+v refused %v", ep, h.ledger().Refused)
		}
		if h.ledger().Last.Result.Disqual[4] == "" {
			t.Fatal("the withheld dealer is not recorded as disqualified")
		}
	})
	t.Run("bounds re-checked, no state change", func(t *testing.T) {
		h := run(t, 4, 3)
		if h.ledger().Epoch() != nil || h.ledger().Ceremony().Failed == "" {
			t.Fatalf("epoch %v, ceremony %+v", h.ledger().Epoch(), h.ledger().Ceremony())
		}
	})
}

// Bad partials are refused and not stored: one that is not the holder's, one at a wrong
// message, the requester's own, a second of the same person, one of a non-holder.
func TestBadPartialsRefused(t *testing.T) {
	h := newNet(t, 6)
	idx := []int{0, 1, 2, 3, 4}
	h.dkg(3, idx)
	h.derive(idx)
	id := h.request(0, act(h), h.now+1)
	pl, _ := h.ledger().Payload(id)
	dg := payloadDigest(pl)

	// Node 1 signs with a random scalar: valid points, wrong share.
	h.add(1, h.rawPartial(1, id, PartialSign(randScalar(), dg[:], DST), nil, PartialDomain), h.now+2)
	// Node 2 signs another message with its real share.
	other := digest("another operation")
	h.add(2, h.rawPartial(2, id, PartialSign(h.nodes[2].Share, other[:], DST), nil, PartialDomain), h.now+3)
	// Node 2 signs under the default tag instead of the ahto tag.
	h.add(2, h.rawPartial(2, id, PartialSign(h.nodes[2].Share, dg[:], DefaultDST), nil, PartialDomain), h.now+4)
	// The requester (node 0) signs its own request: refused whatever key signs.
	h.partial(0, id, h.now+5)
	// Node 5 is a person in the log but not a holder.
	h.nodes[5].Share = randScalar()
	h.add(5, h.rawPartial(5, id, PartialSign(h.nodes[5].Share, dg[:], DST), nil, PartialDomain), h.now+6)
	if n := len(h.ledger().Counted(id)); n != 0 {
		t.Fatalf("%d bad partials counted", n)
	}
	for _, want := range []string{"does not verify", "requester's person", "not a holder"} {
		if !refusedWith(h.ledger(), want) {
			t.Errorf("no refusal containing %q: %v", want, h.ledger().Refused)
		}
	}
	// Good ones count once per person, and t of them sign.
	h.partial(1, id, h.now+7)
	h.partial(1, id, h.now+8)
	h.partial(2, id, h.now+9)
	if len(h.ledger().Counted(id)) != 2 || !refusedWith(h.ledger(), "second partial of one person") {
		t.Fatalf("counted %d, refused %v", len(h.ledger().Counted(id)), h.ledger().Refused)
	}
	// Too few partials: the used-approval entry is refused (t - 1 cannot act).
	a3 := act(h)
	a3.Executor = h.nodeHex[3]
	id3 := approve(t, h, 0, a3, []int{1, 2})
	pl3, _ := h.ledger().Payload(id3)
	dg3 := payloadDigest(pl3)
	h.add(3, draftOrFatal(t, KindApprovalUsed, id3[:], PartialSign(randScalar(), dg3[:], DST)), h.now+10)
	if !refusedWith(h.ledger(), "fewer than t partials") {
		t.Fatalf("a use with t-1 partials was not refused: %v", h.ledger().Refused)
	}
	// With the third partial a node that is not the executor cannot log the use first.
	a := act(h)
	a.Executor = h.nodeHex[4]
	id2 := approve(t, h, 0, a, []int{1, 2, 3})
	dr, err := UsedDraft(h.ledger(), id2, 0)
	if err != nil {
		t.Fatal(err)
	}
	h.add(2, dr, h.now+20)
	if !refusedWith(h.ledger(), "executor's node key") || h.ledger().Used(id2) {
		t.Fatalf("another node burned the approval: %v", h.ledger().Refused)
	}
	h.add(4, dr, h.now+21)
	if !h.ledger().Used(id2) {
		t.Fatalf("the executor could not use it: %v", h.ledger().Refused)
	}
	h.agree()
}

func draftOrFatal(t *testing.T, kind byte, hdr, body []byte) p2p.Draft {
	t.Helper()
	d, err := draft(kind, hdr, body, 0)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// ---- misbehaviour ----

// run opens a DKG among idx with the CA and plays it with the behaviours in b: "" honest,
// "silent" (no deal, no response), "nodeal", "baddeal" (a corrupted share for the lowest honest
// holder), "copy" (another dealer's commitments and proof as its own), "nopop" (a zeroed
// proof), "inf" (a commitment at infinity).
func (h *net) run(sp *Spec, idx []int, b map[int]string) {
	h.t.Helper()
	dr, _ := OpenDraft(sp, nil, 0)
	h.addCA(dr, h.now+1)
	c := h.ledger().Ceremony()
	base := h.now
	victim := uint16(0)
	for _, i := range idx {
		if b[i] == "" {
			victim = h.nodes[i].Slot
			break
		}
	}
	deals := map[int]*Deal{}
	var honestFirst *Deal
	for k, i := range idx {
		at := base + int64(k) + 2
		n := h.nodes[i]
		switch b[i] {
		case "silent", "nodeal":
			continue
		case "copy":
			if honestFirst == nil {
				h.t.Fatal("a copy needs an honest dealer first")
			}
			dr, err := n.msg(KindDeal, c, honestFirst.encode(), at)
			if err != nil {
				h.t.Fatal(err)
			}
			h.add(i, dr, at)
			continue
		}
		dr, d, err := n.DealDraft(c, at)
		if err != nil {
			h.t.Fatal(err)
		}
		switch b[i] {
		case "baddeal":
			d.Cts[victim] = encodeScalar(newScalar().Add(mustScalar(h.t, d.Cts[victim]), newScalar().One()))
		case "nopop":
			d.Pop = make([]byte, len(d.Pop))
		case "inf":
			d.Commits[1] = grpKey.Point().Null()
		}
		if b[i] != "" {
			if dr, err = n.msg(KindDeal, c, d.encode(), at); err != nil {
				h.t.Fatal(err)
			}
		} else if honestFirst == nil {
			honestFirst = d
		}
		deals[i] = d
		h.add(i, dr, at)
	}
	var responders []int
	skip := map[int]string{}
	for _, i := range idx {
		if b[i] == "silent" {
			skip[i] = "resp"
		}
		responders = append(responders, i)
	}
	h.finish(idx, responders, skip, deals)
}

func mustScalar(t *testing.T, b []byte) kyber.Scalar {
	t.Helper()
	s, err := decodeScalar(b)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Malicious holders on both sides of the robustness condition. The RFC states that Pedersen DKG
// is robust against t-1 malicious holders when n >= 2t-1, and also requires t > n/2 and, at
// finish, t + 1 qualified persons. Those do not meet: t > n/2 means n <= 2t-1, and t-1 bad
// holders leave n-t+1 <= t honest ones, fewer than t + 1. So a ceremony survives exactly
// n-t-1 disqualified holders; with t-1 of them it fails, safely (a failed ceremony, no change
// of state, never a wrong key). The test runs each shape with t-1 malicious holders (fails
// safe) and with n-t-1 (finishes, and the honest holders sign).
func TestMaliciousHolders(t *testing.T) {
	kinds := []string{"baddeal", "copy", "silent", "nopop", "inf", "nodeal"}
	for _, sh := range []struct{ n, t int }{{5, 3}, {7, 4}, {9, 5}, {5, 4}, {6, 4}, {7, 5}} {
		for _, mal := range []int{sh.t - 1, sh.n - sh.t - 1} {
			t.Run(name(sh.n, sh.t)+"m"+itoa(mal), func(t *testing.T) {
				h := newNet(t, sh.n)
				var idx []int
				for i := range sh.n {
					idx = append(idx, i)
				}
				// Honest holders first (a copy needs an honest dealer before it), malicious last.
				b := map[int]string{}
				for k := range mal {
					b[sh.n-1-k] = kinds[k%len(kinds)]
				}
				h.run(h.spec(false, 1, sh.t, idx), idx, b)
				h.agree()
				ep := h.ledger().Epoch()
				survives := sh.n-mal >= sh.t+1
				if (ep != nil) != survives {
					t.Fatalf("n=%d t=%d with %d malicious: finished=%v, expected %v (refused %v)", sh.n, sh.t, mal, ep != nil, survives, h.ledger().Refused)
				}
				if ep == nil {
					if h.ledger().Ceremony().Failed == "" {
						t.Fatal("the failed ceremony is not marked failed")
					}
					return
				}
				var honest []int
				for _, i := range idx {
					if _, bad := b[i]; !bad {
						honest = append(honest, i)
					}
				}
				if len(ep.Holders) != len(honest) {
					t.Fatalf("%d holders, %d honest", len(ep.Holders), len(honest))
				}
				h.derive(honest)
				sig, dg, _ := groupSign(t, h, honest[0], honest[1:1+sh.t], act(h))
				if VerifyBLS(ep.GroupKey, dg[:], sig, DST) != nil {
					t.Fatal("the honest holders' signature does not verify under the finished key")
				}
			})
		}
	}
}

func name(n, t int) string { return "n" + itoa(n) + "t" + itoa(t) }

func itoa(i int) string { return string(rune('0' + i)) }

// Proof of possession: a deal with no valid proof, with another dealer's proof, or with
// another dealer's commitments is refused, as is one that is for another ceremony.
func TestProofOfPossession(t *testing.T) {
	h := newNet(t, 7)
	idx := []int{0, 1, 2, 3, 4, 5, 6}
	h.run(h.spec(false, 1, 4, idx), idx, map[int]string{6: "nopop", 5: "copy"})
	for _, want := range []string{"proof of possession"} {
		if !refusedWith(h.ledger(), want) {
			t.Fatalf("no refusal containing %q: %v", want, h.ledger().Refused)
		}
	}
	if got := len(h.ledger().Refused); got != 2 {
		t.Fatalf("%d refusals, want 2: %v", got, h.ledger().Refused)
	}
	// The same proof is not valid in another ceremony or epoch or for another dealer.
	var id [32]byte
	a0 := randScalar()
	c0 := grpKey.Point().Mul(a0, nil)
	pop := popProve(id, 1, 0, a0, c0)
	if !popVerify(id, 1, 0, c0, pop) {
		t.Fatal("an honest proof does not verify")
	}
	id2 := id
	id2[0] = 1
	if popVerify(id2, 1, 0, c0, pop) || popVerify(id, 2, 0, c0, pop) || popVerify(id, 1, 1, c0, pop) {
		t.Fatal("a proof verified for another ceremony, epoch or dealer")
	}
}

// Subgroup and infinity inside a deal: a commitment at infinity is refused (the "inf" dealer).
func TestInfinityInDealRefused(t *testing.T) {
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	h.run(h.spec(false, 1, 3, idx), idx, map[int]string{4: "inf"})
	if !refusedWith(h.ledger(), "infinity") {
		t.Fatalf("a commitment at infinity was not refused: %v", h.ledger().Refused)
	}
	if ep := h.ledger().Epoch(); ep == nil || len(ep.Holders) != 4 {
		t.Fatalf("epoch %+v", ep)
	}
	// A KEM key at infinity cannot be listed in an opening.
	h2 := newNet(t, 5)
	sp := h2.spec(false, 1, 3, idx)
	sp.Holders[2].KEM = encodePoint(grpSig.Point().Null())
	dr, _ := OpenDraft(sp, nil, 0)
	h2.addCA(dr, h2.now+1)
	if !refusedWith(h2.ledger(), "KEM key") || h2.ledger().Ceremony() != nil {
		t.Fatalf("an infinite KEM key was accepted: %v", h2.ledger().Refused)
	}
}

// Complaints, justification and disqualification. A proven complaint decides at once (anyone
// can decrypt the share); a bare complaint is decided by the dealer's justification.
func TestComplaintsAndJustification(t *testing.T) {
	setup := func(t *testing.T) (*net, *Ceremony, map[int]*Deal) {
		h := newNet(t, 5)
		idx := []int{0, 1, 2, 3, 4}
		dr, _ := OpenDraft(h.spec(false, 1, 3, idx), nil, 0)
		h.addCA(dr, h.now+1)
		c := h.ledger().Ceremony()
		deals := map[int]*Deal{}
		for k, i := range idx {
			dr, d, _ := h.nodes[i].DealDraft(c, h.now+int64(k)+2)
			if i == 4 { // dealer 4 corrupts the share it sends to holder 0
				d.Cts[0] = encodeScalar(newScalar().Add(mustScalar(t, d.Cts[0]), newScalar().One()))
				dr, _ = h.nodes[4].msg(KindDeal, c, d.encode(), h.now+int64(k)+2)
			}
			deals[i] = d
			h.add(i, dr, h.now+int64(k)+2)
		}
		return h, c, deals
	}
	respond := func(h *net, c *Ceremony, bare bool) {
		for k, i := range []int{0, 1, 2, 3, 4} {
			at := c.Spec.DealBy + int64(k) + 1
			var dr p2p.Draft
			var err error
			if bare && i == 0 {
				dr, err = h.nodes[0].BareResponseDraft(c, []uint16{4}, at)
			} else {
				dr, err = h.nodes[i].ResponseDraft(c, at)
			}
			if err != nil {
				t.Fatal(err)
			}
			h.add(i, dr, at)
		}
	}
	t.Run("proven complaint disqualifies the dealer even if it justifies", func(t *testing.T) {
		h, c, deals := setup(t)
		respond(h, c, false)
		dr, _ := h.nodes[4].JustifyDraft(c, deals[4], c.Spec.RespondBy+1) // the correct share, revealed
		h.add(4, dr, c.Spec.RespondBy+1)
		h.finishAt(0, c.Spec.JustifyBy+1)
		h.mustNoRefusals()
		res := h.ledger().Last.Result
		if res == nil || slicesContains(res.Qualified, 4) || !slicesContains(res.Qualified, 0) {
			t.Fatalf("result %+v", res)
		}
		h.derive([]int{0, 1, 2, 3})
		h.agree()
	})
	t.Run("a bare complaint is rebutted by a valid justification (the RFC rule)", func(t *testing.T) {
		h, c, deals := setup(t)
		respond(h, c, true)
		dr, _ := h.nodes[4].JustifyDraft(c, deals[4], c.Spec.RespondBy+1)
		h.add(4, dr, c.Spec.RespondBy+1)
		h.finishAt(0, c.Spec.JustifyBy+1)
		res := h.ledger().Last.Result
		// By the RFC's literal rule the complainer is disqualified and the dealer stays: an
		// honest recipient that complains without a decryption proof loses. Recorded as a
		// finding; the client always attaches the proof.
		if res == nil || slicesContains(res.Qualified, 0) || !slicesContains(res.Qualified, 4) {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("a bare complaint with no justification disqualifies the dealer", func(t *testing.T) {
		h, c, _ := setup(t)
		respond(h, c, true)
		h.finishAt(0, c.Spec.JustifyBy+1)
		res := h.ledger().Last.Result
		if res == nil || slicesContains(res.Qualified, 4) || !slicesContains(res.Qualified, 0) {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("a false complaint is shown false by the proof", func(t *testing.T) {
		h := newNet(t, 5)
		idx := []int{0, 1, 2, 3, 4}
		dr, _ := OpenDraft(h.spec(false, 1, 3, idx), nil, 0)
		h.addCA(dr, h.now+1)
		c := h.ledger().Ceremony()
		var d3 *Deal
		for k, i := range idx {
			dr, d, _ := h.nodes[i].DealDraft(c, h.now+int64(k)+2)
			if i == 3 {
				d3 = d
			}
			h.add(i, dr, h.now+int64(k)+2)
		}
		// Holder 1 accuses honest dealer 3 with a decryption proof; the proof shows the
		// share is fine, so the accuser is disqualified.
		cp, _ := NewComplaint(c.ID, 1, d3, h.nodes[1].kem)
		cp.Dealer = 3
		for k, i := range idx {
			at := c.Spec.DealBy + int64(k) + 1
			dr, _ := h.nodes[i].ResponseDraft(c, at)
			if i == 1 {
				dr, _ = h.nodes[1].msg(KindResponse, c, encodeResponse([]Complaint{cp}), at)
			}
			h.add(i, dr, at)
		}
		h.finishAt(0, c.Spec.JustifyBy+1)
		res := h.ledger().Last.Result
		if res == nil || slicesContains(res.Qualified, 1) || !slicesContains(res.Qualified, 3) {
			t.Fatalf("result %+v", res)
		}
	})
}

func slicesContains(s []uint16, v uint16) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// Key bias, as the RFC words it: a dealer that has seen the others' commitments and then
// withdraws changes the qualified set but cannot pick the key, and the finished key still
// verifies. Its only lever is the choice between two keys it can compute in advance (with its
// deal and without); a deal built to steer the key to a chosen value has no proof of
// possession and is refused.
func TestKeyBias(t *testing.T) {
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	dr, _ := OpenDraft(h.spec(false, 1, 3, idx), nil, 0)
	h.addCA(dr, h.now+1)
	c := h.ledger().Ceremony()
	base := h.now
	deals := map[int]*Deal{}
	for k, i := range idx[:4] {
		dr, d, _ := h.nodes[i].DealDraft(c, base+int64(k)+2)
		deals[i] = d
		h.add(i, dr, base+int64(k)+2)
	}
	// The adversary (node 4) reads the commitments from the log and computes both outcomes.
	without := grpKey.Point().Null()
	for _, d := range h.ledger().Ceremony().Deals {
		without = grpKey.Point().Add(without, d.Commits[0])
	}
	_, mine, _ := h.nodes[4].DealDraft(c, 0)
	with := grpKey.Point().Add(without, mine.Commits[0])

	// Steering: it wants key T. It must add the point T - (sum of the others); it does not
	// know that point's discrete log, so it cannot prove possession of it.
	target := grpKey.Point().Mul(randScalar(), nil)
	_, steer, _ := h.nodes[4].DealDraft(c, 0)
	steer.Commits[0] = grpKey.Point().Sub(target, without)
	steer.Pop = popProve(c.ID, 1, 4, randScalar(), steer.Commits[0]) // a proof for a key it does not know
	dr, _ = h.nodes[4].msg(KindDeal, c, steer.encode(), base+10)
	h.add(4, dr, base+10)
	if !refusedWith(h.ledger(), "proof of possession") {
		t.Fatalf("a steering deal was accepted: %v", h.ledger().Refused)
	}

	// It withdraws: responds, never deals.
	h.finish(idx[:4], idx, nil, deals)
	ep := h.ledger().Epoch()
	if ep == nil {
		t.Fatalf("no epoch: %v", h.ledger().Refused)
	}
	if !ep.GroupKey.Equal(without) || ep.GroupKey.Equal(with) || ep.GroupKey.Equal(target) {
		t.Fatal("the finished key is not exactly the sum of the qualified dealers' constant terms")
	}
	h.derive([]int{0, 1, 2, 3})
	sig, dg, _ := groupSign(t, h, 0, []int{1, 2, 3}, act(h))
	if VerifyBLS(ep.GroupKey, dg[:], sig, DST) != nil {
		t.Fatal("the finished key does not verify")
	}
	h.agree()
}

// The DKG's shares work under plain kyber tbls with its own tag: the commitments the log holds
// are kyber's public polynomial, and kyber's partial, verify and recover agree with ours.
func TestDKGSharesUnderKyber(t *testing.T) {
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	h.dkg(3, idx)
	h.derive(idx)
	ep := h.ledger().Epoch()
	pub := share.NewPubPoly(grpKey, baseG2(), ep.Commits)
	scheme := tbls.NewThresholdSchemeOnG1(suite)
	msg := []byte("kyber over the dkg")
	var kp [][]byte
	for _, i := range idx {
		s, err := scheme.Sign(&share.PriShare{I: uint32(h.nodes[i].Slot), V: h.nodes[i].Share}, msg)
		if err != nil {
			t.Fatal(err)
		}
		if err := scheme.VerifyPartial(pub, msg, s); err != nil {
			t.Fatalf("kyber refuses a DKG share's partial: %v", err)
		}
		kp = append(kp, s)
	}
	rec, err := scheme.Recover(pub, msg, kp[:3], 3, 5)
	if err != nil || scheme.VerifyRecovered(ep.GroupKey, msg, rec) != nil || VerifyBLS(ep.GroupKey, msg, rec, DefaultDST) != nil {
		t.Fatalf("kyber's recovered signature: %v", err)
	}
}

// Time comes from the log head, not from the entry: a forward-dated finish cannot cut the
// justify window short (one entry moves the clock at most maxSkew). A backdated entry cannot
// be made at all with the real log, whose Add and Append refuse an entry older than the one
// before it; the ledger ignores the entry's own time besides, so it would not help.
func TestHeadTimeNotEntryTime(t *testing.T) {
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	sp := h.spec(false, 1, 3, idx)
	sp.DealBy, sp.RespondBy, sp.JustifyBy = h.now+20000, h.now+40000, h.now+60000
	dr, _ := OpenDraft(sp, nil, 0)
	h.addCA(dr, h.now+1)
	c := h.ledger().Ceremony()
	for k, i := range idx[:4] {
		d, _, _ := h.nodes[i].DealDraft(c, 0)
		h.add(i, d, h.now+int64(k)+2)
	}
	// Forward-dated finish while the head is far from the last deadline.
	fin, _ := FinishDraft(c.ID, &Result{Epoch: 1, T: 3}, 0)
	h.add(0, fin, sp.JustifyBy+1)
	if !refusedWith(h.ledger(), "last deadline") || h.ledger().Epoch() != nil {
		t.Fatalf("a forward-dated finish was accepted: %v", h.ledger().Refused)
	}
	h.agree()
}

// Complaints: duplicates, an unknown dealer and more than n are refused; a justification
// nobody asked for is refused; two splits of one body are refused.
func TestComplaintCapsAndCanonicalChunks(t *testing.T) {
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	dr, _ := OpenDraft(h.spec(false, 1, 3, idx), nil, 0)
	h.addCA(dr, h.now+1)
	c := h.ledger().Ceremony()
	for k, i := range idx {
		d, _, _ := h.nodes[i].DealDraft(c, 0)
		h.add(i, d, h.now+int64(k)+2)
	}
	at := c.Spec.DealBy + 1
	for k, cs := range [][]Complaint{
		{{Dealer: 1}, {Dealer: 1}},
		{{Dealer: 99}},
		{{Dealer: 0}, {Dealer: 1}, {Dealer: 2}, {Dealer: 3}, {Dealer: 4}, {Dealer: 4}},
	} {
		d, _ := h.nodes[k].msg(KindResponse, c, encodeResponse(cs), at)
		h.add(k, d, at)
	}
	if n := len(h.ledger().Refused); n != 3 || len(c.Resp) != 0 {
		t.Fatalf("%d refused, %d responses kept: %v", n, len(c.Resp), h.ledger().Refused)
	}
	// An unsolicited justification.
	j, _ := h.nodes[0].msg(KindJustify, c, encodeJustify(map[uint16][]byte{1: encodeScalar(randScalar())}), c.Spec.RespondBy+1)
	h.add(0, j, c.Spec.RespondBy+1)
	// Two splits of one request body.
	a := Action{Method: "m", Expiry: h.now + 3600}
	_ = a
	h.agree()
	if !refusedWith(h.ledger(), "nobody asked") {
		t.Fatalf("unsolicited justification accepted: %v", h.ledger().Refused)
	}
}

func TestCanonicalChunks(t *testing.T) {
	body := make([]byte, 1500)
	one, _ := fields([]byte("h"), body)
	if _, _, err := joinFields(one); err != nil {
		t.Fatal(err)
	}
	if _, _, err := joinFields([][]byte{[]byte("h"), body[:500], body[500:1000], body[1000:]}); err == nil {
		t.Fatal("a second split of one body was accepted")
	}
	if _, _, err := joinFields([][]byte{[]byte("h"), body[:1000], body[1000:], nil}); err == nil {
		t.Fatal("an empty trailing chunk was accepted")
	}
}

// A holder refuses an opening that lists another KEM key for it, and a reshare approval must
// name the reshare method.
func TestOwnKEMAndMethod(t *testing.T) {
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	sp := h.spec(false, 1, 3, idx)
	sp.Holders[2].KEM = encodePoint(grpSig.Point().Mul(randScalar(), nil)) // a key the opener knows
	dr, _ := OpenDraft(sp, nil, 0)
	h.addCA(dr, h.now+1)
	c := h.ledger().Ceremony()
	if _, _, err := h.nodes[2].DealDraft(c, 0); err == nil {
		t.Fatal("a holder dealt in an opening with another KEM key for it")
	}
	if _, err := h.nodes[2].ResponseDraft(c, 0); err == nil {
		t.Fatal("a holder responded in such an opening")
	}
	if _, _, err := h.nodes[1].DealDraft(c, 0); err != nil {
		t.Fatalf("a holder with its own key listed was refused: %v", err)
	}
}

// junk writes n cheap entries a step apart: a non-spike entry (a person) and a refused spike
// entry (a request with an empty body), each stamped an hour after the one before.
func (h *net) junk(n int) {
	for k := range n {
		h.now += 3600
		h.seal(h.admin, p2p.Draft{Kind: p2p.KindPerson, Time: uint64(h.now), F: [][]byte{[]byte("junk" + itoa(k%10) + itoa(k/10)), []byte("j")}})
		h.now += 3600
		h.seal(h.nodeKeys[1], p2p.Draft{Kind: KindRequest, Flags: p2p.FlagNonCritical, Time: uint64(h.now), F: [][]byte{[]byte("x")}})
	}
	h.sync()
}

// Many cheap entries, of other kinds and of the spike's own, do not move the ledger's clock: not
// past a deal window, not to the finish gate, not to an approval's expiry.
func TestCheapEntriesDoNotMoveClock(t *testing.T) {
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	sp := h.spec(false, 1, 3, idx)
	sp.DealBy, sp.RespondBy, sp.JustifyBy = h.now+400000, h.now+500000, h.now+600000
	dr, _ := OpenDraft(sp, nil, 0)
	h.addCA(dr, h.now+1)
	clock := h.ledger().now
	h.junk(50) // 100 entries over 100 hours; each, if it counted, would add an hour
	if got := h.ledger().now; got != clock {
		t.Fatalf("100 cheap entries moved the clock by %d s", got-clock)
	}
	c := h.ledger().Ceremony()
	for k, i := range idx {
		d, _, _ := h.nodes[i].DealDraft(c, 0)
		h.add(i, d, h.now+int64(k)+1)
	}
	if h.ledger().Ceremony().Deals[4] == nil {
		t.Fatalf("a deal inside its window was refused: %v", h.ledger().Refused[len(h.ledger().Refused)-1])
	}
	if got := h.ledger().now; got > clock+int64(len(idx))*maxSkew {
		t.Fatalf("the clock ran to %d s past its start", got-clock)
	}
	fin, _ := FinishDraft(c.ID, &Result{Epoch: 1, T: 3}, 0)
	h.add(0, fin, sp.JustifyBy+1)
	if !refusedWith(h.ledger(), "last deadline") || h.ledger().Epoch() != nil {
		t.Fatalf("the finish gate was reached: %v", h.ledger().Refused)
	}

	// An approval is not expired by cheap entries either.
	g := newNet(t, 5)
	g.dkg(3, idx)
	g.derive(idx)
	id := g.request(0, Action{Method: "m", Expiry: g.now + 3600}, g.now+1)
	g.junk(30)
	g.partial(1, id, g.now+1)
	if refusedWith(g.ledger(), "expired") {
		t.Fatal("cheap entries expired the approval")
	}
	if len(g.ledger().Counted(id)) != 1 {
		t.Fatal("cheap entries expired the approval")
	}
	g.agree()
}

// DOCUMENTED LIMIT, not a wanted behaviour (RFC 0050, Phase 1 results, "Stalled clock"): the
// clock moves only on accepted holder-signed records, so once the last partial is in, a
// used-approval entry stamped ten days later is judged at most an hour after that partial and
// an approval that should long have expired is accepted. Phase 2 must fix this with a
// log-enforced, monotone, bounded time; when it does, this test must flip to expect a refusal.
func TestStalledClockDoesNotExpireApproval(t *testing.T) {
	h := newNet(t, 5)
	idx := []int{0, 1, 2, 3, 4}
	h.dkg(3, idx)
	h.derive(idx)
	a := act(h)
	a.Executor = h.nodeHex[4]
	a.Expiry = h.now + 7200
	id := approve(t, h, 0, a, []int{1, 2, 3})
	dr, err := UsedDraft(h.ledger(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	h.add(4, dr, h.now+10*24*3600) // ten days after an approval that expires in two hours
	if !h.ledger().Used(id) {
		t.Fatalf("the known-unsafe outcome changed (good news, update the RFC): %v", h.ledger().Refused)
	}
}
