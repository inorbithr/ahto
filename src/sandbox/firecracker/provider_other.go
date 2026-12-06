//go:build !linux

package firecracker

import (
	"context"
	"net"

	"github.com/inorbithr/ahto/src/sandbox"
)

// Provider runs sandboxes as Firecracker microVMs, on Linux only.
type Provider struct{}

// New returns sandbox.ErrUnsupported: Firecracker runs on Linux only.
func New(Config) (*Provider, error) { return nil, sandbox.ErrUnsupported }

// Create returns sandbox.ErrUnsupported.
func (p *Provider) Create(context.Context, sandbox.Spec) (sandbox.Sandbox, error) {
	return nil, sandbox.ErrUnsupported
}

// Sweep returns sandbox.ErrUnsupported.
func (p *Provider) Sweep(context.Context) error { return sandbox.ErrUnsupported }

// Close does nothing.
func (p *Provider) Close() error { return nil }

// Host is a sandbox host, on Linux only.
type Host struct{}

// StartHost returns sandbox.ErrUnsupported: the sandbox host runs on Linux only.
func StartHost(HostOptions) (*Host, error) { return nil, sandbox.ErrUnsupported }

// Serve returns sandbox.ErrUnsupported.
func (h *Host) Serve(context.Context) error { return sandbox.ErrUnsupported }

// TrustedPath returns sandbox.ErrUnsupported: the root-owned file rule is checked on Linux only.
func TrustedPath(string, bool) (string, error) { return "", sandbox.ErrUnsupported }

// peerCred returns sandbox.ErrUnsupported: peer credentials are read on Linux only.
func peerCred(*net.UnixConn) (uid, pid int, err error) { return -1, 0, sandbox.ErrUnsupported }
