package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// A gateway on this machine's loopback that runs elsewhere (a container) leaves this machine
// with no network key. An agent set up here then signs in with a key of its own, kept in the
// config folder like a joined gateway's (`ahto identity join`: a key file and its session file
// named after the host): `ahto setup` admits it once, with an admin key (--owner-key) that
// invites it, and mcp-headers and mcp-proxy sign in with it afterwards. The owner key signs
// in nowhere else here, only for a gateway whose peer id and network fingerprint were given
// from outside the listener, and its session ends with the invite: an agent never carries
// the owner's rights (ADR 0062, 2026-12-18).

// gatewayBaseOf is the base URL of the gateway at addr as this machine dials it.
func gatewayBaseOf(cfg Settings, addr string) string {
	if cfg.Protocol.TLS.CertFile != "" {
		return "https://" + addr
	}
	return "http://" + addr
}

// hostAgentKeyFile is the key file of the agent credential g (nil is member) for the gateway
// at base: the file `ahto identity join` keeps for it, with the role's key in its name for
// any role but member.
func hostAgentKeyFile(base string, g *identity.AgentGrants) (string, error) {
	dir, err := identity.RemoteDir()
	if err != nil {
		return "", err
	}
	file, err := identity.DefaultKeyFile(dir, base)
	if err != nil || g == nil || g.Key == "member" {
		return file, err
	}
	return strings.TrimSuffix(file, ".key") + "." + g.Key + ".key", nil
}

// hostAgentHeaders is mcpHeaders for a machine with no network key: the session of the kept
// agent key for the gateway at addr, signing in again with it when the gateway ended it.
// ok is false when no key is kept, which leaves the caller to say how to make one.
func hostAgentHeaders(ctx context.Context, cfg Settings, addr string, g *identity.AgentGrants) (h map[string]string, ok bool, err error) {
	base := gatewayBaseOf(cfg, addr)
	file, err := hostAgentKeyFile(base, g)
	if err != nil || !fileExists(file) {
		return nil, false, nil //nolint:nilerr // no folder or no key: nothing was admitted here
	}
	h, err = remoteHeaders(ctx, base, file)
	var se *identity.StatusError
	if errors.As(err, &se) && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden) {
		return nil, true, plain(fmt.Errorf("the gateway at %s refused this machine's agent key (%s): an owner may have removed it. "+
			"Delete that file and run ahto setup --identity on again to admit a new one", addr, file))
	}
	return h, true, err
}

// hostAdmit is what one admission needs besides the settings: the admin key file (taken from
// --owner-key, or identity.owner_key_file) and the pin of the gateway, both given from outside
// the loopback listener. Anything that holds the port could otherwise name another gateway of
// the network as the audience and pass the owner's signature on to it.
type hostAdmit struct {
	ownerKeyFile string
	peer         string // the gateway's peer id: the audience of its challenges
	network      string // the fingerprint of its network
}

// hostAdmitOf is the admission the flags and the settings ask for: a flag wins over its setting.
func hostAdmitOf(cfg Settings, ownerKey, peer, network string) hostAdmit {
	return hostAdmit{
		ownerKeyFile: cmp.Or(ownerKey, cfg.Identity.OwnerKeyFile),
		peer:         strings.TrimSpace(cmp.Or(peer, cfg.Identity.GatewayPeer)),
		network:      strings.ToLower(strings.TrimSpace(cmp.Or(network, cfg.Identity.GatewayNetwork))),
	}
}

// errNoGatewayPin says how to get the pin the owner key needs before it signs.
func errNoGatewayPin(addr string) error {
	return plain(fmt.Errorf("the owner key signs only for a gateway you name from outside the port at %s, so another gateway behind that port cannot get an owner session: "+
		"pass its peer id, --gateway-peer <id> (run `ahto p2p id --network <n>` where the gateway runs); "+
		"--gateway-network <fingerprint> also pins the network (the `sign-in fingerprint` that `ahto p2p network --network <n>` prints there)", addr))
}

