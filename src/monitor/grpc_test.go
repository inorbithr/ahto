package monitor

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	monitorv1 "github.com/inorbithr/ahto/sdk/go/ahto/monitor/v1"
)

// counted counts the connections a listener takes.
type counted struct {
	net.Listener
	n atomic.Int64
}

func (c *counted) Accept() (net.Conn, error) {
	conn, err := c.Listener.Accept()
	if err == nil {
		c.n.Add(1)
	}
	return conn, err
}

func listen(t testing.TB) *counted {
	t.Helper()
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return &counted{Listener: l}
}

// grpcServer serves the health service hs (none when nil) and returns host:port.
func grpcServer(t testing.TB, hs healthpb.HealthServer, o ...grpc.ServerOption) string {
	t.Helper()
	l := listen(t)
	s := grpc.NewServer(o...)
	if hs != nil {
		healthpb.RegisterHealthServer(s, hs)
	}
	go func() { _ = s.Serve(l) }()
	t.Cleanup(s.Stop)
	return l.Addr().String()
}

// answers is a health service made of one function.
type answers struct {
	healthpb.UnimplementedHealthServer
	f func(context.Context, *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error)
}

func (a answers) Check(ctx context.Context, r *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	return a.f(ctx, r)
}

func refuses(c codes.Code) answers {
	return answers{f: func(context.Context, *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
		return nil, status.Error(c, "a text nobody keeps")
	}}
}

