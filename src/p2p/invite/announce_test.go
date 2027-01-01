package invite_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/invite"
	"github.com/inorbithr/ahto/src/protocol"
)

// announceFixture is an admin node holding the CA key and a joiner node of the same network,
// each behind its own Server. The joiner's log is the genesis an invite carries.
type announceFixture struct {
	admin, joiner       *p2p.Node
	adminSrv, joinerSrv *p2p.Server
	sa, sj              p2p.Settings
	jn                  p2p.Network
	ckey                crypto.PrivKey
	log                 *p2p.Log
	skew                atomic.Int64
	next                string
}

func newAnnounceFixture(t testing.TB) *announceFixture {
	t.Helper()
	f := &announceFixture{sa: settings(t), sj: settings(t)}
	probe := p2p.Network{ID: "acme", KeyFile: "acme.key"}
	for _, s := range []p2p.Settings{f.sa, f.sj} {
		if _, _, err := p2p.LoadKey(s.KeyPath(probe), true); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	if f.ckey, _, err = p2p.LoadKey(filepath.Join(f.sa.Dir, "acme.ca.key"), true); err != nil {
		t.Fatal(err)
	}
	ca, err := p2p.PublicCA(f.ckey)
	if err != nil {
		t.Fatal(err)
	}
	f.log = p2p.NewLog("acme", nil)
	if _, err := f.log.Add(f.ckey, p2p.Entry{Action: p2p.ActGenesis, Key: ca}); err != nil {
		t.Fatal(err)
	}
	net := p2p.Network{ID: "acme", CA: ca}
	if err := f.log.Save(f.sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	f.sa.Networks = []p2p.Network{net}
	f.sa.SetDefaults()
	if f.admin, err = p2p.New(f.sa, f.sa.Networks[0]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.admin.Close() })
	f.jn = net
	f.jn.Bootstrap = []string{"/ip4/127.0.0.1/tcp/1/p2p/" + f.admin.ID().String()}
	if err := f.log.Save(f.sj.LogPath(f.jn)); err != nil {
		t.Fatal(err)
	}
	f.sj.Networks = []p2p.Network{f.jn}
	f.sj.SetDefaults()
	if f.joiner, err = p2p.New(f.sj, f.sj.Networks[0]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.joiner.Close() })
	clock := func() time.Time { return time.Now().Add(time.Duration(f.skew.Load())) }
	f.admin.SetJoinClock(clock) // one announce per peer per 10 s: the tests move the clock instead of waiting
	f.joiner.SetJoinClock(clock)
	ops := p2p.Ops{
		RevokedPath: func(id string) string { return filepath.Join(f.sa.Dir, id+".revoked") },
		OpenInvite: func(text, fp string, now time.Time) (p2p.InviteInfo, error) {
			inv, _, err := invite.Open(text, fp, now)
			return p2p.InviteInfo{ID: inv.ID, Network: inv.Network, Expires: inv.Expires, Bootstrap: inv.Bootstrap}, err
		},
		Invite: func(context.Context, *p2pv1.CreateInviteRequest) (*p2pv1.CreateInviteResponse, error) {
			return &p2pv1.CreateInviteResponse{Invite: f.next, Fingerprint: f.log.Fingerprint()}, nil
		},
	}
	f.adminSrv = p2p.NewServer([]*p2p.Node{f.admin}, nil).WithOps(ops)
	f.joinerSrv = p2p.NewServer([]*p2p.Node{f.joiner}, nil).WithOps(ops)
	return f
}

// invite makes an invite that names the admin's real address, and with live opens the admin's
// pairing gate the way CreateInvite does.
func (f *announceFixture) invite(t testing.TB, ttl time.Duration, live bool) string {
	t.Helper()
	return f.inviteVia(t, ttl, live, nil)
}

