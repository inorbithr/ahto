//go:build !linux

package firecracker

import (
	"context"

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
