package protocol

import (
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// The pages for agents come from the catalog: a denied rpc is on none of them, and the
// paths follow the REST mount and the proxy's prefix (atlas/rfc/0012).
func TestDiscoveryPages(t *testing.T) {
	// The prefix comes in X-Forwarded-Prefix, so the gateway is behind a proxy and sets
	// allow_remote (a forwarding header is refused without it, atlas/adr/0071).
	_, url := serveWith(t, Settings{
		AllowRemote: true, Listen: "127.0.0.1:8080",
		Rpcs:     Policy{Deny: []string{"base.BaseService.GetInfo"}},
		Surfaces: map[string]SurfaceSettings{SurfaceREST: {Path: "/v/"}},
	}, Options{})

	code, txt := do(t, "GET", url+"/llms.txt", "")
	for _, want := range []string{"# ahto\n", "\n> A gateway to ", "There is no authentication.", "## Surfaces", "- [openapi](/openapi.json)",
		"## base", "- base_ping (GET /v/v1/base/ping)", "curl -s 'http://127.0.0.1:", "/v/v1/base/ping'", `"method":"base.Ping"`, `"method":"tools/list"`} {
		if code != 200 || !strings.Contains(txt, want) {
			t.Errorf("llms.txt: %d, no %q in\n%s", code, want, txt)
		}
	}
	if strings.Contains(txt, "base_get_info") || strings.Contains(txt, "JSON-RPC method") {
		t.Errorf("llms.txt has a denied call or the full text:\n%s", txt)
	}

	code, full := do(t, "GET", url+"/llms-full.txt?backend=base", "")
	if code != 200 || !strings.Contains(full, "JSON-RPC method: base.Ping") || !strings.Contains(full, "  - message (string)") || strings.Contains(full, "base_get_info") {
		t.Errorf("llms-full.txt: %d\n%s", code, full)
	}
	if code, _ := do(t, "GET", url+"/llms-full.txt?backend=nope", ""); code != 404 {
		t.Errorf("unknown backend: %d", code)
	}
	if code, _ := do(t, "POST", url+"/llms.txt", ""); code != 405 {
		t.Errorf("POST llms.txt: %d", code)
	}

	// The prefix of a proxy is in every path, and a bad one is dropped, never echoed.
	_, page := do(t, "GET", url+"/agent", "", "X-Forwarded-Prefix", "/api/")
	for _, want := range []string{"<!doctype html>", `<a href="/api/openapi.json">`, "GET /api/v/v1/base/ping", "<details>"} {
		if !strings.Contains(page, want) {
			t.Errorf("agent page: no %q", want)
		}
	}
	if strings.Contains(page, "<script") || strings.Contains(page, "base_get_info") {
		t.Error("agent page has a script or a denied call")
	}
	for _, bad := range []string{`/a"><script>x</script>`, "/../x", "//evil.example", "/" + strings.Repeat("a", 70), "/a/b/c/d/e"} {
		_, page := do(t, "GET", url+"/agent", "", "X-Forwarded-Prefix", bad)
		if strings.Contains(page, "<script>x") || strings.Contains(page, "evil.example") || !strings.Contains(page, `<a href="/openapi.json">`) {
			t.Errorf("prefix %q was taken", bad)
		}
	}
	_, page = do(t, "GET", url+"/agent", "", "Host", `x"><b>`)
	if strings.Contains(page, `"><b>`) {
		t.Error("a bad Host reached the page")
	}

	// The OpenAPI document names the proxy's prefix as its server, so its paths resolve.
	var doc struct {
		Servers []struct{ URL string }
		Paths   map[string]any
	}
	_, body := do(t, "GET", url+"/openapi.json", "", "X-Forwarded-Prefix", "/api")
	if err := json.Unmarshal([]byte(body), &doc); err != nil || len(doc.Servers) != 1 || doc.Servers[0].URL != "/api" || doc.Paths["/v/v1/base/ping"] == nil {
		t.Errorf("openapi behind a proxy: %v %+v", err, doc.Servers)
	}
	doc.Servers = nil
	_, body = do(t, "GET", url+"/openapi.json", "")
	if err := json.Unmarshal([]byte(body), &doc); err != nil || doc.Servers != nil {
		t.Errorf("openapi without a proxy has servers: %v %+v", err, doc.Servers)
	}
}

// Who may call is said the same way on every page and in the OpenAPI document: no
// authentication with identity off, a session and how to get one with it on.
func TestDiscoveryAccess(t *testing.T) {
	allow := func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }
	for _, tc := range []struct {
		name    string
		opts    Options
		want    []string
		schemes bool
	}{
		{"off", Options{}, []string{"There is no authentication."}, false},
		{"on", Options{Identity: Identity{Authorize: allow}}, []string{"A call needs a session. ", "identity.VerifySignIn", "the " + SessionCookie + " cookie", "the " + SessionHeader + " header"}, true},
		{"on, public", Options{Identity: Identity{Authorize: allow}, Public: true}, []string{"A call needs a session, except a read outside identity.", "runs in public mode"}, true},
	} {
		_, url := serveWith(t, Settings{}, tc.opts)
		var doc struct {
			Info       struct{ Description string }
			Components struct {
				SecuritySchemes map[string]struct{ Type, In, Name string }
			}
			Security []map[string][]string
		}
		_, txt := do(t, "GET", url+"/llms.txt", "")
		_, page := do(t, "GET", url+"/agent", "")
		_, body := do(t, "GET", url+"/openapi.json", "")
		if err := json.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatal(err)
		}
		for _, want := range tc.want {
			for surface, got := range map[string]string{"llms.txt": txt, "agent": page, "openapi": doc.Info.Description} {
				if !strings.Contains(got, want) {
					t.Errorf("%s, %s: no %q", tc.name, surface, want)
				}
			}
		}
		if tc.schemes == strings.Contains(txt, "no authentication") {
			t.Errorf("%s: llms.txt says no authentication: %t", tc.name, !tc.schemes)
		}
		h, c := doc.Components.SecuritySchemes["session"], doc.Components.SecuritySchemes["session_cookie"]
		if got := h.In == "header" && h.Name == SessionHeader && c.In == "cookie" && c.Name == SessionCookie && len(doc.Security) == 3; got != tc.schemes {
			t.Errorf("%s: security %+v %+v", tc.name, doc.Components.SecuritySchemes, doc.Security)
		}
	}
}

func TestFirstSentence(t *testing.T) {
	for in, want := range map[string]string{
		"Ping answers. It is cheap.":         "Ping answers.",
		"One line\nwrapped here.\n\nMore.":   "One line wrapped here.",
		"":                                   "",
		"No stop":                            "No stop",
		"Reads files, e.g. a Go file. Next.": "Reads files, e.g. a Go file.",
		"Lists v1.2 tags, i.e. all. Next.":   "Lists v1.2 tags, i.e. all.",
	} {
		if got := firstSentence(in); got != want {
			t.Errorf("firstSentence(%q) = %q, want %q", in, got, want)
		}
	}
}
