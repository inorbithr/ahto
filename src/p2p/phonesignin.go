package p2p

import (
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// PhoneSignInFunc takes the browser's answer a phone relayed for a provider sign-in it started
// on this Mac (atlas/rfc/0059, 4.1): the state and code its app link carried and the completion
// key the start gave. It answers "" when the sign-in goes on, else the reason (state_unknown,
// state_expired). It must not wait for the provider: the identity service answers at once and
// does the exchange on its own goroutine. The code and the key are never logged.
type PhoneSignInFunc func(state, code string, key []byte) (reason string)

// WithSignIn serves the provider sign-in of network through f for the hub of that network, the
// ones there are and the one Follow makes. Nil takes it away.
func (s *PhoneLink) WithSignIn(network string, f PhoneSignInFunc) *PhoneLink {
	s.mu.Lock()
	defer s.mu.Unlock()
	var p *PhoneSignInFunc
	if f != nil {
		p = &f
	}
	next := make(map[string]*PhoneSignInFunc, len(s.signIns)+1)
	for k, v := range s.signIns {
		next[k] = v
	}
	next[network] = p
	s.signIns = next
	if h := (*s.hubs.Load())[network]; h != nil {
		h.signIn.Store(p)
	}
	return s
}

// signInFrame answers a phone's relayed sign-in: the Mac's identity service runs the same
// completion as its own callback route does. A hub with none says so, so the phone's app does
// not wait for a browser that nobody is listening for.
func (h *PhoneHub) signInFrame(c *PhoneConn, b []byte) {
	var m p2pv1.PhoneSignIn
	res := p2pv1.PhoneSignInResult{Reason: "provider_not_enabled"}
	if f := h.signIn.Load(); f != nil && proto.Unmarshal(b, &m) == nil {
		res.Reason = (*f)(m.GetState(), m.GetCode(), m.GetCompletionKey())
		res.Ok = res.Reason == ""
	}
	c.offer(phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_SignInResult{SignInResult: &res}}))
}
