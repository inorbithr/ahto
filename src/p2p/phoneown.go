package p2p

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// A network may have phones of more than one person. The app says which of the paired phones are
// the person's own (OwnPhones); only those get its lists and its pushes, and only they may answer
// (RFC 0074). Everything here is keyed by the peer id, which the connection proved.

const phoneReasonNotOwn = "not_own_phone"

// ownFrame tells a connected phone what the app calls it now.
func ownFrame(own p2pv1.PhoneOwn) []byte {
	return phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Own{Own: &p2pv1.PhoneOwnUpdate{Own: own}}})
}

// ownPhones is what the app said about the paired phones. The zero value is an app that did not
// say: every paired phone is served as an own one.
type ownPhones struct {
	said bool
	m    map[string]p2pv1.PhoneOwn // YES or UNDECIDED; a phone that is not in it is NO
}

func (o *ownPhones) of(peer string) p2pv1.PhoneOwn {
	if !o.said {
		return p2pv1.PhoneOwn_PHONE_OWN_UNSPECIFIED
	}
	if own, ok := o.m[peer]; ok {
		return own
	}
	return p2pv1.PhoneOwn_PHONE_OWN_NO
}

// gets is whether peer is served the app's lists and may answer. Views name their phones themselves.
func (o *ownPhones) gets(peer string) bool {
	if !o.said {
		return true
	}
	return o.m[peer] == p2pv1.PhoneOwn_PHONE_OWN_YES
}

// same is whether g says what is held.
func (o *ownPhones) same(g *p2pv1.OwnPhones) bool {
	if g == nil || !o.said {
		return g == nil && !o.said
	}
	if len(g.GetPeers())+len(g.GetUndecided()) != len(o.m) {
		return false
	}
	for _, p := range g.GetPeers() {
		if o.m[p] != p2pv1.PhoneOwn_PHONE_OWN_YES {
			return false
		}
	}
	for _, p := range g.GetUndecided() {
		if o.m[p] != p2pv1.PhoneOwn_PHONE_OWN_UNDECIDED {
			return false
		}
	}
	return true
}

// checkOwn refuses a group with a phone that is not paired or is named twice.
func checkOwn(req *p2pv1.PublishItemsRequest) error {
	g := req.GetOwnPhones()
	if g == nil {
		return nil
	}
	paired := make(map[string]bool, len(req.GetPairedPeers())) // true once it is named
	for _, p := range req.GetPairedPeers() {
		paired[p] = false
	}
	for _, list := range [][]string{g.GetPeers(), g.GetUndecided()} {
		for _, p := range list {
			named, ok := paired[p]
			if !ok {
				return status.Errorf(codes.InvalidArgument, "own_phones: peer %q is not in paired_peers", p)
			}
			if named {
				return status.Errorf(codes.InvalidArgument, "own_phones: peer %q is listed twice", p)
			}
			paired[p] = true
		}
	}
	return nil
}

// ownForgotten refuses a call without own_phones once one had it, also from another or an older app:
// read as "every phone is served" it would hand one person's lists to another. A restart of the
// gateway ends it.
func (h *PhoneHub) ownForgotten(req *p2pv1.PublishItemsRequest) error {
	if req.GetOwnPhones() == nil && h.own.said {
		return status.Error(codes.FailedPrecondition, "own_phones is missing, and this gateway was told before which phones are the person's own: without it every paired phone would get the lists. Send it with every call; an app that does not know it can publish again after the gateway restarts")
	}
	return nil
}

// setOwn takes what the app says about its phones. A phone that is no own one any more gives back
// every list, its open terminals end and what it asked for is refused. It answers the phones that
// became own ones: they are sent every list by offerLists once the table stands. Under h.mu.
func (h *PhoneHub) setOwn(g *p2pv1.OwnPhones) (joined map[*PhoneConn]struct{}) {
	was := h.own
	if was.same(g) { // the common call: no map, no scan of the phones
		return nil
	}
	h.own = ownPhones{said: g != nil}
	if g != nil {
		h.own.m = make(map[string]p2pv1.PhoneOwn, len(g.GetPeers())+len(g.GetUndecided()))
		for _, p := range g.GetPeers() {
			h.own.m[p] = p2pv1.PhoneOwn_PHONE_OWN_YES
		}
		for _, p := range g.GetUndecided() {
			h.own.m[p] = p2pv1.PhoneOwn_PHONE_OWN_UNDECIDED
		}
	}
	for c := range h.conns {
		own := h.own.of(c.Peer)
		if own == was.of(c.Peer) {
			continue
		}
		before, after := was.gets(c.Peer), h.own.gets(c.Peer)
		if before && !after {
			h.endTerminalReqs(func(r *termReq) bool { return !r.view && r.conn.Peer == c.Peer }, p2pv1.TerminalEnd_TERMINAL_END_NOT_OWN_PHONE, true, true)
			h.refuseInFlight(func(peer string) bool { return peer == c.Peer }, phoneReasonNotOwn, phoneReasonNotOwn)
		}
		ok := c.offer(ownFrame(own))
		switch {
		case before && !after:
			ok = ok && h.offerNone(c)
		case !before && after:
			if joined == nil {
				joined = map[*PhoneConn]struct{}{}
			}
			joined[c] = struct{}{}
		}
		if !ok { // it redials and gets what it is to have after its hello
			h.drop(c, p2pv1.PhoneState_PHONE_STATE_DISCONNECTED)
		}
	}
	return joined
}

// offerLists sends an own phone every list that is held. Under h.mu.
func (h *PhoneHub) offerLists(c *PhoneConn, items bool) bool {
	if items && !c.offer(h.snapshotFrame()) {
		return false
	}
	return c.offer(h.agents.frame) && c.offer(h.state.frame) && c.offer(h.offers.frame) && c.offer(h.shares.frame) // offer skips nil
}

// offerNone sends a phone that is not the person's own an empty one of each list, so that none
// stays on its screen from before. The relay addresses are the gateway's own and it needs them.
// Under h.mu.
func (h *PhoneHub) offerNone(c *PhoneConn) bool {
	none := phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Items{Items: &p2pv1.ItemsUpdate{Seq: h.seq, Snapshot: true}}})
	return c.offer(none) && c.offer(emptyAgentsFrame) && c.offer(h.relaysFrame()) && c.offer(emptyOffersFrame) && c.offer(emptyTerminalsFrame)
}

// relaysFrame is the status without the app's value. Under h.mu.
func (h *PhoneHub) relaysFrame() []byte {
	if len(h.relayAddrs) == 0 {
		return emptyStatusFrame
	}
	return phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Status{Status: &p2pv1.StatusUpdate{PublisherPeerId: h.gateway, RelayAddrs: h.relayAddrs}}})
}

// getsPush is whether a push that waited in the queue may still go to peer.
func (h *PhoneHub) getsPush(peer string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, paired := h.paired[peer]
	return paired && h.own.gets(peer)
}
