package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	manet "github.com/multiformats/go-multiaddr/net"
	ucli "github.com/urfave/cli/v3"
	"go.yaml.in/yaml/v4"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	settingsv1 "github.com/inorbithr/ahto/sdk/go/ahto/settings/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/settings"
)

// onOffGateway runs fn with the P2P and settings services of one `ahto serve` over a config
// file that says nothing about networks and a saved file holding saved (network acme).
func onOffGateway(t *testing.T, saved string, fn func(ctx context.Context, svc *p2p.Server, set *settings.Server, savedPath, keys string)) {
	t.Helper()
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	cfgPath, savedPath := filepath.Join(dir, "ahto.yaml"), filepath.Join(dir, "saved.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", savedPath)
	writeConfig(t, cfgPath, "p2p:\n  dir: "+keys+"\n  nat: {port_map: false, autonat: false, hole_punching: false}\n")
	if saved != "" {
		writeConfig(t, savedPath, saved)
		if _, _, err := p2p.LoadKey(filepath.Join(keys, "acme.key"), true); err != nil {
			t.Fatal(err)
		}
	}
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			who, svc, stop, err := serveP2P(ctx)
			if err != nil {
				return err
			}
			defer stop()
			cfg, _ := config.FromContext[Settings](ctx)
			cfg.Protocol.WriteToken = "test" // the gateway checks it before the service is called
			set, err := settingsService(ctx, cmd, cfg, agent.NewRegistry(cfg.Agents, agent.Options{}), who, svc)
			if err != nil {
				return err
			}
			fn(ctx, svc.WithOps(p2pOps(ctx, nil)), set, savedPath, keys)
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error", "--lake", filepath.Join(dir, "lake")}); err != nil {
		t.Fatal(err)
	}
}

// The first network of a gateway that never had networking runs when CreateNetwork answers:
// it listens, takes an invite, and off, on and leave work on it like on any other. Before it,
// the gateway holds no port and no file for networking.
func TestTheFirstNetworkStartsWithoutARestart(t *testing.T) {
	onOffGateway(t, "", func(ctx context.Context, svc *p2p.Server, set *settings.Server, _, keys string) {
		if svc.On() || len(svc.Nodes()) != 0 {
			t.Fatal("networking is on")
		}
		if _, err := os.Lstat(keys); !os.IsNotExist(err) {
			t.Fatalf("p2p.dir exists with networking off: %v", err)
		}
		made, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "home", Listen: []string{"/ip4/127.0.0.1/tcp/0"}, TakesInvites: true})
		if err != nil || made.GetRestartRequired() {
			t.Fatalf("create: %v %v", made, err)
		}
		nd := nodeOf(svc, "home")
		if nd == nil || !svc.On() || !open(ctx, tcpOf(t, nd)) || nd.Self().ID.String() != made.GetPeerId() {
			t.Fatal("the first network does not run")
		}
		if _, err := svc.CreateInvite(ctx, &p2pv1.CreateInviteRequest{Network: "home", Bootstrap: []string{"/ip4/192.0.2.1/tcp/4001/p2p/" + made.GetPeerId()}}); err != nil {
			t.Fatalf("invite: %v", err)
		}
		if res := update(t, ctx, set, "p2p.enabled", "false"); len(res.GetRestart()) != 0 || len(svc.Nodes()) != 0 {
			t.Fatalf("off: %v", res.GetRestart())
		}
		if res := update(t, ctx, set, "p2p.enabled", "true"); len(res.GetRestart()) != 0 || nodeOf(svc, "home") == nil {
			t.Fatalf("on: %v", res.GetRestart())
		}
	})
}

const oneSaved = "p2p:\n  enabled: true\n  networks:\n    - {id: acme, listen: [/ip4/127.0.0.1/tcp/0]}\n"

// tcpOf is the TCP address the network's node listens on.
func tcpOf(t *testing.T, nd *p2p.Node) string {
	t.Helper()
	for _, a := range nd.Self().Listen {
		if na, err := manet.ToNetAddr(a); err == nil && na.Network() == "tcp" {
			return na.String()
		}
	}
	t.Fatalf("no tcp address: %v", nd.Self().Listen)
	return ""
}

