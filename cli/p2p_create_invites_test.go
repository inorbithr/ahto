package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// errMeta is the ErrorInfo metadata of a failed call.
func errMeta(err error) map[string]string {
	for _, d := range status.Convert(err).Details() {
		if ei, ok := d.(*errdetails.ErrorInfo); ok {
			return ei.GetMetadata()
		}
	}
	return nil
}

// inviteNode is a node whose saved file holds the given YAML.
func inviteNode(t *testing.T, saved string) (node *p2p.Server, dir, savedPath string) {
	t.Helper()
	dir = t.TempDir()
	cfgPath := filepath.Join(dir, "node.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(dir, "p2p")))
	savedPath = filepath.Join(dir, "saved.yaml")
	writeConfig(t, savedPath, saved)
	t.Setenv(EnvPrefix+"SETTINGS_FILE", savedPath)
	return p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath))), dir, savedPath
}

func caFiles(dir, id string) []string {
	var got []string
	for _, f := range []string{id + ".ca.key", id + ".members"} {
		if _, err := os.Stat(filepath.Join(dir, "p2p", f)); err == nil {
			got = append(got, f)
		}
	}
	return got
}

// takes_invites makes the CA key, the log's genesis and the ca line, so CreateInvite works at
// once, and ListNetworks says this node holds the CA key.
func TestP2PCreateNetworkTakesInvites(t *testing.T) {
	node, dir, saved := inviteNode(t, "protocol:\n  listen: 127.0.0.1:18099\n")
	res, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "studio", TakesInvites: true})
	if err != nil || !res.GetTakesInvites() || res.GetFingerprint() == "" || res.GetPeerId() == "" {
		t.Fatalf("CreateNetwork: %v %v", res, err)
	}
	b, _ := os.ReadFile(saved)
	if !strings.Contains(string(b), "ca: ed25519:") {
		t.Errorf("saved file has no ca line:\n%s", b)
	}
	boot := "/ip4/203.0.113.9/udp/4001/quic-v1/p2p/" + res.GetPeerId()
	inv, err := node.CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{Network: "studio", Bootstrap: []string{boot}})
	if err != nil || inv.GetInvite() == "" || inv.GetFingerprint() != res.GetFingerprint() {
		t.Fatalf("CreateInvite right after: %v %v", inv, err)
	}
	list, err := node.ListNetworks(t.Context(), &p2pv1.ListNetworksRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, n := range list.GetNetworks() {
		if n.GetId() == "studio" {
			found = true
			if !n.GetHoldsCaKey() || n.GetAdmission() != "members" {
				t.Errorf("ListNetworks: %v", n)
			}
		}
	}
	if !found {
		t.Errorf("ListNetworks lacks the network: %v", list)
	}
	if len(caFiles(dir, "studio")) == 0 {
		t.Errorf("no CA files in %s", dir)
	}
}

// A failure after the CA step removes the CA key and the log it made.
func TestP2PCreateNetworkFailureLeavesNoCA(t *testing.T) {
	node, dir, saved := inviteNode(t, "p2p:\n  announce: [/ip4/203.0.113.5/tcp/4001]\n")
	if _, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "first"}); err != nil {
		t.Fatal(err)
	}
	// The second network is refused by the settings check, after the CA and genesis were made.
	_, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "second", TakesInvites: true})
	if status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonSettingsInvalid {
		t.Fatalf("second create: %v", err)
	}
	if got := caFiles(dir, "second"); len(got) != 0 {
		t.Errorf("a failed create left %v", got)
	}
	if b, _ := os.ReadFile(saved); strings.Contains(string(b), "second") {
		t.Errorf("the refused network was saved:\n%s", b)
	}
	if !strings.Contains(err.Error(), "node key was kept") {
		t.Errorf("message does not say the node key was kept: %v", err)
	}
}

