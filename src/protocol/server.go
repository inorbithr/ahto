package protocol

import (
	"context"
	"errors"
	"net"
	"net/http"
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

// ServeListener is Serve on a listener the caller made.
func ServeListener(ctx context.Context, g *Gateway, lis net.Listener) error {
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
	serve := func() error { return srv.Serve(lis) }
	if tls {
		serve = func() error { return srv.ServeTLS(lis, g.settings.TLS.CertFile, g.settings.TLS.KeyFile) }
	}
	if err := serve(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-stopped
}
