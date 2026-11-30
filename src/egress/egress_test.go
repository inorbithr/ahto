package egress

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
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
	req.Header.Set("X-Api-Key", "placeholder")
	req.Header.Set("Authorization", "Bearer placeholder")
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
	_, _ = io.WriteString(conn, "GET /v1/responses HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nAuthorization: Bearer placeholder\r\n\r\n")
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
	deadline := time.Now().Add(5 * time.Second)
	for answers(t, s) {
		if time.Now().After(deadline) {
			t.Fatal("the route still answers after its context ended")
		}
		time.Sleep(10 * time.Millisecond)
	}

	http.DefaultClient.CloseIdleConnections()
	up.Client().CloseIdleConnections()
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
