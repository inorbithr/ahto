package protocol

import (
	"bytes"
	"cmp"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// The pages for agents (atlas/rfc/0012). Each is built per request from the catalog
// (Gateway.Rpcs), so a denied rpc is never on them and nothing is written twice.
const (
	// SurfaceLLMs is /llms.txt: what the gateway is, how to call it and one line per call.
	SurfaceLLMs = "llms"
	// SurfaceLLMsFull is /llms-full.txt: llms.txt with each call's full text and fields.
	SurfaceLLMsFull = "llms-full"
	// SurfaceAgent is /agent: the same as an HTML page with no JavaScript.
	SurfaceAgent = "agent"
)

// maxPrefix is the longest X-Forwarded-Prefix the gateway takes.
const maxPrefix = 64

var (
	forwardedPrefix = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+){1,4}$`)
	hostName        = regexp.MustCompile(`^[A-Za-z0-9.:\[\]-]{1,255}$`)
)

// ForwardedPrefix is the path a proxy mounts the gateway under, from the
// X-Forwarded-Prefix header ("/api"), without a trailing "/". It is "" when the
// header is missing or is not one to four plain path segments of at most 64 bytes,
// so what a client sends cannot put markup or another host into a page.
func ForwardedPrefix(r *http.Request) string {
	p := strings.TrimSuffix(r.Header.Get("X-Forwarded-Prefix"), "/")
	if len(p) > maxPrefix || !forwardedPrefix.MatchString(p) {
		return ""
	}
	for seg := range strings.SplitSeq(p[1:], "/") {
		if seg == "." || seg == ".." {
			return ""
		}
	}
	return p
}

// origin is the scheme and host the request came to, for the examples, or "" when the
// Host header is not a plain host name.
func origin(r *http.Request) string {
	if !hostName.MatchString(r.Host) {
		return ""
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// guide is what the three pages show.
type guide struct {
	Version  string
	Public   bool
	Identity bool   // Options.Authorize is set: a call needs a session (RFC 0014)
	Origin   string // scheme and host, in front of the paths of the examples
	Prefix   string // the forwarded prefix, already in front of every path
	Calls    int
	Backends []guideBackend
	Surfaces []guideSurface
	// Full adds each call's whole comment and its fields.
	Full bool
	// Example is a GET with no path variables, for the examples: a Ping when there is one.
	Example *guideCall
}

type guideBackend struct {
	Name  string
	Calls []guideCall
}

type guideCall struct {
	Tool, Name, Verb, Path, Summary, Comment string
	Streaming                                bool
	Fields                                   []guideField
}

type guideField struct{ Name, Type, Summary string }

type guideSurface struct{ Name, Path, What string }

// surfaceWhat says what the built-in surfaces are.
var surfaceWhat = map[string]string{
	SurfaceREST:     "REST routes from google.api.http; JSON in and out, server streams as server-sent events",
	SurfaceOpenAPI:  "OpenAPI 3.1 document of the REST routes",
	SurfaceJSONRPC:  `JSON-RPC 2.0 over POST; the method "` + DiscoverMethod + `" answers the OpenRPC document`,
	SurfaceMCP:      "MCP over streamable HTTP; tools/list names every call",
	SurfaceMCPSSE:   "MCP over HTTP with server-sent events (the 2024-11-05 transport); GET opens the stream",
	SurfaceGraphQL:  "GraphQL over POST",
	SurfaceWS:       "JSON-RPC over WebSocket, with server streams",
	SurfaceMQTT:     "MQTT over WebSocket",
	SurfaceLLMs:     "the index of calls, one line each",
	SurfaceLLMsFull: "every call with its full description and fields; ?backend=<name> for one backend",
	SurfaceAgent:    "the same as an HTML page with no JavaScript",
}

// guide builds the guide for a request. backend, when set, keeps one backend.
func (g *Gateway) guide(r *http.Request, full bool, backend string) guide {
	prefix := ForwardedPrefix(r)
	out := guide{Version: g.opts.Version, Public: g.opts.Public, Identity: g.opts.Authorize != nil, Origin: origin(r), Prefix: prefix, Full: full}
	for _, m := range g.Surfaces() {
		out.Surfaces = append(out.Surfaces, guideSurface{Name: m.Name(), Path: prefix + m.At, What: surfaceWhat[m.Name()]})
	}
	rest, restOn := g.mounted(SurfaceREST)
	rest = strings.TrimSuffix(rest, "/")
	byName := map[string]*guideBackend{}
	examplePing := false
	for _, rpc := range g.Rpcs() {
		if backend != "" && rpc.Backend != backend {
			continue
		}
		b := byName[rpc.Backend]
		if b == nil {
			b = &guideBackend{Name: rpc.Backend}
			byName[rpc.Backend] = b
		}
		c := guideCall{Tool: rpc.Tool, Name: cmp.Or(rpc.Short, rpc.Name), Summary: firstSentence(rpc.Comment), Streaming: rpc.Streaming()}
		if restOn && len(rpc.Bindings) > 0 {
			c.Verb, c.Path = rpc.Bindings[0].Verb, prefix+restPath(rest, rpc.Bindings[0])
		}
		if full {
			c.Comment, c.Fields = rpc.Comment, fieldsOf(rpc)
		}
		b.Calls = append(b.Calls, c)
		out.Calls++
		simple := c.Verb == http.MethodGet && !c.Streaming && len(rpc.Bindings[0].Template.Fields()) == 0
		if ping := rpc.Method.Name() == "Ping"; simple && (out.Example == nil || ping && !examplePing) {
			example := c
			out.Example, examplePing = &example, ping
		}
	}
	for _, b := range byName {
		slices.SortFunc(b.Calls, func(x, y guideCall) int { return strings.Compare(x.Tool, y.Tool) })
		out.Backends = append(out.Backends, *b)
	}
	slices.SortFunc(out.Backends, func(x, y guideBackend) int { return strings.Compare(x.Name, y.Name) })
	return out
}

// fieldsOf lists the fields of an rpc's request with their JSON Schema type and the
// first sentence of their comment.
func fieldsOf(rpc *transcode.Rpc) []guideField {
	props, _ := transcode.Schema(rpc.Method.Input())["properties"].(map[string]any)
	fields := rpc.Method.Input().Fields()
	out := make([]guideField, 0, fields.Len())
	for i := range fields.Len() {
		name := string(fields.Get(i).Name())
		s, _ := props[name].(map[string]any)
		typ, _ := s["type"].(string)
		if items, ok := s["items"].(map[string]any); ok {
			t, _ := items["type"].(string)
			typ = "array of " + cmp.Or(t, "object")
		}
		desc, _ := s["description"].(string)
		out = append(out, guideField{Name: name, Type: cmp.Or(typ, "object"), Summary: firstSentence(desc)})
	}
	return out
}

// firstSentence is the text up to the first sentence end (". ", not after an abbreviation
// such as "e.g.") or blank line, on one line. It is the one-line summary of a call: the
// llms guide, the brief MCP tool list and the OpenAPI summary all use it.
func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "\n\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.Join(strings.Fields(s), " ")
	for from := 0; ; {
		i := strings.Index(s[from:], ". ")
		if i < 0 {
			break
		}
		i += from
		if abbreviation(s[:i+1]) {
			from = i + 1
			continue
		}
		s = s[:i+1]
		break
	}
	return s
}

// abbreviation reports whether s, which ends in a full stop, ends in a word that does not
// end a sentence: "e.g.", "i.e.", "etc." or "vs.".
func abbreviation(s string) bool {
	for _, a := range []string{"e.g.", "i.e.", "etc.", "vs."} {
		if strings.HasSuffix(s, a) {
			return true
		}
	}
	return false
}

// llmsHandler serves /llms.txt, or /llms-full.txt when full is set.
func (g *Gateway) llmsHandler(full bool) http.Handler {
	return pageHandler(func(w http.ResponseWriter, r *http.Request) {
		backend := ""
		if full {
			backend = r.URL.Query().Get("backend")
		}
		gd := g.guide(r, full, backend)
		if backend != "" && len(gd.Backends) == 0 {
			writeProblem(w, Problem{Status: http.StatusNotFound, Code: "not_found", Message: "no backend of that name"})
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(gd.markdown())
	})
}

// agentHandler serves /agent.
func (g *Gateway) agentHandler() http.Handler {
	return pageHandler(func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		if err := agentPage.Execute(&buf, g.guide(r, true, "")); err != nil {
			writeProblem(w, FromError(err))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		_, _ = w.Write(buf.Bytes())
	})
}

// pageHandler takes GET and HEAD and marks the answer as built per request.
func pageHandler(fn http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeProblem(w, Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "the page takes GET"})
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Vary", "X-Forwarded-Prefix")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		fn(w, r)
	})
}

// markdown writes the guide in the llms.txt format (https://llmstxt.org): a title, a
// quote that sums it up, then sections of links.
func (gd guide) markdown() []byte {
	var b bytes.Buffer
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p("# %s", ServerName)
	p("")
	p("> A gateway to %s on %s of ahto %s, a local Git data lake. "+
		"Every call is on each surface below. %s", words.Count(gd.Calls, "call"), words.Count(len(gd.Backends), "backend"), gd.Version, gd.Access())
	p("")
	p("## Surfaces")
	p("")
	for _, s := range gd.Surfaces {
		if s.What == "" {
			p("- %s: %s", s.Name, s.Path)
			continue
		}
		p("- [%s](%s): %s", s.Name, s.Path, s.What)
	}
	if ex := gd.Example; ex != nil {
		p("")
		p("## Examples")
		p("")
		p("```sh")
		p("curl -s '%s%s'", gd.Origin, ex.Path)
		if path, ok := gd.surfacePath(SurfaceJSONRPC); ok {
			p("curl -s '%s%s' -H 'Content-Type: application/json' \\", gd.Origin, path)
			p(`  -d '{"jsonrpc":"2.0","id":1,"method":"%s"}'`, ex.Name)
		}
		if path, ok := gd.surfacePath(SurfaceMCP); ok {
			p("curl -s '%s%s' -H 'Content-Type: application/json' \\", gd.Origin, path)
			p(`  -H 'Accept: application/json, text/event-stream' \`)
			p(`  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'`)
		}
		p("```")
	}
	for _, bk := range gd.Backends {
		p("")
		p("## %s", bk.Name)
		if !gd.Full {
			p("")
		}
		for _, c := range bk.Calls {
			if gd.Full {
				p("")
			}
			line := "- " + c.Tool
			if c.Path != "" {
				line += " (" + c.Verb + " " + c.Path + ")"
			}
			if c.Streaming {
				line += " [stream]"
			}
			if c.Summary != "" {
				line += ": " + c.Summary
			}
			p("%s", line)
			if !gd.Full {
				continue
			}
			p("  JSON-RPC method: %s", c.Name)
			if c.Comment != "" && c.Comment != c.Summary {
				for l := range strings.SplitSeq(strings.TrimSpace(c.Comment), "\n") {
					p("  %s", strings.TrimRight(l, " "))
				}
			}
			for _, f := range c.Fields {
				line := "  - " + f.Name + " (" + f.Type + ")"
				if f.Summary != "" {
					line += ": " + f.Summary
				}
				p("%s", line)
			}
		}
	}
	return b.Bytes()
}

