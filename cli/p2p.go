package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/hashicorp/raft"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/safego"
	"github.com/inorbithr/ahto/src/ui"
)

// onHangup calls f on each SIGHUP until ctx is done or stop is called. While it listens,
// SIGHUP does not end the process. stop returns once f is not running.
func onHangup(ctx context.Context, name string, f func()) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	done := make(chan struct{})
	safego.Go(name, func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				f()
			}
		}
	})
	return func() {
		signal.Stop(hup)
		cancel()
		<-done
	}
}

// logUnmatchedNever logs each never_share entry that matches no repository of the lake, so
// a misspelled one shows. It changes nothing about who may read.
func logUnmatchedNever(shares *p2p.Shares, anyKey func(string, func(string) bool) bool) {
	for _, g := range shares.Unmatched(anyKey) {
		log.Warn().Str("entry", g).Msg("never_share: this entry matches no repository in the lake; check how it is written")
	}
}

// hasTerminal says whether one of the process's standard streams is a terminal.
var hasTerminal = func() bool {
	return ui.Terminal(os.Stdin) != nil || ui.Terminal(os.Stdout) != nil || ui.Terminal(os.Stderr) != nil
}

// hangup sends SIGHUP to the process pid.
func hangup(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Signal(syscall.SIGHUP)
}

// serveP2P makes the P2P runtime, starts its nodes when p2p.enabled is set, and reloads them
// on SIGHUP and after a call that saves a network or p2p.enabled (Reload). With p2p off the
// runtime is empty, so the first network starts without a restart: it opens no port, dials
// nobody and writes no file. Bootstrap dials run in the background, so a bootstrap peer that
// is down does not hold the gateway back. who holds the node's identity (authorityMember),
// none while it is off. net is the P2PService over the nodes and their share lists (RFC 0034).
// stop closes them all.
func serveP2P(ctx context.Context) (who *signIn, net *p2p.Server, stop func(), err error) {
	cfg, _ := config.FromContext[Settings](ctx)
	if cfg.P2P.Enabled && len(cfg.P2P.Networks) == 0 {
		_, err := cfg.P2P.Network("")
		return nil, nil, nil, err
	}
	if cfg, err = settleFirstKeys(ctx, cfg); err != nil {
		return nil, nil, nil, err
	}
	nodeCtx, cancel := context.WithCancel(ctx)
	r := &p2pRuntime{who: signInOf(nil), base: ctx, ctx: nodeCtx, shares: p2p.NewShares(nil)}
	r.who.start = func(ctx context.Context, s p2p.Settings, n p2p.Network, first *firstStart) error {
		return r.srv.Hold(func() error { return r.turnOn(ctx, s, n, first) })
	}
	r.srv = p2p.NewServer(nil, r.shares).WithReload(r.reload).WithPhone(p2p.OffPhoneLink())
	if err := r.apply(cfg, true); err != nil {
		cancel()
		return nil, nil, nil, err
	}
	stopHangup := onHangup(nodeCtx, "p2p reload on SIGHUP", func() {
		if !r.srv.On() && hasTerminal() {
			// Networking is off: closing the terminal ends the process, as it does for any
			// program that does not listen for the signal.
			signal.Reset(syscall.SIGHUP)
			if err := hangup(os.Getpid()); err != nil {
				log.Error().Err(err).Msg("SIGHUP: the process does not end by it")
			}
			return
		}
		if err := r.srv.Reload(ctx); err != nil {
			log.Error().Err(err).Msg("p2p: SIGHUP: the reload failed; before the swap the nodes are unchanged, after it a restarted network may be down")
		}
	})
	var once sync.Once
	if r.m != nil {
		r.who.m.Store(r.m)
		r.srv.SetSignIn(r.m.network)
	}
	return r.who, r.srv, func() {
		once.Do(func() {
			cancel()
			stopHangup()
			r.close()
		})
	}, nil
}

