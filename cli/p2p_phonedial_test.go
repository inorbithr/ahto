package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/p2p"
)

// phoneDialRig is a gateway node with the phone stream and terminals on, and a second member
// (the stand-in) that joined, is admitted and is paired. keyPath is the stand-in's key.
type phoneDialRig struct {
	hub     *p2p.PhoneHub
	cfg     string
	keyPath string
	addr    string
	phone   peer.ID
}

func newPhoneDialRig(t *testing.T) *phoneDialRig {
	t.Helper()
	f := newInviteFixture(t)
	a := &loopNode{cfg: f.adminCfg, s: p2p.Settings{Enabled: true, Mode: p2p.ModeServer, Dir: filepath.Join(f.dir, "admin"),
		Listen: []string{"/ip4/127.0.0.1/tcp/0"}, NAT: p2p.NAT{PortMap: new(false), AutoNAT: new(false), HolePunching: new(false)}}}
	a.s.SetDefaults()
	out, err := ahtoAt(t, a.cfg, "init", "--network", "acme")
	if err != nil {
		t.Fatal(err)
	}
	if a.id, err = peer.Decode(regexp.MustCompile(`12D3\S+`).FindString(out)); err != nil {
		t.Fatal(err)
	}
	if _, err := ahtoAt(t, a.cfg, "admit", a.id.String(), "--network", "acme", "--name", "admin"); err != nil {
		t.Fatal(err)
	}
	caKey, _, err := p2p.LoadKey(a.s.CAKeyPath(p2p.Network{ID: "acme"}), false)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := p2p.PublicCA(caKey)
	if err != nil {
		t.Fatal(err)
	}
	a.n = p2p.Network{ID: "acme", CA: ca}
	a.up(t)
	link := p2p.NewPhoneLink([]*p2p.Node{a.node}).WithTerminals(true)
	r := &phoneDialRig{hub: link.Hub("acme"), addr: a.addr(t)}

	// The stand-in's own directory and config: its key is made by the command itself.
	dir := filepath.Join(f.dir, "phone")
	r.cfg = filepath.Join(f.dir, "phone.yaml")
	writeConfig(t, r.cfg, fmt.Sprintf("p2p:\n  dir: %s\n", dir))
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(f.dir, "phone-saved.yaml"))
	invite, fp := inviteFrom(t, a.cfg, "--bootstrap", r.addr)
	if out, err = ahtoAt(t, r.cfg, "join", invite, "--fingerprint", fp, "--p2p-listen", "/ip4/127.0.0.1/tcp/0"); err != nil {
		t.Fatalf("join: %q %v", out, err)
	}
	r.keyPath = filepath.Join(dir, "phone-key")
	if out, err = ahtoAt(t, r.cfg, "phone-dial", "--network", "acme", "--key", r.keyPath, "--new-key"); err != nil {
		t.Fatalf("new key: %q %v", out, err)
	}
	m := regexp.MustCompile(`(?m)^peer id: (\S+)$`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("new key printed %q", out)
	}
	if fi, err := os.Stat(r.keyPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", fi, err)
	}
	if r.phone, err = peer.Decode(m[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := ahtoAt(t, a.cfg, "admit", m[1], "--network", "acme", "--name", "phone"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.node.ReloadLog(); err != nil {
		t.Fatal(err)
	}
	return r
}

// pair has an app watch the link (the hub refuses a publish without one) and pairs peers; the
// app's events are the channel it returns.
func (r *phoneDialRig) pair(t *testing.T, peers ...string) <-chan *p2pv1.WatchLinkResponse {
	t.Helper()
	events := make(chan *p2pv1.WatchLinkResponse, 64)
	go func() {
		_ = r.hub.Watch(t.Context(), func(e *p2pv1.WatchLinkResponse) error { events <- e; return nil })
	}()
	select {
	case <-events: // the hello: the hub holds the watch now
	case <-time.After(5 * time.Second):
		t.Fatal("the watch gave no hello")
	}
	if _, err := r.hub.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: peers}); err != nil {
		t.Fatal(err)
	}
	return events
}

func (r *phoneDialRig) dial(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return ahtoAt(t, r.cfg, append([]string{"phone-dial", "--network", "acme", "--node", r.addr, "--key", r.keyPath}, args...)...)
}

// The stand-in dials a real gateway as the paired phone: its language reaches the app's watch
// stream, the terminal it opens is a TerminalRequested, the snapshot the app pushes comes back as
// one printed line with a byte count and no data, and the release at the end is a TerminalReleased.
func TestP2PPhoneDial(t *testing.T) {
	r := newPhoneDialRig(t)
	events := r.pair(t, r.phone.String())
	if err := r.hub.PublishShares([]*p2pv1.PhoneTerminal{{TerminalId: "t1", Title: "tab", AgentId: "agent"}}); err != nil {
		t.Fatal(err)
	}
	next := func() *p2pv1.WatchLinkResponse {
		select {
		case e := <-events:
			return e
		case <-time.After(20 * time.Second):
			t.Fatal("the app got no event")
			return nil
		}
	}

	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := r.dial(t, "--language", "hr", "--open", "t1", "--for", "3s")
		done <- result{out, err}
	}()

	var lang, req string
	for req == "" || lang == "" {
		e := next()
		if pc := e.GetPeerChanged(); pc.GetState() == p2pv1.PhoneState_PHONE_STATE_CONNECTED {
			lang = pc.GetLanguage()
		}
		if tr := e.GetTerminalRequested(); tr != nil {
			if tr.GetTerminalId() != "t1" || tr.GetFromPeer() != r.phone.String() {
				t.Fatalf("requested = %v", tr)
			}
			req = tr.GetRequestId()
		}
	}
	if lang != "hr" {
		t.Errorf("the app saw language %q, want hr", lang)
	}
	secret := "secret-screen-text"
	if ok, end, err := r.hub.PushTerminalFrame("t1", &p2pv1.TerminalFrame{TerminalId: "t1", RequestId: req, Snapshot: true, Data: []byte(secret), Cols: 80, Rows: 24}); err != nil || !ok {
		t.Fatalf("push: %v %v %v", ok, end, err)
	}
	for released := false; !released; {
		if tr := next().GetTerminalReleased(); tr != nil {
			if tr.GetRequestId() != req {
				t.Fatalf("released %q, opened %q", tr.GetRequestId(), req)
			}
			released = true
		}
	}
	res := <-done
	if res.err != nil {
		t.Fatalf("phone-dial: %v\n%s", res.err, res.out)
	}
	if strings.Contains(res.out, secret) {
		t.Errorf("the output holds the terminal data:\n%s", res.out)
	}
	var snap *phoneLine
	for _, ln := range bytes.Split(bytes.TrimSpace([]byte(res.out)), []byte("\n")) {
		var l phoneLine
		if err := json.Unmarshal(ln, &l); err != nil {
			t.Fatalf("line %q: %v", ln, err)
		}
		if l.Kind == "terminal_frame" && l.Snapshot {
			snap = &l
		}
	}
	if snap == nil || snap.TerminalID != "t1" || snap.RequestID != req || snap.Bytes != len(secret) {
		t.Fatalf("no snapshot line for t1 in:\n%s", res.out)
	}
}

// A key the gateway has not paired is refused with an error, not a hang or a success.
func TestP2PPhoneDialNotPaired(t *testing.T) {
	r := newPhoneDialRig(t)
	r.pair(t, "someone-else")
	out, err := r.dial(t, "--for", "1s")
	if err == nil || !strings.Contains(err.Error(), "paired") {
		t.Fatalf("an unpaired stand-in got %q, %v", out, err)
	}
}
