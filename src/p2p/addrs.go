package p2p

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"slices"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"

	"github.com/inorbithr/ahto/src/internal/container"
)

// localOnly is an address no other host can use: loopback, link-local (169.254/16,
// fe80::/10) or unspecified. libp2p's manet helpers say loopback, IPv6 link-local and
// unspecified; IPv4 link-local is the one they lack.
func localOnly(a ma.Multiaddr) bool {
	if manet.IsIPLoopback(a) || manet.IsIP6LinkLocal(a) || manet.IsIPUnspecified(a) {
		return true
	}
	if v, err := a.ValueForProtocol(ma.P_IP4); err == nil {
		ip, err := netip.ParseAddr(v)
		return err == nil && ip.IsLinkLocalUnicast()
	}
	return false
}

// hasIP reports whether a starts with an IP address; /p2p-circuit, the relay listener, has none.
func hasIP(a ma.Multiaddr) bool {
	_, err4 := a.ValueForProtocol(ma.P_IP4)
	_, err6 := a.ValueForProtocol(ma.P_IP6)
	return err4 == nil || err6 == nil
}

// withoutLocal is addrs without the local-only ones, or addrs as they are when nothing
// else is left: a node that listens on loopback only (a test, a single-host setup) still
// tells its peers where it is.
func withoutLocal(addrs []ma.Multiaddr) []ma.Multiaddr {
	out := make([]ma.Multiaddr, 0, len(addrs))
	for _, a := range addrs {
		if !localOnly(a) {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return addrs
	}
	return out
}

// dialableFor returns the test a node applies to every address it would dial: an address
// of the node itself is refused (a peer that listens on 127.0.0.1:4100 means a different
// 127.0.0.1:4100 to every other host), and so is a local-only one, unless the node itself
// has no other address to dial from (it listens on loopback only, or not at all).
// own lists the node's own addresses, listen and announced.
//
// configured lists the addresses the operator set (bootstrap): those stay dialable, even
// on loopback, because the operator chose them. Only addresses learned from peers (identify,
// the DHT) are filtered; nil means none are configured.
func dialableFor(own, configured func() []ma.Multiaddr) func(ma.Multiaddr) bool {
	return func(a ma.Multiaddr) bool {
		addrs := own()
		if slices.ContainsFunc(addrs, a.Equal) {
			return false
		}
		if !localOnly(a) || (configured != nil && slices.ContainsFunc(configured(), a.Equal)) {
			return true
		}
		// A node with no address of its own beyond loopback may dial loopback.
		return !slices.ContainsFunc(addrs, func(o ma.Multiaddr) bool { return hasIP(o) && !localOnly(o) })
	}
}

// dialable is addrs filtered by ok.
func dialable(addrs []ma.Multiaddr, ok func(ma.Multiaddr) bool) []ma.Multiaddr {
	out := make([]ma.Multiaddr, 0, len(addrs))
	for _, a := range addrs {
		if ok(a) {
			out = append(out, a)
		}
	}
	return out
}

// savedAddrTTL is how long a loaded address stays in the peerstore. A dial that
// reaches the member replaces it with the connection's own address.
const savedAddrTTL = 24 * time.Hour

// AddrsPath is the network's file of members' last-known addresses, <id>.addrs in
// Dir. kad-dht keeps no routing table across restarts, so this file is what lets a
// node whose bootstrap peers are all down reach a member it knew before.
func (s Settings) AddrsPath(n Network) string { return s.file(n.ID + ".addrs") }

// loadAddrs reads the addrs file into the peerstore, for live members only. A
// missing file is a first start; an unreadable one is logged and ignored.
func (nd *Node) loadAddrs() {
	if nd.dht == nil || nd.log == nil {
		return
	}
	var saved map[string][]string
	b, ok := nd.readSaved(nd.s.AddrsPath(nd.network()), "addresses", &saved)
	if !ok {
		return
	}
	now := time.Now()
	nd.addrsMu.Lock()
	defer nd.addrsMu.Unlock()
	nd.known = make(map[peer.ID][]string, len(saved))
	for id, strs := range saved {
		pid, err := peer.Decode(id)
		if err != nil || pid == nd.h.ID() {
			continue
		}
		if m, ok := nd.log.Member(pid); !ok || !m.Live(now) {
			continue
		}
		var addrs []ma.Multiaddr
		var keep []string
		for _, s := range strs {
			if a, err := ma.NewMultiaddr(s); err == nil && nd.dialOK(a) {
				addrs = append(addrs, a)
				keep = append(keep, s)
			}
		}
		if len(addrs) > 0 {
			nd.h.Peerstore().AddAddrs(pid, addrs, savedAddrTTL)
			nd.known[pid] = keep
		}
	}
	nd.wrote = b
}

// saveAddrs writes each live member's addresses: the peerstore's when it holds
// some, else the last ones known, so a member offline longer than the peerstore
// keeps addresses stays in the file. It writes only when the content changed.
func (nd *Node) saveAddrs() {
	if nd.dht == nil || nd.log == nil {
		return
	}
	now, path := time.Now(), nd.s.AddrsPath(nd.network())
	nd.addrsMu.Lock()
	defer nd.addrsMu.Unlock()
	next := make(map[peer.ID][]string)
	for _, m := range nd.log.Members() {
		if m.ID == nd.h.ID() || !m.Live(now) {
			continue
		}
		if addrs := nd.DialableAddrs(m.ID); len(addrs) > 0 {
			strs := make([]string, len(addrs))
			for i, a := range addrs {
				strs[i] = a.String()
			}
			slices.Sort(strs)
			next[m.ID] = slices.Compact(strs)
		} else if old := nd.known[m.ID]; len(old) > 0 {
			next[m.ID] = old
		}
	}
	nd.known = next
	out := make(map[string][]string, len(next))
	for id, strs := range next {
		out[id.String()] = strs
	}
	nd.wrote = nd.writeSaved(path, "addresses", out, nd.wrote)
}

// readSaved reads a file writeSaved wrote into v, and returns its bytes and whether v holds
// them. A missing file is a first start; an unreadable one is logged and ignored.
func (nd *Node) readSaved(path, what string, v any) ([]byte, bool) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		nd.lg.Warn().Err(err).Str("network", nd.n.ID).Msg("p2p: saved " + what + " unreadable; ignored")
		return b, false
	}
	return b, true
}