// p2pRuntime is the nodes this process runs and what Reload does to them (RFC 0051
// section 7). The Server's mutex covers apply, so run and m need no lock of their own.
type p2pRuntime struct {
	base   context.Context // holds the settings and the way to read them again
	ctx    context.Context // lives as long as the nodes
	srv    *p2p.Server
	shares *p2p.Shares
	m      *member         // the authority member, at most one: from the start, or since turnOn
	who    *signIn         // what the gateway asks for m
	push   *p2p.PushSender // of the phone link while it runs, nil when p2p.phone.push is off
	attest p2p.PhoneSetup  // AttestMode and AttestApp of the phone link while it runs
	phone  bool            // the phone link runs
	run    []runningNode
}

// runningNode is a node with the restart key its network had when it started.
type runningNode struct {
	id  string
	nd  *p2p.Node
	key string
	cfg p2p.Network // its settings as the node runs them: what a reload does not change stays as it was
}

// restartKey is what makes a running node of network n out of date: the pre-shared key
// file's content (FinishJoin writes it). "missing" is a psk file that is not there yet;
// "" a network with no psk file.
func restartKey(s p2p.Settings, n p2p.Network) string {
	path := s.PSKPath(n)
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "missing"
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// reload reads the settings again and applies them: the one body of SIGHUP and of a call
// that saved a network.
func (r *p2pRuntime) reload(context.Context) error {
	cfg, ok, err := reloadSettings(r.base)
	if !ok {
		return errors.New("this command cannot reload its config")
	}
	if err != nil {
		return fmt.Errorf("the config does not load: %w", err)
	}
	return r.apply(cfg, false)
}

// apply makes the running nodes match cfg: it starts the networks that are new, restarts
// the one whose key file changed (closed first, started second: both would bind the same
// listen addresses), gives the others their peer list and log, closes the ones cfg no
// longer holds, and swaps the server's list. Nodes are made before any is closed, so a
// failure there leaves the old ones running. At startup an error is fatal, a network with
// no psk file is an error, and the authority member starts; after it, a network whose psk
// file is not there yet waits, and so does a network that would run the authority member
// (the gateway's identity is built once), until the next start; the others do not wait for it. With p2p.enabled off no network is left to run, so
// every node is drained and closed; a node whose network runs the authority member stays,
// and the answer is an error: the gateway's sign-in lives on it until a restart.
func (r *p2pRuntime) apply(cfg Settings, startup bool) (err error) {
	s := cfg.P2P
	if !s.Enabled {
		if r.m != nil {
			return fmt.Errorf("network %s runs this gateway's sign-in; restart to turn networking off", r.m.network)
		}
		s.Networks = nil
	}
	for _, w := range s.SharedFiles() {
		log.Warn().Str("shared", w).Msg("p2p: two networks name one file; leaving one of them keeps it")
	}
	byID := make(map[string]runningNode, len(r.run))
	for _, rn := range r.run {
		byID[rn.id] = rn
	}
	type slot struct {
		runningNode
		n       p2p.Network
		restart bool
	}
	slots := make([]slot, 0, len(s.Networks))
	var fresh []*p2p.Node
	var waiting []string // sign-in networks saved since the start: they run after a restart
	var nm *member
	defer func() {
		if err != nil { // nothing was swapped in: the old nodes stay
			for _, nd := range fresh {
				_ = nd.Close()
			}
			if nm != nil {
				nm.close()
			}
		}
	}()
	for _, n := range s.Networks {
		key := restartKey(s, n)
		cur, ok := byID[n.ID]
		switch {
		case !ok:
			if !startup && key == "missing" {
				log.Info().Str("network", n.ID).Msg("p2p: reload: waiting for the psk file; the network starts when it is written")
				continue
			}
			if n.Authority.Member && !startup {
				// The identity is built once, at the start. It waits; the other networks do not.
				log.Info().Str("network", n.ID).Msg("p2p: reload: this network carries sign-in; it starts at the next restart")
				waiting = append(waiting, n.ID)
				continue
			}
			nd, err := p2p.New(s, n)
			if err != nil {
				return &p2p.StartError{Network: n.ID, Err: err}
			}
			r.srv.Attach(nd)
			fresh = append(fresh, nd)
			if n.Authority.Member {
				if nm != nil {
					return fmt.Errorf("network %s would run a second authority member; at most one network may", n.ID)
				}
				if err := freshFounding(s, n); err != nil {
					return err
				}
				if nm, err = authorityMember(s, n, nd, nil); err != nil {
					return err
				}
				if mark, err := began(s, n); err != nil || mark != beganOn {
					if err := markBegan(s, n, beganOn); err != nil { // a first key later is refused by the group's files too
						log.Warn().Err(err).Str("network", n.ID).Msg("identity: the mark that sign-in began was not written")
					}
				}
			}
			st := nd.Self()
			log.Info().Str("network", n.ID).Str("peer", st.ID.String()).Str("mode", st.Mode).
				Interface("listen", st.Listen).Bool("dht", *s.DHT).Int("peer_list", len(n.Peers)).Msg("p2p: node up")
			slots = append(slots, slot{runningNode: runningNode{id: n.ID, nd: nd, key: key, cfg: n}, n: n})
		case cur.key != key:
			if n.Authority.Member {
				log.Warn().Str("network", n.ID).Msg("p2p: reload: the pre-shared key file changed, and the old key is still in use: this network carries sign-in, so the new one applies at the next restart")
				slots = append(slots, slot{runningNode: cur, n: n})
				continue
			}
			// Everything the new node needs is checked now, while the old one still runs.
			if _, _, err := p2p.LoadKey(s.KeyPath(n), false); err != nil {
				return &p2p.StartError{Network: n.ID, Err: err}
			}
			if path := s.PSKPath(n); path != "" {
				if _, err := p2p.LoadPSK(path); err != nil {
					return &p2p.StartError{Network: n.ID, Err: err}
				}
			}
			slots = append(slots, slot{runningNode: runningNode{id: n.ID, key: key, cfg: n}, n: n, restart: true})
		default:
			slots = append(slots, slot{runningNode: cur, n: n})
		}
	}
	if nm != nil && r.m != nil {
		return errors.New("a second authority member")
	}
	var gone []*p2p.Node // taken out of the list: drained, then closed
	var restarting []int
	for i, sl := range slots {
		if sl.restart {
			gone = append(gone, byID[sl.id].nd)
			restarting = append(restarting, i)
		}
	}
	for _, rn := range r.run {
		if !slices.ContainsFunc(slots, func(sl slot) bool { return sl.id == rn.id }) {
			gone = append(gone, rn.nd)
		}
	}
	live := func() []*p2p.Node {
		out := make([]*p2p.Node, 0, len(slots))
		for _, sl := range slots {
			if sl.nd != nil {
				out = append(out, sl.nd)
			}
		}
		return out
	}
	// The point of no return: from here the old nodes of a restart and a removal go.
	for _, i := range restarting {
		slots[i].nd = nil
	}
	r.setPhone(cfg.P2P)
	if r.m == nil {
		r.m, nm = nm, nil // the runtime owns it now
	}
	if len(gone) > 0 {
		r.srv.Swap(live())
		var wg sync.WaitGroup // in parallel: N retired nodes wait one DrainTimeout, not N
		for _, nd := range gone {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r.srv.Drain(nd, p2p.DrainTimeout)
				_ = nd.Close()
			}()
		}
		wg.Wait()
	}
	var restartErr error
	for _, i := range restarting {
		nd, err := newWithRetry(s, slots[i].n)
		if err == nil {
			r.srv.Attach(nd)
		}
		if err != nil { // the files were checked: a listen address held past the retries
			log.Error().Err(err).Str("network", slots[i].id).Msg("p2p: reload: the node did not restart; the network is down until the next reload")
			restartErr = errors.Join(restartErr, &p2p.StartError{Network: slots[i].id, Err: fmt.Errorf("it is down until the next reload: %w", err)})
			continue
		}
		slots[i].nd = nd
		fresh = append(fresh, nd)
	}
	// Fresh nodes are in the runtime now: a later error must not close them.
	started := fresh
	fresh = nil
	// The shares and the bar in one step, before a node dials: a network started just now shares
	// nothing until its list is set.
	if err := r.shares.Replace(s.Networks, cfg.NeverShare); err != nil { // Validate refused it already: kept as a second guard
		restartErr = errors.Join(restartErr, err)
	}
	for _, nd := range started {
		id := nd.Self().Network
		safego.Go("p2p start "+id, func() {
			if err := nd.Start(r.ctx); err != nil && r.ctx.Err() == nil {
				log.Warn().Err(err).Str("network", id).Msg("p2p: started without a bootstrap peer")
			}
		})
	}
	r.run = r.run[:0]
	inUse := make(map[string]p2p.Network, len(slots))
	for _, sl := range slots {
		if sl.nd == nil {
			continue
		}
		if !slices.Contains(started, sl.nd) {
			refreshNode(sl.nd, sl.n)
			sl.cfg.Peers, sl.cfg.Share = sl.n.Peers, sl.n.Share
		}
		r.run = append(r.run, sl.runningNode)
		inUse[sl.id] = sl.cfg
	}
	r.srv.Swap(live())
	applied := cfg.P2P // without what waits for a restart
	applied.Networks = slices.DeleteFunc(slices.Clone(s.Networks), func(n p2p.Network) bool { return slices.Contains(waiting, n.ID) })
	for i, n := range applied.Networks {
		if cur, ok := inUse[n.ID]; ok {
			applied.Networks[i] = cur
		}
	}
	r.srv.SetApplied(applied)
	return restartErr
}

