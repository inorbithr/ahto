package egress

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/testwait"
)

// testNet is TEST-NET-3. The gate refuses it like every documentation range; the tests
// treat it as public so they never name a real address.
var testNet = netip.MustParsePrefix("203.0.113.0/24")

func testRefuse(a netip.Addr) string {
	if testNet.Contains(a.Unmap()) {
		return ""
	}
	return refusal(a)
}

// fakeDNS answers lookups from a map and counts them.
type fakeDNS struct {
	mu      sync.Mutex
	answers map[string][]netip.Addr
	lookups int
}

func (f *fakeDNS) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	if a, ok := f.answers[host]; ok {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func (f *fakeDNS) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lookups
}

// fakeNet stands in for the network: every dial reaches the one local listener, and the
// addresses asked for are recorded.
type fakeNet struct {
	to     string
	mu     sync.Mutex
	dialed []string
}

func (f *fakeNet) dial(ctx context.Context, network, address string) (net.Conn, error) {
	f.mu.Lock()
	f.dialed = append(f.dialed, address)
	f.mu.Unlock()
	var d net.Dialer
	return d.DialContext(ctx, network, f.to)
}

func (f *fakeNet) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dialed...)
}

// echo is a TLS server that answers "got " and the request body.
func echo(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_, _ = io.WriteString(w, "got "+string(b))
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // tunnels the tests open and drop
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

type rig struct {
	gate *Server
	dns  *fakeDNS
	net  *fakeNet
	up   *httptest.Server
	logs *testwait.Buffer
}

// startGate runs a gate for g with the fake resolver and network in front of echo. Names
// not in answers resolve to nothing.
func startGate(t *testing.T, ctx context.Context, g Gate, answers map[string][]netip.Addr) *rig {
	t.Helper()
	return startGateTo(t, ctx, echo(t), g, answers)
}

func startGateTo(t *testing.T, ctx context.Context, up *httptest.Server, g Gate, answers map[string][]netip.Addr) *rig {
	t.Helper()
	r := &rig{dns: &fakeDNS{answers: answers}, net: &fakeNet{to: up.Listener.Addr().String()}, up: up, logs: &testwait.Buffer{}}
	g.Resolver, g.Dial, g.refuse = r.dns, r.net.dial, testRefuse
	log := zerolog.New(r.logs).Level(zerolog.DebugLevel)
	s, err := StartGate(log.WithContext(ctx), g)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	r.gate = s
	return r
}

var public = []netip.Addr{netip.MustParseAddr("203.0.113.10")}

// basic is a Proxy-Authorization value for user and pass.
func basic(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

// connect sends line (a request line and headers) to the gate with its token and returns
// the connection and the status.
func connect(t *testing.T, s *Server, line string) (net.Conn, *bufio.Reader, int) {
	t.Helper()
	c, br, code, _ := send(t, s, line+"\r\nProxy-Authorization: "+basic("ahto", s.Token()))
	return c, br, code
}

// send sends line to the gate as is and returns the connection, the status and the
// response header. After a 200 the reader carries the tunnel.
func send(t *testing.T, s *Server, line string) (net.Conn, *bufio.Reader, int, http.Header) {
	t.Helper()
	var d net.Dialer
	c, err := d.DialContext(t.Context(), "tcp", strings.TrimPrefix(s.URL(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, line+"\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
	}
	_ = c.SetDeadline(time.Time{})
	return c, br, resp.StatusCode, resp.Header
}

func status(t *testing.T, s *Server, target string) int {
	t.Helper()
	c, _, code := connect(t, s, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target)
	_ = c.Close()
	return code
}

// client is an HTTPS client that goes through the gate and trusts up's certificate.
func client(r *rig) *http.Client {
	tr := r.up.Client().Transport.(*http.Transport).Clone()
	u, _ := url.Parse(r.gate.ProxyURL())
	tr.Proxy = http.ProxyURL(u)
	return &http.Client{Transport: tr, Timeout: 10 * time.Second}
}

func TestGateTunnelsToAllowedHost(t *testing.T) {
	r := startGate(t, context.Background(), Gate{Hosts: []string{"*.example.com"}},
		map[string][]netip.Addr{"api.example.com": public})
	c := client(r)
	defer c.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example.com/v1/x", strings.NewReader("secret-payload"))
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(b) != "got secret-payload" {
		t.Errorf("body %q", b)
	}
	if got := r.net.got(); len(got) != 1 || got[0] != "203.0.113.10:443" {
		t.Errorf("dialed %v", got)
	}
	logs := r.logs.String()
	if strings.Contains(logs, "secret-payload") || strings.Contains(logs, "got ") || strings.Contains(logs, r.gate.Token()) {
		t.Errorf("payload in the log: %s", logs)
	}
	for _, want := range []string{`"host":"api.example.com"`, `"port":443`, `"decision":"allow"`, `"addr":"203.0.113.10:443"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("log has no %s: %s", want, logs)
		}
	}
}

func TestGateRefusesUnlistedHostsBeforeLookup(t *testing.T) {
	r := startGate(t, context.Background(), Gate{Hosts: []string{"*.example.com", "example.net"}},
		map[string][]netip.Addr{"example.com": public, "badexample.com": public, "a.example.net": public, "example.org": public})
	for _, target := range []string{"example.com:443", "badexample.com:443", "a.example.net:443", "example.org:443", "example.com.evil.test:443"} {
		if code := status(t, r.gate, target); code != http.StatusForbidden {
			t.Errorf("%s: status %d", target, code)
		}
	}
	if n := r.dns.count(); n != 0 {
		t.Errorf("%d lookups for hosts not on the list", n)
	}
	if !strings.Contains(r.logs.String(), `"reason":"host not allowed"`) {
		t.Errorf("no reason in the log: %s", r.logs)
	}
}

// Decided hears every CONNECT the gate decided, allowed or not: a run's summary lists the
// hosts it reached from it.
func TestGateReportsDecisions(t *testing.T) {
	var (
		mu  sync.Mutex
		got []string
	)
	// A slow listener: the allow must still be in the report once the client sees 200.
	r := startGate(t, context.Background(), Gate{Hosts: []string{"api.example.com"}, Decided: func(host string, port uint16, allowed bool) {
		if allowed {
			time.Sleep(50 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		got = append(got, fmt.Sprintf("%s:%d %v", host, port, allowed))
	}}, map[string][]netip.Addr{"api.example.com": public, "other.example.com": public})
	c, _, code := connect(t, r.gate, "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443")
	defer func() { _ = c.Close() }()
	if code != http.StatusOK {
		t.Fatalf("allowed host: status %d", code)
	}
	if code := status(t, r.gate, "other.example.com:443"); code != http.StatusForbidden {
		t.Fatalf("other host: status %d", code)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"api.example.com:443 true", "other.example.com:443 false"}; !slices.Equal(got, want) {
		t.Errorf("decided %v, want %v", got, want)
	}
}

func TestGateRefusesNonPublicAddresses(t *testing.T) {
	bad := []string{"127.0.0.1", "::1", "10.0.0.1", "192.168.1.1", "172.16.0.1", "100.64.0.1",
		"169.254.169.254", "fe80::1", "fc00::1", "::ffff:127.0.0.1", "::ffff:169.254.169.254", "0.0.0.0", "::",
		"224.0.0.1", "ff02::1", "255.255.255.255", "198.18.0.1", "192.0.2.1", "2001:db8::1", "64:ff9b::a00:1", "2002:a00:1::1"}
	answers := map[string][]netip.Addr{}
	for i, a := range bad {
		answers["h"+string(rune('a'+i))+".example.com"] = []netip.Addr{netip.MustParseAddr(a)}
	}
	r := startGate(t, context.Background(), Gate{Hosts: []string{"*.example.com"}}, answers)
	for i, a := range bad {
		if code := status(t, r.gate, "h"+string(rune('a'+i))+".example.com:443"); code != http.StatusForbidden {
			t.Errorf("%s: status %d", a, code)
		}
	}
	if got := r.net.got(); len(got) != 0 {
		t.Errorf("dialed %v", got)
	}
}

func TestGateDialsOnlyThePublicAddress(t *testing.T) {
	r := startGate(t, context.Background(), Gate{Hosts: []string{"api.example.com"}},
		map[string][]netip.Addr{"api.example.com": {netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("::ffff:203.0.113.10"), netip.MustParseAddr("169.254.169.254")}})
	if code := status(t, r.gate, "api.example.com:443"); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if got := r.net.got(); len(got) != 1 || got[0] != "203.0.113.10:443" {
		t.Errorf("dialed %v", got)
	}
}

func TestGateRefusesOtherPortsMethodsAndTargets(t *testing.T) {
	r := startGate(t, context.Background(), Gate{Hosts: []string{"api.example.com"}},
		map[string][]netip.Addr{"api.example.com": public})
	if code := status(t, r.gate, "api.example.com:22"); code != http.StatusForbidden {
		t.Errorf("port 22: status %d", code)
	}
	if code := status(t, r.gate, "api.example.com:80"); code != http.StatusForbidden {
		t.Errorf("port 80: status %d", code)
	}
	if code := status(t, r.gate, "api.example.com"); code != http.StatusBadRequest {
		t.Errorf("no port: status %d", code)
	}
	// The target is the request line's authority; a Host header does not stand in for it.
	c, _, code := connect(t, r.gate, "CONNECT /x HTTP/1.1\r\nHost: api.example.com:443")
	_ = c.Close()
	if code != http.StatusBadRequest {
		t.Errorf("path target: status %d", code)
	}
	if n := r.dns.count(); n != 0 {
		t.Errorf("%d lookups", n)
	}
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		req, _ := http.NewRequestWithContext(t.Context(), m, r.gate.URL()+"/", nil)
		req.Header.Set("Proxy-Authorization", basic("ahto", r.gate.Token()))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "CONNECT" {
			t.Errorf("%s: status %d, allow %q", m, resp.StatusCode, resp.Header.Get("Allow"))
		}
	}
	// A plain proxy request (absolute URL) is not CONNECT either.
	c, _, code = connect(t, r.gate, "GET http://api.example.com/ HTTP/1.1\r\nHost: api.example.com")
	_ = c.Close()
	if code != http.StatusMethodNotAllowed {
		t.Errorf("proxy GET: status %d", code)
	}
}

func TestGateIPTargets(t *testing.T) {
	r := startGate(t, context.Background(), Gate{Hosts: []string{"*.example.com", "203.0.113.20", "127.0.0.1", "::1"}}, nil)
	for target, want := range map[string]int{
		"203.0.113.10:443": http.StatusForbidden, // not listed
		"203.0.113.20:443": http.StatusOK,        // listed and public
		"127.0.0.1:443":    http.StatusForbidden, // listed, still loopback
		"[::1]:443":        http.StatusForbidden,
		"10.0.0.1:443":     http.StatusForbidden,
	} {
		if code := status(t, r.gate, target); code != want {
			t.Errorf("%s: status %d, want %d", target, code, want)
		}
	}
	if n := r.dns.count(); n != 0 {
		t.Errorf("%d lookups for IP targets", n)
	}
	if got := r.net.got(); len(got) != 1 || got[0] != "203.0.113.20:443" {
		t.Errorf("dialed %v", got)
	}
}

func TestGateCapsTunnels(t *testing.T) {
	r := startGate(t, context.Background(), Gate{Hosts: []string{"api.example.com"}, MaxTunnels: 1},
		map[string][]netip.Addr{"api.example.com": public})
	first, _, code := connect(t, r.gate, "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443")
	if code != http.StatusOK {
		t.Fatalf("first: status %d", code)
	}
	if code := status(t, r.gate, "api.example.com:443"); code != http.StatusServiceUnavailable {
		t.Errorf("second: status %d", code)
	}
	_ = first.Close()
	testwait.Eventually(t, "the slot to come back after the first tunnel closed", func() bool {
		return status(t, r.gate, "api.example.com:443") == http.StatusOK
	})
}

func TestGateIdleTimeoutEndsTunnel(t *testing.T) {
	r := startGate(t, context.Background(), Gate{Hosts: []string{"api.example.com"}, IdleTimeout: 100 * time.Millisecond},
		map[string][]netip.Addr{"api.example.com": public})
	c, br, code := connect(t, r.gate, "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("read on an idle tunnel: %v, want EOF", err)
	}
}

func TestGateCloseEndsTunnels(t *testing.T) {
	up := echo(t)
	before := runtime.NumGoroutine()
	answers := map[string][]netip.Addr{"api.example.com": public}

	r := startGateTo(t, context.Background(), up, Gate{Hosts: []string{"api.example.com"}}, answers)
	c, br, code := connect(t, r.gate, "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	r.gate.Close()
	r.gate.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("read after Close: %v, want EOF", err)
	}
	_ = c.Close()

	ctx, cancel := context.WithCancel(context.Background())
	r = startGateTo(t, ctx, up, Gate{Hosts: []string{"api.example.com"}}, answers)
	c, br, code = connect(t, r.gate, "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	cancel()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("read after the context ended: %v, want EOF", err)
	}
	_ = c.Close()
	var d net.Dialer
	if _, err := d.DialContext(t.Context(), "tcp", strings.TrimPrefix(r.gate.URL(), "http://")); err == nil {
		t.Error("the gate still listens after its context ended")
	}

	http.DefaultClient.CloseIdleConnections()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && runtime.NumGoroutine() > before {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Errorf("%d goroutines before, %d after Close", before, n)
	}
}

// TestGateWithCurl sends a real curl through the gate with HTTPS_PROXY. The fake
// resolver and network keep it off the internet.
func TestGateWithCurl(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("no curl")
	}
	r := startGate(t, context.Background(), Gate{Hosts: []string{"api.example.com"}},
		map[string][]netip.Addr{"api.example.com": public})
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.up.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(proxy, target string) (string, error) {
		cmd := exec.CommandContext(t.Context(), curl, "-sS", "--fail", "--max-time", "10", "--cacert", ca, "--data", "hello",
			"--write-out", " connect=%{http_connect}", target)
		cmd.Env = []string{"HTTPS_PROXY=" + proxy, "PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if !strings.HasPrefix(r.gate.ProxyURL(), "http://ahto:"+r.gate.Token()+"@127.0.0.1:") {
		t.Fatalf("proxy URL is not http://ahto:<token>@127.0.0.1:<port>")
	}
	if out, err := run(r.gate.ProxyURL(), "https://api.example.com/v1/x"); err != nil || out != "got hello connect=200" {
		t.Errorf("allowed host: %q, %v", out, err)
	}
	if out, err := run(r.gate.ProxyURL(), "https://other.example.com/"); err == nil {
		t.Errorf("unlisted host went through: %q", out)
	}
	// Without the token, or with another one, curl gets 407 and nothing is looked up.
	wrong, _ := url.Parse(r.gate.URL())
	wrong.User = url.UserPassword("ahto", newToken())
	for _, proxy := range []string{r.gate.URL(), wrong.String()} {
		if out, err := run(proxy, "https://api.example.com/v1/x"); err == nil || !strings.HasSuffix(out, " connect=407") {
			t.Errorf("without the token: %q, %v", out, err)
		}
	}
	if n := r.dns.count(); n != 1 {
		t.Errorf("%d lookups, want the one of the allowed request", n)
	}
}

// TestGateRequiresToken checks that a request without the gate's token gets 407 before
// any other check: the same answer for a listed and an unlisted host, a bad port or a
// GET, and no lookup or dial.
func TestGateRequiresToken(t *testing.T) {
	r := startGate(t, context.Background(), Gate{Hosts: []string{"api.example.com"}},
		map[string][]netip.Addr{"api.example.com": public, "other.example.com": public})
	tok := r.gate.Token()
	other := startGate(t, context.Background(), Gate{Hosts: []string{"api.example.com"}}, nil).gate.Token()
	if tok == other || len(tok) < 43 || strings.Trim(tok, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		t.Fatalf("token is not a fresh url-safe value of 32 bytes or more (len %d)", len(tok))
	}
	enc := base64.StdEncoding.EncodeToString
	for _, auth := range []string{
		"",
		basic("ahto", ""),
		basic("ahto", other),            // another gate's token
		basic("ahto", tok[:len(tok)-1]), // a prefix
		basic("ahto", tok+"x"),
		basic(tok, ""),              // the token as the user name
		"Bearer " + tok,             // not Basic
		"Basic " + enc([]byte(tok)), // no colon
		"Basic " + tok,              // not base64 of user:pass
		"basic " + enc([]byte("ahto:" + tok))[1:], // broken base64
	} {
		for _, line := range []string{
			"CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443",
			"CONNECT other.example.com:443 HTTP/1.1\r\nHost: other.example.com:443",
			"CONNECT api.example.com:22 HTTP/1.1\r\nHost: api.example.com:22",
			"GET http://api.example.com/ HTTP/1.1\r\nHost: api.example.com",
		} {
			if auth != "" {
				line += "\r\nProxy-Authorization: " + auth
			}
			c, _, code, h := send(t, r.gate, line)
			_ = c.Close()
			if code != http.StatusProxyAuthRequired || h.Get("Proxy-Authenticate") != `Basic realm="ahto"` {
				t.Errorf("%q with auth #%d: status %d, Proxy-Authenticate %q", line, len(auth), code, h.Get("Proxy-Authenticate"))
			}
		}
	}
	if n, d := r.dns.count(), r.net.got(); n != 0 || len(d) != 0 {
		t.Errorf("%d lookups and dials %v without the token", n, d)
	}
	// The right token passes with any user name, also an empty one.
	for _, user := range []string{"ahto", "", "anyone"} {
		c, _, code, _ := send(t, r.gate, "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443\r\nProxy-Authorization: "+basic(user, tok))
		_ = c.Close()
		if code != http.StatusOK {
			t.Errorf("user %q with the token: status %d", user, code)
		}
	}
	if logs := r.logs.String(); strings.Contains(logs, tok) || strings.Contains(logs, other) {
		t.Error("a token is in the log")
	}
}

func TestStartGateRefusesNonLoopbackListen(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", ":0", "[::]:0", "192.0.2.1:0", "example.com:0"} {
		s, err := StartGate(context.Background(), Gate{Hosts: []string{"api.example.com"}, Listen: addr})
		if err == nil {
			s.Close()
			t.Errorf("%s: started", addr)
		} else if !strings.Contains(err.Error(), "not loopback") {
			t.Errorf("%s: %v", addr, err)
		}
	}
	for _, addr := range []string{"127.0.0.1:0", "localhost:0"} {
		s, err := StartGate(context.Background(), Gate{Hosts: []string{"api.example.com"}, Listen: addr})
		if err != nil {
			t.Errorf("%s: %v", addr, err)
			continue
		}
		s.Close()
	}
}

func TestStartGateRefusesBadConfig(t *testing.T) {
	for _, hosts := range [][]string{nil, {"*"}, {"*."}, {"bad host"}, {"*.*.example.com"}, {"[::1]"}, {"example.com:443"}} {
		if s, err := StartGate(context.Background(), Gate{Hosts: hosts}); err == nil {
			s.Close()
			t.Errorf("%q started", hosts)
		}
	}
}

func TestRefusal(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "127.1.2.3", "::1", "10.0.0.1", "192.168.1.1", "172.16.0.1", "172.31.255.255",
		"100.64.0.1", "169.254.169.254", "fe80::1", "fe80::1%eth0", "fc00::1", "fd00::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1",
		"0.0.0.0", "0.1.2.3", "::", "::127.0.0.1", "224.0.0.1", "239.255.255.250", "ff02::1", "255.255.255.255", "240.0.0.1",
		"192.0.0.8", "192.0.2.1", "198.51.100.1", "203.0.113.1", "198.18.0.1", "198.19.255.255", "192.88.99.1",
		"2001:db8::1", "3fff::1", "2001::1", "2001:2::1", "2002:7f00:1::1", "64:ff9b::7f00:1", "64:ff9b:1::1", "100::1", "5f00::1",
		"168.63.129.16", "::ffff:168.63.129.16"} {
		if refusal(netip.MustParseAddr(a)) == "" {
			t.Errorf("%s passes", a)
		}
	}
	// Globally reachable blocks from the special-purpose registries (AS112) pass.
	for _, a := range []string{"192.31.196.1", "192.175.48.1", "::ffff:192.31.196.1", "2620:4f:8000::1"} {
		if r := refusal(netip.MustParseAddr(a)); r != "" {
			t.Errorf("%s refused: %s", a, r)
		}
	}
	if refusal(netip.Addr{}) == "" {
		t.Error("the zero address passes")
	}
}

// TestOwnAddr checks the match against the host's addresses: mapped and zoned forms
// match, other addresses do not.
func TestOwnAddr(t *testing.T) {
	hosts := []netip.Addr{netip.MustParseAddr("192.0.2.7"), netip.MustParseAddr("2001:db8::7"), netip.MustParseAddr("fe80::7%eth0")}
	for _, a := range []string{"192.0.2.7", "::ffff:192.0.2.7", "2001:db8::7", "fe80::7", "fe80::7%eth1"} {
		if !ownAddr(netip.MustParseAddr(a), hosts) {
			t.Errorf("%s is not matched", a)
		}
	}
	for _, a := range []string{"192.0.2.8", "198.51.100.7", "2001:db8::8", "::ffff:198.51.100.7"} {
		if ownAddr(netip.MustParseAddr(a), hosts) {
			t.Errorf("%s is matched", a)
		}
	}
	if ownAddr(netip.MustParseAddr("192.0.2.7"), nil) {
		t.Error("an empty host list matches")
	}
}

// setHostAddrs replaces the host's address list until the test ends.
func setHostAddrs(t *testing.T, f func() ([]netip.Addr, error)) {
	t.Helper()
	old := hostAddrs
	t.Cleanup(func() { hostAddrs = old })
	hostAddrs = f
}

// TestHostRefusal checks the reasons: a host address is refused, another address is not,
// and an unreadable host list refuses everything.
func TestHostRefusal(t *testing.T) {
	setHostAddrs(t, func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("198.51.100.7")}, nil })
	if r := hostRefusal(netip.MustParseAddr("::ffff:198.51.100.7")); r != "host address" {
		t.Errorf("host address: %q", r)
	}
	if r := hostRefusal(netip.MustParseAddr("198.51.100.8")); r != "" {
		t.Errorf("another address refused: %s", r)
	}
	hostAddrs = func() ([]netip.Addr, error) { return nil, errors.New("no interfaces") }
	if r := hostRefusal(netip.MustParseAddr("198.51.100.8")); r != "host addresses unknown" {
		t.Errorf("unknown host list: %q", r)
	}
}

// TestHostNetwork: an address of the host or in the network of an interface is near, also a
// public one, and every address is when the interfaces cannot be read.
func TestHostNetwork(t *testing.T) {
	old := hostNets
	t.Cleanup(func() { hostNets = old })
	hostNets = func() ([]netip.Prefix, error) {
		return []netip.Prefix{netip.MustParsePrefix("198.51.100.7/28"), netip.MustParsePrefix("2001:db8:1::7/64"), netip.MustParsePrefix("203.0.113.9/32")}, nil
	}
	for a, want := range map[string]bool{
		"198.51.100.7": true, "::ffff:198.51.100.7": true, "198.51.100.1": true, "198.51.100.16": false, "2001:db8:1::ffff": true,
		"2001:db8:1::ffff%eth0": true, "2001:db8:2::1": false, "203.0.113.9": true, "203.0.113.8": false,
	} {
		if got := HostNetwork(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s: %v", a, got)
		}
	}
	hostNets = func() ([]netip.Prefix, error) { return nil, errors.New("no interfaces") }
	if !HostNetwork(netip.MustParseAddr("198.51.100.200")) {
		t.Error("far although nothing is known")
	}
}

// TestGateRefusesHostAddresses checks that the gate and its socket check refuse the
// host's own address, which the address ranges would allow, so a guest cannot reach a
// service the host serves on it.
func TestGateRefusesHostAddresses(t *testing.T) {
	setHostAddrs(t, func() ([]netip.Addr, error) { return public, nil })
	r := startGate(t, context.Background(), Gate{Hosts: []string{"api.example.com"}},
		map[string][]netip.Addr{"api.example.com": public})
	if code := status(t, r.gate, "api.example.com:443"); code != http.StatusForbidden {
		t.Errorf("status %d", code)
	}
	if got := r.net.got(); len(got) != 0 {
		t.Errorf("dialed %v", got)
	}
	if !strings.Contains(r.logs.String(), "host address") {
		t.Errorf("no host address refusal in the log: %s", r.logs.String())
	}
	gt := &gate{Gate: Gate{refuse: testRefuse}}
	if err := gt.control("tcp4", "203.0.113.10:443", nil); err == nil {
		t.Error("the socket check passes a host address")
	}
	if err := gt.control("tcp4", "203.0.113.11:443", nil); err != nil {
		t.Errorf("the socket check refuses another address: %v", err)
	}
}

// TestHostAddrsListsInterfaces checks the default list holds the loopback address.
func TestHostAddrsListsInterfaces(t *testing.T) {
	as, err := hostAddrs()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(as, netip.Addr.IsLoopback) {
		t.Errorf("no loopback address in %v", as)
	}
}

// TestControlChecksTheSocketAddress checks the default dialer's second check.
func TestControlChecksTheSocketAddress(t *testing.T) {
	gt := &gate{Gate: Gate{refuse: refusal}}
	for _, addr := range []string{"127.0.0.1:443", "[::1]:443", "169.254.169.254:80", "[::ffff:10.0.0.1]:443", "nonsense"} {
		if err := gt.control("tcp", addr, nil); err == nil {
			t.Errorf("%s passes", addr)
		}
	}
	if err := gt.control("tcp4", "192.31.196.1:443", nil); err != nil {
		t.Errorf("public address refused: %v", err)
	}
	// A dialer with this Control does not reach a loopback listener.
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lis.Close() }()
	d := &net.Dialer{Control: gt.control}
	if c, err := d.DialContext(t.Context(), "tcp", lis.Addr().String()); err == nil {
		_ = c.Close()
		t.Error("the dialer reached a loopback listener")
	}
}

// A gate with a Route serves plain requests through it, so a sandboxed client reaches the
// model API at the gate's own address with the route's token, never the real key. The
// Route forwards only to its upstream, whatever the request names, and CONNECT still
// needs the gate's token.
func TestGateRoutesPlainRequests(t *testing.T) {
	up := upstream(t, nil)
	h, err := NewHandler(t.Context(), Route{Upstream: up.URL + "/base", Header: "x-api-key", Value: "real-key", Prefix: "/v1/", Transport: up.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	r := startGate(t, context.Background(), Gate{Hosts: []string{"api.example.com"}, Route: h},
		map[string][]netip.Addr{"api.example.com": public})
	post := func(key string) (int, http.Header) {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, r.gate.URL()+"/v1/messages", strings.NewReader("{}"))
		if key != "" {
			req.Header.Set("X-Api-Key", key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header
	}
	if code, hdr := post(h.Token()); code != 200 || hdr.Get("Got-Key") != "real-key" || hdr.Get("Got-Path") != "/base/v1/messages" {
		t.Errorf("with token: status %d, key %q, path %q", code, hdr.Get("Got-Key"), hdr.Get("Got-Path"))
	}
	for _, key := range []string{"", r.gate.Token(), "real-key"} {
		if code, _ := post(key); code != http.StatusUnauthorized {
			t.Errorf("key %q: status %d", key, code)
		}
	}
	// An absolute URL does not pick the upstream.
	c, br, code, hdr := send(t, r.gate, "GET http://evil.example/v1/x HTTP/1.1\r\nHost: evil.example\r\nConnection: close\r\nX-Api-Key: "+h.Token())
	_, _ = io.Copy(io.Discard, br)
	_ = c.Close()
	if code != 200 || hdr.Get("Got-Host") != strings.TrimPrefix(up.URL, "https://") {
		t.Errorf("absolute URL: status %d, host %q", code, hdr.Get("Got-Host"))
	}
	if n := h.Sent(); n != 2 {
		t.Errorf("sent %d, want 2", n)
	}
	c, _, code, _ = send(t, r.gate, "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443")
	_ = c.Close()
	if code != http.StatusProxyAuthRequired {
		t.Errorf("CONNECT without the gate token: status %d", code)
	}
	if code := status(t, r.gate, "api.example.com:443"); code != http.StatusOK {
		t.Errorf("CONNECT with the gate token: status %d", code)
	}
}

// TestGateWithOnlyARoute: a gate with a route and no host starts (a model on this machine
// is reached through the route) and refuses every tunnel.
func TestGateWithOnlyARoute(t *testing.T) {
	route := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	s, err := StartGate(context.Background(), Gate{Route: route})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, s.URL(), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("route status %d", resp.StatusCode)
	}
}

// A gate's Route can be a Mux of two handlers: the model route as before, and a second
// route under /ahto/ with its own token. A token for one fails on the other, the second
// sees the path without the prefix and without the client's query, and it adds no
// credential of its own (NoCredential).
func TestGateMuxTwoRoutes(t *testing.T) {
	var seen struct{ path, query, auth, apiHeader string }
	local := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen.path, seen.query, seen.auth, seen.apiHeader = r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("X-Api-Key")
	}))
	t.Cleanup(local.Close)
	up := upstream(t, nil)
	model, err := NewHandler(t.Context(), Route{Upstream: up.URL + "/base", Header: "x-api-key", Value: "real-key", Prefix: "/v1/", Transport: up.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(model.Close)
	mcp, err := NewHandler(t.Context(), Route{Upstream: local.URL + "?tools=core&repo=r&pin=1", Header: "Authorization", Prefix: "/mcp", NoCredential: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mcp.Close)
	r := startGate(t, context.Background(), Gate{Route: Mux(model, "/ahto/", mcp)}, nil)
	do := func(path, hdr, val string) int {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, r.gate.URL()+path, strings.NewReader("{}"))
		req.Header.Set(hdr, val)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if c := do("/v1/messages", "X-Api-Key", model.Token()); c != 200 {
		t.Errorf("model route with its token: %d", c)
	}
	// A token for one route fails on the other, both ways.
	if c := do("/ahto/mcp", "Authorization", "Bearer "+model.Token()); c != http.StatusUnauthorized {
		t.Errorf("model token on the MCP route: %d", c)
	}
	if c := do("/v1/messages", "X-Api-Key", mcp.Token()); c != http.StatusUnauthorized {
		t.Errorf("MCP token on the model route: %d", c)
	}
	if mcp.Sent() != 0 {
		t.Fatal("a wrong token reached the MCP upstream")
	}
	if c := do("/ahto/mcp?repo=other&pin=0", "Authorization", "Bearer "+mcp.Token()); c != 200 {
		t.Fatalf("MCP route with its token: %d", c)
	}
	if seen.path != "/mcp" || seen.query != "tools=core&repo=r&pin=1" || seen.auth != "" || seen.apiHeader != "" {
		t.Errorf("upstream saw path %q query %q auth %q header %q", seen.path, seen.query, seen.auth, seen.apiHeader)
	}
	if c := do("/ahto/other", "Authorization", "Bearer "+mcp.Token()); c != http.StatusForbidden {
		t.Errorf("path outside /mcp: %d", c)
	}
}

func TestNoCredentialRouteIsHTTPOnly(t *testing.T) {
	if _, err := NewHandler(t.Context(), Route{Upstream: "https://127.0.0.1:1", Header: "Authorization", NoCredential: true}); err == nil {
		t.Error("NoCredential over https")
	}
	if _, err := NewHandler(t.Context(), Route{Upstream: "http://127.0.0.1:1", Header: "Authorization", Value: "x", NoCredential: true}); err == nil {
		t.Error("NoCredential with a value")
	}
}
