package protocol

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mochi-mqtt/server/v2/packets"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/inorbithr/ahto/src/protocol/keyrule"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"github.com/inorbithr/ahto/src/testmcp"
)

// The rate limits and idempotency keys of the protocol surfaces (atlas/rfc/0032).

// send is do that also returns the response headers.
func send(t *testing.T, method, url, body string, header ...string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, string(out)
}

// headerTransport adds headers to every request of an MCP client.
type headerTransport struct{ header http.Header }

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h.header {
		r.Header[k] = v
	}
	return http.DefaultTransport.RoundTrip(r)
}

const proxied = "CF-Connecting-IP"

func TestLimitSettings(t *testing.T) {
	var s Settings
	s.SetDefaults()
	l := s.Limits
	if l.Requests != (Rate{PerSecond: DefaultClientRate, Burst: DefaultClientBurst}) || l.Calls != l.Requests ||
		l.Global != (Rate{PerSecond: DefaultGlobalRate, Burst: DefaultGlobalBurst}) ||
		l.Idempotency != (Idempotency{TTL: Keep(DefaultIdempotencyTTL), KeyTTL: Keep(DefaultIdempotencyKey), MaxBytes: DefaultIdempotencyMax, MaxKeys: DefaultIdempotencyKeys, MaxKeysPerCaller: DefaultIdempotencyKeys / 4, SettleWindow: DefaultSettleWindow}) {
		t.Errorf("defaults = %+v", l)
	}
	// The tester tier is off unless a gateway sets it; set, a field left out is ten times the client's;
	// a limit that is off is off for a tester too.
	if l.Tester.On() {
		t.Errorf("the tester tier is on by default: %+v", l.Tester)
	}
	s = Settings{Limits: Limits{Tester: Tester{Requests: Rate{Burst: 7}}}}
	s.SetDefaults()
	if !s.Limits.Tester.On() || s.Limits.Tester.Requests != (Rate{PerSecond: 200, Burst: 7}) || s.Limits.Tester.Calls != (Rate{PerSecond: 200, Burst: 2000}) {
		t.Errorf("a set tester: %+v", s.Limits.Tester)
	}
	s = Settings{Limits: Limits{Requests: Rate{PerSecond: 5, Burst: 50}, Calls: Rate{Off: true}, Tester: Tester{Requests: Rate{Burst: 7}}}}
	s.SetDefaults()
	if s.Limits.Tester.Requests != (Rate{PerSecond: 50, Burst: 7}) || !s.Limits.Tester.Calls.Off {
		t.Errorf("tester follows the client: %+v", s.Limits.Tester)
	}
	// A field set is kept; only the zero ones are filled.
	s = Settings{Limits: Limits{Calls: Rate{PerSecond: 0.5}, Global: Rate{Off: true}}}
	s.SetDefaults()
	if s.Limits.Calls != (Rate{PerSecond: 0.5, Burst: DefaultClientBurst}) || !s.Limits.Global.Off {
		t.Errorf("partial = %+v", s.Limits)
	}
	if errs := s.Limits.validate(); len(errs) != 0 {
		t.Errorf("valid limits: %v", errs)
	}
	bad := Limits{Requests: Rate{PerSecond: -1, Burst: 1}, Calls: Rate{PerSecond: 1}, Global: Rate{Off: true, PerSecond: -1},
		Idempotency: Idempotency{TTL: Keep(-time.Second), KeyTTL: Keep(-time.Second)}}
	var forever Idempotency
	if err := yaml.Unmarshal([]byte("ttl: forever\nkey_ttl: 36h\nsettle_window: 5s"), &forever); err != nil || forever.TTL != Forever || forever.KeyTTL != Keep(36*time.Hour) || forever.SettleWindow != 5*time.Second {
		t.Errorf("forever: %+v %v", forever, err)
	}
	if err := yaml.Unmarshal([]byte("ttl: soon"), &forever); err == nil {
		t.Error("ttl: soon was accepted")
	}
	var all []string
	for _, err := range bad.validate() {
		all = append(all, err.Error())
	}
	got := strings.Join(all, "\n")
	for _, want := range []string{"protocol.limits.requests.per_second", "protocol.limits.calls.burst", "protocol.limits.idempotency.ttl", "protocol.limits.idempotency.key_ttl", "protocol.limits.idempotency.max_bytes"} {
		if !strings.Contains(got, want) {
			t.Errorf("validate lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "global") {
		t.Errorf("a rate that is off was checked:\n%s", got)
	}
}

func TestClientOf(t *testing.T) {
	for addr, want := range map[string]string{
		"203.0.113.7":          "203.0.113.7",
		"::ffff:203.0.113.7":   "203.0.113.7",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"2001:db8:1:2::9":      "2001:db8:1:2::/64",
		"fe80::1%eth0":         "fe80::/64",
		"not an address":       "?not an address",
	} {
		if got := clientKey(addr); got != want {
			t.Errorf("clientKey(%q) = %q, want %q", addr, got, want)
		}
	}
	req := func(remote string, header ...string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Add(header[i], header[i+1])
		}
		return r
	}
	for name, c := range map[string]struct {
		r    *http.Request
		want string
	}{
		"network peer":           {req("198.51.100.1:4000", proxied, "203.0.113.7"), "198.51.100.1"},
		"loopback, Cloudflare":   {req("127.0.0.1:4000", proxied, "203.0.113.7", "X-Real-IP", "203.0.113.8"), "203.0.113.7"},
		"loopback, X-Real-IP":    {req("[::1]:4000", "X-Real-IP", "203.0.113.8"), "203.0.113.8"},
		"loopback, last forward": {req("127.0.0.1:4000", "X-Forwarded-For", "192.0.2.1", "X-Forwarded-For", "10.0.0.1, 203.0.113.9"), "203.0.113.9"},
		"loopback, no proxy":     {req("127.0.0.1:4000"), ""},
	} {
		if got := clientOf(c.r); got != c.want {
			t.Errorf("%s: clientOf = %q, want %q", name, got, c.want)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter(Rate{PerSecond: 2, Burst: 2})
	now := time.Now()
	for range 2 {
		if l.take("a", now) != 0 {
			t.Fatal("the burst was refused")
		}
	}
	if wait := l.take("a", now); wait != 500*time.Millisecond {
		t.Errorf("over the burst: wait %s, want 500ms", wait)
	}
	if l.take("b", now) != 0 {
		t.Error("another key shares the bucket")
	}
	if l.take("a", now.Add(500*time.Millisecond)) != 0 {
		t.Error("a token did not come back after 1/rate")
	}
	later := now.Add(time.Hour)
	for i := range 3 {
		if refused := l.take("a", later) != 0; refused != (i == 2) {
			t.Errorf("an hour later, take %d: refused %v; a bucket refills to its burst and no more", i+1, refused)
		}
	}
	if off := newLimiter(Rate{Off: true}); off != nil || off.take("a", now) != 0 {
		t.Error("a rate that is off limits")
	}
	if retryAfter(time.Millisecond) != 1 || retryAfter(1500*time.Millisecond) != 2 {
		t.Error("retryAfter does not round up to whole seconds")
	}
}

// A proxied client over its burst of requests gets 429 with Retry-After; the person at
// this machine and other clients do not.
func TestRequestLimit(t *testing.T) {
	_, url := serveBehindProxy(t, Settings{Limits: Limits{Requests: Rate{PerSecond: 0.001, Burst: 3}}}, Options{})
	ping := url + "/v1/base/ping?message=hi"
	for i := range 3 {
		if code, _, body := send(t, "GET", ping, "", proxied, "203.0.113.7"); code != 200 {
			t.Fatalf("request %d: %d %s", i, code, body)
		}
	}
	code, h, body := send(t, "GET", ping, "", proxied, "203.0.113.7")
	if code != http.StatusTooManyRequests || h.Get("Retry-After") == "" || !strings.Contains(body, "too many requests") || !strings.Contains(body, `"code":"resource_exhausted"`) {
		t.Errorf("over the burst: %d %q %s", code, h.Get("Retry-After"), body)
	}
	if code, _, _ := send(t, "GET", ping, "", proxied, "203.0.113.8"); code != 200 {
		t.Errorf("another client: %d", code)
	}
	for range 5 {
		if code, _, _ := send(t, "GET", ping, ""); code != 200 {
			t.Fatalf("a request from this machine: %d", code)
		}
	}
	// An IPv6 client is its /64.
	for range 3 {
		send(t, "GET", ping, "", proxied, "2001:db8::1")
	}
	if code, _, _ := send(t, "GET", ping, "", proxied, "2001:db8::2"); code != http.StatusTooManyRequests {
		t.Errorf("the same /64: %d", code)
	}
}

// Over its burst of calls a client is refused on every surface, in that surface's way.
func TestCallLimit(t *testing.T) {
	s := Settings{Limits: Limits{Requests: Rate{PerSecond: 1000, Burst: 1000}, Calls: Rate{PerSecond: 0.001, Burst: 2}}}
	client := []string{proxied, "203.0.113.7"}
	gateway := func(t *testing.T) string {
		t.Helper()
		_, url := serveBehindProxy(t, s, Options{Local: []Local{echo(t, "echo")}})
		return url
	}

	t.Run("rest", func(t *testing.T) {
		url := gateway(t)
		for range 2 {
			if code, _, body := send(t, "POST", url+"/v1/echo/say", `{"text":"x"}`, client...); code != 200 {
				t.Fatalf("%d %s", code, body)
			}
		}
		code, h, body := send(t, "POST", url+"/v1/echo/say", `{"text":"x"}`, client...)
		if code != http.StatusTooManyRequests || h.Get("Retry-After") == "" || !strings.Contains(body, "too many calls") {
			t.Errorf("over the burst: %d %q %s", code, h.Get("Retry-After"), body)
		}
	})

	t.Run("jsonrpc", func(t *testing.T) {
		url := gateway(t)
		call := `{"jsonrpc":"2.0","id":1,"method":"echo.Say","params":{"text":"x"}}`
		for range 2 {
			if _, _, body := send(t, "POST", url+"/rpc", call, client...); !strings.Contains(body, "echo: x") {
				t.Fatal(body)
			}
		}
		if _, _, body := send(t, "POST", url+"/rpc", call, client...); !strings.Contains(body, "too many calls") {
			t.Errorf("over the burst: %s", body)
		}
	})

	t.Run("ws", func(t *testing.T) {
		url := gateway(t)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		c := dial(ctx, t, url+"/ws", "", client...)
		var last Frame
		for i := range 3 {
			raw, _ := json.Marshal(Frame{Type: FrameCall, ID: "c", Rpc: "echo.Say", Body: json.RawMessage(`{"text":"x"}`)})
			if err := c.Write(ctx, websocket.MessageText, raw); err != nil {
				t.Fatal(err)
			}
			for {
				_, raw, err := c.Read(ctx)
				if err != nil {
					t.Fatal(err)
				}
				var f Frame
				_ = json.Unmarshal(raw, &f)
				if f.Type == FrameEnd || f.Type == FrameError {
					last = f
					break
				}
			}
			if i < 2 && last.Type != FrameEnd {
				t.Fatalf("call %d: %+v", i, last)
			}
		}
		if last.Type != FrameError || last.Error == nil || last.Error.Code != "resource_exhausted" || !strings.Contains(last.Error.Message, "too many calls") {
			t.Errorf("over the burst: %+v", last)
		}
	})

	t.Run("mqtt", func(t *testing.T) {
		url := gateway(t)
		write, read := mqttClient(t, url, "", client...)
		write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Subscribe, Qos: 1}, PacketID: 1, Filters: packets.Subscriptions{{Filter: "rpc/#"}}})
		read(packets.Suback)
		var pk packets.Packet
		for range 3 {
			write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Publish}, TopicName: "rpc/echo.Say", Payload: []byte(`{"text":"x"}`)})
			pk = read(packets.Publish)
		}
		if pk.TopicName != "rpc/echo.Say/error" || !strings.Contains(string(pk.Payload), `"code":"resource_exhausted"`) {
			t.Errorf("over the burst: %s %s", pk.TopicName, pk.Payload)
		}
	})

	t.Run("mcp", func(t *testing.T) {
		url := gateway(t)
		session := testmcp.Session(t, url+"/mcp", &http.Client{Transport: headerTransport{http.Header{proxied: {"203.0.113.7"}}}})
		call := func() (string, bool) {
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "echo_say", Arguments: map[string]any{"text": "x"}})
			if err != nil {
				return err.Error(), true
			}
			return text(t, res), res.IsError
		}
		for range 2 {
			if out, failed := call(); failed {
				t.Fatal(out)
			}
		}
		if out, failed := call(); !failed || !strings.Contains(out, "too many calls") {
			t.Errorf("over the burst: %v %s", failed, out)
		}
	})

	t.Run("global", func(t *testing.T) {
		s := Settings{Limits: Limits{Global: Rate{PerSecond: 0.001, Burst: 3}}}
		_, url := serveBehindProxy(t, s, Options{Local: []Local{echo(t, "echo")}})
		for i := range 3 {
			ip := []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"}[i]
			if code, _, _ := send(t, "POST", url+"/v1/echo/say", `{"text":"x"}`, proxied, ip); code != 200 {
				t.Fatalf("client %d: %d", i, code)
			}
		}
		if code, _, _ := send(t, "POST", url+"/v1/echo/say", `{"text":"x"}`, proxied, "203.0.113.4"); code != http.StatusTooManyRequests {
			t.Errorf("a fourth client over the global burst: %d", code)
		}
		if code, _, _ := send(t, "POST", url+"/v1/echo/say", `{"text":"x"}`); code != 200 {
			t.Errorf("this machine over the global burst: %d", code)
		}
	})
}

