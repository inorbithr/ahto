package p2p

import (
	"bytes"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// The agents table and the status value (RFC 0052, "Agents and shared terminals on the phone",
// step 8). Both are the last value of one publisher: the app whose WatchLink stream is open.
// They go only to the phones the app pinned (the hub's conns are exactly those), are kept as
// the encoded frame a phone gets, and die with the publisher's stream. Nothing here logs: a
// name, a project or a line is the person's data, and no error text repeats one.
const (
	PhoneMaxAgents  = 256 // agents in the table
	phoneMaxName    = 40  // characters: a name, a machine, a harness
	phoneMaxProject = 60  // characters: a project, a model
	phoneMaxStatus  = 160 // characters: the status line
	phoneMaxState   = 32  // bytes: the status state word
)

// published is a value the hub holds as the frame the phones got: nil when none is held.
type published struct{ frame []byte }

// Frames of nothing, sent when a publisher is gone. Built once: they never change.
var (
	emptyAgentsFrame = phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Agents{Agents: &p2pv1.AgentsUpdate{}}})
	emptyStatusFrame = phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Status{Status: &p2pv1.StatusUpdate{}}})
)

// tooLong reports whether s is over max characters. A string of at most max bytes is never
// over, so the common row costs a length check.
func tooLong(s string, max int) bool { return len(s) > max && utf8.RuneCountInString(s) > max }

// PublishAgents replaces the agents table with agents and hands the encoded snapshot, once, to
// every phone. It needs an open WatchLink stream: with no publisher nothing is held.
func (h *PhoneHub) PublishAgents(agents []*p2pv1.PhoneAgent) error {
	if len(agents) > PhoneMaxAgents {
		return status.Errorf(codes.ResourceExhausted, "at most %d agents", PhoneMaxAgents)
	}
	for i, a := range agents {
		phoneText(&a.Name) // before the caps: a run of bad bytes is one character
		phoneText(&a.Machine)
		phoneText(&a.Harness)
		phoneText(&a.Project)
		phoneText(&a.Model)
		switch {
		case !utf8.ValidString(a.GetId()) || !utf8.ValidString(a.GetTerminalId()):
			return status.Errorf(codes.InvalidArgument, "agent %d: an id is valid UTF-8", i)
		case a.GetId() == "" || len(a.GetId()) > phoneMaxID:
			return status.Errorf(codes.InvalidArgument, "agent %d: an id is 1 to %d bytes", i, phoneMaxID)
		case a.GetState() == p2pv1.AgentState_AGENT_STATE_UNSPECIFIED:
			return status.Errorf(codes.InvalidArgument, "agent %d: state is required", i)
		case a.GetSinceMs() < 0:
			return status.Errorf(codes.InvalidArgument, "agent %d: since_ms is not negative", i)
		case len(a.GetTerminalId()) > phoneMaxID:
			return status.Errorf(codes.InvalidArgument, "agent %d: terminal_id is at most %d bytes", i, phoneMaxID)
		case tooLong(a.GetName(), phoneMaxName), tooLong(a.GetMachine(), phoneMaxName), tooLong(a.GetHarness(), phoneMaxName),
			tooLong(a.GetProject(), phoneMaxProject), tooLong(a.GetModel(), phoneMaxProject):
			return status.Errorf(codes.InvalidArgument, "agent %d: a text field is over its length", i)
		}
		for j := range i { // at most 256 rows: the pairs cost nothing a map would save
			if agents[j].GetId() == a.GetId() {
				return status.Errorf(codes.InvalidArgument, "agent %d: its id is listed twice", i)
			}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.agentsOff {
		return status.Error(codes.FailedPrecondition, "agents are off on this gateway (p2p.phone.agents)")
	}
	if h.watch == nil {
		return status.Error(codes.FailedPrecondition, "no app is watching the phone link")
	}
	frame := emptyAgentsFrame
	if len(agents) > 0 {
		frame = phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Agents{Agents: &p2pv1.AgentsUpdate{Agents: agents, PublisherPeerId: h.gateway}}})
		if len(frame) > PhoneMaxFrame { // the writer resets a stream on a frame over it
			return status.Errorf(codes.ResourceExhausted, "the table would not fit one %d byte frame", PhoneMaxFrame)
		}
	}
	h.set(&h.agents, frame, len(agents) > 0)
	return nil
}

// PublishStatus keeps st as the status value and hands it to every phone. An unset status, or
// one with an empty state, clears the value.
func (h *PhoneHub) PublishStatus(st *p2pv1.PhoneStatus) error {
	set := st.GetState() != ""
	if st != nil {
		phoneText(&st.Line)
	}
	switch {
	case st.GetSinceMs() < 0:
		return status.Error(codes.InvalidArgument, "since_ms is not negative")
	case len(st.GetState()) > phoneMaxState || !phoneSnakeCase(st.GetState()):
		return status.Errorf(codes.InvalidArgument, "state is snake case, at most %d bytes", phoneMaxState)
	case tooLong(st.GetLine(), phoneMaxStatus):
		return status.Errorf(codes.InvalidArgument, "line is at most %d characters", phoneMaxStatus)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.agentsOff {
		return status.Error(codes.FailedPrecondition, "the status is off on this gateway (p2p.phone.agents)")
	}
	if h.watch == nil {
		return status.Error(codes.FailedPrecondition, "no app is watching the phone link")
	}
	h.status = nil
	if set {
		h.status = st
	}
	h.rebuildStatus()
	return nil
}

// set keeps frame as the held value (or none when held is false) and sends it to every own phone,
// unless it is what the phones already have. A phone that cannot keep up redials and gets the
// last value after its hello. Under h.mu.
func (h *PhoneHub) set(p *published, frame []byte, held bool) {
	if !held {
		if p.frame == nil { // nothing was sent, so nothing to take back
			return
		}
		p.frame = nil
	} else {
		if bytes.Equal(p.frame, frame) {
			return
		}
		p.frame = frame
	}
	for c := range h.conns {
		if h.own.gets(c.Peer) && !c.offer(frame) {
			h.drop(c, p2pv1.PhoneState_PHONE_STATE_DISCONNECTED)
		}
	}
}

// setAgents switches p2p.phone.agents: the agents table and the status value. Going off takes
// both back, so a phone holds none.
func (h *PhoneHub) setAgents(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.agentsOff == !on {
		return
	}
	h.agentsOff = !on
	if !on {
		h.set(&h.agents, emptyAgentsFrame, false)
		h.status = nil
		h.rebuildStatus()
	}
}

// clearPublished ends what the publisher published: each phone is sent an empty table and an
// empty status, and the hub holds none, so a phone that connects later gets none. Under h.mu.
func (h *PhoneHub) clearPublished() {
	h.set(&h.agents, emptyAgentsFrame, false)
	h.status = nil
	h.rebuildStatus() // the relay addresses stay: they are the gateway's, not the publisher's
	h.set(&h.offers, emptyOffersFrame, false)
	h.clearShares()
	h.clearViews(p2pv1.TerminalEnd_TERMINAL_END_STOPPED, false)
}

// Agents is how many agents the table holds. It decodes the held frame: for tests and probes.
func (h *PhoneHub) Agents() int {
	h.mu.Lock()
	f := h.agents.frame
	h.mu.Unlock()
	var pf p2pv1.PhoneFrame
	if f == nil || proto.Unmarshal(f, &pf) != nil {
		return 0
	}
	return len(pf.GetAgents().GetAgents())
}
