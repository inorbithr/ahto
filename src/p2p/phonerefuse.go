package p2p

import (
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/inorbithr/ahto/src/internal/lru"
)

// The phone stream's refusals were bare resets: a phone that is a connected, paired peer and
// still gets no stream left no line to say which gate shut it out (issue 1909). Each refusal now
// logs one warning with the network, the phone's short peer id, the step and the reason, never an
// address or a key. A phone redials every 2 s to 1 min, so a (peer, step) logs at once, then at
// most once per phoneRefuseWindow with a count of the ones left out; a step also logs at most
// phoneRefuseStepCap lines per window over all peers.

// Variables so a test can shorten them.
var (
	phoneRefuseWindow  = time.Minute
	phoneRefuseEntries = 1024 // (peer, step) pairs kept: the LRU drops the oldest, so a flood of peer ids is bounded
	phoneRefuseStepCap = 20   // lines per step per window over all peers: peer ids are free, so the per-peer limit alone bounds nothing
)

// phoneRefuseSteps are the steps phoneRefuse is called with; any other name shares the last slot.
var phoneRefuseSteps = [...]string{"admit", "open", "hello", "attach", "frame", ""}

func phoneRefuseStep(step string) int {
	for i, s := range phoneRefuseSteps[:len(phoneRefuseSteps)-1] {
		if s == step {
			return i
		}
	}
	return len(phoneRefuseSteps) - 1
}

// stepWindow is the global count of one step: lines logged since start, and lines left out by the cap.
type stepWindow struct {
	start      time.Time
	logged     int
	suppressed int
}

// phoneRefusals is the rate limit of those lines. The zero value is ready.
type phoneRefusals struct {
	mu   sync.Mutex
	seen *lru.Cache[*phoneRefusal]
	step [len(phoneRefuseSteps)]stepWindow
}

type phoneRefusal struct {
	last       time.Time
	suppressed int
}

// note reports whether the line for (id, step) is logged now, and how many were left out since the
// last one: by the per-peer limit, and by the per-step cap over all peers.
func (r *phoneRefusals) note(id peer.ID, step string, now time.Time) (log bool, suppressed int) {
	key := string(id) + "/" + step
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = lru.New[*phoneRefusal](phoneRefuseEntries)
	}
	e, ok := r.seen.Get(key)
	if ok && now.Sub(e.last) < phoneRefuseWindow {
		e.suppressed++
		return false, 0
	}
	w := &r.step[phoneRefuseStep(step)]
	if now.Sub(w.start) >= phoneRefuseWindow {
		w.start, w.logged = now, 0
	}
	if w.logged >= phoneRefuseStepCap {
		w.suppressed++
		return false, 0
	}
	w.logged++
	suppressed, w.suppressed = w.suppressed, 0
	if !ok {
		r.seen.Add(key, &phoneRefusal{last: now})
		return true, suppressed
	}
	suppressed, e.suppressed, e.last = suppressed+e.suppressed, 0, now
	return true, suppressed
}

// phoneRefuse logs why the phone stream of from was reset: step is admit, open, hello, attach or
// frame. Refusals only: the accepted path never calls it.
func (nd *Node) phoneRefuse(from peer.ID, step, reason string) {
	log, suppressed := nd.phoneRefused.note(from, step, time.Now())
	if !log {
		return
	}
	ev := nd.lg.Warn().Str("network", nd.n.ID).Str("peer", from.ShortString()).Str("step", step).Str("reason", reason)
	if suppressed > 0 {
		ev = ev.Int("suppressed", suppressed)
	}
	ev.Msg("p2p: phone stream refused")
}

// why says which part of the admission turned id away (the refusal path of allowed).
func (a *phoneAdmit) why(id peer.ID) string {
	p := a.nd.g.policy.Load()
	if _, off := p.disabled[id]; off {
		return "the peer is disabled on this node"
	}
	switch live, named := p.standing(id); {
	case !named:
		return "not a member: the membership log does not name the peer"
	case !live:
		return "the member is revoked or expired"
	}
	if !p.Allowed(id) {
		return "not a peer this node allows"
	}
	return "not a live member of the log"
}

// phoneGateReason says why HandleFrame refused a frame (the refusal path only): the first body
// field is not the one its tag announced, or a second one follows.
func phoneGateReason(frame []byte, want protowire.Number) string {
	num, _, n := protowire.ConsumeTag(frame)
	if n >= 0 && want != 0 && num != want {
		return "the body field is not the one the frame's tag announced"
	}
	return "a second body field in one frame"
}
