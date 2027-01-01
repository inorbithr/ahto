package protocol

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// listenOn is a listener on host at port, closed with the test.
func listenOn(t *testing.T, host string, port int) (net.Listener, int) {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		t.Skipf("no %s here: %v", host, err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l, l.Addr().(*net.TCPAddr).Port
}

// A gateway on one loopback address answers on both, and holds neither after it stopped.
func TestServeHoldsBothLoopbacks(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1", "0.0.0.0", "::"} {
		t.Run(host, func(t *testing.T) {
			probe, _ := listenOn(t, "::1", 0)
			_ = probe.Close()
			g, _ := serveWith(t, Settings{}, Options{})
			lis, port := listenOn(t, host, 0)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			done := make(chan error, 1)
			go func() { done <- ServeListener(ctx, g, lis) }()
			for _, at := range []string{"127.0.0.1", "::1"} {
				url := "http://" + net.JoinHostPort(at, strconv.Itoa(port)) + "/healthz"
				var err error
				for range 50 { // the second address is taken as serving starts
					var res *http.Response
					req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
					if res, err = http.DefaultClient.Do(req); err == nil {
						_ = res.Body.Close()
						break
					}
					time.Sleep(20 * time.Millisecond)
				}
				if err != nil {
					t.Errorf("%s: %v", url, err)
				}
			}
			for _, at := range otherLoopbacks(lis.Addr().(*net.TCPAddr).IP) {
				if l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort(at, strconv.Itoa(port))); err == nil {
					_ = l.Close()
					t.Errorf("another program took %s at the gateway's port", at)
				}
			}
			stop()
			if err := <-done; err != nil {
				t.Errorf("stopping: %v", err)
			}
			listenOn(t, "127.0.0.1", port)
			listenOn(t, "::1", port)
		})
	}
}

// With another program on the other loopback address the gateway does not start, says where, and
// lets go of its own.
func TestServeRefusesATakenLoopback(t *testing.T) {
	g, _ := serveWith(t, Settings{}, Options{})
	_, port := listenOn(t, "::1", 0)
	lis, _ := listenOn(t, "127.0.0.1", port)
	err := ServeListener(t.Context(), g, lis)
	if err == nil || !strings.Contains(err.Error(), "[::1]:"+strconv.Itoa(port)) || !strings.Contains(err.Error(), "--listen") {
		t.Errorf("a taken [::1]: %v", err)
	}
	listenOn(t, "127.0.0.1", port)
}
