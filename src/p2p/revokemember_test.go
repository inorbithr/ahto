package p2p

import (
	"os"
	"testing"

	"google.golang.org/grpc/codes"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/testwait"
)

// An admin removes a connected member over the rpc: its connection closes with no signal and no
// restart, it does not get back in, and another connected member's log holds the entry. The log
// takes the peer again when it is admitted again.
func TestRevokeMember(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb, sc := testSettings(t, ModeServer), testSettings(t, ModeClient), testSettings(t, ModeClient)
	a, b, c := keyFor(t, sa), keyFor(t, sb), keyFor(t, sc)
	admit(t, l, key, a, "admin")
	admit(t, l, key, b, "lost laptop")
	admit(t, l, key, c, "desk")
	net := Network{ID: "acme", CA: ca}
	for _, s := range []Settings{sa, sb, sc} {
		if err := l.Save(s.LogPath(net)); err != nil {
			t.Fatal(err)
		}
	}
	// A node is an admin when the CA key file is there; the op signs with the key itself.
	if err := os.WriteFile(sa.CAKeyPath(net), []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	member := net
	member.Bootstrap = []string{addr(t, na, "quic-v1")}
	nb, nc := start(t, sb, member), start(t, sc, member)
	for _, nd := range []*Node{nb, nc} {
		if err := nd.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	testwait.Eventually(t, "the admin sees both members", func() bool { return connected(na, b) && connected(na, c) })

	srv := NewServer([]*Node{na}, nil).WithOps(Ops{Revoke: revokeOp(sa, net, key)})
	res, err := srv.RevokeMember(t.Context(), &p2pv1.RevokeMemberRequest{Network: "acme", PeerId: b.String()})
	if err != nil {
		t.Fatal(err)
	}
	if res.GetPeerId() != b.String() || res.GetEntryIndex() < int64(l.Len()) { //nolint:gosec // a log length
		t.Errorf("answer %v, want peer %s and an index past the %d entries before", res, b, l.Len())
	}
	testwait.Eventually(t, "the admin drops the removed member", func() bool { return !connected(na, b) })
	testwait.Eventually(t, "the other member's log holds the revoke", func() bool {
		m, ok := nc.Log().Member(b)
		return ok && m.Revoked
	})
	if !connected(na, c) {
		t.Error("the other member lost its connection")
	}
	testwait.Eventually(t, "the removed side sees the close", func() bool { return !connected(nb, a) })
	if err := nb.Start(t.Context()); err == nil {
		t.Error("the removed member got back in")
	}

	_, err = srv.RevokeMember(t.Context(), &p2pv1.RevokeMemberRequest{Network: "acme", PeerId: b.String()})
	if code, reason := reasonOf(t, err); code != codes.NotFound || reason != ReasonMemberUnknown {
		t.Errorf("a second revoke: %v %q", code, reason)
	}

	again, err := LoadLog(sa.LogPath(net), net.ID, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	admit(t, again, key, b, "found laptop")
	adminSave(t, na, again, sa.LogPath(net))
	if !na.g.policy.Load().Allowed(b) {
		t.Error("a member admitted again after its removal is still refused")
	}
}

// Every refusal is typed, and none of them signs an entry.
func TestRevokeMemberRefusals(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa := testSettings(t, ModeServer)
	a, b := keyFor(t, sa), randomID(t)
	admit(t, l, key, a, "admin")
	admit(t, l, key, b, "laptop")
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	plain := start(t, sa, net) // no CA key file: not an admin
	ops := Ops{Revoke: revokeOp(sa, net, key)}
	try := func(srv *Server, network, id string) (codes.Code, string) {
		t.Helper()
		_, err := srv.RevokeMember(t.Context(), &p2pv1.RevokeMemberRequest{Network: network, PeerId: id})
		return reasonOf(t, err)
	}
	if code, reason := try(NewServer([]*Node{plain}, nil).WithOps(ops), "acme", b.String()); code != codes.FailedPrecondition || reason != ReasonNotAdmin {
		t.Errorf("a node without the CA key: %v %q", code, reason)
	}
	if code, _ := try(NewServer([]*Node{plain}, nil), "acme", b.String()); code != codes.Unimplemented {
		t.Errorf("a gateway that cannot sign: %v", code)
	}
	if err := plain.Close(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(sa.CAKeyPath(net), []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	f := newV2(t)
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	person := randomID(t)
	f.add(t, f.admin, Draft{Kind: KindAdmit, F: [][]byte{[]byte(person), []byte("phone"), []byte("p1")}})
	na.Follow(f.log)
	srv := NewServer([]*Node{na}, nil).WithOps(ops)
	for _, c := range []struct {
		name, network, id string
		code              codes.Code
		reason            string
	}{
		{"no network", "", b.String(), codes.InvalidArgument, ""},
		{"no peer", "acme", "", codes.InvalidArgument, ""},
		{"not a peer ID", "acme", "laptop", codes.InvalidArgument, ""},
		{"another network", "other", b.String(), codes.NotFound, ""},
		{"this node", "acme", a.String(), codes.FailedPrecondition, ReasonOwnNode},
		{"a peer nobody admitted", "acme", randomID(t).String(), codes.NotFound, ReasonMemberUnknown},
		{"a peer the identity log admits", "acme", person.String(), codes.FailedPrecondition, ReasonIdentityMember},
	} {
		code, reason := try(srv, c.network, c.id)
		if code != c.code || (c.reason != "" && reason != c.reason) {
			t.Errorf("%s: %v %q, want %v %q", c.name, code, reason, c.code, c.reason)
		}
	}
	after, err := LoadLog(sa.LogPath(net), net.ID, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if after.Len() != l.Len() {
		t.Errorf("the refusals left %d log entries, want %d", after.Len(), l.Len())
	}

	// With sign-in on, a member that only the member log names is still removed.
	if !na.g.policy.Load().Allowed(b) {
		t.Fatal("the member is not let in before its removal")
	}
	res, err := srv.RevokeMember(t.Context(), &p2pv1.RevokeMemberRequest{Network: "acme", PeerId: b.String()})
	if err != nil || res.GetEntryIndex() < int64(l.Len()) { //nolint:gosec // a log length
		t.Errorf("a member of the member log alone: %v, %v", res, err)
	}
	if na.g.policy.Load().Allowed(b) {
		t.Error("the removed member is still let in")
	}
}
