// Package scratchgw starts a scratch `ahto serve` as a child process: a data folder and a
// home of its own, a free loopback port, and an environment of three variables plus what the
// caller adds, so no token, config or port of the machine reaches it. The bench's per-task
// peer (RFC 0031, issue 1355) and the gateway probes of src/protocol both use it.
package scratchgw

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/procgroup"
	"github.com/inorbithr/ahto/src/testwait"
)

// Query and search memory of a scratch gateway, as for any local serve (the owner's limits).
const (
	QueryMemory  = "2GB"
	SearchMemory = "512MiB"
)

// Options is how to start one gateway.
type Options struct {
	Bin  string   // the ahto binary
	Dir  string   // HOME and XDG_DATA_HOME of the gateway: its lake is Dir/ahto/lake
	Addr string   // a loopback host:port; empty takes a free one
	Args []string // more arguments after `serve`, such as --config <file>
	Env  []string // more KEY=VALUE variables
	// Wait is how long the gateway has to listen and answer /readyz; zero is 30 s.
	Wait time.Duration
}

// Gateway is a running scratch gateway.
type Gateway struct {
	URL    string // http://host:port
	Addr   string
	cancel context.CancelFunc
	done   chan struct{}
	out    *testwait.Buffer
}

// Log is what the gateway has printed so far.
func (g *Gateway) Log() string { return g.out.String() }

// FreeAddr is a loopback address nothing listens on right now.
func FreeAddr(ctx context.Context) (string, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addr := l.Addr().String()
	return addr, l.Close()
}

// Start runs the gateway and returns once the child itself has logged that it listens on its
// address and /readyz answers 200: a gateway that already holds the address answers too, but
// the child then fails to bind and never logs it, so Start cannot pass against another
// gateway. On any failure the child is killed and waited for before Start returns.
func Start(ctx context.Context, o Options) (*Gateway, error) {
	addr := o.Addr
	if addr == "" {
		var err error
		if addr, err = FreeAddr(ctx); err != nil {
			return nil, err
		}
	}
	if o.Wait == 0 {
		o.Wait = 30 * time.Second
	}
	args := append([]string{"serve", "--listen", addr, "--otlp-listen", "off"}, o.Args...)
	cctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(cctx, o.Bin, args...) //nolint:gosec // the caller's ahto binary
	cmd.Dir = o.Dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + o.Dir, "XDG_DATA_HOME=" + o.Dir}, o.Env...)
	out := &testwait.Buffer{}
	cmd.Stdout, cmd.Stderr = out, out
	procgroup.Kill(cmd) // cancelling cctx kills the whole group
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	g := &Gateway{URL: "http://" + addr, Addr: addr, cancel: cancel, done: make(chan struct{}), out: out}
	go func() { _ = cmd.Wait(); close(g.done) }()
	if err := g.waitReady(ctx, o.Wait); err != nil {
		g.Stop()
		return nil, fmt.Errorf("%w; the gateway log:\n%s", err, out.String())
	}
	return g, nil
}

func (g *Gateway) alive() bool {
	select {
	case <-g.done:
		return false
	default:
		return true
	}
}

func (g *Gateway) waitReady(ctx context.Context, wait time.Duration) error {
	listening := "gateway is listening address=" + g.Addr
	deadline := time.Now().Add(wait)
	for !strings.Contains(g.out.String(), listening) {
		if !g.alive() {
			return errors.New("the gateway exited before it listened on " + g.Addr)
		}
		if time.Now().After(deadline) {
			return errors.New("the gateway did not log that it listens on " + g.Addr)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
	for {
		if !g.alive() {
			return errors.New("the gateway exited")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.URL+"/readyz", nil)
		if err != nil {
			return err
		}
		if res, err := http.DefaultClient.Do(req); err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return errors.New("the gateway's /readyz did not answer 200 on " + g.Addr)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Stop kills the gateway and its process group and waits until it is gone. It may be called
// again.
func (g *Gateway) Stop() {
	g.cancel()
	<-g.done
}
