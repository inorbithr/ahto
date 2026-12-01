package firecracker

import (
	"context"
	"fmt"
	"io/fs"
	"net/url"

	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/wire"
)

// guest is the part of a sandbox the guest agent serves: commands and files. The
// provider's microVM and the sandbox host's client (Remote) both embed it, so a sandbox
// run through the host sends exactly the requests a local one sends.
type guest struct {
	agent wire.Client
	proxy string // the guest's proxy URL; empty without egress
}

// noProxy is the guest's NO_PROXY: only the loopback names.
const noProxy = "127.0.0.1,localhost"

// proxyURL is the guest's proxy URL for a gate with token: the guest's proxy address,
// which the guest's init forwards to the host's EgressPort.
func proxyURL(token string) string {
	return (&url.URL{Scheme: "http", User: url.UserPassword("ahto", token), Host: wire.ProxyAddr}).String()
}

// openGate starts the egress gate for eg under ctx. It returns the gate, the host:port
// it listens on, and the guest's proxy URL. The provider runs it next to the microVM; a
// gateway that uses a sandbox host runs it in its own process, so the gate, its rules
// and its report stay with the gateway and the host only relays bytes.
func openGate(ctx context.Context, eg *sandbox.Egress) (gate *egress.Server, addr, proxy string, err error) {
	gate, err = egress.StartGate(ctx, egress.Gate{Hosts: eg.Hosts, Ports: eg.Ports, Decided: eg.Report, Route: eg.Route})
	if err != nil {
		return nil, "", "", fmt.Errorf("firecracker: egress gate: %w", err)
	}
	u, err := url.Parse(gate.URL())
	if err != nil {
		gate.Close()
		return nil, "", "", fmt.Errorf("firecracker: egress gate: %w", err)
	}
	return gate, u.Host, proxyURL(gate.Token()), nil
}

// Exec runs req in the guest. With egress, the proxy variables are added to req.Env, and
// the loopback names skip the proxy: a client sends an Egress.Route request straight to
// the proxy's address, which a proxy client would wrap in a CONNECT the gate refuses.
func (g *guest) Exec(ctx context.Context, req sandbox.ExecRequest, emit func(sandbox.Event)) (int, error) {
	if err := req.Validate(); err != nil {
		return 0, err
	}
	if g.proxy != "" {
		req.Env = sandbox.WithEnv(req.Env,
			"HTTPS_PROXY="+g.proxy, "HTTP_PROXY="+g.proxy, "https_proxy="+g.proxy, "http_proxy="+g.proxy,
			"NO_PROXY="+noProxy, "no_proxy="+noProxy)
	}
	return g.agent.Exec(ctx, req, emit)
}

// CopyIn writes data to path in the guest.
func (g *guest) CopyIn(ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	if _, err := sandbox.CleanPath(path); err != nil {
		return err
	}
	return g.agent.Put(ctx, path, data, mode)
}

// CopyOut reads path from the guest.
func (g *guest) CopyOut(ctx context.Context, path string) ([]byte, error) {
	if _, err := sandbox.CleanPath(path); err != nil {
		return nil, err
	}
	return g.agent.Get(ctx, path)
}