func open(ctx context.Context, addr string) bool {
	c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func update(t *testing.T, ctx context.Context, set *settings.Server, kv ...string) *settingsv1.UpdateSettingsResponse {
	t.Helper()
	req := &settingsv1.UpdateSettingsRequest{Values: map[string]string{}}
	for i := 0; i < len(kv); i += 2 {
		req.Values[kv[i]] = kv[i+1]
	}
	res, err := set.UpdateSettings(ctx, req)
	if err != nil {
		t.Fatalf("update %v: %v", kv, err)
	}
	return res
}

// waits lists the settings that a restart would put into effect.
func waits(t *testing.T, ctx context.Context, set *settings.Server) (keys []string) {
	t.Helper()
	all, err := set.ListSettings(ctx, &settingsv1.ListSettingsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all.GetSettings() {
		if s.GetPending() {
			keys = append(keys, s.GetKey())
		}
	}
	if all.GetRestartNeeded() != (len(keys) > 0) {
		t.Errorf("restart_needed %v with %v waiting", all.GetRestartNeeded(), keys)
	}
	return keys
}

// Founding, leaving and the switch put the list of networks into effect, so no restart is asked for.
// A field that a running node keeps, such as where it listens, is one that waits.
func TestNetworksWaitForNoRestart(t *testing.T) {
	onOffGateway(t, "", func(ctx context.Context, svc *p2p.Server, set *settings.Server, savedPath, _ string) {
		none := func(after string) {
			t.Helper()
			if w := waits(t, ctx, set); len(w) != 0 {
				t.Errorf("after %s: %v wait for a restart", after, w)
			}
		}
		none("the start")
		made, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "home", Listen: []string{"/ip4/127.0.0.1/tcp/0"}, TakesInvites: true})
		if err != nil {
			t.Fatal(err)
		}
		none("the first network")
		update(t, ctx, set, "p2p.enabled", "false")
		none("off")
		update(t, ctx, set, "p2p.enabled", "true")
		none("on")

		// edit writes the saved file with a change to its networks, as a person with an editor does.
		edit := func(change func(nets []any) []any) {
			t.Helper()
			b, err := os.ReadFile(savedPath)
			var doc map[string]any
			if err := errors.Join(err, yaml.Unmarshal(b, &doc)); err != nil {
				t.Fatal(err)
			}
			sec := doc["p2p"].(map[string]any)
			sec["networks"] = change(sec["networks"].([]any))
			out, err := yaml.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(savedPath, out, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		home := func(key string, value any) func([]any) []any {
			return func(nets []any) []any { nets[0].(map[string]any)[key] = value; return nets }
		}
		agents := false
		reload := func() { // a saved switch reads the file again
			t.Helper()
			agents = !agents
			update(t, ctx, set, "p2p.phone.agents", strconv.FormatBool(agents))
		}
		waiting := func(what string) {
			t.Helper()
			if w := waits(t, ctx, set); !slices.Equal(w, []string{"p2p.networks"}) {
				t.Errorf("%s: %v wait, want p2p.networks", what, w)
			}
		}

		// The peer list is read at a reload: until then a peer that is switched off is let in, and that is said.
		peer := map[string]any{"id": "12D3KooWDpJ7As7BWAwRMfu1VU2WCqNjvq387JEYKDBj4kx6nXTN"}
		edit(home("peers", []any{peer}))
		waiting("a new peer")
		reload()
		none("a reload with the new peer")
		peer["enabled"] = false
		edit(home("peers", []any{peer}))
		waiting("a peer switched off")
		reload()
		none("a reload with the peer switched off")

		// A running node keeps its address, also through a reload.
		listen := func(addr string) func([]any) []any { return home("listen", []any{addr}) }
		edit(listen("/ip4/127.0.0.1/tcp/9"))
		waiting("another address")
		reload()
		waiting("another address after a reload")
		edit(listen("/ip4/127.0.0.1/tcp/0"))
		reload()
		none("the first address again")

		// A network that carries the gateway's sign-in starts at a restart.
		edit(func(nets []any) []any {
			return append(nets, map[string]any{"id": "signin", "authority": map[string]any{"member": true}})
		})
		reload()
		waiting("a network with the sign-in")
		if nodeOf(svc, "signin") != nil {
			t.Error("the network with the sign-in runs")
		}
		edit(func(nets []any) []any { return nets[:1] })
		reload()
		none("the first networks again")

		if _, err := svc.LeaveNetwork(ctx, &p2pv1.LeaveNetworkRequest{Network: "home", ConfirmPeerId: made.GetPeerId(), Force: true, ConfirmCaFingerprint: made.GetFingerprint()}); err != nil {
			t.Fatal(err)
		}
		none("leaving")
	})
}

// Leaving the last network stops its node, deletes its files and saves networking as off, in
// one call and with no restart; a network of the same name can be made again at once.
func TestLeaveTheLastNetworkInOneCall(t *testing.T) {
	onOffGateway(t, oneSaved, func(ctx context.Context, svc *p2p.Server, _ *settings.Server, savedPath, keys string) {
		addr := tcpOf(t, nodeOf(svc, "acme"))
		if !open(ctx, addr) {
			t.Fatal("the node does not listen")
		}
		res, err := svc.LeaveNetwork(ctx, &p2pv1.LeaveNetworkRequest{Network: "acme", ConfirmPeerId: nodeOf(svc, "acme").Self().ID.String()})
		if err != nil || res.GetRestartRequired() || res.GetFilesRemoved() == 0 {
			t.Fatalf("leave: %v %v", res, err)
		}
		if len(svc.Nodes()) != 0 || svc.On() || open(ctx, addr) {
			t.Fatalf("still running: %d nodes, on %v, port open %v", len(svc.Nodes()), svc.On(), open(ctx, addr))
		}
		if _, err := os.Lstat(filepath.Join(keys, "acme.key")); !os.IsNotExist(err) {
			t.Errorf("the key remains: %v", err)
		}
		if b, _ := os.ReadFile(savedPath); !strings.Contains(string(b), "enabled: false") {
			t.Errorf("saved: %s", b)
		}
		made, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "acme", Listen: []string{"/ip4/127.0.0.1/tcp/0"}, TakesInvites: true})
		if err != nil || made.GetRestartRequired() || nodeOf(svc, "acme") == nil {
			t.Fatalf("made again: %v %v", made, err)
		}
		if _, err := svc.CreateInvite(ctx, &p2pv1.CreateInviteRequest{Network: "acme", Bootstrap: []string{"/ip4/192.0.2.1/tcp/4001/p2p/" + made.GetPeerId()}}); err != nil {
			t.Fatalf("a network made while the gateway runs makes no invite: %v", err)
		}
	})
}

