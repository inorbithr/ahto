package p2p

import (
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// The log no longer carries a table of the roles each method needs (the gateway reads the
// need of each rpc from its option, src/internal/grants), but these tests ask what a grant
// allows, so they keep a small table of their own, testMethods, and the three calls below
// read it. They exist in tests only.

// allows is a live, unexpired grant holding every role testMethods names for method.
func (s *Snapshot) allows(b binding, ok bool, method string) bool {
	if !ok || s.blocked {
		return false
	}
	need := testMethods[method]
	if need == 0 {
		return false
	}
	var tmp principal
	p := s.peek(b.gen, &tmp)
	if p.roles&need != need || !b.usable(p.live, s.auth) {
		return false
	}
	exp := earliest(b.exp, p.exp)
	return exp == 0 || time.Now().Unix() < exp
}

// Authorize reports whether peer may call method.
func (s *Snapshot) Authorize(id peer.ID, method string) bool {
	if s == nil {
		return false
	}
	b, ok := s.peers.get(id)
	return s.allows(b, ok, method)
}

// AuthorizeCredential is Authorize for a credential key (type tag, then key).
func (s *Snapshot) AuthorizeCredential(key []byte, method string) bool {
	if s == nil {
		return false
	}
	b, ok := getString(s.creds, key)
	return s.allows(b, ok, method)
}

// Authorize is Snapshot.Authorize on the log's current snapshot.
func (l *LogV2) Authorize(id peer.ID, method string) bool { return l.snap.Load().Authorize(id, method) }