// inviteVia is invite with dead bootstrap addresses ahead of the admin's real one.
func (f *announceFixture) inviteVia(t testing.TB, ttl time.Duration, live bool, dead []string) string {
	t.Helper()
	inv := invite.Invite{V: invite.Version, ID: p2p.NewInviteID(), Network: "acme", Genesis: f.log.Since(0)[0],
		Bootstrap: append(dead, f.admin.Host().Addrs()[0].String()+"/p2p/"+f.admin.ID().String()),
		Expires:   time.Now().UTC().Add(ttl).Truncate(time.Second)}
	msg, _ := inv.Signed()
	inv.Sig, _ = f.ckey.Sign(msg)
	text, err := inv.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if live {
		f.next = text
		if _, err := f.adminSrv.CreateInvite(context.Background(), &p2pv1.CreateInviteRequest{Network: "acme"}); err != nil {
			t.Fatal(err)
		}
	}
	return text
}

// announce is the joiner's AnnounceJoin of text as a computer, one admin interval after the last.
func (f *announceFixture) announce(text string) (*p2pv1.AnnounceJoinResponse, error) {
	f.skew.Add(int64(p2p.JoinPeerInterval + time.Second))
	return f.joinerSrv.AnnounceJoin(context.Background(), &p2pv1.AnnounceJoinRequest{
		Network: "acme", Invite: text, Name: "Ada's desktop", DeviceKind: p2pv1.DeviceKind_DEVICE_KIND_COMPUTER})
}