// p2p.enabled is applied when it is saved: off closes the port and keeps the network's
// settings and key, on starts the same node again. The answers say what runs.
func TestNetworkingOffAndOnWithoutARestart(t *testing.T) {
	onOffGateway(t, oneSaved, func(ctx context.Context, svc *p2p.Server, set *settings.Server, _, keys string) {
		id, addr := nodeOf(svc, "acme").Self().ID, tcpOf(t, nodeOf(svc, "acme"))
		state := func() (running, restart bool, pending string) {
			t.Helper()
			res, err := svc.ListNetworks(ctx, &p2pv1.ListNetworksRequest{})
			if err != nil || len(res.GetNetworks()) != 1 {
				t.Fatalf("list: %v %v", res, err)
			}
			all, err := set.ListSettings(ctx, &settingsv1.ListSettingsRequest{})
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range all.GetSettings() {
				if s.GetKey() == "p2p.enabled" && s.GetPending() {
					pending = "p2p.enabled"
				}
			}
			if res.GetNetworks()[0].Running == nil {
				t.Error("running is not said")
			}
			return res.GetNetworks()[0].GetRunning(), res.GetNetworks()[0].GetRestartRequired(), pending
		}
		for range 3 {
			res := update(t, ctx, set, "p2p.enabled", "false")
			if !slices.Equal(res.GetApplied(), []string{"p2p.enabled"}) || len(res.GetRestart()) != 0 {
				t.Fatalf("off: applied %v, restart %v", res.GetApplied(), res.GetRestart())
			}
			if len(svc.Nodes()) != 0 || open(ctx, addr) {
				t.Fatal("off: the node still runs")
			}
			if run, restart, pending := state(); run || !restart || pending != "" { // restart_required as before: a client that knows no running reads it
				t.Errorf("off: running %v, restart_required %v, pending %q", run, restart, pending)
			}
			if _, err := os.Lstat(filepath.Join(keys, "acme.key")); err != nil {
				t.Fatalf("off deleted the key: %v", err)
			}
			if res = update(t, ctx, set, "p2p.enabled", "true"); !slices.Equal(res.GetApplied(), []string{"p2p.enabled"}) {
				t.Fatalf("on: applied %v, restart %v", res.GetApplied(), res.GetRestart())
			}
			nd := nodeOf(svc, "acme")
			if nd == nil || nd.Self().ID != id {
				t.Fatal("on: the network does not run as the same peer")
			}
			if run, _, pending := state(); !run || pending != "" {
				t.Errorf("on: running %v, pending %q", run, pending)
			}
			addr = tcpOf(t, nd)
		}
	})
}

