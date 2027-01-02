package cli

import (
	"context"
	"net"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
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

// adminWriteToken is the optional write token of the admin gateway (#937): only an
// explicit protocol.write_token, never the one minted for the main port, so it is off
// unless the operator sets it and a sidecar in the pod keeps working as before.
func adminWriteToken(cfg Settings) string {
	return cfg.Protocol.WriteToken
}

// serveAdmin runs the admin gateway beside the main one: loopback only, P2PService only.
// A port that is taken only costs the admin listener, never the gateway, so it logs and
// goes on. The returned func waits for it to stop.
func serveAdmin(ctx context.Context, cmd *ucli.Command, who *signIn, net *p2p.Server) func() {
	cfg, _ := config.FromContext[Settings](ctx)
	addr := adminAddr(cfg, who.on())
	if addr == "" {
		return func() {}
	}
	local, err := net.Local()
	if err == nil {
		var g *protocol.Gateway
		if g, err = protocol.NewAdmin(ctx, addr, cmd.Root().Version, adminWriteToken(cfg), log.Logger, local); err == nil {
			ctx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			who.left = append(who.left, func() { // with sign-in on, the main port answers for it
				// The server waits for open requests, the one that turned sign-in on among them, so what
				// comes until it is closed is refused here.
				g.SwitchIdentity(ctx, protocol.Identity{Authorize: refuseSignInOn})
				cancel()
			})
			go func() {
				defer close(done)
				defer cancel()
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

// refuseSignInOn is the answer of the admin gateway once sign-in is on: it has none itself.
func refuseSignInOn(*protocol.Caller, *transcode.Rpc, proto.Message) (string, error) {
	return "", protocol.ReasonStatus(codes.Unauthenticated, protocol.ReasonIdentitySwitched, "sign-in is on at this gateway: sign in at its main port", nil)
}

// withP2PGateway is withGateway for P2PService. Without --listen and with
// protocol.allow_remote it asks the admin gateway on loopback first (the main port leaves
// P2PService out when it has no sign-in); when nothing listens there (sign-in is on, or
// the admin listener is off) it asks the main gateway as withGateway does.
func withP2PGateway[C any](ctx context.Context, cmd *ucli.Command, newClient func(grpc.ClientConnInterface) C, fn func(context.Context, C) error) error {
	cfg, _ := config.FromContext[Settings](ctx)
	if addr := adminAddr(cfg, false); addr != "" && !gatewayDialed(cmd) {
		if h, p, err := net.SplitHostPort(addr); err == nil {
			err = callGateway(ctx, cfg, net.JoinHostPort(h, p), false, adminWriteToken(cfg), newClient, fn)
			if status.Code(err) != codes.Unavailable {
				return plain(err)
			}
		}
	}
	return withGateway(ctx, cmd, newClient, fn)
}