// A keyed REST write runs once: a repeat gets the kept answer, another request under the
// key is refused, a failed call keeps nothing, and a read is not keyed.
func TestIdempotencyREST(t *testing.T) {
	_, url := serveBehindProxy(t, Settings{}, Options{Local: []Local{echo(t, "echo")}})
	say := func(key, text, ip string) (int, http.Header, string) {
		t.Helper()
		h := []string{HeaderIdempotencyKey, key}
		if ip != "" {
			h = append(h, proxied, ip)
		}
		return send(t, "POST", url+"/v1/echo/say", `{"text":"`+text+`"}`, h...)
	}
	replayed := func(h http.Header) bool { return h.Get(HeaderIdempotencyReplayed) == "true" }

	code, h, first := say("k1", "a", "203.0.113.7")
	if code != 200 || replayed(h) || !strings.Contains(first, "echo: a") {
		t.Fatalf("first: %d %v %s", code, h, first)
	}
	if code, h, body := say("k1", "a", "203.0.113.7"); code != 200 || !replayed(h) || body != first {
		t.Errorf("repeat: %d %v %s", code, replayed(h), body)
	}
	if code, _, body := say("k1", "b", "203.0.113.7"); code != 400 || !strings.Contains(body, "used for another request") {
		t.Errorf("another request under the key: %d %s", code, body)
	}
	if code, h, body := say("k1", "b", "203.0.113.8"); code != 200 || replayed(h) || !strings.Contains(body, "echo: b") {
		t.Errorf("the key of another client: %d %v %s", code, replayed(h), body)
	}
	if code, h, _ := say("k1", "a", ""); code != 200 || replayed(h) {
		t.Errorf("the key from this machine: %d %v", code, replayed(h))
	}

	// A failed call keeps nothing: it runs again, and the key is free for another body.
	for range 2 {
		if code, _, body := say("k2", "fail", "203.0.113.7"); code != 400 || !strings.Contains(body, "asked to fail") {
			t.Errorf("failed call: %d %s", code, body)
		}
	}
	if code, h, _ := say("k2", "c", "203.0.113.7"); code != 200 || replayed(h) {
		t.Errorf("the key of a failed call: %d %v", code, replayed(h))
	}

	ping := url + "/v1/base/ping?message=hi"
	for range 2 {
		if code, h, _ := send(t, "GET", ping, "", HeaderIdempotencyKey, "k3"); code != 200 || replayed(h) {
			t.Errorf("a read with a key: %d %v", code, replayed(h))
		}
	}

	for name, key := range map[string]string{"empty": "", "not ASCII": "kä", "control": "k\tk", "too long": strings.Repeat("k", MaxIdempotencyKey+1)} {
		if code, _, body := say(key, "a", ""); code != 400 || !strings.Contains(body, HeaderIdempotencyKey) {
			t.Errorf("%s key: %d %s", name, code, body)
		}
	}
	if code, _, body := say(strings.Repeat("k", MaxIdempotencyKey), "a", ""); code != 200 {
		t.Errorf("a key of the longest length: %d %s", code, body)
	}
}