// setPhone puts p2p.phone into effect: the link runs while both it and networking are on.
// The push sender and App Attest are made when the link starts and stay until it stops; the
// switches of what it carries apply at each reload.
func (r *p2pRuntime) setPhone(s p2p.Settings) {
	c := p2p.PhoneSetup{Agents: s.Phone.Agents, Terminals: s.Phone.Terminals, Requests: s.Phone.Requests, Views: s.Phone.ViewsOn(), Dir: s.Dir}
	switch {
	case !s.Phone.Enabled:
		c.Off = p2p.PhoneOff
	case !s.Enabled:
		c.Off = p2p.PhoneNetworkingOff
	}
	run := c.Off == ""
	if run && !r.phone {
		if s.Phone.Push.Enabled { // RFC 0052, step 10: a bad setting leaves the push off and the link on
			ps, err := p2p.NewPushSender(s)
			if err != nil {
				log.Error().Err(err).Msg("p2p: phone push stays off")
			}
			r.push = ps
		}
		switch m := s.Phone.AttestMode(); { // RFC 0052, App Attest
		case m == p2p.AttestOff:
		case s.Phone.AttestAppID == "":
			log.Warn().Msg("p2p: phone App Attest stays off: set p2p.phone.attest_app_id to <team id>.<bundle id>")
		default:
			r.attest.AttestMode, r.attest.AttestApp = m, s.Phone.AttestAppID
		}
	}
	if run {
		c.Push, c.AttestMode, c.AttestApp = r.push, r.attest.AttestMode, r.attest.AttestApp
	}
	r.srv.Phone().Setup(c, r.srv.Nodes())
	if !run {
		r.stopPush()
		r.attest = p2p.PhoneSetup{}
	}
	r.phone = run
}