// admitHostAgent is the step of `ahto setup` for a gateway on this machine's loopback with
// no network key here: the admin key signs in once, only for the pinned gateway, and invites
// a key of the agent's own (the role of g, the invite of memberSession's admission), which
// joins and is kept 0600 in the config folder with its session. The owner session ends right
// after the invite. It does nothing when g is the owner's role (nil), this machine has a
// network key, there is no admin key file, or a key is already kept (a key the gateway
// refuses is not admitted again: removing it was somebody's choice).
func admitHostAgent(ctx context.Context, cfg Settings, addr string, g *identity.AgentGrants, pin hostAdmit, say func(string, ...any)) error {
	if g == nil || pin.ownerKeyFile == "" || !protocol.LoopbackAddr(addr) {
		return nil
	}
	if _, _, err := nodeKey(cfg); err == nil {
		return nil // the gateway's own key is here: the helper signs in with it
	}
	base := gatewayBaseOf(cfg, addr)
	file, err := hostAgentKeyFile(base, g)
	if err != nil {
		return err
	}
	dir, _ := identity.RemoteDir()
	if err := identity.EnsurePrivateDir(dir); err != nil {
		return err
	}
	unlock, err := lockAgentKey(ctx, file)
	if err != nil {
		return err
	}
	defer unlock()
	if fileExists(file) {
		say("agent key: %s is kept for %s", file, addr)
		return nil
	}
	if pin.peer == "" {
		return errNoGatewayPin(addr)
	}
	owner, _, err := p2p.LoadEd25519(pin.ownerKeyFile, false)
	if err != nil {
		return plain(fmt.Errorf("the owner key (--owner-key): %w", err))
	}
	// The challenge must name the pinned peer and network before the owner key signs.
	session, fp, err := identity.SignInHTTPNetwork(ctx, base, owner, pin.network, pin.peer)
	switch {
	case errors.Is(err, identity.ErrOtherPeer), errors.Is(err, identity.ErrOtherNetwork):
		named := "--gateway-peer"
		if pin.network != "" {
			named += " and --gateway-network"
		}
		return plain(fmt.Errorf("the gateway at %s is not the one named by %s (%w): the owner key signed nothing", addr, named, err))
	case err != nil:
		return plain(fmt.Errorf("the gateway at %s refused the owner key (it may be revoked, or of another network): %w", addr, err))
	}
	if pin.network == "" {
		// Only the peer was pinned: show the network the challenge named, to compare with the
		// `sign-in fingerprint` of `ahto p2p network` on the gateway's machine. Public, never a key.
		say("network: signed in to the network with sign-in fingerprint %s (pin it with --gateway-network)", fp)
	}
	var inv identityv1.CreateInviteResponse
	_, err = identity.CallJSON(ctx, http.MethodPost, base+"/v1/identity/invites", session,
		&identityv1.CreateInviteRequest{Role: g.Role(), Grants: g.Grants, Ttl: durationpb.New(time.Minute)}, &inv)
	// The owner session ends with the invite, whatever the invite answered.
	_, outErr := identity.CallJSON(ctx, http.MethodPost, base+"/v1/identity/signout", session, &identityv1.SignOutRequest{}, &identityv1.SignOutResponse{})
	if err != nil {
		var se *identity.StatusError
		if errors.As(err, &se) && se.Status == http.StatusForbidden {
			return plain(fmt.Errorf("the owner key is not an admin of the network at %s, so it cannot admit the agent's key: "+
				"use an admin key of that network (docs/identity.md#locked-out-of-the-cli) as --owner-key", addr))
		}
		return plain(fmt.Errorf("could not invite the agent key: %w", err))
	}
	if outErr != nil {
		say("owner session: signing out failed (%v); it ends by itself when it expires", outErr)
	}
	joined, err := joinHostAgent(ctx, base, file, inv.GetToken(), pin)
	switch {
	case err != nil && !joined:
		_ = os.Remove(file)
		_ = os.Remove(identity.PeerFile(file))
		return plain(fmt.Errorf("could not admit the agent key: %w", err))
	case err != nil:
		// The gateway holds this credential now: deleting the key would leave it admitted with
		// no one to use it. Keep it; the next run signs in with it.
		return plain(fmt.Errorf("the agent key was admitted at %s but its first sign-in failed: %w; the key is kept in %s, run ahto setup --identity on again to sign in with it", addr, err, file))
	}
	say("agent key: admitted at %s with the %s grants, kept 0600 in %s; the owner key signed in once for the invite, its session ended, and it signs in nowhere else", addr, g.Key, file)
	return nil
}

// joinHostAgent makes the key file, pins the gateway's peer id beside it (the pin, never what
// the listener reported), joins with the invite and keeps the first session, as `ahto identity
// join` does. joined says the gateway took the key: from then on a failure leaves it admitted.
func joinHostAgent(ctx context.Context, base, file, token string, pin hostAdmit) (joined bool, err error) {
	for _, old := range []string{identity.PeerFile(file), identity.SessionFile(file)} {
		if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	k, _, err := p2p.LoadEd25519(file, true)
	if err != nil {
		return false, err
	}
	if err := identity.StorePeer(file, pin.peer); err != nil {
		return false, err
	}
	if _, err := identity.JoinHTTP(ctx, base, k, token, "", pin.peer); err != nil {
		return false, err
	}
	s, err := identity.SignInHTTP(ctx, base, k, pin.network, pin.peer)
	if err != nil {
		return true, err
	}
	return true, identity.SaveSession(file, s)
}