// decide signs e into the admin's log and, when both, the joiner's.
func (f *announceFixture) decide(t testing.TB, e p2p.Entry, both bool) {
	t.Helper()
	if _, err := f.log.Add(f.ckey, e); err != nil {
		t.Fatal(err)
	}
	for _, d := range []struct {
		nd *p2p.Node
		s  p2p.Settings
		n  p2p.Network
		on bool
	}{{f.admin, f.sa, f.sa.Networks[0], true}, {f.joiner, f.sj, f.jn, both}} {
		if !d.on {
			continue
		}
		if err := f.log.Save(d.s.LogPath(d.n)); err != nil {
			t.Fatal(err)
		}
		if _, err := d.nd.ReloadLog(); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *announceFixture) status(t testing.TB) *p2pv1.GetJoinStatusResponse {
	t.Helper()
	f.skew.Add(int64(p2p.JoinPeerInterval + time.Second))
	res, err := f.joinerSrv.GetJoinStatus(context.Background(), &p2pv1.GetJoinStatusRequest{Network: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// settled asks until the request is no longer pending, a few times. The admin's decision closes
// the connection the joiner may be asking over; that ask fails, the state stays pending, and
// the next ask gets the answer, as a client's next poll does.
func (f *announceFixture) settled(t testing.TB) *p2pv1.GetJoinStatusResponse {
	t.Helper()
	st := f.status(t)
	for i := 0; i < 5 && st.GetState() == p2pv1.JoinState_JOIN_STATE_PENDING; i++ {
		st = f.status(t)
	}
	return st
}

func wantReason(t *testing.T, what string, err error, code codes.Code, reason string) {
	t.Helper()
	if status.Code(err) != code || protocol.Reason(err) != reason {
		t.Errorf("%s: %v (code %v reason %q), want %v %s", what, err, status.Code(err), protocol.Reason(err), code, reason)
	}
}

// A computer announces with AnnounceJoin and the admin lists the request with its name, kind
// computer and the same six digits; the joiner reads pending, then declined or admitted.
func TestAnnounceJoinShowsToAdminAndStatusFollows(t *testing.T) {
	for _, outcome := range []string{"declined", "admitted"} {
		t.Run(outcome, func(t *testing.T) {
			f := newAnnounceFixture(t)
			if got := f.status(t).GetState(); got != p2pv1.JoinState_JOIN_STATE_UNSPECIFIED {
				t.Fatalf("before any announce: %v", got)
			}
			res, err := f.announce(f.invite(t, time.Hour, true))
			if err != nil || len(res.GetCompareCode()) != 6 || res.GetAdminPeerId() != f.admin.ID().String() {
				t.Fatalf("AnnounceJoin: %v %v", res, err)
			}
			list, err := f.adminSrv.ListJoinRequests(context.Background(), &p2pv1.ListJoinRequestsRequest{Network: "acme"})
			if err != nil || len(list.GetRequests()) != 1 {
				t.Fatalf("ListJoinRequests: %v %v", list, err)
			}
			r := list.GetRequests()[0]
			if r.GetName() != "Ada's desktop" || r.GetDeviceKind() != p2pv1.DeviceKind_DEVICE_KIND_COMPUTER ||
				r.GetCompareCode() != res.GetCompareCode() || r.GetPeerId() != f.joiner.ID().String() {
				t.Fatalf("the admin sees %v, the joiner %v", r, res)
			}
			if st := f.status(t); st.GetState() != p2pv1.JoinState_JOIN_STATE_PENDING || st.GetCompareCode() != res.GetCompareCode() || st.GetChecked() == nil {
				t.Fatalf("pending: %v", st)
			}
			if outcome == "declined" {
				f.decide(t, p2p.Entry{Action: p2p.ActRevoke, Peer: f.joiner.ID().String()}, false) // the admin's log only
				if st := f.settled(t); st.GetState() != p2pv1.JoinState_JOIN_STATE_DECLINED {
					t.Fatalf("declined: %v", st)
				}
				return
			}
			f.decide(t, p2p.Entry{Action: p2p.ActAdmit, Peer: f.joiner.ID().String(), Name: "Ada's desktop"}, true)
			if st := f.settled(t); st.GetState() != p2pv1.JoinState_JOIN_STATE_ADMITTED {
				t.Fatalf("admitted: %v", st)
			}
		})
	}
}

// Every way an announce is refused is a typed reason, not a text.
func TestAnnounceJoinTypedReasons(t *testing.T) {
	f := newAnnounceFixture(t)
	good := f.invite(t, time.Hour, true)
	_, err := f.announce(good[:len(good)-6] + "AAAAAA")
	wantReason(t, "tampered invite", err, codes.InvalidArgument, p2p.ReasonInviteUnknown)
	_, err = f.announce(f.invite(t, -time.Minute, false))
	wantReason(t, "expired invite", err, codes.InvalidArgument, p2p.ReasonInviteExpired)

	revoked := f.invite(t, time.Hour, true)
	var id string
	if info, _, err := invite.Open(revoked, f.log.Fingerprint(), time.Now()); err == nil {
		id = info.ID
	}
	if _, err := f.adminSrv.RevokeInvite(context.Background(), &p2pv1.RevokeInviteRequest{Network: "acme", InviteId: id}); err != nil {
		t.Fatal(err)
	}
	_, err = f.announce(revoked)
	wantReason(t, "revoked invite", err, codes.InvalidArgument, p2p.ReasonInviteRevoked)

	_, err = f.joinerSrv.AnnounceJoin(context.Background(), &p2pv1.AnnounceJoinRequest{Network: "acme", Invite: good, Name: "x"})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("no device kind: %v", err)
	}
	_, err = f.joinerSrv.AnnounceJoin(context.Background(), &p2pv1.AnnounceJoinRequest{Network: "acme", Invite: good, Name: "a\u202eb", DeviceKind: p2pv1.DeviceKind_DEVICE_KIND_COMPUTER})
	wantReason(t, "bidi name", err, codes.InvalidArgument, p2p.ReasonJoinNameRefused)

	f.decide(t, p2p.Entry{Action: p2p.ActAdmit, Peer: f.joiner.ID().String(), Name: "me"}, true)
	_, err = f.announce(good)
	wantReason(t, "already a member", err, codes.AlreadyExists, p2p.ReasonAlreadyMember)
}

// A network JoinNetwork saved and the gateway has not started answers a typed restart, and an
// admin nobody can reach answers admin_unreachable.
func TestAnnounceJoinNotRunningAndUnreachable(t *testing.T) {
	f := newAnnounceFixture(t)
	saved := p2p.Settings{Networks: []p2p.Network{{ID: "later"}}}
	srv := p2p.NewServer(nil, nil).WithOps(p2p.Ops{
		OpenInvite: func(string, string, time.Time) (p2p.InviteInfo, error) { return p2p.InviteInfo{}, nil },
		Saved:      func(context.Context) (p2p.Settings, error) { return saved, nil },
	})
	_, err := srv.AnnounceJoin(context.Background(), &p2pv1.AnnounceJoinRequest{Network: "later", Invite: "x", Name: "x", DeviceKind: p2pv1.DeviceKind_DEVICE_KIND_COMPUTER})
	wantReason(t, "saved, not started", err, codes.FailedPrecondition, p2p.ReasonNetworkNotRunning)
	for _, d := range status.Convert(err).Details() {
		if ei, ok := d.(*errdetails.ErrorInfo); !ok || ei.GetMetadata()["restart_required"] != "true" {
			t.Errorf("detail %v", d)
		}
	}
	_, err = srv.AnnounceJoin(context.Background(), &p2pv1.AnnounceJoinRequest{Network: "unknown", Invite: "x", Name: "x", DeviceKind: p2pv1.DeviceKind_DEVICE_KIND_COMPUTER})
	if status.Code(err) != codes.NotFound {
		t.Errorf("a network not saved: %v", err)
	}

	text := f.invite(t, time.Hour, true)
	_ = f.admin.Close()
	_, err = f.announce(text)
	wantReason(t, "admin gone", err, codes.Unavailable, p2p.ReasonAdminUnreachable)
}

// An invite lists at most four addresses to try: a real admin behind four dead ones is not
// reached, so a hostile invite cannot make the call dial for minutes.
func TestAnnounceJoinTriesFourAddresses(t *testing.T) {
	f := newAnnounceFixture(t)
	var dead []string
	for range 4 {
		k, _, err := crypto.GenerateEd25519Key(nil)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := peer.IDFromPrivateKey(k)
		dead = append(dead, "/ip4/127.0.0.1/tcp/1/p2p/"+id.String())
	}
	_, err := f.announce(f.inviteVia(t, time.Hour, true, dead))
	wantReason(t, "admin fifth", err, codes.Unavailable, p2p.ReasonAdminUnreachable)
	if _, err := f.announce(f.inviteVia(t, time.Hour, true, dead[:3])); err != nil {
		t.Errorf("admin fourth: %v", err)
	}
}

// A status poll has its own admin cell: it does not spend the announce of the same peer, so a
// re-announce right after a status ask is not join_rate_limited.
func TestStatusQueryDoesNotSpendAnnounce(t *testing.T) {
	f := newAnnounceFixture(t)
	text := f.invite(t, time.Hour, true)
	if _, err := f.announce(text); err != nil {
		t.Fatal(err)
	}
	f.skew.Add(int64(p2p.JoinPeerInterval + time.Second)) // the announce cell is free again
	res, err := f.joinerSrv.GetJoinStatus(context.Background(), &p2pv1.GetJoinStatusRequest{Network: "acme"})
	if err != nil || res.GetChecked() == nil {
		t.Fatalf("status %v, %v: the admin was not asked", res, err)
	}
	_ = f.joiner.Host().Network().ClosePeer(f.admin.ID())
	if _, err := f.joinerSrv.AnnounceJoin(context.Background(), &p2pv1.AnnounceJoinRequest{
		Network: "acme", Invite: text, Name: "Ada's desktop", DeviceKind: p2pv1.DeviceKind_DEVICE_KIND_COMPUTER}); err != nil {
		t.Errorf("announce right after a status ask: %v", err)
	}
}

// BenchmarkAnnounceJoin is AnnounceJoin end to end on loopback: dial, the join exchange and the
// compare code.
func BenchmarkAnnounceJoin(b *testing.B) {
	f := newAnnounceFixture(b)
	text := f.invite(b, time.Hour, true)
	b.ReportAllocs()
	for b.Loop() {
		f.skew.Add(int64(p2p.JoinPeerInterval + time.Second))
		_ = f.joiner.Host().Network().ClosePeer(f.admin.ID())
		if _, err := f.joinerSrv.AnnounceJoin(context.Background(), &p2pv1.AnnounceJoinRequest{
			Network: "acme", Invite: text, Name: "Ada's desktop", DeviceKind: p2pv1.DeviceKind_DEVICE_KIND_COMPUTER}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkGetJoinStatus is the status read between two admin asks: the cached answer.
func BenchmarkGetJoinStatus(b *testing.B) {
	f := newAnnounceFixture(b)
	if _, err := f.announce(f.invite(b, time.Hour, true)); err != nil {
		b.Fatal(err)
	}
	f.status(b)
	req := &p2pv1.GetJoinStatusRequest{Network: "acme"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := f.joinerSrv.GetJoinStatus(context.Background(), req); err != nil {
			b.Fatal(err)
		}
	}
}