// stopPush ends the push sender, after the hubs that use it.
func (r *p2pRuntime) stopPush() {
	if r.push != nil {
		r.push.Close()
		r.push = nil
	}
}

// restartBackoff is the waits between the tries to start a restarted node: the old node's
// listen address may take a moment to be free after Close.
var restartBackoff = []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond}

// newWithRetry is p2p.New, tried again after each wait in restartBackoff.
func newWithRetry(s p2p.Settings, n p2p.Network) (nd *p2p.Node, err error) {
	for i := 0; ; i++ {
		if nd, err = p2p.New(s, n); err == nil || i >= len(restartBackoff) {
			return nd, err
		}
		time.Sleep(restartBackoff[i])
	}
}

// authorityWait bounds the wait for a sign-in service started beside the running gateway to lead.
const authorityWait = 10 * time.Second

// turnOn starts the sign-in service of n, a network that runs here and was founded since, and puts it in
// force without a restart: the service first, the switch once it leads (atlas/rfc/0059). The node keeps its
// connections. After an error the gateway goes on as it
// was; the setting and the founding files are the caller's to take back. The Server's mutex covers it, as it does apply.
// first, when it is not nil, is a person's first key, and what has to be done between the start and
// the switch.
func (r *p2pRuntime) turnOn(ctx context.Context, s p2p.Settings, n p2p.Network, first *firstStart) (err error) {
	if r.m != nil {
		return fmt.Errorf("network %s runs this gateway's sign-in already", r.m.network)
	}
	i := slices.IndexFunc(r.run, func(rn runningNode) bool { return rn.id == n.ID })
	if i < 0 || !n.Authority.Member {
		return fmt.Errorf("network %s does not run here with sign-in", n.ID)
	}
	nd := r.run[i].nd
	m, err := authorityMember(s, n, nd, first.personKey())
	if err != nil {
		nd.Unfollow()
		return err
	}
	defer func() {
		if err != nil {
			m.close()
			nd.Unfollow()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, authorityWait)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for m.group.State() != raft.Leader || m.svc.NotReady() != "" {
		select {
		case <-ctx.Done():
			return fmt.Errorf("the sign-in of network %s was not ready in time: %w", n.ID, ctx.Err())
		case <-tick.C:
		}
	}
	if err := first.commit(ctx, nd, m); err != nil {
		return err
	}
	if err := r.who.turnOn(m); err != nil {
		return err
	}
	r.m, r.run[i].cfg = m, n
	r.srv.SetSignIn(n.ID)
	return nil
}

// close stops the server (a later reload starts nothing), drains and closes every node,
// and closes the identity.
func (r *p2pRuntime) close() {
	nodes := r.srv.Close(p2p.DrainTimeout) // takes the reload mutex: apply, which sets r.m, is over
	if r.m != nil {
		r.m.close()
	}
	for _, nd := range nodes {
		_ = nd.Close()
	}
	r.stopPush()
}

// refreshNode gives a running node its network's new peer list and reads its membership
// log file again. A list that does not apply leaves the old one in place.
func refreshNode(nd *p2p.Node, n p2p.Network) {
	cut := nd.SetPeers(n)
	log.Info().Str("network", n.ID).Int("peer_list", len(n.Peers)).Int("disconnected", len(cut)).Msg("p2p: peer list reloaded")
	if added, err := nd.ReloadLog(); err != nil {
		log.Error().Err(err).Str("network", n.ID).Int("added", added).Msg("p2p: reload: the membership log file does not load")
	} else if added > 0 {
		log.Info().Str("network", n.ID).Int("added", added).Msg("p2p: membership log reloaded")
	}
}

// reloadSettings reads the settings again; ok is false when ctx holds no way to.
func reloadSettings(ctx context.Context) (cfg Settings, ok bool, err error) {
	reload, ok := config.FromContext[Reload[Settings]](ctx)
	if !ok || reload == nil {
		return cfg, false, nil
	}
	cfg, err = reload(ctx)
	return cfg, true, err
}

// P2PCommand returns the "p2p" command: the node key and peer ID of a network.
func P2PCommand() *ucli.Command {
	network := &ucli.StringFlag{Name: "network", Usage: "the network id (default: the only one in p2p.networks)"}
	return &ucli.Command{
		Name:        "p2p",
		Usage:       "set up a peer-to-peer node and its network's members",
		Description: "The node's key and peer ID, the network's CA and the membership log it signs.",
		Category:    "Agents and peers",
		Commands: []*ucli.Command{
			{
				Name:        "init",
				Usage:       "make this node's key for a network and print its peer ID",
				Description: "Once per network. The other nodes put the peer ID in their peer lists. With --save the network is a new Personal network (admits from a peer list) and is added to the saved settings file too; restart `ahto serve` to start it.",
				Flags: []ucli.Flag{network,
					&ucli.BoolFlag{Name: "save", Usage: "also add the network to the saved settings file"},
					&ucli.StringSliceFlag{Name: "p2p-listen", Usage: "with --save: this network's own listen multiaddr; repeat for several"},
					&ucli.BoolFlag{Name: "invites", Usage: "with --save: a network that takes invites: also make its CA key and the log's genesis, and save the ca line (what `ca init` does)"},
					&ucli.BoolFlag{Name: "move-announce", Usage: "with --save: move a global p2p.announce into the one network already saved, so a second can be added"},
				},
				Action: func(ctx context.Context, cmd *ucli.Command) error {
					if cmd.Bool("save") {
						return p2pCreate(ctx, cmd)
					}
					if cmd.Bool("invites") || cmd.Bool("move-announce") {
						return errors.New("p2p: --invites and --move-announce need --save")
					}
					return p2pKey(ctx, cmd, true)
				},
			},
			{
				Name:  "id",
				Usage: "print this node's peer ID in a network",
				Flags: []ucli.Flag{network},
				Action: func(ctx context.Context, cmd *ucli.Command) error {
					return p2pKey(ctx, cmd, false)
				},
			},
			p2pCACommand(network),
			p2pInviteCommand(network),
			p2pJoinCommand(),
			p2pAdmitCommand(network),
			p2pRevokeCommand(network),
			p2pGuardianCommand(network),
			p2pNetworkCommand(network),
			p2pPublishCommand(network),
			p2pBootstrapCommand(network),
			p2pPSKCommand(network),
			p2pStatusCommand(),
			p2pPhoneDialCommand(network),
		},
	}
}

// p2pNetwork is the network named by --network: one in the config, or with a name not
// in it yet, a network with defaults only, so a node can make keys and an admin can
// start a log before the config is written.
func p2pNetwork(ctx context.Context, cmd *ucli.Command) (p2p.Settings, p2p.Network, error) {
	return networkByID(ctx, cmd.String("network"))
}

// networkByID is p2pNetwork for an id the caller already has (the flag, or a request).
func networkByID(ctx context.Context, id string) (p2p.Settings, p2p.Network, error) {
	cfg, _ := config.FromContext[Settings](ctx)
	s := cfg.P2P
	n, err := s.Network(id)
	if err == nil {
		return s, n, nil
	}
	if id == "" {
		return s, n, err
	}
	s.Networks = []p2p.Network{{ID: id}}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		return s, n, errors.Join(fmt.Errorf("p2p: network %q", id), err)
	}
	return s, s.Networks[0], nil
}

