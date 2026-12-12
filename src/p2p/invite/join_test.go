package invite_test

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/invite"
	"github.com/inorbithr/ahto/src/testwait"
)

func noNAT() *bool { f := false; return &f }

func settings(t *testing.T) p2p.Settings {
	t.Helper()
	s := p2p.Settings{Enabled: true, Mode: p2p.ModeServer, Dir: t.TempDir(), NAT: p2p.NAT{PortMap: noNAT(), AutoNAT: noNAT(), HolePunching: noNAT()},
		Listen: []string{"/ip4/127.0.0.1/tcp/0"}}
	s.SetDefaults()
	return s
}

// The join protocol with the real invite package: CreateInvite opens the gate, a signed invite
// pairs, a tampered or expired one does not.
func TestJoinWithRealInvite(t *testing.T) {
	sa, sj := settings(t), settings(t)
	probe := p2p.Network{ID: "acme", KeyFile: "acme.key"}
	for _, s := range []p2p.Settings{sa, sj} {
		if _, _, err := p2p.LoadKey(s.KeyPath(probe), true); err != nil {
			t.Fatal(err)
		}
	}
	ckey, _, err := p2p.LoadKey(filepath.Join(sa.Dir, "acme.ca.key"), true) // the admin's CA key file: its presence makes the node the admin
	if err != nil {
		t.Fatal(err)
	}
	ca, err := p2p.PublicCA(ckey)
	if err != nil {
		t.Fatal(err)
	}
	l := p2p.NewLog("acme", nil)
	if _, err := l.Add(ckey, p2p.Entry{Action: p2p.ActGenesis, Key: ca}); err != nil {
		t.Fatal(err)
	}
	net := p2p.Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	sa.Networks = []p2p.Network{net}
	sa.SetDefaults()
	admin, err := p2p.New(sa, sa.Networks[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	make1 := func(ttl time.Duration) string {
		inv := invite.Invite{V: invite.Version, ID: p2p.NewInviteID(), Network: "acme", Genesis: l.Since(0)[0], Bootstrap: []string{"/ip4/127.0.0.1/tcp/1/p2p/" + admin.ID().String()},
			Expires: time.Now().UTC().Add(ttl).Truncate(time.Second)}
		msg, _ := inv.Signed()
		inv.Sig, _ = ckey.Sign(msg)
		text, err := inv.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	var next string
	srv := p2p.NewServer([]*p2p.Node{admin}, nil).WithOps(p2p.Ops{
		RevokedPath: func(id string) string { return filepath.Join(sa.Dir, id+".revoked") },
		OpenInvite: func(text, fp string, now time.Time) (p2p.InviteInfo, error) {
			inv, _, err := invite.Open(text, fp, now)
			return p2p.InviteInfo{ID: inv.ID, Network: inv.Network, Expires: inv.Expires}, err
		},
		Invite: func(context.Context, *p2pv1.CreateInviteRequest) (*p2pv1.CreateInviteResponse, error) {
			return &p2pv1.CreateInviteResponse{Invite: next, Fingerprint: l.Fingerprint()}, nil
		},
	})
	jn := net
	jn.Bootstrap = []string{"/ip4/127.0.0.1/tcp/1/p2p/" + admin.ID().String()}
	sj.Networks = []p2p.Network{jn}
	sj.SetDefaults()
	joiner, err := p2p.New(sj, sj.Networks[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = joiner.Close() })
	var skew atomic.Int64
	admin.SetJoinClock(func() time.Time { return time.Now().Add(time.Duration(skew.Load())) })
	dial := func(text string) (p2p.JoinResult, error) {
		testwait.Eventually(t, "the last pairing connection is gone", func() bool { return joiner.Host().Network().Connectedness(admin.ID()) != 1 })
		skew.Add(int64(p2p.JoinPeerInterval + time.Second)) // one announce per peer per 10 s
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if err := joiner.Host().Connect(ctx, peer.AddrInfo{ID: admin.ID(), Addrs: admin.Host().Addrs()}); err != nil {
			return p2p.JoinResult{}, err
		}
		inv, _, _ := invite.Open(text, l.Fingerprint(), time.Now().Add(-time.Hour))
		return joiner.Announce(ctx, admin.ID(), text, inv.ID, "Ada's phone", 1, nil)
	}

	next = make1(time.Minute)
	good := next
	if _, err := srv.CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{Network: "acme"}); err != nil { // the gate opens
		t.Fatal(err)
	}
	res, err := dial(good)
	if err != nil {
		t.Fatal(err)
	}
	rs, _, _ := admin.JoinRequests()
	if len(rs) != 1 || rs[0].Code != res.Code || rs[0].Peer != joiner.ID() {
		t.Fatalf("requests %+v, joiner code %s", rs, res.Code)
	}
	tampered := good[:len(good)-6] + strings.Repeat("A", 6)
	if _, err := dial(tampered); err == nil || !strings.Contains(err.Error(), p2p.ReasonInviteUnknown) {
		t.Errorf("a tampered invite: %v, want %s", err, p2p.ReasonInviteUnknown)
	}
	expired := make1(-time.Minute)
	if _, err := dial(expired); err == nil || !strings.Contains(err.Error(), p2p.ReasonInviteExpired) {
		t.Errorf("an expired invite: %v, want %s", err, p2p.ReasonInviteExpired)
	}
}
