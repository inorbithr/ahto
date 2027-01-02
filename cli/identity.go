package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/raft"
	"github.com/libp2p/go-libp2p/core/peer"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/identity/provider"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/authority"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/safego"
)

// member is the gateway's identity (RFC 0014): the identity service over the network's v2
// membership log, and the authority group that commits that log. close shuts all of it
// down.
type member struct {
	network string // the id of the network whose log this identity serves
	svc     *identity.Service
	log     *p2p.LogV2
	group   *authority.Group
	owner   []byte             // the node key, tagged: the one key `ahto ui` mints a one-time code with
	key     ed25519.PrivateKey // the node key, the delegated admin of a network founded here
	founder bool               // this node holds the CA key or is the founding's guardian: the network was founded here
	close   func()
}

// authorityMember is the identity of network n on node nd, nil (identity off) unless n's
// authority.member is set: then this node is a voter of the network's authority group,
// bootstrapped with authority.voters (this node alone by default), and its gateway serves
// sign-in and asks every caller for a session. first is the person's key a first start brings
// (foundingKeys), nil for every other start.
func authorityMember(s p2p.Settings, n p2p.Network, nd *p2p.Node, first []byte) (*member, error) {
	if !n.Authority.Member {
		return nil, nil
	}
	nk, err := p2p.Ed25519(nd.Host().Peerstore().PrivKey(nd.ID()))
	if err != nil {
		return nil, err
	}
	owner, err := p2p.KeyV2(nk)
	if err != nil {
		return nil, err
	}
	ca, err := identityCA(n)
	if err != nil {
		return nil, err
	}
	caKey, err := caHolder(s, n)
	if err != nil {
		return nil, err
	}
	if caKey != nil && ca == nil {
		ca = p2p.TagEd25519(caKey[ed25519.SeedSize:])
	}
	if ca == nil {
		warnMemberWithoutCA(n.ID)
	}
	boot, err := authorityVoters(n, nd.ID())
	if err != nil {
		return nil, err
	}
	voters := make([]raft.Server, len(boot))
	for i, id := range boot {
		voters[i] = raft.Server{ID: raft.ServerID(id.String()), Address: raft.ServerAddress(id.String())}
	}
	log := p2p.NewLogV2(n.ID, ca)
	nd.Follow(log) // the gater lets in whom this log admits, and drops whom it revokes
	keepGenesis(s.GenesisPath(n), n.ID, log)
	ly, err := authority.Listen(nd.Host(), n.ID, log, boot...)
	if err != nil {
		return nil, err
	}
	ly.Gate(nd.Allowed) // a revoked voter in its notice window gets no answer (RFC 0051)
	conf := raft.DefaultConfig()
	conf.LocalID = raft.ServerID(nd.ID().String())
	conf.LogOutput = io.Discard
	tr := raft.NewNetworkTransport(ly, 3, 2*time.Second, io.Discard)
	dir := s.AuthorityDir(n)
	g, err := authority.Open(filepath.Join(dir, "raft"), conf, tr, voters, log)
	if err != nil {
		_ = tr.Close()
		return nil, err
	}
	le := authority.StartLease(g, ly, 0, nil)
	stop := func() { le.Close(); _ = g.Close(); _ = tr.Close() }
	guardian, root, err := founding(s, n, ca, nk, g, owner, first)
	if err != nil {
		stop()
		return nil, err
	}
	if guardian != nil {
		unserve, prev := guardian.Serve(ly), stop
		stop = func() { unserve(); prev(); _ = root.Close() }
	}
	if err := g.Renew(ly, guardian); err != nil {
		stop()
		return nil, err
	}
	svc, err := identity.New(filepath.Join(dir, "sessions"), log, le)
	if err != nil {
		stop()
		return nil, err
	}
	if err := svc.Keep(s.AuditDir(n), n.AuditRetention()); err != nil {
		stop()
		_ = svc.Close()
		return nil, err
	}
	svc.LocalAgents = identity.OpenLocalAgents(s.LocalAgentsPath(n))
	svc.Self = nd.ID().String() // the audience of its challenges, so a signature for this node signs in nowhere else
	svc.Writer, svc.Key = g, nk // invites commit through the group, signed as the network's admin when it was founded here
	if caKey != nil {
		g.Checkpoints(caKey, n.Authority.CheckpointEvery) // while this node leads
		svc.CA = caKey                                    // and for `ahto p2p ca checkpoint`
	}
	svc.Checkpoints = g // an offline-signed checkpoint needs no CA key here
	wireRemoval(svc, nd, g, boot)
	return &member{network: n.ID, svc: svc, log: log, group: g, owner: owner, key: nk, founder: caKey != nil || guardian != nil, close: func() { stop(); _ = svc.Close() }}, nil
}

