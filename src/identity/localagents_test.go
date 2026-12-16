package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// agentNode is a node of the fixture's network: a service over the same log with its own folder
// and share list, as every node of a network has, and the agent list it keeps.
type agentNode struct {
	f    *fixture
	list string
}

func (f *fixture) node(t *testing.T, shared bool) *agentNode {
	t.Helper()
	n := &fixture{log: f.log, admin: f.admin, clock: f.clock, dir: t.TempDir()}
	n.boot(t)
	n.svc.Resolve = scopeCatalog().resolve
	n.svc.Network = "acme"
	n.svc.Shares = p2p.NewShares([]p2p.Network{{ID: "acme", Share: []p2p.Share{{Repo: "github.com/acme/*", Access: "read"}}}})
	l := filepath.Join(t.TempDir(), "local-agents")
	n.svc.LocalAgents = OpenLocalAgents(l)
	return &agentNode{f: n, list: l}
}

func remoteCaller(t *testing.T, secret string) *protocol.Caller {
	c := caller(t, secret)
	c.Loopback, c.SocketLocal = false, false // through a published port: no local socket
	return c
}

func srcRpc(t *testing.T, name string) *transcode.Rpc {
	m := sourcev1.File_ahto_source_v1_source_proto.Services().ByName("SourceService").Methods()
	return rpcOf(t, "source", m.ByName(protoreflect.Name(name)))
}

// The agent credential ahto mcp-headers admits reaches a gateway in a container through its
// published port, so from no local socket. This node lists it as its own agent, and then it
// reads as a local caller does; the list is the node's own, so the same credential on another
// node of the network, which does not list it, follows that node's share list.
func TestLocalAgentReadsOnThisNodeOnly(t *testing.T) {
	f := newFixture(t)
	a, b := f.node(t, true), f.node(t, true)
	agentKey := f.person(t, "agent", RoleMember, "")
	remoteKey := f.person(t, "remote", RoleMember, "")
	cred, err := p2p.KeyV2(agentKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetLocalAgent(t.Context(), a.list, "agent-key", cred); err != nil {
		t.Fatal(err)
	}
	type who struct {
		n    *agentNode
		c    *protocol.Caller
		name string
	}
	onA := who{a, remoteCaller(t, a.f.session(t, agentKey)), "listed agent on the node that lists it"}
	onB := who{b, remoteCaller(t, b.f.session(t, agentKey)), "same credential on a node that does not list it"}
	rem := who{a, remoteCaller(t, a.f.session(t, remoteKey)), "remote member on the same transport"}
	forged := remoteCaller(t, a.f.session(t, remoteKey))
	forged.WriteToken, forged.Origin, forged.Client = "forged", "http://127.0.0.1", "ahto-loopback=1"
	list := &sourcev1.ListRepositoriesRequest{}
	secret := func() proto.Message { return &sourcev1.GetTreeRequest{Repo: "github.com/other/secret"} }
	for _, c := range []struct {
		name string
		w    who
		rpc  string
		req  proto.Message
		want codes.Code
	}{
		{"", onA, "ListRepositories", list, codes.OK},
		{"", onA, "GetTree", secret(), codes.OK},
		{"", onB, "ListRepositories", list, codes.PermissionDenied},
		{"", onB, "GetTree", secret(), codes.PermissionDenied},
		{"", onB, "GetTree", &sourcev1.GetTreeRequest{Repo: "github.com/acme/x"}, codes.OK},
		{"", rem, "ListRepositories", list, codes.PermissionDenied},
		{"", rem, "GetTree", secret(), codes.PermissionDenied},
		{"", who{a, forged, "forged strings"}, "ListRepositories", list, codes.PermissionDenied},
		{"", who{a, forged, "forged strings"}, "GetTree", secret(), codes.PermissionDenied},
		// reads only: the listed agent holds read, and a write still needs its own grant
		{"", onA, "AddRepository", &sourcev1.AddRepositoryRequest{}, codes.PermissionDenied},
	} {
		n := c.w.n.f.svc
		if _, err := n.Authorize(c.w.c, srcRpc(t, c.rpc), c.req); status.Code(err) != c.want {
			t.Errorf("%s, %s: %v, want %v", c.w.name, c.rpc, err, c.want)
		}
		// a stream that is open is held to the same rule
		if err := n.Reauthorize(c.w.c, srcRpc(t, c.rpc), c.req); status.Code(err) != c.want {
			t.Errorf("%s, %s, reauthorize: %v, want %v", c.w.name, c.rpc, err, c.want)
		}
	}
	ctxOf := func(c *protocol.Caller) context.Context {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(protocol.MDSession, hex.EncodeToString(c.Session[:])))
		return protocol.WithCaller(ctx, c)
	}
	for _, c := range []struct {
		w    who
		want bool
	}{{onA, true}, {onB, false}, {rem, false}} {
		if got := c.w.n.f.svc.MayListRepositories(ctxOf(c.w.c)); got != c.want {
			t.Errorf("%s: names visible = %v, want %v", c.w.name, got, c.want)
		}
	}

	// Revoking the credential in the log ends it, listed or not, at the next call.
	h := f.admissionOf(t, "agent")
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindRevokeCredential, F: [][]byte{cred, h[:]}})
	if _, err := a.f.svc.Authorize(onA.c, srcRpc(t, "ListRepositories"), list); status.Code(err) != codes.Unauthenticated {
		t.Errorf("revoked credential: %v, want Unauthenticated", err)
	}
	if err := a.f.svc.Reauthorize(onA.c, srcRpc(t, "ListRepositories"), list); status.Code(err) != codes.Unauthenticated {
		t.Errorf("revoked credential, open stream: %v, want Unauthenticated", err)
	}
}