// A key covers one call; a JSON-RPC batch of two writes under it is refused for the second.
func TestIdempotencyBatch(t *testing.T) {
	_, url := serveBehindProxy(t, Settings{}, Options{Local: []Local{echo(t, "echo")}})
	batch := `[{"jsonrpc":"2.0","id":1,"method":"echo.Say","params":{"text":"a"}},{"jsonrpc":"2.0","id":2,"method":"echo.Say","params":{"text":"b"}}]`
	_, _, body := send(t, "POST", url+"/rpc", batch, HeaderIdempotencyKey, "k")
	if !strings.Contains(body, "covers one call") || strings.Count(body, "echo: ") != 1 {
		t.Errorf("batch under one key: %s", body)
	}
}

// The store: a key whose call still runs is refused with Aborted, a finished one replays,
// an answer too large or expired is not kept, and forgotten keys do not pile up.
func TestIdempotencyClaim(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) { testIdempotencyClaim(t, kind) })
	}
}

func testIdempotencyClaim(t *testing.T, kind string) {
	g, _ := serveWith(t, Settings{}, tableOptions(t, kind, Options{Local: []Local{echo(t, "echo")}}))
	rpc, ok := g.Lookup("echo.Say")
	if !ok {
		t.Fatal("echo.Say not found")
	}
	msg := func(d protoreflect.MessageDescriptor, text string) *dynamicpb.Message {
		m := dynamicpb.NewMessage(d)
		m.Set(d.Fields().ByName("text"), protoreflect.ValueOfString(text))
		return m
	}
	req := msg(rpc.Method.Input(), "a")
	claim := func(key string) (*idemClaim, *dynamicpb.Message, error) {
		t.Helper()
		c, replay, err := g.claim(t.Context(), g.identity(), &visit{client: "c", key: key}, SurfaceREST, "", "", rpc, req)
		out, _ := replay.(*dynamicpb.Message)
		return c, out, err
	}

	c, _, err := claim("k")
	if c == nil || err != nil {
		t.Fatalf("first claim: %v %v", c, err)
	}
	if _, _, err := claim("k"); status.Code(err) != codes.Aborted {
		t.Errorf("a claim while the call runs: %v", err)
	}
	c.finish(msg(rpc.Method.Output(), "echo: a"))
	if c2, out, err := claim("k"); c2 != nil || err != nil || out.Get(out.Descriptor().Fields().ByName("text")).String() != "echo: a" {
		t.Errorf("a claim after the call: %v %v %v", c2, out, err)
	}

	v := &visit{client: "c", key: "one"}
	if c, _, err := g.claim(t.Context(), g.identity(), v, SurfaceJSONRPC, "", "", rpc, req); c == nil || err != nil {
		t.Fatalf("first call of a request: %v", err)
	}
	if _, _, err := g.claim(t.Context(), g.identity(), v, SurfaceJSONRPC, "", "", rpc, req); status.Code(err) != codes.InvalidArgument {
		t.Errorf("second call of a request: %v", err)
	}
	if c, _, err := g.claim(t.Context(), g.identity(), &visit{client: "c", key: "ws"}, SurfaceWS, "", "", rpc, req); c == nil || err != nil {
		t.Errorf("a key on a WebSocket call: %v %v", c, err)
	}

	// Too large: an answer over max_bytes/16 is not kept, and the key stays used: a repeat
	// is answer_expired, never a second apply.
	g.rec.set.MaxBytes = idempotencyAnswerShare
	c, _, _ = claim("big")
	c.finish(msg(rpc.Method.Output(), "echo: more than one byte"))
	if c, _, err := claim("big"); c != nil || reasonOf(err) != ReasonAnswerExpired {
		t.Errorf("the key of an answer too large: %v %v", c, err)
	}
	g.rec.set.MaxBytes = DefaultIdempotencyMax

	// Expired: the answer is gone and the key stays used until key_ttl.
	g.rec.set.TTL = Keep(time.Millisecond)
	c, _, _ = claim("old")
	c.finish(msg(rpc.Method.Output(), "echo: a"))
	time.Sleep(5 * time.Millisecond)
	if c, _, err := claim("old"); c != nil || reasonOf(err) != ReasonAnswerExpired {
		t.Errorf("an expired answer: %v %v", c, err)
	}
	g.rec.set.KeyTTL = Keep(time.Millisecond)
	time.Sleep(5 * time.Millisecond)
	if c, _, err := claim("old"); c == nil || err != nil {
		t.Errorf("a key past key_ttl: %v %v", c, err)
	}
	g.rec.set.TTL, g.rec.set.KeyTTL = Keep(DefaultIdempotencyTTL), Keep(DefaultIdempotencyKey)

	// Keys of failed calls leave no row behind.
	before, err := g.RecordStats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		c, _, _ := claim("gone" + time.Duration(i).String())
		c.drop()
	}
	if after, err := g.RecordStats(t.Context()); err != nil || after.Rows != before.Rows {
		t.Errorf("rows %d -> %d after dropped keys: %v", before.Rows, after.Rows, err)
	}
}

