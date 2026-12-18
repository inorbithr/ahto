package cli

import (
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
// named after the host): `ahto setup` admits it once, with identity.owner_key_file as the admin
// that invites it, and mcp-headers and mcp-proxy sign in with it afterwards. The owner key
// signs in nowhere else here: an agent never carries the owner's rights (ADR 0062, 2026-12-18).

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

// admitHostAgent is the step of `ahto setup` for a gateway on this machine's loopback with
// no network key here: identity.owner_key_file signs in once as the admin and invites a key
// of the agent's own (the role of g, the invite of memberSession's admission), which joins
// and is kept 0600 in the config folder with its session. It does nothing when g is the
// owner's role (nil), this machine has a network key, there is no owner key file, or a key
// is already kept (a key the gateway refuses is not admitted again: removing it was
// somebody's choice).
func admitHostAgent(ctx context.Context, cfg Settings, addr string, g *identity.AgentGrants, say func(string, ...any)) error {
	if g == nil || cfg.Identity.OwnerKeyFile == "" || !protocol.LoopbackAddr(addr) {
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
	owner, _, err := p2p.LoadEd25519(cfg.Identity.OwnerKeyFile, false)
	if err != nil {
		return plain(fmt.Errorf("identity.owner_key_file: %w", err))
	}
	audience, err := identity.AudienceHTTP(ctx, base)
	if err != nil {
		return plain(fmt.Errorf("could not ask the gateway at %s: %w", addr, err))
	}
	session, err := identity.SignInHTTP(ctx, base, owner, "", audience)
	if err != nil {
		return plain(fmt.Errorf("the gateway at %s refused the key in identity.owner_key_file (it may be revoked, or of another network): %w", addr, err))
	}
	var inv identityv1.CreateInviteResponse
	if _, err := identity.CallJSON(ctx, http.MethodPost, base+"/v1/identity/invites", session,
		&identityv1.CreateInviteRequest{Role: g.Role(), Grants: g.Grants, Ttl: durationpb.New(time.Minute)}, &inv); err != nil {
		var se *identity.StatusError
		if errors.As(err, &se) && se.Status == http.StatusForbidden {
			return plain(fmt.Errorf("the key in identity.owner_key_file is not an admin of the network at %s, so it cannot admit the agent's key: "+
				"bind an admin key there (docs/identity.md#locked-out-of-the-cli) and set identity.owner_key_file to it", addr))
		}
		return plain(fmt.Errorf("could not invite the agent key: %w", err))
	}
	if err := joinHostAgent(ctx, base, file, inv.GetToken(), audience); err != nil {
		_ = os.Remove(file)
		return plain(fmt.Errorf("could not admit the agent key: %w", err))
	}
	say("agent key: admitted at %s with the %s grants, kept 0600 in %s; the owner key signed in once for the invite and signs in nowhere else", addr, g.Key, file)
	return nil
}

// joinHostAgent makes the key file, joins with the invite, pins the gateway's peer id and
// keeps the first session, as `ahto identity join` does.
func joinHostAgent(ctx context.Context, base, file, token, audience string) error {
	for _, old := range []string{identity.PeerFile(file), identity.SessionFile(file)} {
		if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	k, _, err := p2p.LoadEd25519(file, true)
	if err != nil {
		return err
	}
	if _, err := identity.JoinHTTP(ctx, base, k, token, "", audience); err != nil {
		return err
	}
	if err := identity.StorePeer(file, audience); err != nil {
		return err
	}
	s, err := identity.SignInHTTP(ctx, base, k, "", audience)
	if err != nil {
		return err
	}
	return identity.SaveSession(file, s)
}