// admissionOf is the hash of the entry that admitted the credential of person id.
func (f *fixture) admissionOf(t *testing.T, id string) [32]byte {
	t.Helper()
	for _, raw := range f.log.Since(0) {
		if e, err := p2p.ParseV2(raw); err == nil && e.Kind == p2p.KindCredential && string(e.F[0]) == id {
			return sha256.Sum256(raw)
		}
	}
	t.Fatalf("no credential entry for %s", id)
	return [32]byte{}
}

// A list that is missing, cannot be read, is not private or is a link trusts nobody.
func TestLocalAgentsFailClosed(t *testing.T) {
	_, dev, _ := ed25519.GenerateKey(rand.Reader)
	cred, _ := p2p.KeyV2(dev)
	dir := t.TempDir()
	path := filepath.Join(dir, "local-agents")
	l := OpenLocalAgents(path)
	if l.Has(cred) {
		t.Error("a missing list trusts a credential")
	}
	if err := SetLocalAgent(t.Context(), path, "agent-key", cred); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the list is %v, %v; want mode 0600", fi, err)
	}
	if !l.Has(cred) {
		t.Fatal("a listed credential is not trusted")
	}
	if os.Chmod(path, 0o644) == nil && l.Has(cred) {
		t.Error("a list readable by others trusts a credential")
	}
	_ = os.Chmod(path, 0o600)
	if !l.Has(cred) {
		t.Fatal("the list is not trusted again at 0600")
	}
	if os.Chmod(path, 0) == nil && l.Has(cred) {
		t.Error("a list that cannot be read trusts a credential")
	}
	_ = os.Chmod(path, 0o600)
	link := filepath.Join(dir, "linked")
	if os.Symlink(path, link) == nil && OpenLocalAgents(link).Has(cred) {
		t.Error("a link to a list trusts a credential")
	}
	var nilList *LocalAgents
	if nilList.Has(cred) || l.Has(nil) {
		t.Error("a nil list or an empty credential is trusted")
	}
}

// An agent name holds one credential: replacing the credential drops the old one, and
// dropping the name drops its credential.
func TestLocalAgentReplacedCredentialDropped(t *testing.T) {
	mk := func() []byte {
		_, dev, _ := ed25519.GenerateKey(rand.Reader)
		k, _ := p2p.KeyV2(dev)
		return k
	}
	oldK, newK, other := mk(), mk(), mk()
	path := filepath.Join(t.TempDir(), "local-agents")
	ctx := t.Context()
	for name, k := range map[string][]byte{"agent-key": oldK, "agent-key-tasks": other} {
		if err := SetLocalAgent(ctx, path, name, k); err != nil {
			t.Fatal(err)
		}
	}
	l := OpenLocalAgents(path)
	if !l.Has(oldK) || !l.Has(other) {
		t.Fatal("listed credentials are not trusted")
	}
	if err := SetLocalAgent(ctx, path, "agent-key", newK); err != nil {
		t.Fatal(err)
	}
	if l.Has(oldK) || !l.Has(newK) || !l.Has(other) {
		t.Errorf("after a replace: old %v new %v other %v", l.Has(oldK), l.Has(newK), l.Has(other))
	}
	if err := DropLocalAgent(ctx, path, "agent-key"); err != nil {
		t.Fatal(err)
	}
	if l.Has(newK) || !l.Has(other) {
		t.Error("a dropped agent is still trusted, or another was dropped")
	}
}

// A credential of the same length written right after the first, with the file's modification
// time put back to what it was (a coarse clock), is still seen: the list is read again when its
// inode or change time differs.
func TestLocalAgentSameLengthReplacementSeen(t *testing.T) {
	mk := func() []byte {
		_, dev, _ := ed25519.GenerateKey(rand.Reader)
		k, _ := p2p.KeyV2(dev)
		return k
	}
	oldK, newK := mk(), mk()
	path := filepath.Join(t.TempDir(), "local-agents")
	if err := SetLocalAgent(t.Context(), path, "agent-key", oldK); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	l := OpenLocalAgents(path)
	if !l.Has(oldK) {
		t.Fatal("a listed credential is not trusted")
	}
	if err := SetLocalAgent(t.Context(), path, "agent-key", newK); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.Stat(path); now.Size() != fi.Size() {
		t.Fatalf("size %d, want the same %d", now.Size(), fi.Size())
	}
	if l.Has(oldK) || !l.Has(newK) {
		t.Errorf("same-length replacement: old %v, new %v", l.Has(oldK), l.Has(newK))
	}
	if left, _ := filepath.Glob(path + ".*"); len(left) != 1 { // the .lock file only
		t.Errorf("files left beside the list: %v", left)
	}
}

// BenchmarkLocalAgentsHas is the cost of the one lstat a member's read pays when it would be
// refused and the credential is listed.
func BenchmarkLocalAgentsHas(b *testing.B) {
	_, dev, _ := ed25519.GenerateKey(rand.Reader)
	cred, _ := p2p.KeyV2(dev)
	path := filepath.Join(b.TempDir(), "local-agents")
	if err := SetLocalAgent(b.Context(), path, "agent-key", cred); err != nil {
		b.Fatal(err)
	}
	l := OpenLocalAgents(path)
	b.ReportAllocs()
	for b.Loop() {
		if !l.Has(cred) {
			b.Fatal("not listed")
		}
	}
}