// A keyed write sent twice in WebSocket frames has one effect and the same answer; the
// same key from another client is not shared; a bad key is refused.
func TestIdempotencyWS(t *testing.T) {
	var runs, runs2 atomic.Int32
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	defer release()
	_, url := serveBehindProxy(t, Settings{}, Options{Local: []Local{echoGated(t, "echo", &runs, gate, ""), echoGated(t, "other", &runs2, nil, "other")}})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	callRpc := func(c *websocket.Conn, rpc, id, key, body string) Frame {
		t.Helper()
		raw, _ := json.Marshal(Frame{Type: FrameCall, ID: id, Rpc: rpc, IdempotencyKey: key, Body: json.RawMessage(body)})
		if err := c.Write(ctx, websocket.MessageText, raw); err != nil {
			t.Fatal(err)
		}
		var first Frame
		for {
			_, raw, err := c.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var f Frame
			if err := json.Unmarshal(raw, &f); err != nil {
				t.Fatal(err)
			}
			if f.Type == FrameEnd {
				return first
			}
			if first.Type == "" {
				first = f
			}
			if f.Type == FrameError {
				return f
			}
		}
	}
	say := func(c *websocket.Conn, id, key, text string) Frame {
		t.Helper()
		return callRpc(c, "echo.Say", id, key, `{"text":"`+text+`"}`)
	}
	a := dial(ctx, t, url+"/ws", "", proxied, "203.0.113.7")
	first := say(a, "1", "k1", "a")
	if first.Type != FrameData || !strings.Contains(string(first.Body), "echo: a") {
		t.Fatalf("first: %+v", first)
	}
	if again := say(a, "2", "k1", "a"); again.Type != FrameData || string(again.Body) != string(first.Body) {
		t.Errorf("repeat: %+v", again)
	}
	// The repeat on another connection of the same client is the same call.
	a2 := dial(ctx, t, url+"/ws", "", proxied, "203.0.113.7")
	if again := say(a2, "1", "k1", "a"); string(again.Body) != string(first.Body) {
		t.Errorf("repeat on a second connection: %+v", again)
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("effects of the same keyed write: %d, want 1", n)
	}
	if f := say(a, "3", "k1", "b"); f.Error == nil || !strings.Contains(f.Error.Message, "used for another request") {
		t.Errorf("another request under the key: %+v", f)
	}
	b := dial(ctx, t, url+"/ws", "", proxied, "203.0.113.8")
	if f := say(b, "1", "k1", "a"); f.Type != FrameData || !strings.Contains(string(f.Body), "echo: a") || runs.Load() != 2 {
		t.Errorf("the key of another client: %+v, effects %d", f, runs.Load())
	}
	// The same key and body on another rpc is another request.
	if f := say(a, "3a", "k3", ""); f.Type != FrameData {
		t.Fatalf("empty body: %+v", f)
	}
	if f := callRpc(a, "other.Say", "3b", "k3", `{"text":""}`); f.Error == nil || f.Error.Code != "invalid_argument" || runs2.Load() != 0 {
		t.Errorf("same key and body, another rpc: %+v, effects %d", f, runs2.Load())
	}
	// A second frame with the key of a call that is still running is refused.
	held := make(chan Frame, 1)
	go func() { held <- say(a2, "7", "k2", "hold") }()
	for runs.Load() != 4 {
		select {
		case <-ctx.Done():
			t.Fatal("the held call never started")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if f := say(a, "8", "k2", "hold"); f.Error == nil || f.Error.Code != "aborted" || runs.Load() != 4 {
		t.Errorf("key of a call still running: %+v, effects %d", f, runs.Load())
	}
	release()
	if f := <-held; f.Type != FrameData {
		t.Errorf("held call: %+v", f)
	}
	// A call without a key, or with the key in the upgrade request only, is not keyed.
	say(a, "4", "", "a")
	say(a, "5", "", "a")
	if n := runs.Load(); n != 6 {
		t.Errorf("effects after two calls without a key: %d, want 6", n)
	}
	// A key in the upgrade request covers no frame: two keyless calls on such a
	// connection are two effects.
	h := dial(ctx, t, url+"/ws", "", proxied, "203.0.113.9", HeaderIdempotencyKey, "upgrade-key")
	say(h, "1", "", "a")
	say(h, "2", "", "a")
	if n := runs.Load(); n != 8 {
		t.Errorf("effects after two calls without a key on a keyed upgrade: %d, want 8", n)
	}
	for name, key := range map[string]string{"not ASCII": "kä", "control": "k\tk", "too long": strings.Repeat("k", MaxIdempotencyKey+1)} {
		if f := say(a, "6", key, "a"); f.Error == nil || f.Error.Code != "invalid_argument" {
			t.Errorf("%s key: %+v", name, f)
		}
	}
}

// The same for MQTT: the key is the Idempotency-Key user property of the request.
func TestIdempotencyMQTT(t *testing.T) {
	var runs atomic.Int32
	_, url := serveBehindProxy(t, Settings{}, Options{Local: []Local{echoCounting(t, "echo", &runs)}})
	prop := HeaderIdempotencyKey
	client := func(ip string) func(key, text string) packets.Packet {
		write, read := mqttClient(t, url, "", proxied, ip)
		write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Subscribe, Qos: 1}, PacketID: 1, Filters: packets.Subscriptions{{Filter: "replies/" + ip}}})
		read(packets.Suback)
		return func(key, text string) packets.Packet {
			t.Helper()
			pk := packets.Packet{
				FixedHeader: packets.FixedHeader{Type: packets.Publish}, TopicName: "rpc/echo.Say", Payload: []byte(`{"text":"` + text + `"}`),
				Properties: packets.Properties{ResponseTopic: "replies/" + ip},
			}
			if key != "" {
				pk.Properties.User = []packets.UserProperty{{Key: prop, Val: key}}
			}
			write(pk)
			return read(packets.Publish)
		}
	}
	a, b := client("203.0.113.7"), client("203.0.113.8")
	first := a("k1", "a")
	if !strings.Contains(string(first.Payload), "echo: a") {
		t.Fatalf("first: %s", first.Payload)
	}
	if again := a("k1", "a"); string(again.Payload) != string(first.Payload) {
		t.Errorf("repeat: %s", again.Payload)
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("effects of the same keyed write: %d, want 1", n)
	}
	if pk := a("k1", "b"); !strings.Contains(string(pk.Payload), "used for another request") {
		t.Errorf("another request under the key: %s", pk.Payload)
	}
	if pk := b("k1", "a"); !strings.Contains(string(pk.Payload), "echo: a") || runs.Load() != 2 {
		t.Errorf("the key of another client: %s, effects %d", pk.Payload, runs.Load())
	}
	a("", "a")
	if n := runs.Load(); n != 3 {
		t.Errorf("effects of a call without a key: %d, want 3", n)
	}
	// The user property name is matched without case, as the header is.
	prop = "idempotency-key"
	if pk := a("k1", "a"); string(pk.Payload) != string(first.Payload) || runs.Load() != 3 {
		t.Errorf("a lower-case property name: %s, effects %d, want the first answer and 3", pk.Payload, runs.Load())
	}
	prop = HeaderIdempotencyKey
	if pk := a("kä", "a"); !strings.Contains(string(pk.Payload), "invalid_argument") {
		t.Errorf("a bad key: %s", pk.Payload)
	}
}

