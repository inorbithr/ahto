package protocol

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog"
)

// wsRaw is a WebSocket to url that sends and reads frames as JSON text.
func wsRaw(t *testing.T, url string, header ...string) (send func(string), recv func() string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	c := dial(ctx, t, url+"/ws", "", header...)
	send = func(s string) {
		t.Helper()
		if err := c.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	recv = func() string {
		t.Helper()
		_, raw, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	return send, recv
}

// TestWebSocketWriteGate: with identity off and a write token set, a write over /ws needs
// the token in the first frame (type "auth"). Without it, or with a wrong one, the write is
// refused as it is over HTTP; a read needs no token; a client that sets the Ahto-Write
// header on the upgrade (a program, not a browser) is let through as before.
func TestWebSocketWriteGate(t *testing.T) {
	const token = "ws-write-token"
	_, url := serveWith(t, Settings{WriteToken: token}, Options{Local: []Local{echo(t, "echo")}})
	write := `{"type":"call","id":"w","rpc":"echo.Say","body":{"text":"x"}}`
	read := `{"type":"call","id":"r","rpc":"base.Ping","body":{"message":"hi"}}`
	denied := func(t *testing.T, got string) {
		t.Helper()
		if !strings.Contains(got, `"type":"error"`) || !strings.Contains(got, `"code":"permission_denied"`) {
			t.Errorf("frame = %s, want a permission_denied error", got)
		}
	}

	t.Run("no auth frame", func(t *testing.T) {
		send, recv := wsRaw(t, url)
		send(write)
		denied(t, recv())
	})
	t.Run("wrong token", func(t *testing.T) {
		send, recv := wsRaw(t, url)
		send(`{"type":"auth","token":"nope"}`)
		denied(t, recv())
		send(write)
		denied(t, recv())
	})
	t.Run("right token", func(t *testing.T) {
		send, recv := wsRaw(t, url)
		send(`{"type":"auth","token":"` + token + `"}`)
		send(write)
		if got := recv(); !strings.Contains(got, "echo: x") {
			t.Errorf("frame = %s, want the echo", got)
		}
	})
	t.Run("auth after a call", func(t *testing.T) {
		send, recv := wsRaw(t, url)
		send(read)
		recv()
		recv()
		send(`{"type":"auth","token":"` + token + `"}`)
		if got := recv(); !strings.Contains(got, `"code":"invalid_argument"`) {
			t.Errorf("frame = %s, want invalid_argument", got)
		}
		send(write)
		denied(t, recv())
	})
	t.Run("read needs no token", func(t *testing.T) {
		send, recv := wsRaw(t, url)
		send(read)
		if got := recv(); !strings.Contains(got, `"message":"hi"`) {
			t.Errorf("frame = %s, want the ping", got)
		}
	})
	t.Run("header on the upgrade", func(t *testing.T) {
		send, recv := wsRaw(t, url, WriteHeader, token)
		send(write)
		if got := recv(); !strings.Contains(got, "echo: x") {
			t.Errorf("frame = %s, want the echo", got)
		}
	})
}

// TestWebSocketHandlerWithoutGuard: the handler never runs a call with no Caller. Reached
// without the guard in front of it, a write still needs the token.
func TestWebSocketHandlerWithoutGuard(t *testing.T) {
	g, _ := serveWith(t, Settings{WriteToken: "tok"}, Options{Local: []Local{echo(t, "echo")}})
	srv := httptest.NewServer(g.wsHandler())
	t.Cleanup(srv.Close)
	send, recv := wsRaw(t, srv.URL)
	send(`{"type":"call","id":"w","rpc":"echo.Say","body":{"text":"x"}}`)
	if got := recv(); !strings.Contains(got, `"code":"permission_denied"`) {
		t.Errorf("frame = %s, want permission_denied", got)
	}
}

// TestWebSocketOrigin: a WebSocket upgrade has no CORS, so the guard takes one only with no Origin
// (a program) or the gateway's own origin. A page on another loopback port is refused on /ws and
// /mqtt, as it cannot read an HTTP answer either.
func TestWebSocketOrigin(t *testing.T) {
	_, url := serve(t, Settings{})
	cases := []struct {
		name, origin string
		ok           bool
	}{
		{"no origin", "", true},
		{"same origin", url, true},
		{"other loopback port", "http://127.0.0.1:1", false},
		{"other loopback name", "http://localhost" + strings.TrimPrefix(url, "http://127.0.0.1"), false},
		{"other site", "https://example.com", false},
	}
	for _, path := range []string{"/ws", "/mqtt"} {
		for _, tc := range cases {
			t.Run(path+" "+tc.name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				opts := &websocket.DialOptions{HTTPHeader: http.Header{}}
				if tc.origin != "" {
					opts.HTTPHeader.Set("Origin", tc.origin)
				}
				if path == "/mqtt" {
					opts.Subprotocols = []string{"mqtt"}
				}
				c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http")+path, opts) //nolint:bodyclose // the library closes it
				if err == nil {
					_ = c.CloseNow()
				}
				if tc.ok && err != nil {
					t.Fatalf("Origin %q refused: %v", tc.origin, err)
				}
				if !tc.ok && (err == nil || resp == nil || resp.StatusCode != http.StatusForbidden) {
					t.Fatalf("Origin %q: err %v, resp %v; want a 403", tc.origin, err, resp)
				}
			})
		}
	}
}

// TestGatewayCloseWhileMQTTConnects: Close must not stop the broker under a connection that is
// being set up (mochi-mqtt's Server.Close raced EstablishConnection, issue 850). A closed http
// server does not wait for hijacked connections, so the gateway has to.
func TestGatewayCloseWhileMQTTConnects(t *testing.T) {
	for range 20 {
		g, err := New(t.Context(), Settings{}, Options{Version: "test", Environment: "development", Logger: zerolog.Nop()})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(g.Router())
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/mqtt", &websocket.DialOptions{Subprotocols: []string{"mqtt"}}) //nolint:bodyclose // the library closes it
				if err == nil {
					_ = c.CloseNow()
				}
			}()
		}
		g.Close()
		wg.Wait()
		srv.Close()
	}
}