func TestGRPCHealth(t *testing.T) {
	hs := health.NewServer()
	hs.SetServingStatus("shop.v1.Cart", healthpb.HealthCheckResponse_SERVING)
	hs.SetServingStatus("shop.v1.Pay", healthpb.HealthCheckResponse_NOT_SERVING)
	plain := "grpc://" + grpcServer(t, hs)

	web := httptest.NewUnstartedServer(http.NotFoundHandler())
	web.StartTLS()
	t.Cleanup(web.Close)
	pool := x509.NewCertPool()
	pool.AddCert(web.Certificate())
	secure := "grpcs://" + grpcServer(t, hs, grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: web.TLS.Certificates, MinVersion: tls.VersionTLS12})))
	http1 := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(http1.Close)

	late := "grpc://" + grpcServer(t, answers{f: func(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	slow := "grpc://" + grpcServer(t, answers{f: func(context.Context, *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
		time.Sleep(60 * time.Millisecond)
		return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
	}})
	large := "grpc://" + grpcServer(t, answers{f: func(context.Context, *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
		r := &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}
		r.ProtoReflect().SetUnknown(append([]byte{0xfa, 0x01, 0x88, 0x27}, make([]byte, 5000)...)) // field 31, 5000 bytes
		return r, nil
	}})
	headers := "grpc://" + grpcServer(t, answers{f: func(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
		_ = grpc.SetHeader(ctx, metadata.Pairs("x-much", strings.Repeat("a", 20<<10)))
		return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
	}})
	closed := listen(t)
	_ = closed.Close()
	silent := listen(t) // takes connections and says nothing
	go func() {
		var open []net.Conn // held, or the collector closes them
		for {
			c, err := silent.Accept()
			if err != nil {
				for _, c := range open {
					_ = c.Close()
				}
				return
			}
			open = append(open, c)
		}
	}()

	trusting, system := NewNetProber(), NewNetProber()
	trusting.roots = pool
	for _, tc := range []struct {
		what, target string
		p            *NetProber
		private      bool
		timeout, max int
		want         uint8
	}{
		{"the whole server", plain, system, true, 2000, 0, ClassNone},
		{"a service that serves", plain + "/shop.v1.Cart", system, true, 2000, 0, ClassNone},
		{"a service that does not", plain + "/shop.v1.Pay", system, true, 2000, 0, ClassStatus},
		{"a service it does not know", plain + "/shop.v1.None", system, true, 2000, 0, ClassStatus},
		{"no health service", "grpc://" + grpcServer(t, nil), system, true, 2000, 0, ClassStatus},
		{"it wants a sign-in", "grpc://" + grpcServer(t, refuses(codes.Unauthenticated)), system, true, 2000, 0, ClassStatus},
		{"it forbids the call", "grpc://" + grpcServer(t, refuses(codes.PermissionDenied)), system, true, 2000, 0, ClassStatus},
		{"it fails", "grpc://" + grpcServer(t, refuses(codes.Internal)), system, true, 2000, 0, ClassOther},
		{"it says itself that time is up", "grpc://" + grpcServer(t, refuses(codes.DeadlineExceeded)), system, true, 2000, 0, ClassOther},
		{"with TLS", secure, trusting, true, 2000, 0, ClassNone},
		{"with TLS, a service", secure + "/shop.v1.Cart", trusting, true, 2000, 0, ClassNone},
		{"a certificate for another name", strings.Replace(secure, "127.0.0.1", "localhost", 1), trusting, true, 2000, 0, ClassTLS},
		{"a certificate nobody signed", secure, system, true, 2000, 0, ClassTLS},
		{"TLS to a server without", strings.Replace(plain, "grpc:", "grpcs:", 1), trusting, true, 2000, 0, ClassTLS},
		{"no TLS to a server with", strings.Replace(secure, "grpcs:", "grpc:", 1), trusting, true, 2000, 0, ClassOther},
		{"a web server", "grpc://" + strings.TrimPrefix(http1.URL, "http://"), system, true, 2000, 0, ClassOther},
		{"no answer in time", late, system, true, 150, 0, ClassTimeout},
		{"a server that says nothing", "grpc://" + silent.Addr().String(), system, true, 150, 0, ClassTimeout},
		{"a TLS server that says nothing", "grpcs://" + silent.Addr().String(), trusting, true, 150, 0, ClassTimeout},
		{"slower than the limit", slow, system, true, 2000, 20, ClassSlow},
		{"an answer of 5 KB", large, system, true, 2000, 0, ClassOther},
		{"headers of 20 KB", headers, system, true, 2000, 0, ClassOther},
		{"a closed port", "grpc://" + closed.Addr().String(), system, true, 2000, 0, ClassRefused},
		{"no such name", "grpc://nobody.invalid:443", system, true, 5000, 0, ClassDNS},
		{"an address inside", plain, system, false, 2000, 0, ClassBlocked},
		{"an address inside, with TLS", secure, trusting, false, 2000, 0, ClassBlocked},
	} {
		t.Run(tc.what, func(t *testing.T) {
			t.Parallel()
			it := &Item{Kind: KindGRPC, Target: tc.target, TimeoutMS: tc.timeout, MaxMS: tc.max}
			r := tc.p.Probe(t.Context(), it, tc.private)
			if r.Class != tc.want || r.OK != (tc.want == ClassNone) || r.StatusClass != 0 {
				t.Errorf("%+v, want class %d", r, tc.want)
			}
		})
	}
}

// A server that drops the connection sees one, not the library's second try.
func TestGRPCMakesOneConnection(t *testing.T) {
	for name, drop := range map[string]func(net.Conn){
		"at once":          func(net.Conn) {},
		"after it listens": func(c net.Conn) { _, _ = io.ReadFull(c, make([]byte, 24)) },
	} {
		l := listen(t)
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				drop(c)
				_ = c.Close()
			}
		}()
		for i := range int64(5) {
			r := NewNetProber().Probe(t.Context(), &Item{Kind: KindGRPC, Target: "grpc://" + l.Addr().String(), TimeoutMS: 700}, true)
			time.Sleep(20 * time.Millisecond)
			if r.OK || l.n.Load() != i+1 {
				t.Fatalf("%s, check %d: %+v, %d connections", name, i, r, l.n.Load())
			}
		}
	}
}

// The environment's proxy is not asked.
func TestGRPCUsesNoProxy(t *testing.T) {
	proxy := listen(t)
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(k, "http://"+proxy.Addr().String())
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	target := "grpc://" + grpcServer(t, health.NewServer())
	if r := NewNetProber().Probe(t.Context(), &Item{Kind: KindGRPC, Target: target, TimeoutMS: 2000}, true); !r.OK || proxy.n.Load() != 0 {
		t.Errorf("%+v, %d connections to the proxy", r, proxy.n.Load())
	}
}

