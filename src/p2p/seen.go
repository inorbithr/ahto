package p2p

import (
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
)

// seenEvery is how often the file moves on for a member that stays connected: a node that
// stops without Close loses at most this much of its last-seen time, and one with steady
// connections writes the file once per seenEvery, not on every save.
const seenEvery = time.Hour

// SeenPath is the network's file of when each member was last connected to this node,
// <id>.seen in Dir. It is apart from the addrs file, whose format older versions read.
func (s Settings) SeenPath(n Network) string { return s.file(n.ID + ".seen") }

// sawLeave records that id's last connection ended at t. Only a peer the membership log names
// is recorded: anyone may reach the join protocol, and strangers must not grow the map.
func (nd *Node) sawLeave(id peer.ID, t time.Time) {
	if nd.log == nil {
		return
	}
	if _, ok := nd.log.Member(id); !ok {
		return
	}
	nd.seenMu.Lock()
	defer nd.seenMu.Unlock()
	if nd.seen == nil {
		nd.seen = map[peer.ID]time.Time{}
	}
	nd.seen[id] = t
}

// lastSeen is when id's last connection ended, and false when this node knows of none.
func (nd *Node) lastSeen(id peer.ID) (time.Time, bool) {
	nd.seenMu.Lock()
	defer nd.seenMu.Unlock()
	t, ok := nd.seen[id]
	return t, ok
}

// loadSeen reads the seen file, for peers the log names. New calls it before anything saves,
// so a node that is closed without Start keeps the times. A time ahead of the clock is dropped.
func (nd *Node) loadSeen() {
	var saved map[string]time.Time
	b, ok := nd.readSaved(nd.s.SeenPath(nd.network()), "last-seen times", &saved)
	nd.seenMu.Lock()
	nd.seenWrote = b // unreadable bytes too: the next save replaces them
	nd.seenMu.Unlock()
	if !ok {
		return
	}
	now := time.Now()
	for id, t := range saved {
		if pid, err := peer.Decode(id); err == nil && !t.After(now) {
			nd.sawLeave(pid, t)
		}
	}
}

// saveSeen writes when each member was last connected. One that is connected now, also only
// through a relay, counts as seen at the last full seenEvery.
func (nd *Node) saveSeen() {
	if nd.log == nil {
		return
	}
	hour, path := time.Now().Truncate(seenEvery), nd.s.SeenPath(nd.network())
	nd.seenMu.Lock()
	defer nd.seenMu.Unlock()
	out := make(map[string]time.Time, len(nd.seen))
	for _, m := range nd.log.Members() {
		t := nd.seen[m.ID]
		if t.Before(hour) && nd.h.Network().Connectedness(m.ID) != network.NotConnected {
			t = hour
		}
		if !t.IsZero() {
			out[m.ID.String()] = t.UTC()
		}
	}
	if len(out) == 0 && nd.seenWrote == nil {
		return // nobody seen yet: no file
	}
	nd.seenWrote = nd.writeSaved(path, "last-seen times", out, nd.seenWrote)
}

// closeSeen is the last save: a member connected now is seen now. Close calls it before the
// host closes, because the node no longer hears those connections end.
func (nd *Node) closeSeen() {
	now := time.Now()
	for _, id := range nd.h.Network().Peers() {
		nd.sawLeave(id, now)
	}
	nd.saveSeen()
}