// Count is how many calls and backends, for the page.
func (gd guide) Count() string {
	return words.Count(gd.Calls, "call") + " on " + words.Count(len(gd.Backends), "backend")
}

// Access says who may call, as every page and the OpenAPI document say it.
func (gd guide) Access() string { return access(gd.Identity, gd.Public) }

// access says who may call the gateway: anyone who reaches it with identity off, a caller
// with a session with it on, and in public mode no call that writes or reaches outside.
func access(identity, public bool) string {
	s := "There is no authentication."
	if identity {
		s = "A call needs a session"
		if public {
			s += ", except a read outside identity"
		}
		s += ". Sign in with identity.CreateSignInChallenge and identity.VerifySignIn: the answer sets the session in the " +
			SessionCookie + " cookie (the " + SessionHeader + " header over gRPC), and a program sends it back in that cookie or the " +
			SessionHeader + " header. A web page (a caller with an Origin, a Sec-Fetch-Site or the " + PageHeader + " header) gets the secret in two parts, the cookie and session.page_secret of the answer, and " +
			"sends the second in the " + PageHeader + " header; the cookie alone is no session. MQTT carries no session."
	}
	if public {
		s += " This gateway runs in public mode: calls that write or reach outside are refused or left out."
	}
	return s
}

// surfacePath is where a surface is mounted on this page, prefix included.
func (gd guide) surfacePath(name string) (string, bool) {
	for _, s := range gd.Surfaces {
		if s.Name == name {
			return s.Path, true
		}
	}
	return "", false
}