// One switch: a network made while networking is off turns every saved one on, and the answer
// names them.
func TestMakingANetworkWhileOffNamesWhatElseStarts(t *testing.T) {
	onOffGateway(t, oneSaved, func(ctx context.Context, svc *p2p.Server, set *settings.Server, _, _ string) {
		update(t, ctx, set, "p2p.enabled", "false")
		res, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "beta", Listen: []string{"/ip4/127.0.0.1/tcp/0"}})
		if err != nil || res.GetRestartRequired() || !slices.Equal(res.GetAlsoStarted(), []string{"acme"}) {
			t.Fatalf("create while off: %v %v", res, err)
		}
		res, err = svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "gamma", Listen: []string{"/ip4/127.0.0.1/tcp/0"}})
		if err != nil || len(res.GetAlsoStarted()) != 0 || len(svc.Nodes()) != 3 {
			t.Fatalf("create while on: %v %v", res, err)
		}
	})
}

// A network that cannot start leaves nothing saved: the next start of the gateway must not
// stop at a setting this call could not put into effect.
func TestNetworkingOnThatFailsSavesNothing(t *testing.T) {
	onOffGateway(t, oneSaved, func(ctx context.Context, svc *p2p.Server, set *settings.Server, savedPath, keys string) {
		update(t, ctx, set, "p2p.enabled", "false")
		before, _ := os.ReadFile(savedPath)
		if err := os.WriteFile(filepath.Join(keys, "acme.key"), []byte("not a key"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := set.UpdateSettings(ctx, &settingsv1.UpdateSettingsRequest{Values: map[string]string{"p2p.enabled": "true"}})
		if protocol.Reason(err) != p2p.ReasonNotStarted || protocol.Meta(err, "failed_network") != "acme" || !strings.Contains(err.Error(), "not saved") {
			t.Fatalf("on with a broken key: %v", err)
		}
		if after, _ := os.ReadFile(savedPath); !bytes.Equal(before, after) {
			t.Errorf("the saved file changed:\n%s", after)
		}
		if svc.On() || len(svc.Nodes()) != 0 {
			t.Error("networking says it is on")
		}
	})
}

// The settings service and the P2P service write one file: neither loses the other's change.
func TestSettingsAndNetworksSavedAtOnce(t *testing.T) {
	onOffGateway(t, oneSaved, func(ctx context.Context, svc *p2p.Server, set *settings.Server, savedPath, _ string) {
		ids := []string{"beta", "gamma", "delta", "epsilon"}
		done := make(chan error, 1)
		go func() {
			for _, id := range ids {
				if _, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: id, Listen: []string{"/ip4/127.0.0.1/tcp/0"}}); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
		for i := range 40 {
			update(t, ctx, set, "runs.path", filepath.Join(t.TempDir(), fmt.Sprint(i))) // any key will do
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(savedPath)
		for _, id := range ids {
			if !strings.Contains(string(b), "id: "+id) {
				t.Errorf("network %s is lost:\n%s", id, b)
			}
		}
	})
}

// A network that carries the gateway's sign-in cannot be turned off while the gateway runs:
// the reload says so and keeps every node, and a save of p2p.enabled waits for a restart.
func TestNetworkingWithSignInWaitsForARestart(t *testing.T) {
	onOffGateway(t, oneSaved, func(ctx context.Context, svc *p2p.Server, _ *settings.Server, savedPath, _ string) {
		svc.SetSignIn("acme")
		before, _ := os.ReadFile(savedPath)
		_, err := svc.LeaveNetwork(ctx, &p2pv1.LeaveNetworkRequest{Network: "acme", ConfirmPeerId: nodeOf(svc, "acme").Self().ID.String()})
		if after, _ := os.ReadFile(savedPath); protocol.Reason(err) != p2p.ReasonSignInNetwork || !bytes.Equal(before, after) || nodeOf(svc, "acme") == nil {
			t.Errorf("leave: %v, saved:\n%s", err, after)
		}
		m := &member{network: "acme"}
		r := &p2pRuntime{base: ctx, ctx: ctx, srv: svc, m: m, run: []runningNode{{id: "acme", nd: nodeOf(svc, "acme")}}}
		if err := r.apply(Settings{}, false); err == nil || !strings.Contains(err.Error(), "network acme runs this gateway's sign-in; restart") {
			t.Errorf("off: %v", err)
		}
		if nodeOf(svc, "acme") == nil || !svc.On() {
			t.Error("the node was stopped")
		}
		if !liveNetworking(ctx, m, svc) || !liveNetworking(ctx, nil, svc) {
			t.Error("liveNetworking: want true while networking stays on")
		}
		writeConfig(t, savedPath, strings.Replace(oneSaved, "enabled: true", "enabled: false", 1))
		if liveNetworking(ctx, m, svc) || !liveNetworking(ctx, nil, svc) {
			t.Error("liveNetworking of off: want false with sign-in on, true without")
		}
	})
}

// A person with a paired phone turns networking off and leaves the last network like anybody
// else: the phone link's own setting stays as they set it, its answer says what is off, and it
// runs again with the next network. Its own switches apply at once too.
func TestNetworkingOffAndLeaveWithThePhoneLinkOn(t *testing.T) {
	saved := oneSaved + "  phone: {enabled: true, agents: true}\n"
	onOffGateway(t, saved, func(ctx context.Context, svc *p2p.Server, set *settings.Server, savedPath, _ string) {
		link := svc.Phone()
		answer := func() string { // of a call by the app: "" when the link runs
			_, err := link.PublishItems(ctx, &p2pv1.PublishItemsRequest{Network: "acme"})
			if r := protocol.Reason(err); r == protocol.ReasonPhoneLinkDisabled || r == protocol.ReasonNetworkingOff {
				if (r == protocol.ReasonNetworkingOff) != (status.Convert(err).Message() == p2p.PhoneNetworkingOff) {
					t.Errorf("reason %s with %v", r, err)
				}
				return status.Convert(err).Message()
			}
			return ""
		}
		// What GetInfo names follows the switches at once: an app reads it to know what it may use.
		has := features(Settings{}, nil, svc)
		named := func(on bool) {
			t.Helper()
			if got := slices.Contains(has(), "p2p.phone"); got != on {
				t.Errorf("capabilities name the phone link: %v, want %v", got, on)
			}
		}
		if link.Hub("acme") == nil || answer() != "" {
			t.Fatal("the phone link does not run")
		}
		named(true)
		for range 3 {
			update(t, ctx, set, "p2p.enabled", "false")
			if link.Hub("acme") != nil || answer() != p2p.PhoneNetworkingOff {
				t.Fatalf("networking off: %q", answer())
			}
			update(t, ctx, set, "p2p.enabled", "true")
			if link.Hub("acme") == nil || answer() != "" {
				t.Fatalf("networking on: %q", answer())
			}
		}

		update(t, ctx, set, "p2p.phone.enabled", "false")
		if link.Hub("acme") != nil || answer() != p2p.PhoneOff || nodeOf(svc, "acme") == nil {
			t.Fatalf("the phone link off: %q", answer())
		}
		named(false)
		update(t, ctx, set, "p2p.phone.enabled", "true")
		if link.Hub("acme") == nil {
			t.Fatal("the phone link on made no hub")
		}
		named(true)

		if _, err := svc.LeaveNetwork(ctx, &p2pv1.LeaveNetworkRequest{Network: "acme", ConfirmPeerId: nodeOf(svc, "acme").Self().ID.String()}); err != nil {
			t.Fatalf("leave with the phone link on: %v", err)
		}
		if b, _ := os.ReadFile(savedPath); !strings.Contains(string(b), "agents: true") || svc.On() || answer() != p2p.PhoneNetworkingOff {
			t.Fatalf("after leave: %q, saved:\n%s", answer(), b)
		}
		if _, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "beta", Listen: []string{"/ip4/127.0.0.1/tcp/0"}}); err != nil {
			t.Fatal(err)
		}
		if link.Hub("beta") == nil {
			t.Fatal("the next network has no phone link")
		}
	})
}

// Views are on with no word in the settings (RFC 0074). Saving false takes a held list back from the
// phone at once, the app's next call names the setting, and the false stays when something else is saved.
func TestPhoneViewsSetting(t *testing.T) {
	onOffGateway(t, oneSaved+"  phone: {enabled: true}\n", func(ctx context.Context, svc *p2p.Server, set *settings.Server, savedPath, _ string) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		h := svc.Phone().Hub("acme")
		if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"phone"}}); err != nil {
			t.Fatal(err)
		}
		ready := make(chan struct{}, 8)
		go func() { _ = h.Watch(ctx, func(*p2pv1.WatchLinkResponse) error { ready <- struct{}{}; return nil }) }()
		<-ready
		c, err := h.Attach("phone", "phone", "ios", false, 0)
		if err != nil {
			t.Fatal(err)
		}
		offer := func() error {
			return h.PublishViews([]*p2pv1.PhoneView{{Id: "v1", Kind: "thread"}}, []string{"phone"})
		}
		views := func() (n int) { // the last list the phone was sent, -1 for none
			n = -1
			for len(c.Frames()) > 0 {
				var f p2pv1.PhoneFrame
				if err := proto.Unmarshal(<-c.Frames(), &f); err != nil {
					t.Fatal(err)
				}
				if v := f.GetViews(); v != nil {
					n = len(v.GetViews())
				}
			}
			return n
		}
		if err := offer(); err != nil || views() != 1 {
			t.Fatalf("with no word in the settings: %v", err)
		}
		update(t, ctx, set, "p2p.phone.views", "false")
		if n := views(); n != 0 {
			t.Fatalf("switched off, the phone's last list has %d views, want an empty one", n)
		}
		update(t, ctx, set, "p2p.phone.agents", "true")
		if err := offer(); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "p2p.phone.views") {
			t.Fatalf("switched off: %v", err)
		}
		if b, _ := os.ReadFile(savedPath); !strings.Contains(string(b), "views: false") {
			t.Fatalf("the saved false is gone:\n%s", b)
		}
		update(t, ctx, set, "p2p.phone.views", "true")
		if err := offer(); err != nil || views() != 1 {
			t.Fatalf("on again: %v", err)
		}
	})
}

