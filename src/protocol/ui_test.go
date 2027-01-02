package protocol

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// get sends a GET with the headers and returns the response with its body read.
// reply is what get read: the status, the headers and the body.
type reply struct {
	code   int
	header http.Header
	body   string
}

func get(t *testing.T, url string, header ...string) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, _ := io.ReadAll(res.Body)
	return reply{res.StatusCode, res.Header, string(body)}
}

// With a web app the gateway's own paths answer as before, the app fills the rest, and the
// gateway is also below /api with that prefix in its pages (ui.go).
func TestWebApp(t *testing.T) {
	app := fstest.MapFS{
		"index.html":          {Data: []byte("<!doctype html><title>app</title>")},
		"assets/index-ab1.js": {Data: []byte("console.log(1)")},
		"docs/gateway.md":     {Data: []byte("# The gateway")},
		"favicon.svg":         {Data: []byte("<svg/>")},
	}
	_, url := serveWith(t, Settings{}, Options{UI: app})
	html := []string{"Accept", "text/html,application/xhtml+xml,*/*;q=0.8"}

	for _, c := range []struct {
		path   string
		header []string
		code   int
		want   string // in the body
		cache  string // Cache-Control
	}{
		{"/", nil, 200, "<title>app</title>", "no-cache"},
		{"/index.html", nil, 200, "<title>app</title>", "no-cache"},
		{"/docs/getting-started", html, 200, "<title>app</title>", "no-cache"},
		{"/assets/index-ab1.js", nil, 200, "console.log", "public, max-age=31536000, immutable"},
		{"/docs/gateway.md", nil, 200, "# The gateway", "no-cache"},
		{"/assets/gone.js", html, 404, `"code"`, ""},
		{"/docs/gone.md", html, 404, `"code"`, ""},
		{"/somewhere", nil, 404, `"code"`, ""},
		{"/healthz", html, 200, `{"status":"ok"}`, ""},
		{"/v1/base/ping", html, 200, "{", ""},
		{"/v1/nothing/here", html, 404, "no route matches the path", ""},
		{"/api/healthz", nil, 200, `{"status":"ok"}`, ""},
		{"/api/v1/base/ping", nil, 200, "{", ""},
		{"/api/v1/nothing", html, 404, "no route matches the path", ""},
	} {
		res := get(t, url+c.path, c.header...)
		if res.code != c.code || !strings.Contains(res.body, c.want) {
			t.Errorf("%s: %d, want %d with %q in %.200s", c.path, res.code, c.code, c.want, res.body)
		}
		if c.cache != "" && res.header.Get("Cache-Control") != c.cache {
			t.Errorf("%s: Cache-Control %q, want %q", c.path, res.header.Get("Cache-Control"), c.cache)
		}
		if c.code == 200 && c.cache != "" && res.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", c.path)
		}
		if c.code == 200 && c.cache != "" && (res.header.Get("Content-Security-Policy") != "frame-ancestors 'self'" || res.header.Get("X-Frame-Options") != "SAMEORIGIN") {
			t.Errorf("%s: no frame headers: %v", c.path, res.header)
		}
	}
	if ct := get(t, url+"/docs/gateway.md").header.Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
		t.Errorf(".md: Content-Type %q", ct)
	}

	// The gateway's pages name /api in their paths, after a proxy's own prefix.
	if txt := get(t, url+"/api/llms.txt").body; !strings.Contains(txt, "- [openapi](/api/openapi.json)") {
		t.Errorf("/api/llms.txt has no /api paths:\n%.600s", txt)
	}
	// Behind a proxy's own prefix the gateway sets allow_remote (a forwarding header is
	// refused without it, atlas/adr/0071).
	_, proxied := serveWith(t, Settings{AllowRemote: true, Listen: "127.0.0.1:8080"}, Options{UI: app})
	if txt := get(t, proxied+"/api/llms.txt", "X-Forwarded-Prefix", "/ahto").body; !strings.Contains(txt, "(/ahto/api/openapi.json)") {
		t.Errorf("/api/llms.txt behind /ahto:\n%.600s", txt)
	}
	// At the root the gateway's own page wins over the app's file of the same name.
	if txt := get(t, url+"/llms.txt").body; !strings.Contains(txt, "- [openapi](/openapi.json)") {
		t.Errorf("/llms.txt is not the gateway's:\n%.300s", txt)
	}
	// Only GET and HEAD reach the app.
	if code, _ := do(t, "POST", url+"/", ""); code == 200 {
		t.Errorf("POST /: %d", code)
	}
}

