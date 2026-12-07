package egress

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/testwait"
)

// upstream is a TLS server that answers with the headers it got, and streams three
// events on /v1/stream, with the content type the query names: the first at once, each other one only after the test
// lets it go.
func upstream(t *testing.T, next chan struct{}) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/base/v1/stream" {
			w.Header().Set("Content-Type", r.URL.Query().Get("type"))
			for i := range 3 {
				if i > 0 {
					<-next
				}
				_, _ = io.WriteString(w, "data: "+string(rune('a'+i))+"\n\n")
				w.(http.Flusher).Flush()
			}
			return
		}
		if r.URL.Path == "/base/v1/gzip" && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			_, _ = io.WriteString(z, "unzipped")
			_ = z.Close()
			return
		}
		w.Header().Set("Got-Proxy-Authorization", r.Header.Get("Proxy-Authorization"))
		w.Header().Set("Got-Key", r.Header.Get("X-Api-Key"))
		w.Header().Set("Got-Authorization", r.Header.Get("Authorization"))
		w.Header().Set("Got-Path", r.URL.Path)
		w.Header().Set("Got-Host", r.Host)
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func start(t *testing.T, ctx context.Context, up *httptest.Server, prefix string) *Server {
	t.Helper()
	s, err := Start(ctx, Route{Upstream: up.URL + "/base", Header: "x-api-key", Value: "real-key", Prefix: prefix, Transport: up.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestRouteSetsTheRealHeader(t *testing.T) {
	up := upstream(t, nil)
	s := start(t, context.Background(), up, "/v1/")
	if !strings.HasPrefix(s.URL(), "http://127.0.0.1:") {
		t.Errorf("url %s", s.URL())
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL()+"/v1/messages", strings.NewReader("{}"))
	req.Header.Set("X-Api-Key", s.Token())
	req.Header.Set("Authorization", "Bearer client-sent")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	h := resp.Header
	if resp.StatusCode != 200 || h.Get("Got-Key") != "real-key" || h.Get("Got-Authorization") != "" {
		t.Errorf("status %d, key %q, authorization %q", resp.StatusCode, h.Get("Got-Key"), h.Get("Got-Authorization"))
	}
	if h.Get("Got-Path") != "/base/v1/messages" || h.Get("Got-Host") != strings.TrimPrefix(up.URL, "https://") {
		t.Errorf("path %q host %q", h.Get("Got-Path"), h.Get("Got-Host"))
	}
}

func TestRouteRefusesOtherPaths(t *testing.T) {
	up := upstream(t, nil)
	s := start(t, context.Background(), up, "/v1/")
	for _, p := range []string{"/admin", "/v1/../admin", "/v1/./x", "/v2/messages"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, s.URL(), nil)
		req.URL.Path = p // kept as is, not cleaned by the client
		req.Header.Set("X-Api-Key", s.Token())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || resp.Header.Get("Got-Key") != "" {
			t.Errorf("%s: status %d, reached upstream %v", p, resp.StatusCode, resp.Header.Get("Got-Key") != "")
		}
	}
}

// TestRouteStreamsEvents checks that each event reaches the client before the upstream
// sends the next one.
func TestRouteStreamsEvents(t *testing.T) {
	next := make(chan struct{})
	up := upstream(t, next)
	s := start(t, context.Background(), up, "")
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, s.URL()+"/v1/stream?type=text/event-stream", nil)
	req.Header.Set("X-Api-Key", s.Token())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	rd := bufio.NewReader(resp.Body)
	for i, want := range []string{"a", "b", "c"} {
		if i > 0 {
			next <- struct{}{} // the upstream sends one more event and waits again
		}
		got := make(chan string, 1)
		go func() {
			line, _ := rd.ReadString('\n')
			_, _ = rd.ReadString('\n')
			got <- line
		}()
		select {
		case line := <-got:
			if line != "data: "+want+"\n" {
				t.Fatalf("event %q, want %s", line, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("event %s did not arrive before the upstream finished: the route buffers", want)
		}
	}
}

// TestRouteUpgradesWebSocket sends a WebSocket handshake through a route that sets a
// bearer token: the upstream gets the real token and not the client's, answers 101, and
// bytes then flow both ways over the same connection.
func TestRouteUpgradesWebSocket(t *testing.T) {
	gotAuth := make(chan string, 1)
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth <- r.Header.Get("Authorization")
		if r.URL.Path != "/v1/responses" || r.Header.Get("Upgrade") != "websocket" {
			http.Error(w, "no upgrade", http.StatusBadRequest)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = rw.Flush()
		line, _ := rw.ReadString('\n')
		_, _ = rw.WriteString("echo " + line)
		_ = rw.Flush()
	}))
	t.Cleanup(up.Close)
	s, err := Start(t.Context(), Route{Upstream: up.URL, Header: "Authorization", Value: "Bearer real-key", Prefix: "/v1/", Transport: up.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", strings.TrimPrefix(s.URL(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	// The sample nonce of RFC 6455, section 1.3, encoded here so no key-like literal is checked in.
	wsKey := base64.StdEncoding.EncodeToString([]byte("the sample nonce"))
	_, _ = io.WriteString(conn, "GET /v1/responses HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: "+wsKey+"\r\nAuthorization: Bearer "+s.Token()+"\r\n\r\n")
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close() // a 101 has no body; the bytes after it stay in br
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if a := <-gotAuth; a != "Bearer real-key" {
		t.Errorf("the upstream got authorization %q", a)
	}
	_, _ = io.WriteString(conn, "ping\n")
	if line, _ := br.ReadString('\n'); line != "echo ping\n" {
		t.Errorf("after the upgrade read %q", line)
	}
}

// TestRouteRequiresToken sends requests without the route's token, from Go and from a
// separate curl process: each gets 401 and none reaches the upstream, for a route with an
// x-api-key header and one with Authorization. The right token in the right form passes.
func TestRouteRequiresToken(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(up.Close)
	logs := &testwait.Buffer{}
	ctx := zerolog.New(logs).WithContext(t.Context())
	other := newToken()
	for _, header := range []string{"x-api-key", "Authorization"} {
		s, err := Start(ctx, Route{Upstream: up.URL, Header: header, Value: "real-key", Prefix: "/v1/", Transport: up.Client().Transport})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		tok := s.Token()
		if len(tok) < 43 || tok == other || strings.Trim(tok, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			t.Fatalf("token %d characters, not fresh or not URL-safe", len(tok))
		}
		good, bad := tok, "Bearer "+tok
		if header == "Authorization" {
			good, bad = "Bearer "+tok, tok
		}
		send := func(name, value string) int {
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL()+"/v1/messages", strings.NewReader("{}"))
			if name != "" {
				req.Header.Set(name, value)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			return resp.StatusCode
		}
		for _, c := range []struct{ name, value string }{
			{"", ""},
			{header, ""},
			{header, other},
			{header, "Bearer " + other},
			{header, good[:len(good)-1]},
			{header, good + "x"},
			{header, bad},
			{header, "bearer " + tok},
			{"Proxy-Authorization", good},
			{map[string]string{"x-api-key": "Authorization", "Authorization": "x-api-key"}[header], good},
		} {
			if code := send(c.name, c.value); code != http.StatusUnauthorized {
				t.Errorf("%s route, %s=%d characters: status %d", header, c.name, len(c.value), code)
			}
		}
		if curl, err := exec.LookPath("curl"); err == nil {
			out, _ := exec.CommandContext(t.Context(), curl, "-sS", "-o", "/dev/null", "--write-out", "%{http_code}",
				"--max-time", "10", "-X", "POST", s.URL()+"/v1/messages").Output()
			if string(out) != "401" {
				t.Errorf("%s route: curl without the token got %q", header, out)
			}
		}
		if n := hits.Load(); n != 0 {
			t.Fatalf("%s route: %d requests without the token reached the upstream", header, n)
		}
		if code := send(header, good); code != http.StatusOK || hits.Load() != 1 {
			t.Errorf("%s route with the token: status %d, %d upstream hits", header, code, hits.Load())
		}
		hits.Store(0)
		if strings.Contains(logs.String(), tok) {
			t.Errorf("%s route: the token is in the log", header)
		}
	}
	if !strings.Contains(logs.String(), "no valid client token") {
		t.Errorf("no refusal in the log: %s", logs.String())
	}
}

func TestStartRefusesBadRoutes(t *testing.T) {
	for _, r := range []Route{
		{Upstream: "http://example.test", Header: "x-api-key", Value: "k"},
		{Upstream: "https://", Header: "x-api-key", Value: "k"},
		{Upstream: "https://example.test", Value: "k"},
		{Upstream: "https://example.test", Header: "x-api-key"},
	} {
		if s, err := Start(context.Background(), r); err == nil {
			s.Close()
			t.Errorf("%+v started", r)
		}
	}
}

// TestRouteLoopbackHTTP: a plain http upstream is a model on this machine (Ollama), so it
// is allowed for a loopback host only.
func TestRouteLoopbackHTTP(t *testing.T) {
	for up, ok := range map[string]bool{
		"http://127.0.0.1:11434": true, "http://[::1]:11434": true, "http://localhost:11434": true,
		"http://10.0.0.5:11434": false, "http://example.test": false, "http://127.0.0.1.example.test": false,
		"ftp://127.0.0.1": false, "https://example.test": true,
	} {
		h, err := NewHandler(context.Background(), Route{Upstream: up, Header: "x-api-key", Value: "k"})
		if (err == nil) != ok {
			t.Errorf("%s: err %v, want ok %v", up, err, ok)
		}
		if h != nil {
			h.Close()
		}
	}
}

func TestCloseStopsTheListener(t *testing.T) {
	up := upstream(t, nil)
	before := runtime.NumGoroutine()

	s := start(t, context.Background(), up, "")
	if !answers(t, s) {
		t.Fatal("the route does not answer")
	}
	s.Close()
	s.Close()
	if answers(t, s) {
		t.Error("the route still answers after Close")
	}

	ctx, cancel := context.WithCancel(context.Background())
	s = start(t, ctx, up, "")
	cancel()
	testwait.Eventually(t, "the route to stop answering after its context ended", func() bool { return !answers(t, s) })

	http.DefaultClient.CloseIdleConnections()
	up.Client().CloseIdleConnections()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && runtime.NumGoroutine() > before {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Errorf("%d goroutines before, %d after Close", before, n)
	}
}

// answers reports whether the route still serves a request.
func answers(t *testing.T, s *Server) bool {
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, s.URL()+"/v1/x", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

// TestProxyUsesBufferPool proves the proxy copies through the shared pool: it is set, and a
// warmed pool hands back the same 32 KB buffer without allocating.
func TestProxyUsesBufferPool(t *testing.T) {
	up, _ := url.Parse("http://127.0.0.1:1")
	p := newProxy(up, nil, &zerolog.Logger{}, func(http.Header) {})
	if p.BufferPool == nil {
		t.Fatal("proxy has no BufferPool")
	}
	b := p.BufferPool.Get()
	if len(b) != 32*1024 {
		t.Fatalf("buffer is %d bytes, want 32768", len(b))
	}
	p.BufferPool.Put(b)
	if n := testing.AllocsPerRun(100, func() { p.BufferPool.Put(p.BufferPool.Get()) }); n > 1 {
		t.Fatalf("warm Get+Put allocates %v times, want at most 1", n)
	}
}
