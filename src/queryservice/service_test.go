package queryservice

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/internal/testcert"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/light"
)

func TestCheck(t *testing.T) {
	for addr, tok := range map[string]string{"127.0.0.1:1": "", "localhost:1": "", "[::1]:1": "", "0.0.0.0:1": "t", ":1": "t"} {
		if err := Check(addr, tok); err != nil {
			t.Errorf("Check(%q, %q) = %v", addr, tok, err)
		}
	}
	for _, addr := range []string{"0.0.0.0:1", ":1", "10.0.0.5:1", "example.com:1"} {
		if err := Check(addr, ""); err == nil {
			t.Errorf("Check(%q, no token) passed", addr)
		}
	}
}

// Over TLS a client that trusts the certificate reaches the service: health serves, and a
// lake that is not there yet answers Unavailable, not a transport error.
func TestServeTLS(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = t.TempDir()
	ca := testcert.NewCA(t, nil, testcert.Options{})
	leaf := testcert.Leaf(t, ca, testcert.Options{IPs: []net.IP{net.ParseIP("127.0.0.1")}})
	svc, err := New(t.Context(), Options{Lake: s, Token: "t", TLS: ServerTLS(leaf.TLS())})
	if err != nil {
		t.Fatal(err)
	}
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- svc.Serve(ctx, lis) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	if err := light.Health(t.Context(), light.Options{Addr: lis.Addr().String(), TLS: true, SkipVerify: true}); err != nil {
		t.Errorf("health: %v", err)
	}
	// Health checks the certificate like a query: the CA passes, the system roots do not.
	caFile := ca.WriteCert(t, t.TempDir(), "ca.pem")
	if err := light.Health(t.Context(), light.Options{Addr: lis.Addr().String(), TLS: true, CAFile: caFile}); err != nil {
		t.Errorf("health with the CA: %v", err)
	}
	if err := light.Health(t.Context(), light.Options{Addr: lis.Addr().String(), TLS: true}); err == nil {
		t.Error("health passed against a certificate the system roots do not trust")
	}
	cl, err := flightsql.NewClient(lis.Addr().String(), nil, nil, grpc.WithTransportCredentials(credentials.NewClientTLSFromCert(ca.Pool(), "")))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	if _, err := cl.Execute(t.Context(), "SELECT 1"); status.Code(err) != codes.Unauthenticated {
		t.Errorf("no token over TLS: %v", err)
	}
}

func TestClearToken(t *testing.T) {
	for _, c := range []struct {
		addr, tok string
		tls, want bool
	}{
		{"0.0.0.0:1", "t", false, true},
		{"10.0.0.5:1", "t", false, true},
		{"0.0.0.0:1", "t", true, false},
		{"127.0.0.1:1", "t", false, false},
		{"[::1]:1", "t", false, false},
		{"0.0.0.0:1", "", false, false},
	} {
		if got := ClearToken(c.addr, c.tok, c.tls); got != c.want {
			t.Errorf("ClearToken(%q, %q, %v) = %v", c.addr, c.tok, c.tls, got)
		}
	}
}

// Serve takes no call until the source's heads are loaded (Warmed closes): a client that
// connects earlier is not answered, and a stop before that returns without serving.
func TestServeWaitsForWarmed(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = t.TempDir()
	svc, err := New(t.Context(), Options{Lake: s})
	if err != nil {
		t.Fatal(err)
	}
	warmed := make(chan struct{})
	svc.warmed = warmed
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- svc.Serve(ctx, lis) }()
	health := func(d time.Duration) error {
		c, cancel := context.WithTimeout(t.Context(), d)
		defer cancel()
		return light.Health(c, light.Options{Addr: lis.Addr().String()})
	}
	if err := health(300 * time.Millisecond); err == nil {
		t.Fatal("answered before the heads were loaded")
	}
	close(warmed)
	var herr error
	for range 50 {
		if herr = health(time.Second); herr == nil {
			break
		}
	}
	if herr != nil {
		t.Fatalf("health after Warmed: %v", herr)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("serve: %v", err)
	}
}

// A stop before Warmed returns Serve at once, with no error and nothing served.
func TestServeStopsBeforeWarmed(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = t.TempDir()
	svc, err := New(t.Context(), Options{Lake: s})
	if err != nil {
		t.Fatal(err)
	}
	svc.warmed = make(chan struct{})
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- svc.Serve(ctx, lis) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return on cancel before Warmed")
	}
}