// A write that carries a secret is not keyed: the gateway would keep the invite and its
// code until the key expires. The call log keeps nothing of the same calls.
func TestKeyedSkipsSecretRPCs(t *testing.T) {
	want := map[string]bool{"p2p_create_invite": false, "p2p_join_network": false, "p2p_admit_member": false, "p2p_finish_join": false, "p2p_announce_join": false}
	for _, rpc := range CatalogRpcs() {
		if Secret(rpc) {
			if keyrule.Rpc(rpc) {
				t.Errorf("%s is keyed: its answer would be kept for a replay", rpc.Method.FullName())
			}
			if !keepsNothing(rpc.Tool) {
				t.Errorf("%s is secret but the call log keeps its arguments", rpc.Tool)
			}
		}
		if _, ok := want[rpc.Tool]; ok {
			want[rpc.Tool] = Secret(rpc)
		}
	}
	for tool, secret := range want {
		if !secret {
			t.Errorf("%s is not secret", tool)
		}
	}
}

// serveBehindProxy serves s and o as a gateway behind a proxy on this machine, as these tests send
// the client's address in a forwarding header: such a gateway sets allow_remote (a request
// with a forwarding header is refused without it, atlas/adr/0071), and a pass-through
// Authorize stands in for sign-in so the writes the tests make need no write token.
func serveBehindProxy(t *testing.T, s Settings, o Options) (*Gateway, string) {
	t.Helper()
	s.AllowRemote = true
	o.Identity.Authorize = func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }
	return serveWith(t, s, o)
}

// serveBehindCaddy runs a real Caddy in front of a gateway with the header rules of the
// deploy role's Caddyfile (the global block and the demo snippet, read from the template and
// changed only in the trusted ranges, the upstream and two switches that keep a test off the
// network), and returns the proxy's URL. trusted is Caddy's trusted_proxies for the test: the
// test client is 127.0.0.1, so it is a trusted peer when trusted holds it. The test skips
// where no working caddy is on PATH.
func serveBehindCaddy(t *testing.T, trusted string, s Settings) string {
	t.Helper()
	return serveBehindCaddyLink(t, trusted, s, Options{}, nil)
}