func TestGRPCTargets(t *testing.T) {
	item := func(target string) *Item {
		return &Item{Name: "x", Kind: KindGRPC, Target: target, IntervalSecs: 60}
	}
	for target, want := range map[string]string{
		"grpc://example.com:50051":                "example.com:50051",
		"grpcs://example.com:443/shop.v1.Cart":    "example.com:443",
		"grpc://[2606:4700:4700::1111]:443/a_b-c": "2606:4700:4700::1111:443",
	} {
		it := item(target)
		if err := it.normalize(false); err != nil {
			t.Errorf("%q: %v", target, err)
		} else if d, err := it.dest(); err != nil || strings.NewReplacer("[", "", "]", "").Replace(d) != want {
			t.Errorf("%q goes to %q, %v", target, d, err)
		}
	}
	for _, target := range []string{
		"", "example.com:443", "https://example.com:443", "GRPC://example.com:443", "grpc:example.com:443", "unix:///run/secretx", "grpc://unix:/run/secretx",
		"grpc://example.com", "grpc://example.com:0", "grpc://example.com:70000", "grpc://example.com:http", "grpc://:443",
		"grpc://secretx@example.com:443", "grpc://u:secretx@example.com:443/a", "grpc://example.com:443/", "grpc://example.com:443/a/secretx",
		"grpc://example.com:443/a?secretx", "grpc://example.com:443?secretx", "grpc://example.com:443/a#secretx", "grpc://example.com:443/%61secretx",
		"grpc://exa%6dple.com:443", "grpc://exam ple.com:443", "grpc://example.com:443/a secretx", "grpc://example.com:443/a\nsecretx", "grpc://a\nsecretx.example.com:443", "grpc://a\x00secretx:443",
		"grpc://example.com:443/" + strings.Repeat("a", 201),
	} {
		it := item(target)
		if err := it.normalize(true); status.Code(err) != codes.InvalidArgument || strings.Contains(err.Error(), "secretx") {
			t.Errorf("%q: %v", target, err)
		}
	}
	for _, target := range []string{"grpc://127.0.0.1:1", "grpc://localhost:1", "grpcs://[::1]:1/a", "grpc://10.1.2.3:1", "grpc://169.254.169.254:80"} {
		it := item(target)
		if err := it.normalize(true); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "address") {
			t.Errorf("%q: %v", target, err)
		}
		it = item(target)
		it.Private = true
		if err := it.normalize(true); err != nil {
			t.Errorf("%q with private: %v", target, err)
		}
	}
	it := item("grpc://example.com:443")
	it.ExpectStatus = 200
	if err := it.normalize(false); status.Code(err) != codes.InvalidArgument {
		t.Errorf("expect_status: %v", err)
	}
}

// The library gives up connecting after 20 seconds of its own: the monitor's limit counts.
func TestGRPCWaitsAsLongAsTheMonitorSays(t *testing.T) {
	if testing.Short() {
		t.Skip("takes 21 seconds")
	}
	t.Parallel()
	l := listen(t)
	for _, scheme := range []string{"grpc", "grpcs"} {
		t.Run(scheme, func(t *testing.T) {
			t.Parallel()
			r := NewNetProber().Probe(t.Context(), &Item{Kind: KindGRPC, Target: scheme + "://" + l.Addr().String(), TimeoutMS: 21000}, true)
			if r.Class != ClassTimeout || r.LatencyMS < 20900 {
				t.Errorf("%+v", r)
			}
		})
	}
}

// The library's limit and the check's do not race for the reason.
func TestGRPCSilentServerIsAlwaysATimeout(t *testing.T) {
	t.Parallel()
	l := listen(t)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
		}
	}()
	p := NewNetProber()
	var wg sync.WaitGroup
	for i := range 400 {
		wg.Go(func() {
			scheme := "grpc"
			if i%2 == 1 {
				scheme = "grpcs"
			}
			r := p.Probe(t.Context(), &Item{Kind: KindGRPC, Target: scheme + "://" + l.Addr().String(), TimeoutMS: 2000 + i%7*100}, true)
			if r.Class != ClassTimeout {
				t.Errorf("%s: %+v", scheme, r)
			}
		})
		if i%40 == 39 { // the system resets connections that wait in too long a queue
			time.Sleep(20 * time.Millisecond)
		}
	}
	wg.Wait()
}

// The limit of one check in five seconds is for the port, not for how it is written.
func TestDestinationIsTheSameHoweverWritten(t *testing.T) {
	for _, it := range []Item{
		{Kind: KindGRPC, Target: "grpc://Example.com.:0443"}, {Kind: KindGRPC, Target: "grpcs://example.com:+443/a"},
		{Kind: KindTCP, Target: "example.com:0443"}, {Kind: KindHTTP, Target: "https://example.com/a"}, {Kind: KindHTTP, Target: "https://example.com:0443"},
	} {
		if d, err := it.dest(); d != "example.com:443" || err != nil {
			t.Errorf("%q: %q %v", it.Target, d, err)
		}
	}
}