// writeSaved writes v, a map, to path as JSON when that differs from wrote, the bytes last
// read or written, and returns what the file holds now.
func (nd *Node) writeSaved(path, what string, v any, wrote []byte) []byte {
	b, err := json.Marshal(v) // map keys are sorted, so equal content gives equal bytes
	if err != nil || bytes.Equal(b, wrote) {
		return wrote
	}
	if err := writeFile(path, b); err != nil {
		nd.lg.Warn().Err(err).Str("network", nd.n.ID).Msg("p2p: saving " + what + " failed")
		return wrote
	}
	return b
}

// privateOnly reports whether addrs holds no address a host outside this one's network
// could dial: every one is private, loopback or link-local. No addresses at all, such as
// a client's, is not private only: there is nothing to report.
func privateOnly(addrs []ma.Multiaddr) bool {
	return len(addrs) > 0 && !slices.ContainsFunc(addrs, manet.IsPublicAddr)
}

// hostOnly reports whether addrs holds no address another host could dial: every one is
// loopback, link-local or, by inside, an address that exists only within this container.
// A DNS name counts as reachable, and so does a relay's circuit address, which starts with
// the relay's own address. No addresses at all is not host only: there is nothing to report.
func hostOnly(addrs []ma.Multiaddr, inside func(netip.Addr) bool) bool {
	return len(addrs) > 0 && !slices.ContainsFunc(addrs, func(a ma.Multiaddr) bool {
		if localOnly(a) {
			return false
		}
		ip, err := manet.ToIP(a)
		if err != nil {
			return true // no IP address: a DNS name
		}
		v, ok := netip.AddrFromSlice(ip)
		return !ok || !inside(v.Unmap())
	})
}

// insideContainer returns the test for an address that exists only within this container: a
// private address of one of its own interfaces that announce does not name. Outside a
// container nothing is, since the same ranges are ordinary LAN addresses there. A container
// on the host's own network looks the same as one behind a bridge, so callers warn, never
// refuse, and announcing the address settles it.
func insideContainer(announce []string) func(netip.Addr) bool {
	if container.Kind() == "" {
		return func(netip.Addr) bool { return false }
	}
	as, _ := net.InterfaceAddrs() // unreadable: only loopback and link-local are found
	return insideOf(as, announce)
}

func insideOf(own []net.Addr, announce []string) func(netip.Addr) bool {
	in := make(map[netip.Addr]bool, len(own))
	for _, a := range own {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().IsPrivate() {
			in[p.Addr().Unmap()] = true
		}
	}
	for _, s := range announce {
		if a, err := ma.NewMultiaddr(s); err == nil {
			if ip, err := manet.ToIP(a); err == nil {
				v, _ := netip.AddrFromSlice(ip)
				delete(in, v.Unmap())
			}
		}
	}
	return func(ip netip.Addr) bool { return in[ip] }
}

// HostOnly reports whether no address of bootstrap, the multiaddrs an invite carries, can be
// dialed from another host; announce is what this node announces on the network. An entry
// that does not parse counts as reachable: the join reports it.
func HostOnly(bootstrap, announce []string) bool {
	addrs := make([]ma.Multiaddr, 0, len(bootstrap))
	for _, b := range bootstrap {
		a, err := ma.NewMultiaddr(b)
		if err != nil {
			return false
		}
		addrs = append(addrs, a)
	}
	return hostOnly(addrs, insideContainer(announce))
}

// warnHostOnly logs once, at start, that no other host can dial this node: every address it
// has is host only, and the network has no relay to reach it through.
func (nd *Node) warnHostOnly(inside func(netip.Addr) bool) {
	if nd.autoRelay && len(nd.relayEntries()) > 0 {
		return
	}
	if addrs := nd.h.Addrs(); hostOnly(addrs, inside) {
		nd.lg.Warn().Str("network", nd.n.ID).Strs("addrs", addrStrings(addrs)).
			Msg("p2p: no other host can dial this node's addresses; set announce on this network (or p2p.announce) to an address they can reach")
	}
}

// DialableAddrs are the addresses this node would dial for id, from its peerstore. A
// loopback or link-local address a peer reported about itself is not one, and neither is
// the node's own.
func (nd *Node) DialableAddrs(id peer.ID) []ma.Multiaddr {
	return dialable(nd.h.Peerstore().Addrs(id), nd.dialOK)
}

// pruneAddrs drops the peerstore addresses of id that this node may not dial, so the
// dial path and the addrs file never see them. It reports how many dialable ones remain.
func (nd *Node) pruneAddrs(id peer.ID) int {
	all := nd.h.Peerstore().Addrs(id)
	ok := dialable(all, nd.dialOK)
	if len(ok) != len(all) {
		nd.h.Peerstore().ClearAddrs(id)
		nd.h.Peerstore().AddAddrs(id, ok, savedAddrTTL)
	}
	return len(ok)
}