// keepGenesis keeps the genesis entry of log at path once the log first holds one, so
// `ahto p2p network` prints the sign-in fingerprint on a member node, where the genesis
// arrives by sync, as it does on the node that founded the network (signInFingerprint reads
// the one file). The log's hook only starts the one write; a commit costs one atomic load
// afterwards. A genesis that differs from the one already at path is left alone and logged
// once per process (warned), not on every change the log makes after it.
func keepGenesis(path, network string, log *p2p.LogV2) {
	var busy, done atomic.Bool
	var warned sync.Once
	log.OnChange(func() {
		if done.Load() || busy.Swap(true) {
			return
		}
		safego.Go("p2p keep genesis", func() {
			kept, err := log.KeepGenesis(path)
			if err != nil {
				warned.Do(func() {
					slog.Error("p2p: the identity log's genesis is not kept", "network", network, "path", path, "err", err)
				})
			}
			if kept {
				done.Store(true)
				return
			}
			busy.Store(false)
		})
	})
}

// warnMemberWithoutCA logs, once per network at start, that an authority member names no CA:
// the node then trusts the first founding record it sees. It does not refuse to start, since
// `ahto p2p ca init` runs against such an entry before the ca is known.
func warnMemberWithoutCA(network string) {
	slog.Warn("p2p: authority.member is set but the network has no ca: this node will trust the first founding record it sees; add the ca that `ahto p2p ca init` printed to the network entry", "network", network)
}

// caHolder is the CA key of network n when this node is run as the CA holder
// (authority.checkpoint_every), nil when it is not. The key is the one `ahto p2p ca init`
// made, and must be the one the config's ca names. A node that holds it knows the CA even
// when the config does not name it, so the log counts the checkpoints it signs.
func caHolder(s p2p.Settings, n p2p.Network) (ed25519.PrivateKey, error) {
	if n.Authority.CheckpointEvery == 0 {
		return nil, nil
	}
	k, _, err := p2p.LoadEd25519(s.CAKeyPath(n), false)
	if err != nil {
		return nil, err
	}
	if n.CA != "" && p2p.FormatCA(k.Public().(ed25519.PublicKey)) != n.CA {
		return nil, fmt.Errorf("p2p: the CA key at %s is not the config's ca for network %s", s.CAKeyPath(n), n.ID)
	}
	return k, nil
}

// founding hands g the founding log `ahto p2p ca init` wrote for n, when there is one, and
// is this node's guardian, with the root of its locks to close, when the founding names its
// key nk as one: the guardian that signed the first certificate signs its renewals. A founding
// whose keys are not among mine is refused (foundingKeys).
func founding(s p2p.Settings, n p2p.Network, ca []byte, nk ed25519.PrivateKey, g *authority.Group, mine ...[]byte) (*authority.Guardian, *os.Root, error) {
	f, err := p2p.LoadLogV2(s.GenesisPath(n), n.ID, ca)
	if err != nil || f.Len() == 0 {
		return nil, nil, err
	}
	if err := foundingKeys(s, n, f, false, mine...); err != nil {
		return nil, nil, err
	}
	g.Genesis(f)
	keys, _ := f.Snapshot().Guardians()
	for k := keys; len(k) >= ed25519.PublicKeySize; k = k[ed25519.PublicKeySize:] {
		if bytes.Equal(k[:ed25519.PublicKeySize], nk[ed25519.SeedSize:]) {
			return openGuardian(s, n, nk)
		}
	}
	return nil, nil, nil
}