// nextStart is the next start of the gateway over the files the last one left.
func nextStart(t *testing.T, savedPath string) error {
	t.Helper()
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, _ *ucli.Command) error {
			_, _, stop, err := serveP2P(ctx)
			if err == nil {
				stop()
			}
			return err
		},
	}
	return cmd.Run(t.Context(), []string{"ahto", "--config", filepath.Join(filepath.Dir(savedPath), "ahto.yaml"), "--log-level", "error"})
}

// filesIn is every file under dir with its content.
func filesIn(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		out[path] = string(b)
		return err
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return out
}

// A network that cannot start is not made: the call says why, the saved file and the key
// folder are as they were, the gateway starts next time, and the same call works once the
// cause is gone. Saved, it would have ended the gateway at its next start.
func TestANetworkThatCannotStartIsNotMade(t *testing.T) {
	refused := func(t *testing.T, err error, cause string) {
		t.Helper()
		if protocol.Reason(err) != p2p.ReasonNotStarted || !strings.Contains(err.Error(), cause) {
			t.Fatalf("answer = %v", err)
		}
	}
	unchanged := func(t *testing.T, savedPath, saved, keys string, before map[string]string) {
		t.Helper()
		if b, _ := os.ReadFile(savedPath); string(b) != saved {
			t.Errorf("saved:\n%s\nwant:\n%s", b, saved)
		}
		if after := filesIn(t, keys); !maps.Equal(after, before) {
			t.Errorf("key files = %v, want %v", slices.Collect(maps.Keys(after)), slices.Collect(maps.Keys(before)))
		}
		if err := nextStart(t, savedPath); err != nil {
			t.Errorf("the next start fails: %v", err)
		}
	}
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	taken := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", l.Addr().(*net.TCPAddr).Port)

	t.Run("first on a taken port", func(t *testing.T) {
		onOffGateway(t, "", func(ctx context.Context, svc *p2p.Server, _ *settings.Server, savedPath, keys string) {
			_, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "home", Listen: []string{taken}, TakesInvites: true})
			refused(t, err, "address already in use")
			if _, err := os.Stat(savedPath); !os.IsNotExist(err) {
				t.Errorf("a saved file was left: %v", err)
			}
			if f := filesIn(t, keys); len(f) != 0 || svc.On() {
				t.Errorf("left behind: %v", slices.Collect(maps.Keys(f)))
			}
			if err := nextStart(t, savedPath); err != nil {
				t.Errorf("the next start fails: %v", err)
			}
			res, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "home", Listen: []string{"/ip4/127.0.0.1/tcp/0"}, TakesInvites: true})
			if err != nil || res.GetRestartRequired() || nodeOf(svc, "home") == nil {
				t.Errorf("again on a free port: %v %v", res, err)
			}
		})
	})
	t.Run("beside a running one", func(t *testing.T) {
		onOffGateway(t, oneSaved, func(ctx context.Context, svc *p2p.Server, _ *settings.Server, savedPath, keys string) {
			before, nd := filesIn(t, keys), nodeOf(svc, "acme")
			_, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "beta", Listen: []string{taken}, TakesInvites: true})
			refused(t, err, "address already in use")
			if nodeOf(svc, "acme") != nd || !svc.On() {
				t.Error("the network that ran was touched")
			}
			if b, _ := os.ReadFile(savedPath); string(b) != oneSaved {
				t.Errorf("saved:\n%s", b)
			}
			for f := range filesIn(t, keys) {
				if _, ok := before[f]; !ok && strings.Contains(filepath.Base(f), "beta") {
					t.Errorf("left behind: %s", f)
				}
			}
		})
	})
	t.Run("a change that reached another network", func(t *testing.T) {
		saved := "p2p:\n  enabled: true\n  announce: [/ip4/127.0.0.1/tcp/4999]\n  networks:\n    - {id: acme, listen: [/ip4/127.0.0.1/tcp/0]}\n"
		onOffGateway(t, saved, func(ctx context.Context, svc *p2p.Server, _ *settings.Server, savedPath, _ string) {
			_, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "beta", Listen: []string{taken}, MoveAnnounce: true})
			refused(t, err, "address already in use")
			if b, _ := os.ReadFile(savedPath); string(b) != saved || nodeOf(svc, "acme") == nil || len(svc.Nodes()) != 1 {
				t.Errorf("%d networks run, saved:\n%s", len(svc.Nodes()), b)
			}
		})
	})
	t.Run("off beside a broken one", func(t *testing.T) {
		onOffGateway(t, oneSaved, func(ctx context.Context, svc *p2p.Server, set *settings.Server, savedPath, keys string) {
			update(t, ctx, set, "p2p.enabled", "false")
			writeConfig(t, filepath.Join(keys, "acme.key"), "x")
			saved, _ := os.ReadFile(savedPath)
			before := filesIn(t, keys)
			_, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "beta", Listen: []string{"/ip4/127.0.0.1/tcp/0"}})
			refused(t, err, "network acme did not start")
			if protocol.Meta(err, "failed_network") != "acme" || protocol.Meta(err, "network") != "beta" {
				t.Errorf("the answer names %q and %q", protocol.Meta(err, "failed_network"), protocol.Meta(err, "network"))
			}
			unchanged(t, savedPath, string(saved), keys, before)
		})
	})
}