// A global p2p.announce with one network saved is refused with can_move_announce; with
// move_announce it moves into that network's entry, the saved file passes the check, and with
// two networks it is refused with no such offer.
func TestP2PCreateNetworkMovesAnnounce(t *testing.T) {
	node, _, saved := inviteNode(t, "p2p:\n  announce: [/ip4/203.0.113.5/tcp/4001]\n")
	if _, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "first"}); err != nil {
		t.Fatal(err)
	}
	_, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "second"})
	if status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonSettingsInvalid ||
		errMeta(err)["can_move_announce"] != "true" || !strings.Contains(err.Error(), "p2p.announce") {
		t.Fatalf("without move_announce: %v (meta %v)", err, errMeta(err))
	}
	res, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "second", MoveAnnounce: true})
	if err != nil || res.GetMovedAnnounceTo() != "first" {
		t.Fatalf("with move_announce: %v %v", res, err)
	}
	b, _ := os.ReadFile(saved)
	var doc struct {
		P2P struct {
			Announce []string `yaml:"announce"`
			Networks []struct {
				ID       string   `yaml:"id"`
				Announce []string `yaml:"announce"`
			} `yaml:"networks"`
		} `yaml:"p2p"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.P2P.Announce) != 0 || len(doc.P2P.Networks) != 2 || doc.P2P.Networks[0].ID != "first" ||
		len(doc.P2P.Networks[0].Announce) != 1 || len(doc.P2P.Networks[1].Announce) != 0 {
		t.Errorf("saved file:\n%s", b)
	}
	// The saved file now loads: a third network with no announce to move is added.
	if _, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "third"}); err != nil {
		t.Errorf("third create on the moved file: %v", err)
	}

	// Two networks and a global announce: the settings do not hold, and no move is offered.
	// (The node is made on a valid file, which is then edited by hand into the invalid one.)
	node2, _, saved2 := inviteNode(t, "p2p:\n  networks:\n    - id: a\n      listen: [/ip4/0.0.0.0/tcp/4101]\n    - id: b\n      listen: [/ip4/0.0.0.0/tcp/4102]\n")
	writeConfig(t, saved2, "p2p:\n  announce: [/ip4/203.0.113.5/tcp/4001]\n  networks:\n    - id: a\n      listen: [/ip4/0.0.0.0/tcp/4101]\n    - id: b\n      listen: [/ip4/0.0.0.0/tcp/4102]\n")
	for _, move := range []bool{false, true} {
		_, err = node2.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "c", MoveAnnounce: move})
		if status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonSettingsInvalid || errMeta(err)["can_move_announce"] != "" {
			t.Errorf("two networks, move_announce=%v: %v (meta %v)", move, err, errMeta(err))
		}
	}
}

// A second network that finds no free port answers FAILED_PRECONDITION no_free_port and names
// the ports tried.
func TestP2PCreateNetworkNoFreePort(t *testing.T) {
	node, _, _ := inviteNode(t, "p2p:\n  mode: server\n  networks:\n    - id: a\n")
	old := freePorts
	t.Cleanup(func() { freePorts = old })
	freePorts = func(p2p.Settings, bool) ([]string, error) {
		return nil, errors.New("p2p: no free port to listen on (tried 4001, 4002)")
	}
	_, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "b"})
	if status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonNoFreePort || !strings.Contains(err.Error(), "4001, 4002") {
		t.Errorf("no free port: %v (reason %q)", err, protocol.Reason(err))
	}
}

// `ahto p2p init --save --invites` runs the same function, and --move-announce moves the announce.
func TestP2PInitInvitesFlag(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(dir, "p2p")))
	saved := filepath.Join(dir, "saved.yaml")
	writeConfig(t, saved, "p2p:\n  announce: [/ip4/203.0.113.5/tcp/4001]\n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	ahto := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := New("test")
		cmd.Writer, cmd.ErrWriter = &out, &out
		err := cmd.Run(t.Context(), append([]string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p", "init"}, args...))
		return out.String(), err
	}
	out, err := ahto("--save", "--invites", "--network", "one")
	if err != nil || !strings.Contains(out, "fingerprint: ") {
		t.Fatalf("init --invites: %q %v", out, err)
	}
	if got := caFiles(dir, "one"); len(got) != 2 {
		t.Errorf("CA files: %v", got)
	}
	if _, err := ahto("--save", "--network", "two"); err == nil || !strings.Contains(err.Error(), "p2p.announce") {
		t.Errorf("second without --move-announce: %v", err)
	}
	out, err = ahto("--save", "--move-announce", "--network", "two")
	if err != nil || !strings.Contains(out, "moved the global announce into network one") {
		t.Errorf("--move-announce: %q %v", out, err)
	}
	if _, err := ahto("--invites", "--network", "x"); err == nil {
		t.Error("--invites without --save was taken")
	}
}

// Two creates of one id at once: one wins, the other answers ALREADY_EXISTS, and the loser's
// rollback leaves the winner's CA key and genesis in place.
func TestP2PCreateNetworkConcurrentKeepsWinnersCA(t *testing.T) {
	node, dir, _ := inviteNode(t, "protocol:\n  listen: 127.0.0.1:18099\n")
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, 2)
	resp := make([]*p2pv1.CreateNetworkResponse, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resp[i], errs[i] = node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "studio", TakesInvites: true})
		}()
	}
	close(start)
	wg.Wait()
	var won *p2pv1.CreateNetworkResponse
	for i := range errs {
		switch {
		case errs[i] == nil:
			if won != nil {
				t.Fatal("both creates won")
			}
			won = resp[i]
		case status.Code(errs[i]) != codes.AlreadyExists:
			t.Errorf("loser: %v", errs[i])
		}
	}
	if won == nil {
		t.Fatalf("no create won: %v", errs)
	}
	if got := caFiles(dir, "studio"); len(got) != 2 {
		t.Errorf("after the loser's rollback the CA files are %v", got)
	}
	boot := "/ip4/203.0.113.9/udp/4001/quic-v1/p2p/" + won.GetPeerId()
	if inv, err := node.CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{Network: "studio", Bootstrap: []string{boot}}); err != nil || inv.GetFingerprint() != won.GetFingerprint() {
		t.Errorf("CreateInvite after the race: %v %v", inv, err)
	}
}

// initCA undoes only what its own call made: a second call that found the key and the
// genesis there removes nothing.
func TestInitCAUndoesOnlyWhatItMade(t *testing.T) {
	dir := t.TempDir()
	s := p2p.Settings{Dir: dir}
	s.Networks = []p2p.Network{{ID: "studio"}}
	s.SetDefaults()
	n := s.Networks[0]
	first, err := initCA(s, n, "", "")
	if err != nil || !first.madeKey || !first.madeLog {
		t.Fatalf("first: %+v %v", first, err)
	}
	second, err := initCA(s, n, "", "")
	if err != nil || second.madeKey || second.madeLog {
		t.Fatalf("second: %+v %v", second, err)
	}
	second.Undo()
	for _, f := range []string{first.KeyPath, first.LogPath} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("the second call's undo removed %s", f)
		}
	}
	first.Undo()
	if _, err := os.Stat(first.KeyPath); err == nil {
		t.Error("the first call's undo left the key")
	}
}

// A pauses between making the CA and saving; B, started then, waits for A's lock instead of
// racing it. A wins, B answers ALREADY_EXISTS, and the network's CA works.
func TestP2PCreateNetworkLocksFromCAToSave(t *testing.T) {
	node, dir, _ := inviteNode(t, "protocol:\n  listen: 127.0.0.1:18099\n")
	paused, release := make(chan struct{}), make(chan struct{})
	afterInitCA = func() {
		afterInitCA = nil // only A pauses
		close(paused)
		<-release
	}
	t.Cleanup(func() { afterInitCA = nil })
	var aRes *p2pv1.CreateNetworkResponse
	var aErr, bErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		aRes, aErr = node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "studio", TakesInvites: true})
	}()
	<-paused
	bDone := make(chan struct{})
	go func() {
		defer close(bDone)
		_, bErr = node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "studio", TakesInvites: true})
	}()
	select {
	case <-bDone:
		t.Fatal("B ran while A held the network")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	<-done
	<-bDone
	if aErr != nil || status.Code(bErr) != codes.AlreadyExists {
		t.Fatalf("A: %v, B: %v", aErr, bErr)
	}
	if got := caFiles(dir, "studio"); len(got) != 2 {
		t.Errorf("CA files %v", got)
	}
	boot := "/ip4/203.0.113.9/udp/4001/quic-v1/p2p/" + aRes.GetPeerId()
	if _, err := node.CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{Network: "studio", Bootstrap: []string{boot}}); err != nil {
		t.Errorf("CreateInvite: %v", err)
	}
}

// A create in another process saved the network between A's CA step and A's undo: A's undo
// finds the saved settings name the network with the CA, and keeps the files.
func TestUndoKeepsACASavedByAnother(t *testing.T) {
	node, dir, _ := inviteNode(t, "protocol:\n  listen: 127.0.0.1:18099\n")
	cfgPath := filepath.Join(dir, "node.yaml")
	ctx := ctxOf(t, cfgPath)
	s, n, err := networkByID(ctx, "studio")
	if err != nil {
		t.Fatal(err)
	}
	a, err := initCA(s, n, "", "") // A made the files...
	if err != nil || !a.madeKey || !a.madeLog {
		t.Fatalf("A: %+v %v", a, err)
	}
	res, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "studio", TakesInvites: true}) // ...B saved
	if err != nil {
		t.Fatal(err)
	}
	if note := undoUnlessSaved(ctx, a, "studio"); note != "" { // ...and A's save failed
		t.Errorf("note %q", note)
	}
	if got := caFiles(dir, "studio"); len(got) != 2 {
		t.Errorf("A's undo took B's CA: %v", got)
	}
	boot := "/ip4/203.0.113.9/udp/4001/quic-v1/p2p/" + res.GetPeerId()
	if _, err := node.CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{Network: "studio", Bootstrap: []string{boot}}); err != nil {
		t.Errorf("CreateInvite: %v", err)
	}
}

// A saved file that cannot be read or parsed is no proof the CA is unused: a failed create
// keeps the CA key and the genesis, and says so in the error.
func TestFailedCreateKeepsCAWhenSavedFileUnreadable(t *testing.T) {
	for name, garble := range map[string]func(t *testing.T, saved string){
		"garbled": func(t *testing.T, saved string) { writeConfig(t, saved, "p2p: [unclosed\n  - : :\n") },
		"unreadable": func(t *testing.T, saved string) {
			if err := os.Remove(saved); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(saved, 0o700); err != nil { // reading a directory fails
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			node, dir, saved := inviteNode(t, "protocol:\n  listen: 127.0.0.1:18099\n")
			garble(t, saved) // after the node's settings loaded
			_, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "studio", TakesInvites: true})
			if err == nil || !strings.Contains(err.Error(), "were kept") || !strings.Contains(err.Error(), "studio.ca.key") {
				t.Fatalf("the error does not say the CA was kept: %v", err)
			}
			if got := caFiles(dir, "studio"); len(got) != 2 {
				t.Errorf("a failed create with an unreadable saved file left %v", got)
			}
		})
	}
}

// identity_authority makes the network the identity authority: authority.member is saved and the
// founding log is written, so the gateway mounts identity at its next start, and the restart
// reason of an identity call says so. Another saved authority, or no takes_invites, leaves the
// network as without the flag and the response says why.
func TestP2PCreateNetworkIdentityAuthority(t *testing.T) {
	node, dir, saved := inviteNode(t, "protocol:\n  listen: 127.0.0.1:18099\n")
	res, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "studio", TakesInvites: true, IdentityAuthority: true})
	if err != nil || !res.GetIdentityAuthority() || res.GetIdentityAuthorityReason() != "" {
		t.Fatalf("CreateNetwork: %v %v", res, err)
	}
	b, _ := os.ReadFile(saved)
	if !strings.Contains(string(b), "member: true") {
		t.Fatalf("saved file has no authority.member:\n%s", b)
	}
	genesis := filepath.Join(dir, "p2p", "studio.authority", "genesis")
	if _, err := os.Stat(genesis); err != nil {
		t.Fatalf("no founding log: %v", err)
	}
	// The saved settings load, the network is the one authority, and the founding log reads.
	cfg, _, err := reloadSettings(ctxOf(t, filepath.Join(dir, "node.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	n, err := cfg.P2P.Network("studio")
	if err != nil || !n.Authority.Member {
		t.Fatalf("reloaded network: %+v %v", n, err)
	}
	l, err := p2p.LoadLogV2(cfg.P2P.GenesisPath(n), "studio", nil)
	if err != nil || l.Len() == 0 {
		t.Fatalf("founding log: %v len %d", err, l.Len())
	}
	// A second network asks too: it is made, is no authority, and the reason names the first.
	res, err = node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "dogfood", TakesInvites: true, IdentityAuthority: true, Listen: []string{"/ip4/0.0.0.0/udp/4102/quic-v1", "/ip4/0.0.0.0/tcp/4102"}})
	if err != nil || res.GetIdentityAuthority() || res.GetIdentityAuthorityReason() != ReasonAuthorityExists+"studio" || !res.GetTakesInvites() {
		t.Fatalf("second create: %v %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "p2p", "dogfood.authority")); err == nil {
		t.Error("a network that is not the authority got an authority folder")
	}
	b, _ = os.ReadFile(saved)
	if strings.Count(string(b), "member: true") != 1 {
		t.Errorf("want one authority.member:\n%s", b)
	}
	// Without takes_invites there is no CA to found with.
	res, err = node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "plain", IdentityAuthority: true, Listen: []string{"/ip4/0.0.0.0/udp/4103/quic-v1", "/ip4/0.0.0.0/tcp/4103"}})
	if err != nil || res.GetIdentityAuthority() || res.GetIdentityAuthorityReason() != ReasonAuthorityNeedsInvites {
		t.Fatalf("plain create: %v %v", res, err)
	}
}

// The default is today's behaviour: takes_invites alone writes no authority.member and no founding log.
func TestP2PCreateNetworkDefaultIsNoAuthority(t *testing.T) {
	node, dir, saved := inviteNode(t, "protocol:\n  listen: 127.0.0.1:18099\n")
	res, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "studio", TakesInvites: true})
	if err != nil || res.GetIdentityAuthority() || res.GetIdentityAuthorityReason() != "" {
		t.Fatalf("CreateNetwork: %v %v", res, err)
	}
	if b, _ := os.ReadFile(saved); strings.Contains(string(b), "authority") {
		t.Errorf("saved file names an authority:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "p2p", "studio.authority")); err == nil {
		t.Error("an authority folder was made")
	}
}

// A failure after the founding removes the founding log and folder this call made, with the CA.
func TestP2PCreateNetworkAuthorityFailureUndoes(t *testing.T) {
	node, dir, saved := inviteNode(t, "p2p:\n  announce: [/ip4/203.0.113.5/tcp/4001]\n")
	if _, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "first"}); err != nil {
		t.Fatal(err)
	}
	// Refused by the settings check after the CA and the founding were made.
	_, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "second", TakesInvites: true, IdentityAuthority: true})
	if protocol.Reason(err) != ReasonSettingsInvalid {
		t.Fatalf("second create: %v", err)
	}
	if got := caFiles(dir, "second"); len(got) != 0 {
		t.Errorf("a failed create left %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "p2p", "second.authority")); err == nil {
		t.Error("a failed create left the authority folder")
	}
	if b, _ := os.ReadFile(saved); strings.Contains(string(b), "second") {
		t.Errorf("the refused network was saved:\n%s", b)
	}
}

// Two creates that both ask for the authority: the one that saves second is refused with the
// reason of the up-front check, not settings_invalid, and leaves nothing behind.
func TestP2PCreateNetworkAuthorityRace(t *testing.T) {
	node, dir, saved := inviteNode(t, "protocol:\n  listen: 127.0.0.1:18099\n")
	afterInitCA = func() {
		afterInitCA = nil // only the first create pauses; this other one saves first
		// Directly, not through the service: the service holds its own lock for the paused call.
		if _, err := createNetwork(ctxOf(t, filepath.Join(dir, "node.yaml")), createParams{ID: "winner", TakesInvites: true, Authority: true, Listen: []string{"/ip4/0.0.0.0/udp/4104/quic-v1", "/ip4/0.0.0.0/tcp/4104"}}); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { afterInitCA = nil })
	_, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "loser", TakesInvites: true, IdentityAuthority: true})
	if status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonAuthorityRaced {
		t.Fatalf("loser: %v (reason %q)", err, protocol.Reason(err))
	}
	if got := caFiles(dir, "loser"); len(got) != 0 {
		t.Errorf("the loser left %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "p2p", "loser.authority")); err == nil {
		t.Error("the loser left its authority folder")
	}
	if b, _ := os.ReadFile(saved); strings.Contains(string(b), "loser") || strings.Count(string(b), "member: true") != 1 {
		t.Errorf("saved file:\n%s", b)
	}
}