// A TCP host with a control character is refused when it is added, and one saved before still loads.
func TestTCPControlCharacters(t *testing.T) {
	bad := "a\nb.example.com:1"
	s := newService(t, &memStore{}, Settings{Max: DefaultMax, Concurrency: DefaultWorkers, Dir: t.TempDir()})
	_, err := s.AddMonitor(t.Context(), &monitorv1.AddMonitorRequest{Monitor: &monitorv1.Monitor{Name: "x", Kind: monitorv1.MonitorKind_MONITOR_KIND_TCP, Target: bad, IntervalSecs: 60}})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("%v", err)
	}
	it := Item{Name: "x", Kind: KindTCP, Target: bad, IntervalSecs: 60}
	if err := it.normalize(false); err != nil {
		t.Errorf("a saved one: %v", err)
	}
}

// A gRPC monitor that the release before kept as paused runs after the update.
func TestASavedGRPCMonitorRuns(t *testing.T) {
	st := &memStore{items: []any{map[string]any{"id": "mon_later", "name": "cart", "kind": "grpc", "target": "grpcs://example.com:443/shop.v1.Cart", "interval_secs": 60}}}
	items, err := fromMaps(st.items)
	if err != nil {
		t.Fatal(err)
	}
	set := Settings{Max: DefaultMax, Concurrency: DefaultWorkers, Dir: t.TempDir(), Items: items}
	if err := set.Validate(); err != nil {
		t.Fatal(err)
	}
	s := newService(t, st, set)
	out, err := s.RunOnce(t.Context(), &monitorv1.RunOnceRequest{Id: "cart"})
	if err != nil || out.GetMonitor().GetKind() != monitorv1.MonitorKind_MONITOR_KIND_GRPC || out.GetMonitor().GetPaused() {
		t.Errorf("%v %v", out, err)
	}
	for _, change := range []func(*Item){
		func(it *Item) { it.Kind = "grcp" }, func(it *Item) { it.Kind = "" }, func(it *Item) { it.Target = "grpc://10.0.0.1:1" }, func(it *Item) { it.Target = "grpc://x" },
	} {
		bad := set
		bad.Items = append([]Item(nil), items...)
		change(&bad.Items[0])
		if bad.Validate() == nil {
			t.Errorf("accepted: %+v", bad.Items[0])
		}
	}
}

func TestGRPCLeavesNothingOpen(t *testing.T) {
	addr := grpcServer(t, health.NewServer())
	p, it := NewNetProber(), &Item{Kind: KindGRPC, Target: "grpc://" + addr, TimeoutMS: 5000}
	if r := p.Probe(t.Context(), it, true); !r.OK {
		t.Fatalf("%+v", r)
	}
	settle := func() int {
		n := 0
		for range 100 {
			runtime.GC()
			if m := runtime.NumGoroutine(); m == n {
				return n
			} else {
				n = m
			}
			time.Sleep(20 * time.Millisecond)
		}
		return n
	}
	before := settle()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 125 {
				if r := p.Probe(t.Context(), it, true); !r.OK {
					t.Errorf("%+v", r)
					return
				}
			}
		})
	}
	wg.Wait()
	if after := settle(); after > before+5 {
		t.Errorf("%d goroutines before a thousand checks, %d after", before, after)
	}
}

func BenchmarkProbeGRPCLoopback(b *testing.B) {
	p, it := NewNetProber(), &Item{Kind: KindGRPC, Target: "grpc://" + grpcServer(b, health.NewServer()), TimeoutMS: 2000}
	b.ReportAllocs()
	for b.Loop() {
		if r := p.Probe(b.Context(), it, true); !r.OK {
			b.Fatal("check failed")
		}
	}
}

// The watched server is not told when the check gives up, so it cannot say so before the check
// does: a check without an answer is a timeout each time, also with many at once.
func TestGRPCDeadlineIsOurs(t *testing.T) {
	var told atomic.Int32
	target := "grpc://" + grpcServer(t, answers{f: func(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
		if _, ok := ctx.Deadline(); ok {
			told.Add(1)
		}
		<-ctx.Done()
		return nil, status.FromContextError(ctx.Err()).Err()
	}})
	p := NewNetProber()
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			if r := p.Probe(t.Context(), &Item{Kind: KindGRPC, Target: target, TimeoutMS: 150}, true); r.Class != ClassTimeout {
				t.Errorf("%+v, want class %d", r, ClassTimeout)
			}
		})
	}
	wg.Wait()
	if n := told.Load(); n != 0 {
		t.Errorf("the server was told the deadline of %d checks", n)
	}
}