// openGuardian is n's guardian with the node key nk, its locks in AuthorityDir/guardian,
// and that directory's root, which the caller closes.
func openGuardian(s p2p.Settings, n p2p.Network, nk ed25519.PrivateKey) (*authority.Guardian, *os.Root, error) {
	dir := filepath.Join(s.AuthorityDir(n), "guardian")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	return authority.NewGuardian(root, n.ID, nk), root, nil
}

// authorityVoters is the peers n's authority group is bootstrapped with: authority.voters,
// else self alone.
func authorityVoters(n p2p.Network, self peer.ID) ([]peer.ID, error) {
	if len(n.Authority.Voters) == 0 {
		return []peer.ID{self}, nil
	}
	boot := make([]peer.ID, 0, len(n.Authority.Voters))
	for _, v := range n.Authority.Voters {
		id, err := peer.Decode(v)
		if err != nil {
			return nil, err
		}
		boot = append(boot, id)
	}
	return boot, nil
}

// groupKeys is the raw Ed25519 keys of ids, 32 bytes each, as a certificate holds them.
func groupKeys(ids []peer.ID) ([]byte, error) {
	keys := make([]byte, 0, len(ids)*ed25519.PublicKeySize)
	for _, id := range ids {
		k, ok := p2p.IDKey(id)
		if !ok {
			return nil, fmt.Errorf("p2p: voter %s is not an ed25519 peer", id)
		}
		keys = append(keys, k...)
	}
	return keys, nil
}

// providers are the secrets and client ids of the sign-in providers cfg names.
func providers(cfg Settings) (secrets map[string]forge.Secret, ids map[string]string, err error) {
	secrets, ids = map[string]forge.Secret{}, map[string]string{}
	for name, p := range map[string]identity.SSOProvider{provider.NameGoogle: cfg.Identity.SSO.Google, provider.NameGitHub: cfg.Identity.SSO.GitHub} {
		sec, err := p.Secret(name)
		if err != nil {
			return nil, nil, err
		}
		if sec != "" {
			secrets[name] = sec
		}
		ids[name] = p.ClientIDFor(name)
	}
	return secrets, ids, nil
}

// providersSet says whether wireSignIn would mount a provider's sign-in for cfg.
func providersSet(cfg Settings) bool {
	secrets, ids, err := providers(cfg)
	return err == nil && (len(secrets) > 0 || ids[provider.NameGitHub] != "")
}

// wireSignIn turns the provider sign-in of RFC 0059 on for member m: the client secrets are read
// from the files identity.sso.<provider>.client_secret_file name, or the build's own (never logged), the sealing
// key derives from the node key's seed, the gateway's port makes the browser's return address,
// and a paired phone's relayed answer reaches the same completion as the loopback route. It
// answers the surface the gateway mounts at /signin/. A provider with no secret is off (GitHub with a client id signs in by a code and needs none), and with none on it mounts nothing and answers a nil surface.
func wireSignIn(cfg Settings, m *member, ph *p2p.PhoneLink) (protocol.Surface, error) {
	secrets, ids, err := providers(cfg)
	if err != nil {
		return nil, err
	}
	// GitHub signs in by a code and needs no secret: a client id alone turns it on.
	if len(secrets) == 0 && ids[provider.NameGitHub] == "" { // sign-in off: nothing mounted, and a listen value main accepts is not parsed
		return nil, nil
	}
	_, port, err := net.SplitHostPort(cfg.Protocol.Listen)
	if err != nil {
		return nil, fmt.Errorf("protocol.listen: %w", err)
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return nil, fmt.Errorf("protocol.listen: %w", err)
	}
	m.svc.SignIn = &identity.SignInConfig{Secrets: secrets, ClientIDs: ids, Device: cfg.Identity.SSO.GitHub.Device, Seed: m.key.Seed(), Port: n, Founding: foundingProviders(cfg)}
	if ph != nil {
		ph.WithSignIn(m.network, m.svc.PhoneSignIn)
	}
	if m.founder && len(m.svc.SignIn.Founding) > 0 { // the first rules of a network founded here, written once (RFC 0059)
		ctx, cancel := context.WithCancel(context.Background())
		prev := m.close
		m.close = func() { cancel(); prev() }
		safego.Go("identity founding rules", func() { m.svc.FoundSignIn(ctx) })
	}
	return m.svc.SignInSurface(), nil
}

