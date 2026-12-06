package loopback

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"
)

// Serve opens a listener on addr, which must be a loopback address, and serves h on it
// until ctx ends. It answers the address it listens on. flag names the setting in its
// errors. A request whose Host is not this machine is refused before h sees it, so a
// web page cannot reach the listener through a DNS name that points here (DNS
// rebinding). write is the write timeout; 0 leaves none, for a listener that streams.
func Serve(ctx context.Context, flag, addr string, h http.Handler, write time.Duration) (string, error) {
	if !Addr(addr) {
		return "", fmt.Errorf("--%s %s is not a loopback address: it has no sign-in; reach a remote one through an SSH tunnel", flag, addr)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return "", fmt.Errorf("--%s: %w", flag, err)
	}
	return Run(ctx, ln, hosts{h}, write), nil
}

// Run serves h on ln until ctx ends, then shuts it down, and answers the address. It is
// the one place ahto's side listeners (OTLP, the remote intake, the agent tap, pprof) set
// their server limits, so a slow or oversized client holds none of them. write is the
// write timeout; 0 leaves none, for a listener that streams.
func Run(ctx context.Context, ln net.Listener, h http.Handler, write time.Duration) string {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Minute,
		WriteTimeout:      write,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	return ln.Addr().String()
}

// hosts refuses a request whose Host is not this machine.
type hosts struct{ h http.Handler }

func (s hosts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !Addr(r.Host) {
		http.Error(w, "this listener takes loopback hosts only", http.StatusForbidden)
		return
	}
	s.h.ServeHTTP(w, r)
}
