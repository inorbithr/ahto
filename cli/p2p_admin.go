package cli

import (
	"context"
	"net"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// adminAddr is where the admin gateway listens (protocol.admin_listen), or "" when it is
// off or not wanted: it exists only with protocol.allow_remote and no sign-in, the one
// case where the main port leaves P2PService out (atlas/rfc/0014, note of 2026-12-05).
func adminAddr(cfg Settings, identity bool) string {
	a := cfg.Protocol.AdminListen
	if a == "" || a == protocol.AdminOff || cfg.Public || identity || !cfg.Protocol.AllowRemote {
		return ""
	}
	return a
}

// adminWriteToken is the optional write token of the admin gateway (#937): the one
// resolveWriteToken gives, which with allow_remote is only an explicit protocol.write_token
// (nothing is minted for a remote gateway), so it is off unless the operator sets it.
func adminWriteToken(cfg Settings) string {
	t, _ := resolveWriteToken(cfg, false)
	return t
}

// serveAdmin runs the admin gateway beside the main one: loopback only, P2PService only.
// A port that is taken only costs the admin listener, never the gateway, so it logs and
// goes on. The returned func waits for it to stop.
func serveAdmin(ctx context.Context, cmd *ucli.Command, m *member, net *p2p.Server) func() {
	cfg, _ := config.FromContext[Settings](ctx)
	addr := adminAddr(cfg, m != nil)
	if addr == "" {
		return func() {}
	}
	if net == nil { // p2p is off: the service says so, as on the main port
		net = p2p.NewServer(nil, nil).WithOps(p2pOps(ctx))
	}
	local, err := net.Local()
	if err == nil {
		var g *protocol.Gateway
		if g, err = protocol.NewAdmin(ctx, addr, cmd.Root().Version, adminWriteToken(cfg), log.Logger, local); err == nil {
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer g.Close()
				if err := protocol.Serve(ctx, g); err != nil {
					log.Warn().Err(err).Str("addr", addr).Msg("the admin listener stopped; `ahto p2p status` falls back to the main port")
				}
			}()
			return func() { <-done }
		}
	}
	log.Warn().Err(err).Str("addr", addr).Msg("the admin listener is off; `ahto p2p status` falls back to the main port")
	return func() {}
}

// withP2PGateway is withGateway for P2PService. Without --gateway and with
// protocol.allow_remote it asks the admin gateway on loopback first (the main port leaves
// P2PService out when it has no sign-in); when nothing listens there (sign-in is on, or
// the admin listener is off) it asks the main gateway as withGateway does.
func withP2PGateway[C any](ctx context.Context, cmd *ucli.Command, newClient func(grpc.ClientConnInterface) C, fn func(context.Context, C) error) error {
	cfg, _ := config.FromContext[Settings](ctx)
	if addr := adminAddr(cfg, false); addr != "" && cmd.String("gateway") == "" {
		if h, p, err := net.SplitHostPort(addr); err == nil {
			actx := ctx
			if t := adminWriteToken(cfg); t != "" {
				actx = metadata.AppendToOutgoingContext(ctx, protocol.WriteHeader, t)
			}
			err = callGateway(actx, cfg, net.JoinHostPort(h, p), false, newClient, fn)
			if status.Code(err) != codes.Unavailable {
				return plain(err)
			}
		}
	}
	return withGateway(ctx, cmd, newClient, fn)
}
