package p2p

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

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
	b, err := os.ReadFile(nd.s.AddrsPath(nd.n))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var saved map[string][]string
	if err == nil {
		err = json.Unmarshal(b, &saved)
	}
	if err != nil {
		nd.lg.Warn().Err(err).Str("network", nd.n.ID).Msg("p2p: saved addresses unreadable; ignored")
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
			if a, err := ma.NewMultiaddr(s); err == nil {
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
	now := time.Now()
	nd.addrsMu.Lock()
	defer nd.addrsMu.Unlock()
	next := make(map[peer.ID][]string)
	for _, m := range nd.log.Members() {
		if m.ID == nd.h.ID() || !m.Live(now) {
			continue
		}
		if addrs := nd.h.Peerstore().Addrs(m.ID); len(addrs) > 0 {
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
	b, err := json.Marshal(out) // map keys are sorted, so equal content gives equal bytes
	if err != nil || bytes.Equal(b, nd.wrote) {
		return
	}
	if err := writeFile(nd.s.AddrsPath(nd.n), b); err != nil {
		nd.lg.Warn().Err(err).Str("network", nd.n.ID).Msg("p2p: saving addresses failed")
		return
	}
	nd.wrote = b
}