// serveBehindCaddyLink is serveBehindCaddy with the gateway's options, and with the temporary
// tester link on when link holds the variables of its block (the template's {{ ... }} names and
// their values).
func serveBehindCaddyLink(t *testing.T, trusted string, s Settings, o Options, link map[string]string) string {
	t.Helper()
	bin, err := exec.LookPath("caddy")
	if err == nil {
		err = exec.CommandContext(t.Context(), bin, "version").Run()
	}
	if err != nil {
		t.Skip("no working caddy on PATH")
	}
	_, gw := serveBehindProxy(t, s, o)
	gu, _ := url.Parse(gw)
	listen := func() string {
		l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		return l.Addr().String()
	}
	front := listen()

	raw, err := os.ReadFile("../../deploy/ansible/roles/ahto/templates/Caddyfile.j2")
	if err != nil {
		t.Fatal(err)
	}
	conf, _, ok := strings.Cut(string(raw), "{% if ahto_domain %}")
	if !ok {
		t.Fatal("the Caddyfile template has no {% if ahto_domain %}: update this test")
	}
	keep := ""
	if link != nil {
		keep = "$1"
	}
	conf = regexp.MustCompile(`(?s)\{% if ahto_tester_link %\}\n(.*?)\{% endif %\}\n`).ReplaceAllString(conf, keep)
	for name, value := range link {
		if !strings.Contains(conf, name) {
			t.Fatalf("the Caddyfile template no longer has %q: update this test", name)
		}
		conf = strings.ReplaceAll(conf, name, value)
	}
	conf = strings.ReplaceAll(conf, "{{ ahto_tester_link_header }}", DefaultTesterProxyHeader)
	for _, r := range [][2]string{
		{"{{ ahto_cloudflare_ranges | join(' ') }}", trusted},
		{"reverse_proxy 127.0.0.1:8080", "reverse_proxy " + gu.Host},
		{"{\n\tservers {", "{\n\tadmin off\n\tauto_https off\n\tservers {"},
	} {
		if !strings.Contains(conf, r[0]) {
			t.Fatalf("the Caddyfile template no longer has %q: update this test", r[0])
		}
		conf = strings.ReplaceAll(conf, r[0], r[1])
	}
	if strings.Contains(conf, "{{ ") || strings.Contains(conf, "{% ") {
		t.Fatal("the Caddyfile template has a variable this test does not fill: update this test")
	}
	conf += "http://" + front + " {\n\timport demo\n}\n"

	dir := t.TempDir()
	file := filepath.Join(dir, "Caddyfile")
	if err := os.WriteFile(file, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bin, "run", "--config", file, "--adapter", "caddyfile")
	cmd.Env = append(os.Environ(), "XDG_DATA_HOME="+dir, "XDG_CONFIG_HOME="+dir, "HOME="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for range 100 {
		if c, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", front); err == nil {
			_ = c.Close()
			return "http://" + front
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("caddy did not listen")
	return ""
}

// The proxy's client-address rule, proven without the CDN in front: real Caddy with the
// deploy Caddyfile's rules, a gateway with a per-client bucket of 3 requests behind it (the
// bucket every per-client limit uses, sign-in starts included: clientOf). Each shape sends
// four requests and reports which answered 200; a shared bucket refuses the fourth.
func TestProxyClientAddressRule(t *testing.T) {
	s := Settings{Limits: Limits{Requests: Rate{PerSecond: 0.001, Burst: 3}}}
	ping := "/api/v1/base/ping?message=hi"
	// run sends four requests with the headers hdr(i) gives and returns the four statuses.
	run := func(t *testing.T, front string, hdr func(i int) []string) (codes [4]int) {
		t.Helper()
		for i := range codes {
			codes[i], _, _ = send(t, "GET", front+ping, "", hdr(i)...)
		}
		return codes
	}
	forged := func(i int) []string {
		return []string{"CF-Connecting-IP", fmt.Sprintf("198.51.100.%d", 10+i), "X-Real-IP", fmt.Sprintf("198.51.100.%d", 20+i), "X-Forwarded-For", fmt.Sprintf("198.51.100.%d, 198.51.100.%d", 30+i, 40+i)}
	}
	shared := [4]int{200, 200, 200, http.StatusTooManyRequests}

	t.Run("an untrusted peer sending all three headers is one bucket, its own address", func(t *testing.T) {
		front := serveBehindCaddy(t, "203.0.113.0/24", s)
		if got := run(t, front, forged); got != shared {
			t.Errorf("four requests: %v, want one shared bucket %v", got, shared)
		}
		// The same bucket a request with no address headers is in.
		if code, _, _ := send(t, "GET", front+ping, ""); code != http.StatusTooManyRequests {
			t.Errorf("a request with no headers from the same peer: %d, want 429 (the shared bucket)", code)
		}
	})

	t.Run("a trusted peer's CF-Connecting-IP wins over a different leftmost X-Forwarded-For", func(t *testing.T) {
		front := serveBehindCaddy(t, "127.0.0.1/32", s)
		hdr := func(i int) []string {
			return []string{"CF-Connecting-IP", "203.0.113.7", "X-Forwarded-For", fmt.Sprintf("198.51.100.%d, 203.0.113.99", 10+i)}
		}
		if got := run(t, front, hdr); got != shared {
			t.Errorf("one real address, a different X-Forwarded-For each time: %v, want one bucket %v", got, shared)
		}
		if code, _, _ := send(t, "GET", front+ping, "", "CF-Connecting-IP", "203.0.113.8"); code != 200 {
			t.Errorf("another real address: %d, want its own bucket", code)
		}
	})

	// The client address is read from CF-Connecting-IP only: a trusted peer that sends none is
	// keyed on its own address, whatever X-Forwarded-For holds.
	t.Run("a trusted peer without CF-Connecting-IP is keyed on its own address", func(t *testing.T) {
		front := serveBehindCaddy(t, "127.0.0.1/32", s)
		hdr := func(i int) []string { return []string{"X-Forwarded-For", fmt.Sprintf("198.51.100.%d", 10+i)} }
		if got := run(t, front, hdr); got != shared {
			t.Errorf("four X-Forwarded-For values: %v, want one bucket %v", got, shared)
		}
	})

	t.Run("a trusted peer without CF-Connecting-IP, the client appended to X-Forwarded-For", func(t *testing.T) {
		front := serveBehindCaddy(t, "127.0.0.1/32", s)
		hdr := func(i int) []string {
			return []string{"X-Forwarded-For", fmt.Sprintf("198.51.100.%d, 203.0.113.50", 10+i)}
		}
		if got := run(t, front, hdr); got != shared {
			t.Errorf("X-Forwarded-For with the client appended: %v, want one bucket %v", got, shared)
		}
	})
}

// KeyedMethod is the gateway's keyed rule for a gRPC method path: a write is keyed, a read, a
// sign-in, a stream and an unknown method are not.
func TestKeyedMethod(t *testing.T) {
	for method, want := range map[string]bool{
		"/ahto.task.v1.TaskService/AddTask":            true,
		"/ahto.task.v1.TaskService/ListTasks":          false,
		"/ahto.task.v1.TaskService/GetTask":            false,
		"/ahto.identity.v1.IdentityService/GetSession": false,
		"/ahto.nothing.v1.Nothing/Do":                  false,
		"garbage":                                      false,
	} {
		if got := KeyedMethod(method); got != want {
			t.Errorf("KeyedMethod(%q) = %v, want %v", method, got, want)
		}
	}
}

// CancelRun changes a run's state, so it is a keyed write: a retry with the same
// Idempotency-Key is answered from the record and stops nothing twice. CancelDispatch is
// the same write between two gateways. The reads of runs are not keyed.
func TestCancelRunIsKeyed(t *testing.T) {
	want := map[string]bool{"agent_cancel_run": true, "agent_cancel_dispatch": true, "agent_get_run": false, "agent_watch_run": false}
	for _, rpc := range CatalogRpcs() {
		if k, ok := want[rpc.Tool]; ok {
			if keyrule.Rpc(rpc) != k {
				t.Errorf("%s: keyed %v, want %v", rpc.Tool, keyrule.Rpc(rpc), k)
			}
			delete(want, rpc.Tool)
		}
	}
	for tool := range want {
		t.Errorf("%s is not in the catalog", tool)
	}
}

// key_ttl shorter than ttl would forget a key while its answer is still kept, and the call
// could run twice; load refuses it.
func TestIdempotencyKeyTTLAtLeastTTL(t *testing.T) {
	for name, tc := range map[string]struct {
		i  Idempotency
		ok bool
	}{
		"key_ttl below ttl":       {Idempotency{TTL: Keep(48 * time.Hour), KeyTTL: Keep(24 * time.Hour), MaxBytes: 1}, false},
		"ttl forever, key_ttl 7d": {Idempotency{TTL: Forever, KeyTTL: Keep(DefaultIdempotencyKey), MaxBytes: 1}, false},
		"equal":                   {Idempotency{TTL: Keep(24 * time.Hour), KeyTTL: Keep(24 * time.Hour), MaxBytes: 1}, true},
		"both forever":            {Idempotency{TTL: Forever, KeyTTL: Forever, MaxBytes: 1}, true},
		"key_ttl forever":         {Idempotency{TTL: Keep(24 * time.Hour), KeyTTL: Forever, MaxBytes: 1}, true},
	} {
		var l Limits
		l.setDefaults()
		l.Idempotency = tc.i
		l.Idempotency.MaxKeys, l.Idempotency.MaxKeysPerCaller = 1, 1
		errs := l.validate()
		if (len(errs) == 0) != tc.ok {
			t.Errorf("%s: %v", name, errs)
		}
	}
	var l Limits
	l.setDefaults()
	if errs := l.validate(); len(errs) != 0 {
		t.Errorf("the defaults: %v", errs)
	}
}

func TestIdempotencyMaxKeys(t *testing.T) {
	var l Limits
	l.setDefaults()
	if i := l.Idempotency; i.MaxKeys != DefaultIdempotencyKeys || i.MaxKeysPerCaller != DefaultIdempotencyKeys/4 {
		t.Errorf("defaults: %d keys, %d a caller", i.MaxKeys, i.MaxKeysPerCaller)
	}
	for name, tc := range map[string]struct {
		keys, caller int64
		ok           bool
	}{
		"share follows a lowered cap": {100, 0, true},
		"share equal to the cap":      {100, 100, true},
		"share over the cap":          {100, 101, false},
		"negative cap":                {-1, 0, false},
		"negative share":              {100, -1, false},
	} {
		var l Limits
		l.Idempotency.MaxKeys, l.Idempotency.MaxKeysPerCaller = tc.keys, tc.caller
		l.setDefaults()
		if errs := l.validate(); (len(errs) == 0) != tc.ok {
			t.Errorf("%s: %v", name, errs)
		}
		if tc.keys == 100 && tc.caller == 0 && l.Idempotency.MaxKeysPerCaller != 25 {
			t.Errorf("%s: share %d, want 25", name, l.Idempotency.MaxKeysPerCaller)
		}
	}
}

// A signed-in tester (Identity.Tester) is limited by person, at the tester rates, and not by address:
// a visitor stays at the client rates, a second person has a bucket of their own, the same person
// from another address shares theirs, and the global limit still caps testers (atlas/prd/0017).
func TestTesterLimits(t *testing.T) {
	// The session secret names the person: "aa" is alice, "bb" is bob, any other is no tester.
	secret := func(b string) string { return strings.Repeat(b, 32) }
	hash := func(b string) [32]byte { raw, _ := hex.DecodeString(secret(b)); return sha256.Sum256(raw) }
	people := map[[32]byte]string{hash("aa"): "alice", hash("bb"): "bob"}
	tester := func(c *Caller) string { return people[c.Session] }
	serve := func(t *testing.T, global Rate, tier bool) func(ip, session string, most int) int {
		limits := Limits{Requests: Rate{PerSecond: 0.001, Burst: 2}, Calls: Rate{PerSecond: 0.001, Burst: 2}, Global: global}
		if tier {
			limits.Tester = Tester{Requests: Rate{PerSecond: 0.001, Burst: 6}, Calls: Rate{PerSecond: 0.001, Burst: 5}}
		}
		_, url := serveBehindProxy(t, Settings{Limits: limits}, Options{Local: []Local{echo(t, "echo")}, Identity: Identity{Tester: tester}})
		// calls is how many calls the caller makes before the first refusal, at most most.
		return func(ip, session string, most int) int {
			h := []string{proxied, ip}
			if session != "" {
				h = append(h, SessionHeader, session)
			}
			n := 0
			for n < most {
				if code, _, _ := send(t, "POST", url+"/v1/echo/say", `{"text":"x"}`, h...); code != http.StatusOK {
					break
				}
				n++
			}
			return n
		}
	}

	t.Run("tiers", func(t *testing.T) {
		calls := serve(t, Rate{PerSecond: 1000, Burst: 1000}, true)
		for _, r := range []struct {
			who, ip, session string
			want             int
		}{
			{"a visitor: the client burst", "203.0.113.1", "", 2},
			{"a signed-in caller the hook names no one for: a visitor", "203.0.113.2", secret("cc"), 2},
			{"alice: the tester burst", "203.0.113.3", secret("aa"), 5},
			{"alice from another address: the same bucket, per credential", "203.0.113.4", secret("aa"), 0},
			{"bob from the address of a visitor: a bucket of his own", "203.0.113.1", secret("bb"), 5},
		} {
			if got := calls(r.ip, r.session, 20); got != r.want {
				t.Errorf("%s: %d calls, want %d", r.who, got, r.want)
			}
		}
	})

	// Off by default: the same gateway with no tester set counts a named person as a client.
	t.Run("off unless set", func(t *testing.T) {
		calls := serve(t, Rate{PerSecond: 1000, Burst: 1000}, false)
		if got := calls("203.0.113.7", secret("aa"), 20); got != 2 {
			t.Errorf("a tester on a gateway with no tester tier made %d calls, want the client burst 2", got)
		}
	})

	t.Run("global cap", func(t *testing.T) {
		calls := serve(t, Rate{PerSecond: 0.001, Burst: 3}, true)
		if got := calls("203.0.113.5", secret("aa"), 20); got != 3 {
			t.Errorf("a tester made %d calls, want the global cap 3", got)
		}
		if got := calls("203.0.113.6", secret("bb"), 20); got != 0 {
			t.Errorf("a second tester made %d calls past the global cap", got)
		}
	})
}

// A WebSocket that began as a tester's keeps the tester rate only while the tester is one: the tier is
// asked again for each call, so a person revoked or ended after the upgrade falls to the client rate at once.
func TestTesterWebSocketRechecked(t *testing.T) {
	var revoked atomic.Bool
	tester := func(*Caller) string {
		if revoked.Load() {
			return ""
		}
		return "alice"
	}
	limits := Limits{Requests: Rate{PerSecond: 1000, Burst: 1000}, Calls: Rate{PerSecond: 0.001, Burst: 2},
		Tester: Tester{Requests: Rate{PerSecond: 1000, Burst: 1000}, Calls: Rate{PerSecond: 0.001, Burst: 20}}, Global: Rate{PerSecond: 1000, Burst: 1000}}
	_, url := serveBehindProxy(t, Settings{Limits: limits}, Options{Local: []Local{echo(t, "echo")}, Identity: Identity{Tester: tester}})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c := dial(ctx, t, url+"/ws", "", proxied, "203.0.113.9", SessionHeader, strings.Repeat("aa", 32))
	call := func() string {
		raw, _ := json.Marshal(Frame{Type: FrameCall, ID: "c", Rpc: "echo.Say", Body: json.RawMessage(`{"text":"x"}`)})
		if err := c.Write(ctx, websocket.MessageText, raw); err != nil {
			t.Fatal(err)
		}
		for {
			_, raw, err := c.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var f Frame
			_ = json.Unmarshal(raw, &f)
			if f.Type == FrameEnd {
				return "ok"
			}
			if f.Type == FrameError {
				return "refused"
			}
		}
	}
	for i := range 5 { // past the client burst of 2: the tester rate
		if got := call(); got != "ok" {
			t.Fatalf("call %d as a tester: %s", i, got)
		}
	}
	revoked.Store(true)
	refused := false
	for range 3 { // the client bucket has 2 tokens and takes no more
		if call() == "refused" {
			refused = true
		}
	}
	if !refused {
		t.Error("a tester revoked after the upgrade kept the tester rate on its open socket")
	}
}

// The tester link as testers use it, through a real Caddy with the deploy role's rules: an MCP client signs in on
// every request with basic auth at /api/mcp, a browser holds the cookie. A right login gets the tester rate; a wrong
// one is a 401, and a visitor keeps the public rate. The hash is of a password made up for this test.
func TestTesterLinkBehindCaddy(t *testing.T) {
	const password, hash = "pw-for-this-test", "$2a$04$o080OcTIl7ctmA8yn5tIRezo9nlJnPecviNGOXaOwUC3vppV3sHn6"
	secret, dir := strings.Repeat("ab", 32), t.TempDir()
	secretFile, usersFile := filepath.Join(dir, "link.secret"), filepath.Join(dir, "link.users")
	for file, text := range map[string]string{secretFile: secret, usersFile: "tester " + hash + "\n"} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	wide := Rate{PerSecond: 1000, Burst: 1000}
	const visitor, tester = 2, 5
	limits := Limits{
		Requests: wide, Calls: Rate{PerSecond: 0.001, Burst: visitor}, Global: wide,
		Tester:      Tester{Requests: wide, Calls: Rate{PerSecond: 0.001, Burst: tester}},
		TesterProxy: TesterProxy{SecretFile: secretFile},
	}
	front := serveBehindCaddyLink(t, "127.0.0.1/32", Settings{Limits: limits}, Options{Local: []Local{echo(t, "echo")}}, map[string]string{
		"{{ ahto_tester_link_users_file }}":          usersFile,
		"{{ ahto_tester_link_caddy_secret_file }}":   secretFile,
		"{{ ahto_tester_link_cookie_days * 86400 }}": "86400",
	})
	basic := func(scheme, user, pw string) string {
		return scheme + " " + base64.StdEncoding.EncodeToString([]byte(user+":"+pw))
	}
	// Each case has its own client address, so its own bucket.
	client := 0
	address := func() string { client++; return fmt.Sprintf("203.0.113.%d", client) }

	for _, c := range []struct {
		name string
		h    http.Header
		want int
	}{
		{"mcp, right login", http.Header{"Authorization": {basic("Basic", "tester", password)}}, tester},
		{"mcp, right login, lower-case scheme", http.Header{"Authorization": {basic("basic", "tester", password)}}, tester},
		{"mcp, no login", http.Header{}, visitor},
		{"mcp, no login, forged tester header", http.Header{DefaultTesterProxyHeader: {secret}}, visitor},
	} {
		c.h.Set(proxied, address())
		session := testmcp.Session(t, front+"/api/mcp", &http.Client{Transport: headerTransport{c.h}})
		n := 0
		for n < 20 {
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "echo_say", Arguments: map[string]any{"text": "x"}})
			if err != nil || res.IsError {
				break
			}
			n++
		}
		if n != c.want {
			t.Errorf("%s: %d calls before the first refusal, want %d", c.name, n, c.want)
		}
	}

	const hello = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	for _, c := range []struct {
		name, authorization string
		caddy               bool
	}{
		{"wrong password", basic("Basic", "tester", "wrong"), true},
		{"wrong password, lower-case scheme", basic("basic", "tester", "wrong"), true},
		{"wrong user", basic("Basic", "someone", password), true},
		{"not a login", "Basic x", true},
		{"a session goes to ahto, not to the tester login", "Bearer x", false},
	} {
		code, h, _ := send(t, "POST", front+"/api/mcp", hello, "Accept", "application/json, text/event-stream", "Authorization", c.authorization, proxied, address())
		asked := code == http.StatusUnauthorized && strings.HasPrefix(h.Get("WWW-Authenticate"), "Basic ")
		if asked != c.caddy {
			t.Errorf("%s: status %d, WWW-Authenticate %q; want the tester login's refusal: %v", c.name, code, h.Get("WWW-Authenticate"), c.caddy)
		}
	}

	for _, c := range []struct {
		name, cookie string
		want         int
	}{
		{"browser, the link's cookie", "ahto_tester=" + secret, tester},
		{"browser, a wrong cookie", "ahto_tester=" + strings.Repeat("cd", 32), visitor},
	} {
		n, ip := 0, address()
		for n < 20 {
			if code, _, _ := send(t, "POST", front+"/api/v1/echo/say", `{"text":"x"}`, "Cookie", c.cookie, proxied, ip); code != http.StatusOK {
				break
			}
			n++
		}
		if n != c.want {
			t.Errorf("%s: %d calls before the first refusal, want %d", c.name, n, c.want)
		}
	}
	if code, _, _ := send(t, "GET", front+"/tester", "", proxied, address()); code != http.StatusUnauthorized {
		t.Errorf("/tester with no login: %d, want 401", code)
	}
}