// identityOffReason answers an identity call on a gateway that started without an identity service:
// restart_required when the saved settings now hold an authority member (a network founded or joined
// since this gateway started), identity_off otherwise.
func identityOffReason(ctx context.Context) func(context.Context) (string, string) {
	return func(context.Context) (string, string) {
		if cfg, ok, err := reloadSettings(ctx); err == nil && ok {
			for _, n := range cfg.P2P.Networks {
				if n.Authority.Member {
					return protocol.ReasonRestartRequired, "network " + n.ID + " was founded on this node since the gateway started: restart the gateway, and sign-in is on"
				}
			}
		}
		return protocol.ReasonIdentityOff, "identity is off on this node: found a network on it (ahto p2p ca init, or CreateNetwork with takes_invites) and restart the gateway"
	}
}

// foundingProviders is the providers a network founded on this node turns on in its first rules:
// each one with a public client id (identity.sso.<provider>.client_id, else the build's own), Google first.
func foundingProviders(cfg Settings) []*identityv1.ProviderConfig {
	var out []*identityv1.ProviderConfig
	if id := cfg.Identity.SSO.Google.ClientIDFor(provider.NameGoogle); id != "" {
		out = append(out, &identityv1.ProviderConfig{Provider: identityv1.Provider_PROVIDER_GOOGLE, ClientId: id})
	}
	if id := cfg.Identity.SSO.GitHub.ClientIDFor(provider.NameGitHub); id != "" {
		out = append(out, &identityv1.ProviderConfig{Provider: identityv1.Provider_PROVIDER_GITHUB, ClientId: id})
	}
	return out
}

// wireRemoval connects a removal's receipt to the node (RFC 0059): the device cut, the peers
// that confirm, and the ack this node sends to the authority's leader when it is not the
// leader itself. The peers a receipt waits for are the authority voters, since each runs an
// identity service that acks; the leader takes the others' acks over the removal stream.
func wireRemoval(svc *identity.Service, nd *p2p.Node, g *authority.Group, voters []peer.ID) {
	svc.CutDevices = nd.Enforce
	svc.Peers = func() (connected, offline []string) {
		up := map[peer.ID]bool{}
		for _, p := range nd.Peers() {
			up[p.ID] = true
		}
		for _, v := range voters {
			switch {
			case v == nd.ID():
			case up[v]:
				connected = append(connected, v.String())
			default:
				offline = append(offline, v.String())
			}
		}
		return connected, offline
	}
	svc.SendAck = func(a p2p.RemovalAck) {
		_, lead := g.LeaderWithID()
		to, err := peer.Decode(string(lead))
		if err != nil || to == nd.ID() {
			return // no leader known, or this node is the one that keeps the receipt
		}
		go func() { _ = nd.SendRemovalAck(context.Background(), to, a) }()
	}
	nd.OnRemovalAck(svc.Acked)
}

// identityCA is the CA key the settings give network n, in the form the identity log holds a key
// (p2p.TagEd25519), nil when they give none.
func identityCA(n p2p.Network) ([]byte, error) {
	if n.CA == "" {
		return nil, nil
	}
	pub, err := p2p.ParseCA(n.CA)
	if err != nil {
		return nil, err
	}
	return p2p.TagEd25519(pub), nil
}
