package p2p

import (
	"log/slog"
	"net/netip"
	"slices"
	"strings"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// phoneMaxRelayAddrs is the most relay addresses the gateway hands a phone (RFC 0051, "Relay
// addresses for the phone").
const phoneMaxRelayAddrs = 8

// cgnat is the shared address space of carrier-grade NAT (RFC 6598): not private to netip, and no
// more reachable from outside.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// outsideDialable reports whether a phone away from home could dial a: not a relay circuit, not
// loopback, link-local, unspecified, private (RFC 1918, unique local), carrier-grade NAT or
// multicast, and not a name that only resolves on a home network.
func outsideDialable(a ma.Multiaddr) bool {
	if localOnly(a) {
		return false
	}
	if _, err := a.ValueForProtocol(ma.P_CIRCUIT); err == nil {
		return false
	}
	for _, code := range [...]int{ma.P_IP4, ma.P_IP6} {
		if v, err := a.ValueForProtocol(code); err == nil {
			ip, err := netip.ParseAddr(v)
			return err == nil && !ip.IsPrivate() && !ip.IsMulticast() && !cgnat.Contains(ip.Unmap())
		}
	}
	for _, code := range [...]int{ma.P_DNS, ma.P_DNS4, ma.P_DNS6, ma.P_DNSADDR} {
		if v, err := a.ValueForProtocol(code); err == nil {
			v = strings.ToLower(strings.TrimSuffix(v, "."))
			return v != "localhost" && !strings.HasSuffix(v, ".local") && !strings.HasSuffix(v, ".localhost")
		}
	}
	return false
}

// RelayAddrs are the network's relay-role members from the current log, as dialable multiaddrs each
// ending in /p2p/<relay peer id>: ready to take /p2p-circuit/p2p/<target> for a dial through the relay.
// The gateway hands them to the paired phone, and the mobile app reads them after any log sync. Nil
// before the host is made. They are the network's relays (relayEntries: the same source autorelay uses)
// with an address a phone can dial from outside. An address the operator configured (the
// bootstrap list) is kept as set, even a private one, because the operator chose it; one learned
// from peers must pass outsideDialable. Sorted, without duplicates, at most phoneMaxRelayAddrs. A
// relay with no such address, and a member that is no relay, give nothing.
func (nd *Node) RelayAddrs() []string {
	out, _, _ := nd.relayAddrsWhy()
	return out
}

// relayAddrsWhy is RelayAddrs with the count of relay-role entries and of those that gave no
// address, so a log line can say why the list is empty.
func (nd *Node) relayAddrsWhy() (out []string, relays, skipped int) {
	for _, e := range nd.relayEntries() {
		relays++
		var addrs []ma.Multiaddr
		for _, a := range e.configured {
			if _, err := a.ValueForProtocol(ma.P_CIRCUIT); err != nil && !localOnlyUnspecified(a) {
				addrs = append(addrs, a)
			}
		}
		for _, a := range e.learned {
			if outsideDialable(a) {
				addrs = append(addrs, a)
			}
		}
		if len(addrs) == 0 {
			skipped++
			continue
		}
		full, err := peer.AddrInfoToP2pAddrs(&peer.AddrInfo{ID: e.id, Addrs: addrs})
		if err != nil {
			skipped++
			continue
		}
		for _, a := range full {
			out = append(out, a.String())
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > phoneMaxRelayAddrs {
		out = out[:phoneMaxRelayAddrs]
	}
	return out, relays, skipped
}

// localOnlyUnspecified is an address no host could dial even when configured: 0.0.0.0 or ::.
func localOnlyUnspecified(a ma.Multiaddr) bool {
	for _, code := range [...]int{ma.P_IP4, ma.P_IP6} {
		if v, err := a.ValueForProtocol(code); err == nil {
			ip, err := netip.ParseAddr(v)
			return err != nil || ip.IsUnspecified()
		}
	}
	return false
}

// SetRelayAddrs tells the hub the relay addresses for the phones. They go out in each hello, and in
// a status frame to the connected phones when the list changed. Only a count is ever logged.
func (h *PhoneHub) SetRelayAddrs(addrs []string) { h.setRelayAddrsCounted(addrs, 0, 0) }

// setRelayAddrsCounted is SetRelayAddrs with how many relays the node knows and how many gave no
// address. It logs one line when the list or those counts change, never the addresses.
func (h *PhoneHub) setRelayAddrsCounted(addrs []string, relays, skipped int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	same := slices.Equal(h.relayAddrs, addrs)
	why := [2]int{relays, skipped}
	if same && h.relayWhy == why {
		return
	}
	before := len(h.relayAddrs)
	h.relayWhy = why
	slog.Info("p2p: phone relay addresses", "network", h.network, "count", len(addrs), "before", before, "relays", relays, "skipped", skipped)
	if same {
		return
	}
	h.relayAddrs = addrs
	h.rebuildStatus()
	for c := range h.conns {
		if !h.own.gets(c.Peer) && !c.offer(h.relaysFrame()) {
			h.drop(c, p2pv1.PhoneState_PHONE_STATE_DISCONNECTED)
		}
	}
}

// statusFrame is the status the phones get: the app's value and the relay addresses. Under h.mu.
func (h *PhoneHub) statusFrame() []byte {
	return phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Status{Status: &p2pv1.StatusUpdate{Status: h.status, PublisherPeerId: h.gateway, RelayAddrs: h.relayAddrs}}})
}

// rebuildStatus keeps statusFrame as the held status and sends it to the phones if it changed.
// With neither a status nor relays the phones are sent the empty one, once. Under h.mu.
func (h *PhoneHub) rebuildStatus() {
	held := h.status != nil || len(h.relayAddrs) > 0
	f := emptyStatusFrame
	if held {
		f = h.statusFrame()
	}
	h.set(&h.state, f, held)
}