// The temporary tester link: a proxy on this machine vouches for a request with a header that holds a shared
// secret; such a request is limited at the tester rates, per client address. Every other request keeps its tier.
func TestTesterProxy(t *testing.T) {
	secret := strings.Repeat("ab", 32)
	file := filepath.Join(t.TempDir(), "tester.secret")
	if err := os.WriteFile(file, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	limits := Limits{Requests: Rate{PerSecond: 0.001, Burst: 2}, Calls: Rate{PerSecond: 0.001, Burst: 2}, Global: Rate{PerSecond: 1000, Burst: 1000},
		Tester: Tester{Requests: Rate{PerSecond: 0.001, Burst: 6}, Calls: Rate{PerSecond: 0.001, Burst: 5}}}
	link := limits
	link.TesterProxy = TesterProxy{SecretFile: file}
	// calls makes calls from peer (a socket address) for client ip with the given header values until the first refusal.
	serve := func(t *testing.T, l Limits) func(peer, ip string, h ...string) int {
		g, _ := serveBehindProxy(t, Settings{Limits: l}, Options{Local: []Local{echo(t, "echo")}})
		return func(peer, ip string, h ...string) int {
			n := 0
			for n < 20 {
				req := httptest.NewRequestWithContext(t.Context(), "POST", "/v1/echo/say", strings.NewReader(`{"text":"x"}`))
				req.RemoteAddr = peer
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set(proxied, ip)
				for i := 0; i+1 < len(h); i += 2 {
					req.Header.Set(h[i], h[i+1])
				}
				rec := httptest.NewRecorder()
				g.Router().ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					break
				}
				n++
			}
			return n
		}
	}
	const local, remote = "127.0.0.1:5000", "203.0.113.9:5000"
	calls := serve(t, link)
	for _, c := range []struct {
		name, peer, ip string
		h              []string
		want           int
	}{
		{"loopback peer, right secret: the tester burst", local, "203.0.113.1", []string{DefaultTesterProxyHeader, secret}, 5},
		{"the same address again: its bucket is spent (per address)", local, "203.0.113.1", []string{DefaultTesterProxyHeader, secret}, 0},
		{"another address: a bucket of its own", local, "203.0.113.2", []string{DefaultTesterProxyHeader, secret}, 5},
		{"wrong secret: the client burst", local, "203.0.113.3", []string{DefaultTesterProxyHeader, secret[:63] + "c"}, 2},
		{"short secret: the client burst", local, "203.0.113.4", []string{DefaultTesterProxyHeader, secret[:10]}, 2},
		{"no header: the client burst", local, "203.0.113.5", nil, 2},
		{"untrusted peer, right secret: the client burst", remote, "203.0.113.6", []string{DefaultTesterProxyHeader, secret}, 2},
	} {
		if got := calls(c.peer, c.ip, c.h...); got != c.want {
			t.Errorf("%s: %d calls, want %d", c.name, got, c.want)
		}
	}

	// Off by default: with no tester_proxy a right header changes nothing.
	off := serve(t, limits)
	if got := off(local, "203.0.113.7", DefaultTesterProxyHeader, secret); got != 2 {
		t.Errorf("tester_proxy unset: %d calls, want the client burst 2", got)
	}

	// The secret file is read at start: a missing or short one stops the gateway, and its error never holds the secret.
	for name, path := range map[string]string{"missing": filepath.Join(t.TempDir(), "none"), "short": func() string {
		p := filepath.Join(t.TempDir(), "short")
		_ = os.WriteFile(p, []byte("tooshort-secret"), 0o600)
		return p
	}()} {
		bad := limits
		bad.TesterProxy = TesterProxy{SecretFile: path}
		_, err := New(t.Context(), Settings{Limits: bad}, Options{Version: "test"})
		if err == nil {
			t.Errorf("%s secret file: no error", name)
		} else if strings.Contains(err.Error(), "tooshort-secret") {
			t.Errorf("%s secret file: the error holds the secret: %v", name, err)
		}
	}

	// A set tester_proxy turns the tier on with its default rates and a default header.
	var s Settings
	s.Limits.TesterProxy = TesterProxy{SecretFile: file}
	s.SetDefaults()
	if !s.Limits.Tester.On() || s.Limits.TesterProxy.Header != DefaultTesterProxyHeader {
		t.Errorf("defaults with tester_proxy: %+v", s.Limits)
	}
}