// On a loopback gateway with identity off the gateway hands its own served page the write
// token so the embedded app's same-origin writes pass the gate at Invoke (atlas/studies/0036,
// ADR 0027). The token is injected only into index.html, only when the gate is live, and the
// same-origin policy keeps a cross-site page from reading it. Assets and other files never
// carry it, and a token with HTML-special characters cannot break out of the script.
func TestWebAppWriteToken(t *testing.T) {
	app := fstest.MapFS{
		"index.html":          {Data: []byte("<!doctype html><head><title>app</title></head><body></body>")},
		"assets/index-ab1.js": {Data: []byte("console.log(1)")},
	}
	const token = `tok</script><x>&"'`

	// Identity off with a write token: index.html carries it, assets do not.
	_, url := serveWith(t, Settings{WriteToken: token}, Options{UI: app})
	idx := get(t, url+"/")
	if !strings.Contains(idx.body, "Ahto-Write") || !strings.Contains(idx.body, `window.fetch`) {
		t.Errorf("served index.html has no write-token shim:\n%.400s", idx.body)
	}
	if !strings.Contains(idx.body, "window.ahtoWriteToken=t") {
		t.Errorf("served index.html does not keep the token for the page's WebSocket:\n%.400s", idx.body)
	}
	if strings.Contains(idx.body, token) || strings.Contains(idx.body, "</script><x>") {
		t.Errorf("the token is not HTML-escaped in the page:\n%.400s", idx.body)
	}
	if strings.Contains(idx.body, `\u003c/script\u003e`) == false {
		t.Errorf("expected the token's < > escaped as \\u00xx:\n%.400s", idx.body)
	}
	if js := get(t, url+"/assets/index-ab1.js"); strings.Contains(js.body, "Ahto-Write") {
		t.Errorf("an asset carries the write token: %.200s", js.body)
	}

	// No write token: the page is served untouched.
	_, plain := serveWith(t, Settings{}, Options{UI: app})
	if b := get(t, plain+"/").body; strings.Contains(b, "Ahto-Write") {
		t.Errorf("index.html carries a token with none set:\n%.200s", b)
	}

	// allow_remote: the page goes to anyone who reaches the port or a proxy in front of it,
	// so it never carries the token, whatever the listen address (atlas/adr/0071).
	_, remote := serveWith(t, Settings{WriteToken: token, AllowRemote: true, Listen: "127.0.0.1:8080"}, Options{UI: app})
	if b := get(t, remote+"/").body; strings.Contains(b, "Ahto-Write") || strings.Contains(b, "ahtoWriteToken") {
		t.Errorf("index.html carries the token on a gateway with allow_remote:\n%.200s", b)
	}

	// Identity on (Authorize set): identity decides every call, so no token is injected.
	auth := func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "someone", nil }
	_, ident := serveWith(t, Settings{WriteToken: token}, Options{UI: app, Identity: Identity{Authorize: auth}})
	if b := get(t, ident+"/").body; strings.Contains(b, "Ahto-Write") {
		t.Errorf("index.html carries a token while identity is on:\n%.200s", b)
	}
}

// Without a web app nothing changes: "/" is the gateway's JSON 404 and /api is not a prefix.
func TestNoWebApp(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{})
	for path, code := range map[string]int{"/": 404, "/api/healthz": 404, "/healthz": 200} {
		res := get(t, url+path, "Accept", "text/html")
		if res.code != code || (code == 404 && !strings.Contains(res.header.Get("Content-Type"), "json")) {
			t.Errorf("%s: %d %s %.100s", path, res.code, res.header.Get("Content-Type"), res.body)
		}
	}
}
