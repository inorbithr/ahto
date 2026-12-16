//go:build threshold_spike

package threshold

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
)

const (
	netName = "acme"
	t0      = int64(1_800_000_000)
)

// net is the test harness: one writer log of the real membership log type, a replica of it
// per holder, a ledger per replica, and one delegated node key per holder.
type net struct {
	t        *testing.T
	ca       ed25519.PrivateKey
	caKey    []byte
	admin    ed25519.PrivateKey
	log      *p2p.LogV2
	replicas []*p2p.LogV2
	ledgers  []*Ledger
	nodes    []*Node
	nodeKeys []ed25519.PrivateKey
	nodeHex  []string
	synced   uint64
	now      int64
}

func gen(t testing.TB) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// newNet makes a log with genesis, a delegated admin, and n holders, each a person with a
// credential key and a delegated node key, each with a replica and a ledger.
func newNet(t *testing.T, n int) *net {
	t.Helper()
	h := &net{t: t, ca: gen(t), admin: gen(t), now: t0, log: p2p.NewLogV2(netName, nil)}
	h.caKey, _ = p2p.KeyV2(h.ca)
	adminKey, _ := p2p.KeyV2(h.admin)
	_, gp := p2ptest.Guardians(4)
	h.seal(h.ca, p2p.Draft{Kind: p2p.KindGenesis, Arg: 3, Time: uint64(h.now), F: [][]byte{h.caKey, gp}})
	h.seal(h.ca, p2p.Draft{Kind: p2p.KindDelegate, Time: uint64(h.now), F: [][]byte{adminKey}})
	for i := range n {
		h.addHolder(fmt.Sprintf("p%d", i), uint16(i))
	}
	return h
}

func (h *net) seal(key ed25519.PrivateKey, d p2p.Draft) []byte {
	h.t.Helper()
	raw, err := h.log.Add(key, d)
	if err != nil {
		h.t.Fatalf("log add kind %d: %v", d.Kind, err)
	}
	return raw
}

// addHolder registers a person with a credential key in the log and starts a node, replica and
// ledger for it. Its node key is delegated, so it can sign the entries its holder writes.
func (h *net) addHolder(person string, slot uint16) *Node {
	cred, nk := gen(h.t), gen(h.t)
	nkey, _ := p2p.KeyV2(nk)
	h.seal(h.ca, p2p.Draft{Kind: p2p.KindDelegate, Time: uint64(h.now), F: [][]byte{nkey}})
	nd, err := NewNode(netName, person, cred, slot)
	if err != nil {
		h.t.Fatal(err)
	}
	h.seal(h.admin, p2p.Draft{Kind: p2p.KindPerson, Time: uint64(h.now), F: [][]byte{[]byte(person), []byte(person)}})
	h.seal(h.admin, p2p.Draft{Kind: p2p.KindCredential, Time: uint64(h.now), F: [][]byte{[]byte(person), nd.CredKey, nil, nil}})
	rep := p2p.NewLogV2(netName, nil)
	h.nodes, h.nodeKeys, h.nodeHex = append(h.nodes, nd), append(h.nodeKeys, nk), append(h.nodeHex, hex.EncodeToString(nkey))
	h.replicas = append(h.replicas, rep)
	h.ledgers = append(h.ledgers, NewLedger(netName, h.caKey, func() Directory { return rep.Snapshot() }))
	return nd
}

// sync copies the writer's new entries to every replica and applies them in every ledger.
func (h *net) sync() {
	h.t.Helper()
	for _, raw := range h.log.Since(h.synced) {
		for _, r := range h.replicas {
			if _, err := r.Append(raw); err != nil {
				h.t.Fatal(err)
			}
		}
	}
	h.synced = h.log.Len()
	for i, l := range h.ledgers {
		if err := l.Sync(h.replicas[i]); err != nil {
			h.t.Fatal(err)
		}
	}
}

// add seals d with holder i's node key at time at, syncs, and returns the entry.
func (h *net) add(i int, d p2p.Draft, at int64) []byte {
	h.t.Helper()
	d.Time = uint64(at) //nolint:gosec // unix seconds
	raw := h.seal(h.nodeKeys[i], d)
	h.now = max(h.now, at)
	h.sync()
	return raw
}

// addCA seals d with the CA key.
func (h *net) addCA(d p2p.Draft, at int64) []byte {
	h.t.Helper()
	d.Time = uint64(at) //nolint:gosec // unix seconds
	raw := h.seal(h.ca, d)
	h.now = max(h.now, at)
	h.sync()
	return raw
}

// ledger is the first replica's ledger; agree checks the others hold the same state.
func (h *net) ledger() *Ledger { return h.ledgers[0] }

func (h *net) agree() {
	h.t.Helper()
	a := h.ledgers[0]
	for i, b := range h.ledgers[1:] {
		if fmt.Sprint(a.Refused) != fmt.Sprint(b.Refused) {
			h.t.Fatalf("ledger %d refused %v, ledger 0 refused %v", i+1, b.Refused, a.Refused)
		}
		if (a.cur == nil) != (b.cur == nil) || (a.cur != nil && (a.cur.Epoch != b.cur.Epoch || !a.cur.GroupKey.Equal(b.cur.GroupKey))) {
			h.t.Fatalf("ledger %d holds another epoch or group key", i+1)
		}
		if a.cer != nil {
			ra, ea := a.compute(a.cer)
			rb, eb := b.compute(b.cer)
			if (ea == nil) != (eb == nil) || (ea == nil && string(ra.encode()) != string(rb.encode())) {
				h.t.Fatalf("ledger %d computes another result", i+1)
			}
		}
	}
}

