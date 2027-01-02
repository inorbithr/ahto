package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	ma "github.com/multiformats/go-multiaddr"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/testwait"
)

func p2pEnv(t testing.TB) {
	t.Helper()
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT", "LAKE_DIR"} {
		t.Setenv(EnvPrefix+k, "")
	}
	oldLog, oldCtx := log.Logger, zerolog.DefaultContextLogger
	t.Cleanup(func() { log.Logger, zerolog.DefaultContextLogger = oldLog, oldCtx })
}

func writeConfig(t testing.TB, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// `ahto p2p init` makes the key once and prints the peer ID; `ahto p2p id` prints the
// same ID, and asks for init while there is no key. A network not in the config yet
// can be named.
func TestP2PKeyCommands(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ahto.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n  networks:\n    - id: acme\n", filepath.Join(dir, "keys")))
	ahto := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		cmd := New("test")
		cmd.Writer, cmd.ErrWriter = &out, &errOut
		err := cmd.Run(t.Context(), append([]string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p"}, args...))
		return out.String(), err
	}
	if _, err := ahto("id"); err == nil || !strings.Contains(err.Error(), "ahto p2p init") {
		t.Errorf("id with no key: %v", err)
	}
	out, err := ahto("init")
	if err != nil || !strings.Contains(out, "peer id: 12D3KooW") || !strings.Contains(out, "network: acme") {
		t.Fatalf("init: %q %v", out, err)
	}
	id, err := ahto("id")
	if err != nil || !strings.Contains(out, "peer id: "+strings.TrimSpace(id)) {
		t.Errorf("id %q does not match init %q: %v", id, out, err)
	}
	if again, err := ahto("init"); err != nil || again != out {
		t.Errorf("a second init changed the key: %q %v", again, err)
	}
	if out, err := ahto("init", "--network", "beta"); err != nil || !strings.Contains(out, "network: beta") {
		t.Errorf("init of a network not in the config: %q %v", out, err)
	}
	if _, err := ahto("init", "--network", "Not Valid"); err == nil {
		t.Error("init took a bad network id")
	}
	if _, err := os.Stat(filepath.Join(dir, "keys", "beta.key")); err != nil {
		t.Error(err)
	}
}

// `ahto serve` with p2p on and two networks (RFC 0034): each network is its own node with
// its own peer ID and listen address, and lets in only its own peers. After the config
// disables c in beta and the process gets SIGHUP, c is cut off and b stays in acme: the
// reload reaches every network, each with its own list.
func TestP2PServeReloadsPeers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the reload is a SIGHUP to this process, which Windows cannot send")
	}
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	_, aID, err := p2p.LoadKey(filepath.Join(keys, "acme.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	_, betaID, err := p2p.LoadKey(filepath.Join(keys, "beta.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	if aID == betaID {
		t.Fatal("the node has one peer ID in both networks")
	}
	// b is a client in acme, c a client in beta, each with its own key.
	client := func(name, network string) (p2p.Settings, fmt.Stringer) {
		s := p2p.Settings{Enabled: true, Mode: p2p.ModeClient, Dir: filepath.Join(dir, name)}
		s.NAT = p2p.NAT{PortMap: new(false), AutoNAT: new(false), HolePunching: new(false)}
		_, id, err := p2p.LoadKey(filepath.Join(s.Dir, network+".key"), true)
		if err != nil {
			t.Fatal(err)
		}
		return s, id
	}
	bs, bID := client("b", "acme")
	cs, cID := client("c", "beta")

	cfgPath := filepath.Join(dir, "ahto.yaml")
	// acme gets one share until the reload, which takes it away with c.
	share := func(on bool) string {
		if on {
			return "{repo: github.com/acme/*, access: read}"
		}
		return ""
	}
	config := func(enabled bool) string {
		return fmt.Sprintf(`p2p:
  enabled: true
  dir: %s
  nat: {port_map: false, autonat: false, hole_punching: false}
  networks:
    - id: acme
      listen: [/ip4/127.0.0.1/tcp/0]
      peers:
        - {id: %s, name: laptop-1}
      share: [%s]
    - id: beta
      listen: [/ip4/127.0.0.1/tcp/0]
      peers:
        - {id: %s, name: laptop-2, enabled: %t}
`, keys, bID, share(enabled), cID, enabled)
	}
	writeConfig(t, cfgPath, config(true))

	connected := func(nd *p2p.Node, id fmt.Stringer) bool {
		for _, p := range nd.Peers() {
			if p.ID.String() == id.String() {
				return true
			}
		}
		return false
	}
	// dial starts a client node of network toward the given port and peer ID.
	dial := func(ctx context.Context, s p2p.Settings, network string, port int, id fmt.Stringer) (*p2p.Node, error) {
		s.Networks = []p2p.Network{{ID: network, Bootstrap: []string{fmt.Sprintf("/ip4/127.0.0.1/tcp/%d/p2p/%s", port, id)}}}
		s.SetDefaults()
		nd, err := p2p.New(s, s.Networks[0])
		if err != nil {
			return nil, err
		}
		return nd, nd.Start(ctx)
	}

	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			_, svc, stop, err := serveP2P(ctx)
			if err != nil {
				return err
			}
			defer stop()
			// The p2p service on the gateway, read by a loopback caller with identity off.
			g, _, closeAll, err := gateway(ctx, cmd, nil, svc)
			if err != nil {
				return err
			}
			defer closeAll()
			get := func(path string, out proto.Message) int {
				req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1"+path, nil)
				req.RemoteAddr = "127.0.0.1:1234"
				rec := httptest.NewRecorder()
				g.Router().ServeHTTP(rec, req)
				if out != nil && rec.Code == http.StatusOK {
					if err := protojson.Unmarshal(rec.Body.Bytes(), out); err != nil {
						t.Fatalf("%s: %v: %s", path, err, rec.Body)
					}
				}
				return rec.Code
			}
			networks := func() map[string]*p2pv1.Network {
				var res p2pv1.ListNetworksResponse
				if code := get("/v1/p2p/networks", &res); code != http.StatusOK {
					t.Fatalf("list networks: %d", code)
				}
				out := make(map[string]*p2pv1.Network, len(res.GetNetworks()))
				for _, n := range res.GetNetworks() {
					out[n.GetId()] = n
				}
				return out
			}

			// The networks listen on port 0; the ports are what the nodes bound, read back
			// from the service so no other node can take one between a pick and the bind.
			boundPort := func(network string) int {
				var self p2pv1.GetSelfResponse
				if code := get("/v1/p2p/networks/"+network+"/self", &self); code != http.StatusOK {
					t.Fatalf("%s self: %d", network, code)
				}
				for _, l := range self.GetListen() {
					if m, err := ma.NewMultiaddr(l); err == nil {
						if v, err := m.ValueForProtocol(ma.P_TCP); err == nil {
							port, _ := strconv.Atoi(v)
							return port
						}
					}
				}
				t.Fatalf("%s bound no tcp address: %v", network, self.GetListen())
				return 0
			}
			acmePort, betaPort := boundPort("acme"), boundPort("beta")

			// Each peer gets into its own network.
			b, err := dial(ctx, bs, "acme", acmePort, aID)
			if b != nil {
				defer func() { _ = b.Close() }()
			}
			if err != nil {
				return fmt.Errorf("b did not get into acme: %w", err)
			}
			c, err := dial(ctx, cs, "beta", betaPort, betaID)
			if c != nil {
				defer func() { _ = c.Close() }()
			}
			if err != nil {
				return fmt.Errorf("c did not get into beta: %w", err)
			}
			// ListNetworks shows both networks, each with its own peer ID, and acme's share.
			ns := networks()
			acme, beta := ns["acme"], ns["beta"]
			if len(ns) != 2 || acme == nil || beta == nil {
				return fmt.Errorf("list networks: %v", ns)
			}
			if acme.GetPeerId() != aID.String() || beta.GetPeerId() != betaID.String() {
				return fmt.Errorf("peer IDs: acme %s beta %s", acme.GetPeerId(), beta.GetPeerId())
			}
			if acme.GetRestartRequired() || beta.GetRestartRequired() {
				return fmt.Errorf("a running network asks for a restart: acme %v beta %v", acme.GetRestartRequired(), beta.GetRestartRequired())
			}
			// A network the settings hold and no node runs is listed with restart_required,
			// its peer ID from its key file and counts of 0 (RFC 0051 section 7).
			_, gammaID, err := p2p.LoadKey(filepath.Join(keys, "gamma.key"), true)
			if err != nil {
				return err
			}
			writeConfig(t, cfgPath, config(true)+"    - {id: gamma, listen: [/ip4/127.0.0.1/tcp/0]}\n")
			ns = networks()
			gamma := ns["gamma"]
			if len(ns) != 3 || gamma == nil || !gamma.GetRestartRequired() || gamma.GetPeerId() != gammaID.String() ||
				gamma.GetMembers() != 0 || gamma.GetConnected() != 0 || ns["acme"].GetRestartRequired() || ns["beta"].GetRestartRequired() {
				return fmt.Errorf("list networks with a saved one that is not running: %v", ns)
			}
			writeConfig(t, cfgPath, config(true))
			if sh := acme.GetShares(); len(sh) != 1 || sh[0].GetRepo() != "github.com/acme/*" || sh[0].GetAccess() != "read" {
				return fmt.Errorf("acme shares: %v", sh)
			}
			if len(beta.GetShares()) != 0 {
				return fmt.Errorf("beta shares what it was not given: %v", beta.GetShares())
			}
			// ListPeers shows b in acme, dialed in, under its name from the peer list.
			var peers p2pv1.ListPeersResponse
			if code := get("/v1/p2p/networks/acme/peers", &peers); code != http.StatusOK {
				return fmt.Errorf("list peers: %d", code)
			}
			if p := peers.GetPeers(); len(p) != 1 || p[0].GetPeerId() != bID.String() || p[0].GetDirection() != "inbound" || p[0].GetName() != "laptop-1" {
				return fmt.Errorf("acme peers: %v", p)
			}
			var self p2pv1.GetSelfResponse
			if code := get("/v1/p2p/networks/beta/self", &self); code != http.StatusOK || self.GetPeerId() != betaID.String() || len(self.GetListen()) == 0 {
				return fmt.Errorf("beta self: %d %v", code, &self)
			}
			if code := get("/v1/p2p/networks/nope/self", nil); code != http.StatusNotFound {
				return fmt.Errorf("a network this node is not in: %d, want 404", code)
			}
			// And not into the other: b's acme key is not on beta's list, c's not on acme's.
			for _, x := range []struct {
				name    string
				s       p2p.Settings
				network string
				port    int
				id      fmt.Stringer
			}{{"b into beta", bs, "beta", betaPort, betaID}, {"c into acme", cs, "acme", acmePort, aID}} {
				x.s.Dir = filepath.Join(dir, "cross-"+x.network)
				if _, _, err := p2p.LoadKey(filepath.Join(x.s.Dir, x.network+".key"), true); err != nil {
					return err
				}
				nd, err := dial(ctx, x.s, x.network, x.port, x.id)
				if nd != nil {
					_ = nd.Close()
				}
				if err == nil {
					return fmt.Errorf("%s: a stranger got in", x.name)
				}
			}

			writeConfig(t, cfgPath, config(false))
			if err := sendReload(); err != nil {
				return err
			}
			testwait.Eventually(t, "c still connected after the reload", func() bool { return !connected(c, betaID) })
			again, err := dial(ctx, cs, "beta", betaPort, betaID)
			if again != nil {
				_ = again.Close()
			}
			if err == nil {
				return fmt.Errorf("c got back in after it was disabled")
			}
			if !connected(b, aID) {
				return fmt.Errorf("the reload of beta cut b off acme")
			}
			// The same SIGHUP took acme's share away.
			if sh := networks()["acme"].GetShares(); len(sh) != 0 {
				return fmt.Errorf("acme still shares %v after the reload", sh)
			}
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error", "--lake", filepath.Join(dir, "lake")}); err != nil {
		t.Fatal(err)
	}
}

// fakeP2P is a P2PService over two networks, one with a peer and a share.
type fakeP2P struct {
	p2pv1.UnimplementedP2PServiceServer
	nets  []*p2pv1.Network
	selfs atomic.Int32 // GetSelf calls
}

func (f *fakeP2P) ListNetworks(context.Context, *p2pv1.ListNetworksRequest) (*p2pv1.ListNetworksResponse, error) {
	return &p2pv1.ListNetworksResponse{Networks: f.nets}, nil
}

func (f *fakeP2P) GetSelf(_ context.Context, r *p2pv1.GetSelfRequest) (*p2pv1.GetSelfResponse, error) {
	f.selfs.Add(1)
	if r.GetNetwork() == "noself" {
		return nil, status.Error(codes.Internal, "self store down")
	}
	if r.GetNetwork() == "priv" {
		return &p2pv1.GetSelfResponse{Network: "priv", Addrs: []string{"/ip4/10.0.0.5/tcp/4100"}, PrivateOnly: true}, nil
	}
	switch r.GetNetwork() {
	case "norelay":
		return &p2pv1.GetSelfResponse{Network: "norelay", RelayClient: true}, nil
	case "relayed":
		return &p2pv1.GetSelfResponse{Network: "relayed", RelayClient: true, RelayAddresses: []string{"/ip4/203.0.113.7/tcp/4100/p2p/12D3KooWrelay/p2p-circuit"}}, nil
	}
	return &p2pv1.GetSelfResponse{Network: r.GetNetwork()}, nil
}

func (f *fakeP2P) ListMembers(_ context.Context, r *p2pv1.ListMembersRequest) (*p2pv1.ListMembersResponse, error) {
	if r.GetNetwork() != "priv" {
		return &p2pv1.ListMembersResponse{}, nil
	}
	return &p2pv1.ListMembersResponse{Members: []*p2pv1.Member{
		{PeerId: "12D3KooWpod", Name: "pod", Live: true, NoDialableAddress: true},
		{PeerId: "12D3KooWok", Name: "ok", Live: true},
	}}, nil
}

func (f *fakeP2P) ListPeers(_ context.Context, r *p2pv1.ListPeersRequest) (*p2pv1.ListPeersResponse, error) {
	if r.GetNetwork() == "broken" {
		return nil, status.Error(codes.Internal, "peer store down")
	}
	if r.GetNetwork() != "acme" && r.GetNetwork() != "noself" {
		return &p2pv1.ListPeersResponse{}, nil
	}
	return &p2pv1.ListPeersResponse{Peers: []*p2pv1.Peer{{PeerId: "12D3KooWlaptop", Name: "laptop-1", Direction: "inbound", LatencyMs: 12, Addrs: []string{"/ip4/127.0.0.1/tcp/4001"}}}}, nil
}

// fakeAuthority answers GetAuthorityStatus with one lease state.
type fakeAuthority struct {
	identityv1.UnimplementedIdentityServiceServer
	state identityv1.GetAuthorityStatusResponse_LeaseState
}

func (f *fakeAuthority) GetAuthorityStatus(context.Context, *identityv1.GetAuthorityStatusRequest) (*identityv1.GetAuthorityStatusResponse, error) {
	return &identityv1.GetAuthorityStatusResponse{LeaseState: f.state}, nil
}

// `ahto p2p status` says NOT_VOTER, and what to do, for a node outside authority.voters,
// and says nothing about the authority for a node that is a voter.
func TestP2PStatusNotVoter(t *testing.T) {
	run := func(state identityv1.GetAuthorityStatusResponse_LeaseState) string {
		lis, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		s := grpc.NewServer()
		p2pv1.RegisterP2PServiceServer(s, &fakeP2P{nets: []*p2pv1.Network{{Id: "acme", PeerId: "12D3KooWacme"}}})
		identityv1.RegisterIdentityServiceServer(s, &fakeAuthority{state: state})
		go func() { _ = s.Serve(lis) }()
		t.Cleanup(s.Stop)
		out, err := runCLI(t, "", "p2p", "status", "--gateway", lis.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := run(identityv1.GetAuthorityStatusResponse_LEASE_STATE_NOT_VOTER); !strings.Contains(out, "NOT_VOTER") || !strings.Contains(out, "authority.voters") {
		t.Errorf("a non-voter's status lacks NOT_VOTER and authority.voters:\n%s", out)
	}
	if out := run(identityv1.GetAuthorityStatusResponse_LEASE_STATE_OK); strings.Contains(out, "authority:") {
		t.Errorf("a voter's status mentions the authority:\n%s", out)
	}
}

// `ahto p2p status` lists each network with this node's peer ID in it, its shares and
// the peers connected, from the gateway's P2PService; with no network it says p2p is off.
func TestP2PStatus(t *testing.T) {
	serve := func(f *fakeP2P) string {
		lis, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		s := grpc.NewServer()
		p2pv1.RegisterP2PServiceServer(s, f)
		go func() { _ = s.Serve(lis) }()
		t.Cleanup(s.Stop)
		return lis.Addr().String()
	}
	good := &fakeP2P{nets: []*p2pv1.Network{
		{Id: "acme", PeerId: "12D3KooWacme", Mode: "server", Reachability: "public", Admission: "list", Connected: 1,
			Shares: []*p2pv1.Share{{Repo: "github.com/acme/*", Access: "read"}}},
		{Id: "beta", PeerId: "12D3KooWbeta", Mode: "client", Reachability: "unknown", Admission: "list"},
	}}
	addr := serve(good)
	out, err := runCLI(t, "", "p2p", "status", "--gateway", addr)
	if err != nil {
		t.Fatal(err)
	}
	// It says when this node advertises only private addresses and which members have no
	// dialable address, instead of leaving the tables to look healthy.
	privOut, err := runCLI(t, "", "p2p", "status", "--gateway", serve(&fakeP2P{nets: []*p2pv1.Network{{Id: "priv", PeerId: "12D3KooWme"}}}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"advertises only private addresses (/ip4/10.0.0.5/tcp/4100)", "set announce", "member pod (12D3KooWpod) has no dialable address"} {
		if !strings.Contains(privOut, want) {
			t.Errorf("status lacks %q:\n%s", want, privOut)
		}
	}
	// A relay client says where a relay holds a reservation for it, or that none does; a node that is
	// not a relay client says nothing about relays.
	relayOut, err := runCLI(t, "", "p2p", "status", "--gateway", serve(&fakeP2P{nets: []*p2pv1.Network{{Id: "norelay"}, {Id: "relayed"}, {Id: "plain"}}}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"norelay: no relay reservation", "relayed: relay addresses: /ip4/203.0.113.7/tcp/4100/p2p/12D3KooWrelay/p2p-circuit"} {
		if !strings.Contains(relayOut, want) {
			t.Errorf("status lacks %q:\n%s", want, relayOut)
		}
	}
	if strings.Contains(relayOut, "plain: ") {
		t.Errorf("status says something about relays for a node that is no relay client:\n%s", relayOut)
	}
	if strings.Contains(privOut, "member ok") {
		t.Errorf("status flags a member with an address:\n%s", privOut)
	}
	if n := good.selfs.Load(); n != int32(len(good.nets)) {
		t.Errorf("text output called GetSelf %d times, want once per network for the address notes", n)
	}
	for _, want := range []string{"acme", "12D3KooWacme", "beta", "12D3KooWbeta", "github.com/acme/* (read)", "laptop-1", "inbound", "12 ms"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	js, err := runCLI(t, "", "p2p", "status", "--gateway", addr, "-o", "json", "--network", "acme")
	if err != nil || !strings.Contains(js, `"peer_id": "12D3KooWlaptop"`) || strings.Contains(js, "beta") {
		t.Errorf("json for acme: %q %v", js, err)
	}
	afterJSON := good.selfs.Load()
	if afterJSON == 0 {
		t.Error("json output did not call GetSelf")
	}
	if _, err := runCLI(t, "", "p2p", "status", "--gateway", addr, "--network", "nope"); err == nil {
		t.Error("a network this node does not run was accepted")
	}
	csv, err := runCLI(t, "", "p2p", "status", "--gateway", addr, "-o", "csv")
	if err != nil || !strings.HasPrefix(csv, "NETWORK,PEER ID,") || !strings.Contains(csv, "beta,12D3KooWbeta") {
		t.Errorf("csv: %q %v", csv, err)
	}
	if n := good.selfs.Load(); n != afterJSON {
		t.Errorf("csv output called GetSelf %d times", n-afterJSON)
	}
	jl, err := runCLI(t, "", "p2p", "status", "--gateway", addr, "-o", "jsonl")
	if err != nil || len(strings.Split(strings.TrimSpace(jl), "\n")) != 2 || !strings.Contains(jl, `"peer_id":"12D3KooWlaptop"`) {
		t.Errorf("jsonl: %q %v", jl, err)
	}
	if good.selfs.Load() == afterJSON {
		t.Error("jsonl output did not call GetSelf")
	}
	// One network that cannot be read does not wipe the others: it shows its error and the
	// command fails.
	bad := serve(&fakeP2P{nets: []*p2pv1.Network{{Id: "acme", PeerId: "12D3KooWacme"}, {Id: "broken", PeerId: "12D3KooWbroken"}}})
	for _, format := range []string{"text", "csv", "json", "jsonl"} {
		out, err := runCLI(t, "", "p2p", "status", "--gateway", bad, "-o", format)
		t.Logf("%s:\n%s", format, out)
		if err == nil || !strings.Contains(err.Error(), "broken") {
			t.Errorf("%s: a failing network did not fail the command: %v", format, err)
		}
		if !strings.Contains(out, "12D3KooWacme") || !strings.Contains(out, "peer store down") {
			t.Errorf("%s: want acme and the error of broken:\n%s", format, out)
		}
	}
	// GetSelf failing after ListPeers worked: the network shows its error and no peers.
	ns := serve(&fakeP2P{nets: []*p2pv1.Network{{Id: "noself", PeerId: "12D3KooWnoself"}}})
	nsOut, err := runCLI(t, "", "p2p", "status", "--gateway", ns, "-o", "json")
	if err == nil || !strings.Contains(nsOut, "self store down") || strings.Contains(nsOut, "12D3KooWlaptop") {
		t.Errorf("GetSelf failure: %q %v", nsOut, err)
	}
	// A gateway that leaves P2PService out (allow_remote with no sign-in) is named as the
	// reason, not "no method".
	lis, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	empty := grpc.NewServer()
	go func() { _ = empty.Serve(lis) }()
	t.Cleanup(empty.Stop)
	_, nsErr := runCLI(t, "", "p2p", "status", "--gateway", lis.Addr().String())
	if nsErr == nil || !strings.Contains(nsErr.Error(), "probably") || !strings.Contains(nsErr.Error(), "protocol.allow_remote") {
		t.Errorf("a gateway without P2PService: want the likely allow_remote reason, got %v", nsErr)
	}
	// The CLI prints the gateway's own text after the hint ...
	if !strings.Contains(nsErr.Error(), "unknown service") {
		t.Errorf("the gateway's own text must stay visible, got %v", nsErr)
	}
	// ... and the call keeps the original status, so callers can still test it.
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_, callErr := listP2PNetworks(t.Context(), p2pv1.NewP2PServiceClient(conn))
	if st, ok := status.FromError(callErr); !errors.Is(callErr, errP2PNotServed) || !ok || st.Code() != codes.Unimplemented {
		t.Errorf("the original status must survive the hint, got %v", callErr)
	}
	off, err := runCLI(t, "", "p2p", "status", "--gateway", serve(&fakeP2P{}))
	if err != nil || !strings.Contains(off, "p2p is off") {
		t.Errorf("p2p off: %q %v", off, err)
	}
}

// With protocol.allow_remote the main port leaves P2PService out, so `ahto p2p status`
// with no --gateway asks the admin listener first (atlas/rfc/0014, note of 2026-12-05);
// with nothing there it asks the main port.
func TestP2PStatusUsesAdminListener(t *testing.T) {
	listen := func() (net.Listener, string) {
		lis, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return lis, lis.Addr().String()
	}
	adminLis, admin := listen()
	s := grpc.NewServer()
	p2pv1.RegisterP2PServiceServer(s, &fakeP2P{nets: []*p2pv1.Network{{Id: "acme", PeerId: "12D3KooWacme"}}})
	go func() { _ = s.Serve(adminLis) }()
	t.Cleanup(s.Stop)
	// The main port serves no P2PService, as with allow_remote and no sign-in.
	mainLis, mainAddr := listen()
	empty := grpc.NewServer()
	go func() { _ = empty.Serve(mainLis) }()
	t.Cleanup(empty.Stop)
	cfg := "protocol:\n  allow_remote: true\n  listen: " + mainAddr + "\n  admin_listen: " + admin + "\n"
	out, err := runCLI(t, cfg, "p2p", "status")
	if err != nil || !strings.Contains(out, "12D3KooWacme") {
		t.Fatalf("status through the admin listener: %q %v", out, err)
	}
	// The admin listener is not used without allow_remote, nor when it is off.
	for _, body := range []string{
		"protocol:\n  listen: " + mainAddr + "\n  admin_listen: " + admin + "\n",
		"protocol:\n  allow_remote: true\n  listen: " + mainAddr + "\n  admin_listen: off\n",
	} {
		if _, err := runCLI(t, body, "p2p", "status"); err == nil || !strings.Contains(err.Error(), "probably") {
			t.Errorf("config %q used the admin listener: %v", body, err)
		}
	}
}

// BenchmarkListNetworksSaved is ListNetworks with Ops.Saved wired as `ahto serve` wires it: each
// call goes through the real config reload (settings file on disk, layers merged) and reads
// the key file of each stopped network. No node runs, so every saved network is a stopped one.
func BenchmarkListNetworksSaved(b *testing.B) {
	for _, n := range []int{0, 1, 4} {
		b.Run(fmt.Sprintf("stopped=%d", n), func(b *testing.B) {
			p2pEnv(b)
			dir := b.TempDir()
			keys := filepath.Join(dir, "keys")
			var nets strings.Builder
			for i := range n {
				id := fmt.Sprintf("net%d", i)
				if _, _, err := p2p.LoadKey(filepath.Join(keys, id+".key"), true); err != nil {
					b.Fatal(err)
				}
				fmt.Fprintf(&nets, "    - {id: %s, listen: [/ip4/127.0.0.1/tcp/%d]}\n", id, 4100+i)
			}
			cfg := fmt.Sprintf("p2p:\n  enabled: %t\n  dir: %s\n  nat: {port_map: false, autonat: false, hole_punching: false}\n", n > 0, keys)
			if n > 0 {
				cfg += "  networks:\n" + nets.String()
			}
			cfgPath := filepath.Join(dir, "ahto.yaml")
			writeConfig(b, cfgPath, cfg)
			o := Options{EnvPrefix: EnvPrefix}
			cmd := &ucli.Command{
				Name: "ahto", Flags: Flags(o), Before: Before[Settings](o),
				Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
				Action: func(ctx context.Context, _ *ucli.Command) error {
					srv := p2p.NewServer(nil, nil).WithOps(p2pOps(ctx, nil))
					req := &p2pv1.ListNetworksRequest{}
					res, err := srv.ListNetworks(ctx, req)
					if err != nil || len(res.GetNetworks()) != n {
						b.Fatalf("%d networks, want %d: %v", len(res.GetNetworks()), n, err)
					}
					b.ReportAllocs()
					b.ResetTimer()
					for b.Loop() {
						if _, err := srv.ListNetworks(ctx, req); err != nil {
							b.Fatal(err)
						}
					}
					return nil
				},
			}
			if err := cmd.Run(b.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error"}); err != nil {
				b.Fatal(err)
			}
		})
	}
}
