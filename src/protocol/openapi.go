package protocol

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/inorbithr/ahto/sdk/go"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// templateVar matches a variable of a google.api.http path, "{name}" or "{name=shelves/*}".
var templateVar = regexp.MustCompile(`\{([^}=]+)(=[^}]*)?\}`)

// restPrefix is the path the REST surface is mounted at, without the trailing "/".
func (g *Gateway) restPrefix() string {
	at, _ := g.mounted(SurfaceREST)
	return strings.TrimSuffix(at, "/")
}

// restPath is the OpenAPI path of a route: the prefix, then the template with each
// variable as "{name}".
func restPath(prefix string, b transcode.Binding) string {
	return prefix + templateVar.ReplaceAllString(b.Template.String(), "{$1}")
}

// OpenAPI returns the OpenAPI 3.1 document of the REST surface: one operation per
// google.api.http route of the catalog, with the same JSON Schemas the MCP tools use.
// Paths carry the prefix the REST surface is mounted at.
//
// The document names every method of ahto's own protos, not only the ones this gateway
// serves. A method it does not serve (identity is off, public mode leaves it out, protocol.rpcs
// refuses it) has "x-served": false and "x-reason" saying why, so the API explorer can document
// all of them and offer "Try it" only for the rest (atlas/rfc/0026).
func (g *Gateway) OpenAPI() map[string]any {
	live := g.Rpcs()
	entries := make([]apiRpc, 0, len(live))
	served := map[string]bool{}
	for _, rpc := range live {
		served[rpc.FullMethod()] = true
		entries = append(entries, apiRpc{rpc: rpc})
	}
	backends := map[string]*backend{}
	for _, b := range g.backends {
		backends[b.name] = b
	}
	denied := g.Denied()
	for _, rpc := range CatalogRpcs() {
		if served[rpc.FullMethod()] {
			continue
		}
		reason := "this gateway does not serve it"
		switch b := backends[rpc.Backend]; {
		case slices.Contains(denied, string(rpc.Method.FullName())):
			reason = "refused by this gateway's rpc policy"
			if g.opts.Public {
				reason = "off in public mode"
			}
		case b == nil && rpc.Backend == "identity":
			reason = "identity is off here"
		case b != nil && !b.loaded:
			reason = "its backend is not ready"
		}
		entries = append(entries, apiRpc{rpc: rpc, reason: reason})
	}
	return g.openAPIOf(entries)
}

// apiRpc is one method of the document: reason is empty when the gateway serves it, else
// why it does not.
type apiRpc struct {
	rpc    *transcode.Rpc
	reason string
}

// CatalogRpcs lists every rpc of ahto's own protos, a backend per package ("ahto.source.v1" is
// "source"), in the order of the descriptor set. It is what a gateway could serve with every
// service on; the live table is what it does.
func CatalogRpcs() []*transcode.Rpc {
	files, err := pb.Files()
	if err != nil {
		return nil
	}
	var out []*transcode.Rpc
	files.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		parts := strings.Split(string(fd.Package()), ".")
		if len(parts) < 2 || parts[0] != "ahto" || fd.Services().Len() == 0 {
			return true
		}
		var services []protoreflect.ServiceDescriptor
		for i := range fd.Services().Len() {
			services = append(services, fd.Services().Get(i))
		}
		rpcs, err := transcode.Rpcs(parts[1], services)
		if err != nil {
			return true
		}
		for i := range rpcs {
			out = append(out, &rpcs[i])
		}
		return true
	})
	slices.SortFunc(out, func(a, b *transcode.Rpc) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// openAPIOf builds the document of the given methods.
func (g *Gateway) openAPIOf(entries []apiRpc) map[string]any {
	prefix := g.restPrefix()
	problem := map[string]any{"$ref": "#/components/schemas/Problem"}
	failed := map[string]any{
		"description": "the call failed",
		"content":     map[string]any{"application/json": map[string]any{"schema": problem}},
	}

	paths := map[string]any{}
	for _, e := range entries {
		rpc := e.rpc
		in := transcode.Schema(rpc.Method.Input())
		props, _ := in["properties"].(map[string]any)
		out := transcode.Schema(rpc.Method.Output())
		for i, b := range rpc.Bindings {
			op := map[string]any{
				"operationId": rpc.Name,
				"tags":        []any{rpc.Backend},
				"x-rpc":       strings.TrimPrefix(rpc.FullMethod(), "/"),
			}
			if i > 0 {
				op["operationId"] = rpc.Name + "_" + strings.ToLower(b.Verb) + "_" + string(rune('a'+i))
			}
			if rpc.Comment != "" {
				op["summary"] = firstSentence(rpc.Comment)
				op["description"] = rpc.Comment
			}
			if e.reason != "" {
				op["x-served"] = false
				op["x-reason"] = e.reason
			}

			inPath := b.Template.Fields()
			params := []any{}
			for _, f := range inPath {
				params = append(params, map[string]any{"name": f, "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
			}
			// What the path and the body do not fill comes from the query string.
			if b.Body != "*" {
				skip := append([]string{b.Body}, inPath...)
				params = append(params, queryParams(rpc.Method.Input(), "", skip, nil)...)
			}
			if len(params) > 0 {
				op["parameters"] = params
			}

			if b.Body != "" {
				body := in
				if b.Body != "*" {
					body, _ = props[b.Body].(map[string]any)
				}
				op["requestBody"] = map[string]any{"content": map[string]any{"application/json": map[string]any{"schema": body}}}
			}
			ok := map[string]any{"description": "the answer", "content": map[string]any{"application/json": map[string]any{"schema": out}}}
			if rpc.Streaming() {
				ok = map[string]any{
					"description": `server-sent events: "message" carries one answer, "error" a problem, "end" closes the stream`,
					"content":     map[string]any{"text/event-stream": map[string]any{"schema": out}},
				}
			}
			op["responses"] = map[string]any{"200": ok, "default": failed}

			path := restPath(prefix, b)
			item, _ := paths[path].(map[string]any)
			if item == nil {
				item = map[string]any{}
				paths[path] = item
			}
			item[strings.ToLower(b.Verb)] = op
		}
	}
	identity := g.opts.Authorize != nil
	components := map[string]any{"schemas": map[string]any{"Problem": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"code":    map[string]any{"type": "string", "description": "the gRPC code in snake case"},
			"message": map[string]any{"type": "string"},
			"details": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
		},
		"required": []any{"code", "message"},
	}}}
	doc := map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       ServerName,
			"version":     g.opts.Version,
			"description": "Every method of the gateway's backends. One this gateway does not serve has x-served false and x-reason. " + access(identity, g.opts.Public),
		},
		"paths":      paths,
		"components": components,
	}
	if identity {
		// What a program sends, either of the two (a web page's session is its own page's matter); the
		// sign-in calls need none, so none is an option too.
		components["securitySchemes"] = map[string]any{
			"session":        map[string]any{"type": "apiKey", "in": "header", "name": SessionHeader},
			"session_cookie": map[string]any{"type": "apiKey", "in": "cookie", "name": SessionCookie},
		}
		doc["security"] = []any{map[string]any{"session": []any{}}, map[string]any{"session_cookie": []any{}}, map[string]any{}}
	}
	return doc
}

// openapiHandler serves the OpenAPI document.
func (g *Gateway) openapiHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeProblem(w, Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "the document takes GET"})
			return
		}
		doc := g.OpenAPI()
		// Behind a proxy that mounts the gateway under a path, a client resolves the
		// paths against it (atlas/rfc/0012).
		if p := ForwardedPrefix(r); p != "" {
			doc["servers"] = []any{map[string]any{"url": p}}
		}
		out, err := json.Marshal(doc)
		if err != nil {
			writeProblem(w, FromError(err))
			return
		}
		WriteJSON(w, http.StatusOK, out)
	})
}

// queryParams lists the fields of a message as query parameters. A field of a nested
// message has a dotted name ("page.size"), which is how the REST surface binds it.
// Maps, lists of messages and a message inside itself cannot be written that way and
// are left out, as are the names in skip (what the path and the body fill).
func queryParams(md protoreflect.MessageDescriptor, prefix string, skip []string, inside []protoreflect.FullName) []any {
	props, _ := transcode.Schema(md)["properties"].(map[string]any)
	inside = append(inside, md.FullName())
	var out []any
	fields := md.Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		name := prefix + string(fd.Name())
		if slices.Contains(skip, name) || fd.IsMap() {
			continue
		}
		nested := fd.Kind() == protoreflect.MessageKind && fd.Message().Fields().Len() > 0 &&
			!strings.HasPrefix(string(fd.Message().FullName()), "google.protobuf.")
		if !nested {
			out = append(out, map[string]any{"name": name, "in": "query", "schema": props[string(fd.Name())]})
			continue
		}
		if fd.IsList() || slices.Contains(inside, fd.Message().FullName()) {
			continue
		}
		out = append(out, queryParams(fd.Message(), name+".", skip, inside)...)
	}
	return out
}