// BenchmarkGuard is the per-request classing in the guard: a client behind a proxy (no tester link),
// and the same with the link set, a request that passed the password and one that carries no header.
func BenchmarkGuard(b *testing.B) {
	file := filepath.Join(b.TempDir(), "s")
	secret := strings.Repeat("ab", 32)
	_ = os.WriteFile(file, []byte(secret), 0o600)
	for _, c := range []struct {
		name   string
		link   bool
		header string
	}{{"off", false, ""}, {"link_no_header", true, ""}, {"link_vouched", true, secret}} {
		b.Run(c.name, func(b *testing.B) {
			s := Settings{AllowRemote: true, Limits: Limits{Requests: Rate{Off: true}, Calls: Rate{Off: true}}}
			if c.link {
				s.Limits.TesterProxy = TesterProxy{SecretFile: file}
			}
			s.SetDefaults()
			g, err := New(b.Context(), s, Options{Version: "test"})
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(g.Close)
			h := g.guard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			req := httptest.NewRequestWithContext(b.Context(), "GET", "/healthz", nil)
			req.RemoteAddr = "127.0.0.1:5000"
			req.Header.Set(proxied, "203.0.113.1")
			w := httptest.NewRecorder()
			b.ReportAllocs()
			for b.Loop() {
				if c.header != "" {
					req.Header[DefaultTesterProxyHeader] = []string{c.header}
				}
				h.ServeHTTP(w, req)
			}
		})
	}
}