var agentPage = template.Must(template.New("agent").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>ahto gateway</title>
<style>
:root { color-scheme: light dark; --fg: #1b1f24; --muted: #59636e; --line: #d1d9e0; --bg: #ffffff; --code: #f6f8fa; }
@media (prefers-color-scheme: dark) { :root { --fg: #e6edf3; --muted: #9198a1; --line: #3d444d; --bg: #0d1117; --code: #151b23; } }
body { margin: 0 auto; max-width: 60rem; padding: 1rem; font: 15px/1.5 system-ui, sans-serif; color: var(--fg); background: var(--bg); }
code, pre { font: 13px/1.4 ui-monospace, monospace; background: var(--code); border-radius: 4px; }
code { padding: 0 .25rem; } pre { padding: .75rem; overflow-x: auto; }
details { border-top: 1px solid var(--line); padding: .4rem 0; } summary { cursor: pointer; overflow-wrap: anywhere; }
.muted, td:last-child { color: var(--muted); } table { border-collapse: collapse; width: 100%; } td, th { text-align: left; padding: .2rem .5rem .2rem 0; vertical-align: top; }
p.text { white-space: pre-wrap; }
</style>
</head>
<body>
<h1>ahto gateway</h1>
<p>{{.Count}}, version <code>{{.Version}}</code>. Every call is on each surface below. {{.Access}}</p>
<h2>Surfaces</h2>
<table>
{{range .Surfaces}}<tr><td><a href="{{.Path}}"><code>{{.Path}}</code></a></td><td>{{.Name}}</td><td>{{.What}}</td></tr>
{{end}}</table>
{{with .Example}}<h2>Example</h2>
<pre>curl -s '{{$.Origin}}{{.Path}}'</pre>{{end}}
{{range .Backends}}<h2 id="{{.Name}}">{{.Name}}</h2>
{{range .Calls}}<details>
<summary><code>{{.Tool}}</code>{{if .Path}} <span class="muted">{{.Verb}} {{.Path}}</span>{{end}}{{if .Streaming}} <span class="muted">stream</span>{{end}}{{if .Summary}}: {{.Summary}}{{end}}</summary>
<p>JSON-RPC method <code>{{.Name}}</code></p>
{{if .Comment}}<p class="text">{{.Comment}}</p>{{end}}
{{if .Fields}}<table>
<tr><th>Field</th><th>Type</th><th>About</th></tr>
{{range .Fields}}<tr><td><code>{{.Name}}</code></td><td>{{.Type}}</td><td>{{.Summary}}</td></tr>
{{end}}</table>{{end}}
</details>
{{end}}{{end}}
</body>
</html>
`))