// The undo of a change that did not start takes back only what the change made: the key of
// `ahto p2p init`, and the key, log and grant key of a join that waits for its pre-shared
// key, stay, also when p2p.dir is a link to a folder.
func TestAnUndoneChangeKeepsOlderFiles(t *testing.T) {
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	taken := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", l.Addr().(*net.TCPAddr).Port)
	link := func(t *testing.T, keys string) {
		t.Helper()
		if err := os.Symlink(t.TempDir(), keys); err != nil {
			t.Fatal(err)
		}
	}
	for _, linked := range []bool{false, true} {
		t.Run(fmt.Sprintf("create linked %v", linked), func(t *testing.T) {
			onOffGateway(t, "", func(ctx context.Context, svc *p2p.Server, _ *settings.Server, _, keys string) {
				if linked {
					link(t, keys)
				}
				if _, _, err := p2p.LoadKey(filepath.Join(keys, "home.key"), true); err != nil {
					t.Fatal(err)
				}
				before := filesIn(t, keys+"/")
				if _, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "home", Listen: []string{taken}, TakesInvites: true}); protocol.Reason(err) != p2p.ReasonNotStarted {
					t.Fatalf("create = %v", err)
				}
				if after := filesIn(t, keys+"/"); len(before) != 1 || !maps.Equal(before, after) {
					t.Errorf("before %v, after %v", slices.Collect(maps.Keys(before)), slices.Collect(maps.Keys(after)))
				}
			})
		})
		t.Run(fmt.Sprintf("finish linked %v", linked), func(t *testing.T) {
			saved := "p2p:\n  enabled: false\n  networks:\n    - {id: acme, psk_file: acme.psk, listen: [/ip4/127.0.0.1/tcp/0]}\n"
			onOffGateway(t, saved, func(ctx context.Context, svc *p2p.Server, _ *settings.Server, savedPath, keys string) {
				if linked {
					if err := os.RemoveAll(keys); err != nil {
						t.Fatal(err)
					}
					link(t, keys)
				}
				for _, f := range []string{"acme.key.x25519", "acme.log", "other.key", "acme.key"} {
					writeConfig(t, filepath.Join(keys, f), "waiting "+f)
				}
				before := filesIn(t, keys+"/")
				undo := p2pOps(ctx, nil).Begin() // FinishJoin writes the pre-shared key and no setting
				writeConfig(t, filepath.Join(keys, "acme.psk"), "psk")
				if err := undo("acme", func() error { return nil }); err != nil {
					t.Fatal(err)
				}
				if after := filesIn(t, keys+"/"); len(before) != 4 || !maps.Equal(before, after) {
					t.Errorf("before %v, after %v", slices.Collect(maps.Keys(before)), slices.Collect(maps.Keys(after)))
				}
				if b, _ := os.ReadFile(savedPath); string(b) != saved {
					t.Errorf("saved:\n%s", b)
				}
			})
		})
	}
}