// p2pCreate is `ahto p2p init --save`: createNetwork, then the same peer ID text as init.
func p2pCreate(ctx context.Context, cmd *ucli.Command) error {
	res, err := createNetwork(ctx, createParams{ID: cmd.String("network"), Listen: cmd.StringSlice("p2p-listen"), TakesInvites: cmd.Bool("invites"), MoveAnnounce: cmd.Bool("move-announce")})
	if err != nil {
		return err
	}
	w := cmd.Root().Writer
	if _, err = fmt.Fprintf(w, "network: %s\npeer id: %s\nsettings: %s\n", res.Network, res.PeerID, res.Saved); err != nil {
		return err
	}
	if res.MovedAnnounceTo != "" {
		if _, err = fmt.Fprintf(w, "moved the global announce into network %s's own entry\n", res.MovedAnnounceTo); err != nil {
			return err
		}
	}
	if cmd.Bool("invites") {
		_, err = fmt.Fprintf(w, "fingerprint: %s\n\nRestart ahto serve to start it. Then: ahto p2p invite --network %s --bootstrap <multiaddr>/p2p/<id>\n", res.Fingerprint, res.Network)
		return err
	}
	_, err = fmt.Fprint(w, "\nRestart ahto serve to start it. Add the peer ID to another node's p2p.networks[].peers to let it in.\n")
	return err
}

// p2pKey loads, or with create makes, the key of the network named by --network. A
// network not in the config yet may be named, so a node can share its peer ID before
// its config is written.
func p2pKey(ctx context.Context, cmd *ucli.Command, create bool) error {
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	path := s.KeyPath(n)
	_, pid, err := p2p.LoadKey(path, create)
	if err != nil {
		return err
	}
	w := cmd.Root().Writer
	if !create {
		_, err = fmt.Fprintln(w, pid)
		return err
	}
	_, err = fmt.Fprintf(w, "network: %s\npeer id: %s\nkey: %s\n\nAdd it to another node's p2p.networks[].peers to let it in:\n  - id: %s\n    name: <a label>\n", n.ID, pid, path, pid)
	if err == nil && s.Mode == p2p.ModeServer {
		addr := fmt.Sprintf("/ip4/<public ip>/udp/%d/quic-v1/p2p/%s", p2p.DefaultPort, pid)
		if n.PSKFile != "" {
			addr = fmt.Sprintf("/ip4/<public ip>/tcp/%d/p2p/%s", p2p.DefaultPort, pid)
		}
		_, err = fmt.Fprintf(w, "\nOthers bootstrap from this node at its public address, for example:\n  %s\n", addr)
	}
	return err
}
