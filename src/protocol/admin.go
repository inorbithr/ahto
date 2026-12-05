package protocol

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/internal/loopback"
)

// DefaultAdminListen is the address the container image gives protocol.admin_listen.
const DefaultAdminListen = "127.0.0.1:8081"

// NewAdmin is the admin gateway (RFC 0014, 2026-12-05 note): a second gateway on the
// loopback address listen that serves only the local services in locals and nothing
// else, for a gateway that has protocol.allow_remote and no sign-in. That gateway leaves
// those services out of its main port, because a proxy, a sidecar or a port mapping makes
// every caller of it look local. This one has no proxy in front: only a process in the
// network namespace of the node reaches 127.0.0.1, which is the trust of the local admin
// who can run `docker exec`. It refuses a non-loopback listen address, never allows
// remote callers, has no web app, and its catalog holds the rpcs of locals only. Serve it
// with Serve. A non-empty writeToken is the gateway's write token (protocol.write_token):
// every write needs it in the Ahto-Write header, for a pod that runs a sidecar. Empty
// keeps the loopback boundary alone. The image and the chart never publish its port.
func NewAdmin(ctx context.Context, listen, version, writeToken string, log zerolog.Logger, locals ...Local) (*Gateway, error) {
	if len(locals) == 0 {
		return nil, errors.New("protocol: the admin gateway needs a service to serve")
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, fmt.Errorf("protocol.admin_listen %q: %w", listen, err)
	}
	if !loopback.Host(host) {
		return nil, fmt.Errorf("protocol.admin_listen %q is not a loopback address; the admin listener is never open to the network", listen)
	}
	allow := make([]string, len(locals))
	for i, l := range locals {
		allow[i] = l.Name + ".*"
	}
	return New(ctx, Settings{Listen: listen, Rpcs: Policy{Allow: allow}, WriteToken: writeToken}, Options{Version: version, Logger: log, Local: locals})
}