// The task store and the node stats follow the node's key: whoever asks to be told gets the
// settings that hold now, and again at each switch before the call that made it answers.
func TestTheNodesKeyFollowsNetworking(t *testing.T) {
	onOffGateway(t, "", func(ctx context.Context, svc *p2p.Server, set *settings.Server, _, _ string) {
		var got string // the id the task store would write as; "" is its own
		calls := 0
		svc.OnApplied(func(s p2p.Settings) { got, calls = taskOptions(Settings{P2P: s}).PeerID, calls+1 })
		want := func(when, id string, n int) {
			t.Helper()
			if got != id || calls != n {
				t.Fatalf("%s: %q after %d calls, want %q after %d", when, got, calls, id, n)
			}
		}
		want("at the start", "", 1)
		if _, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "acme", Listen: []string{"/ip4/127.0.0.1/tcp/0"}}); err != nil {
			t.Fatal(err)
		}
		id := nodeOf(svc, "acme").Self().ID.String()
		want("the first network", id, 2)
		update(t, ctx, set, "p2p.enabled", "false")
		want("off", "", 3)
		update(t, ctx, set, "p2p.enabled", "true")
		want("on", id, 4)
		if _, err := svc.LeaveNetwork(ctx, &p2pv1.LeaveNetworkRequest{Network: "acme", ConfirmPeerId: id}); err != nil {
			t.Fatal(err)
		}
		want("left", "", 5)
	})
}

