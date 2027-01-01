package protocol

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"time"
)

// shutdownTimeout is how long Serve waits for open requests when it stops.
const shutdownTimeout = 5 * time.Second

// Serve listens on the address of the settings and serves the Router until ctx ends.
func Serve(ctx context.Context, g *Gateway) error {
	var lc net.ListenConfig
	lis, err := lc.Listen(ctx, "tcp", g.settings.Listen)
	if err != nil {
		return err
	}
	return ServeListener(ctx, g, lis)
}

// otherLoopbacks are the loopback addresses to hold beside a listener on ip, so that localhost is this
// gateway whichever of the two a client takes: the other one of the two, and both of them where ip is
// every address and a listener on one address may stand beside that (macOS; elsewhere the listener on
// every address holds them itself).
func otherLoopbacks(ip net.IP) []string {
	switch {
	case ip.Equal(net.IPv4(127, 0, 0, 1)):
		return []string{"::1"}
	case ip.Equal(net.IPv6loopback):
		return []string{"127.0.0.1"}
	case ip.IsUnspecified() && runtime.GOOS == "darwin":
		return []string{"127.0.0.1", "::1"}
	case ip.Equal(net.IPv4zero):
		return []string{"::1"}
	}
	return nil
}

// holdLoopbacks is lis with a listener on each of otherLoopbacks at its port. An address this
// machine does not have is left out with a line in the log; one that another program holds is an error.
func (g *Gateway) holdLoopbacks(ctx context.Context, lis net.Listener) ([]net.Listener, error) {
	all := []net.Listener{lis}
	at, ok := lis.Addr().(*net.TCPAddr)
	if !ok {
		return all, nil
	}
	for _, host := range otherLoopbacks(at.IP) {
		addr := net.JoinHostPort(host, strconv.Itoa(at.Port))
		l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
		switch {
		case err == nil:
			all = append(all, l)
		case addrInUse(err) || ctx.Err() != nil:
			for _, l := range all {
				_ = l.Close()
			}
			if ctx.Err() != nil {
				return nil, err
			}
			return nil, fmt.Errorf("ahto holds both loopback addresses, and another program is on %s: stop that program, or start ahto on another port with --listen 127.0.0.1:<port> (%w)", addr, err)
		default:
			g.opts.Logger.Warn().Err(err).Str("address", addr).Msg("the gateway does not hold this loopback address")
		}
	}
	return all, nil
}

// ServeListener is Serve on a listener the caller made. A listener on one loopback address gets the
// other beside it (holdLoopbacks).
func ServeListener(ctx context.Context, g *Gateway, lis net.Listener) error {
	listeners, err := g.holdLoopbacks(ctx, lis)
	if err != nil {
		return err
	}
	// No write timeout: a server-sent event stream stays open as long as its rpc.
	// HTTP/2 without TLS (h2c) is on so that gRPC clients reach a plaintext port.
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(true)
	srv := &http.Server{
		Protocols:         &protocols,
		Handler:           g.Router(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
	}
	surfaces := map[string]string{}
	for _, m := range g.Surfaces() {
		surfaces[m.Name()] = m.At
	}
	if g.enabled(SurfaceGRPC) {
		surfaces[SurfaceGRPC] = "any path, content type application/grpc"
	}
	tls := g.settings.TLS.CertFile != ""
	g.opts.Logger.Info().Str("address", lis.Addr().String()).Int("rpcs", len(g.Rpcs())).Int("tools", len(g.Tools())).
		Interface("surfaces", surfaces).Bool("allow_remote", g.settings.AllowRemote).Bool("tls", tls).Msg("gateway is listening")

	stopped := make(chan error, 1)
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()
		err := srv.Shutdown(sctx)
		if err != nil {
			// Open streams did not end in time.
			err = srv.Close()
		}
		stopped <- err
	}()
	served := make(chan error, len(listeners))
	for _, l := range listeners {
		go func() {
			if tls {
				served <- srv.ServeTLS(l, g.settings.TLS.CertFile, g.settings.TLS.KeyFile)
			} else {
				served <- srv.Serve(l)
			}
		}()
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		_ = srv.Close()
		return err
	}
	return <-stopped
}