// refusedWith reports whether the ledger refused a record for a reason containing s.
func refusedWith(l *Ledger, s string) bool {
	for _, r := range l.Refused {
		if strings.Contains(r.Reason, s) {
			return true
		}
	}
	return false
}

func (h *net) mustNoRefusals() {
	h.t.Helper()
	if len(h.ledger().Refused) != 0 {
		h.t.Fatalf("unexpected refusals: %v", h.ledger().Refused)
	}
}

// spec is a DKG or reshare spec for the nodes idx with deadlines 100 s apart after now.
func (h *net) spec(reshare bool, epoch uint64, t int, idx []int) *Spec {
	s := &Spec{Reshare: reshare, Epoch: epoch, T: t, DealBy: h.now + 100, RespondBy: h.now + 200, JustifyBy: h.now + 300}
	for _, i := range idx {
		s.Holders = append(s.Holders, h.nodes[i].Holder())
	}
	return s
}

// dkg runs a complete honest DKG among nodes idx, opened by the CA, and returns the spec.
func (h *net) dkg(t int, idx []int) *Spec {
	h.t.Helper()
	sp := h.spec(false, 1, t, idx)
	dr, err := OpenDraft(sp, nil, h.now+1)
	if err != nil {
		h.t.Fatal(err)
	}
	h.addCA(dr, h.now+1)
	h.honestRun(idx, idx, nil)
	return sp
}

// honestRun has every node in idx deal, respond and (if accused) justify, then finish the
// ceremony. skipDeal and skipResp name nodes that stay silent.
func (h *net) honestRun(dealers, idx []int, skip map[int]string) {
	h.t.Helper()
	l := h.ledger()
	c := l.Ceremony()
	base := h.now
	deals := map[int]*Deal{}
	for k, i := range dealers {
		if strings.Contains(skip[i], "deal") {
			continue
		}
		dr, d, err := h.nodes[i].DealDraft(c, base+int64(k)+2)
		if err != nil {
			h.t.Fatal(err)
		}
		deals[i] = d
		h.add(i, dr, base+int64(k)+2)
	}
	h.finish(dealers, idx, skip, deals)
}

func (h *net) finish(dealers, idx []int, skip map[int]string, deals map[int]*Deal) {
	h.t.Helper()
	c := h.ledger().Ceremony()
	for k, i := range idx {
		if strings.Contains(skip[i], "resp") {
			continue
		}
		dr, err := h.nodes[i].ResponseDraft(c, c.Spec.DealBy+int64(k)+1)
		if err != nil {
			h.t.Fatal(err)
		}
		h.add(i, dr, c.Spec.DealBy+int64(k)+1)
	}
	for k, i := range dealers {
		if d := deals[i]; d != nil && len(h.complaintsAgainst(i)) > 0 {
			dr, err := h.nodes[i].JustifyDraft(c, d, c.Spec.RespondBy+int64(k)+1)
			if err != nil {
				h.t.Fatal(err)
			}
			h.add(i, dr, c.Spec.RespondBy+int64(k)+1)
		}
	}
	h.finishAt(idx[0], c.Spec.JustifyBy+1)
}

func (h *net) complaintsAgainst(slot int) []uint16 {
	var out []uint16
	for j, cs := range h.ledger().Ceremony().Resp {
		for _, cp := range cs {
			if int(cp.Dealer) == int(h.nodes[slot].Slot) {
				out = append(out, j)
			}
		}
	}
	return out
}

// finishAt has node i write the finish the ledger computes, at time at.
func (h *net) finishAt(i int, at int64) {
	h.t.Helper()
	l := h.ledger()
	res, err := l.Compute()
	if err != nil {
		// A failed ceremony: the finish is refused. Write the best-effort entry anyway.
		res = &Result{Epoch: l.Ceremony().Spec.Epoch, T: l.Ceremony().Spec.T}
		res.Commits = nil
	}
	dr, err := FinishDraft(l.Ceremony().ID, res, at)
	if err != nil {
		h.t.Fatal(err)
	}
	h.add(i, dr, at)
}

// derive makes every node of idx derive its share of the epoch the ledgers hold.
func (h *net) derive(idx []int) {
	h.t.Helper()
	for k, i := range idx {
		if err := h.nodes[i].DeriveShare(h.ledgers[k%len(h.ledgers)]); err != nil {
			h.t.Fatal(err)
		}
	}
}

func digest(s string) [32]byte { return sha256.Sum256([]byte(s)) }

// request opens an action request by node i (the requester) and returns its id.
func (h *net) request(i int, a Action, at int64) [32]byte {
	h.t.Helper()
	dr, err := h.nodes[i].RequestDraft(a, at)
	if err != nil {
		h.t.Fatal(err)
	}
	return sha256.Sum256(h.add(i, dr, at))
}

// partial has node i write its partial for request id.
func (h *net) partial(i int, id [32]byte, at int64) {
	h.t.Helper()
	dr, err := h.nodes[i].PartialDraft(h.ledger(), id, at)
	if err != nil {
		h.t.Fatal(err)
	}
	h.add(i, dr, at)
}