// A network founded with sign-in waits for a restart, which is no failure: it is saved and says
// restart_required, alone. Until then the other networks are made and left, the phone link is
// switched, and the task store keeps the key of the network that runs.
func TestAFoundedNetworkWaitsAlone(t *testing.T) {
	for name, saved := range map[string]string{"the first": "", "beside another": oneSaved} {
		t.Run(name, func(t *testing.T) {
			onOffGateway(t, saved, func(ctx context.Context, svc *p2p.Server, set *settings.Server, savedPath, _ string) {
				var id string
				svc.OnApplied(func(s p2p.Settings) { id = taskOptions(Settings{P2P: s}).PeerID })
				before := id
				local := "/ip4/127.0.0.1/tcp/0"
				res, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "team", Listen: []string{local}, TakesInvites: true, IdentityAuthority: true})
				if err != nil || !res.GetRestartRequired() || !res.GetIdentityAuthority() || nodeOf(svc, "team") != nil || !svc.On() || id != before {
					t.Fatalf("found: %v %v, on %v, id %q before %q", res, err, svc.On(), id, before)
				}
				if b, _ := os.ReadFile(savedPath); !strings.Contains(string(b), "id: team") {
					t.Fatalf("not saved:\n%s", b)
				}
				if res, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "beta", Listen: []string{local}}); err != nil || res.GetRestartRequired() || nodeOf(svc, "beta") == nil {
					t.Fatalf("another while it waits: %v %v", res, err)
				}
				update(t, ctx, set, "p2p.phone.enabled", "true")
				if svc.Phone().Hub("beta") == nil {
					t.Error("the phone link waits too")
				}
				if _, err := svc.LeaveNetwork(ctx, &p2pv1.LeaveNetworkRequest{Network: "beta", ConfirmPeerId: nodeOf(svc, "beta").Self().ID.String()}); err != nil {
					t.Errorf("leave another while it waits: %v", err)
				}
				list, err := svc.ListNetworks(ctx, &p2pv1.ListNetworksRequest{})
				if err != nil {
					t.Fatal(err)
				}
				for _, n := range list.GetNetworks() {
					if n.GetId() == "team" && (n.GetRunning() || !n.GetRestartRequired()) || n.GetId() == "acme" && !n.GetRunning() {
						t.Errorf("listed: %v", n)
					}
				}
			})
		})
	}
}
