package protocol

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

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
func (g *Gateway) OpenAPI() map[string]any {
	prefix := g.restPrefix()
	problem := map[string]any{"$ref": "#/components/schemas/Problem"}
	failed := map[string]any{
		"description": "the call failed",
		"content":     map[string]any{"application/json": map[string]any{"schema": problem}},
	}

	paths := map[string]any{}
	for _, rpc := range g.Rpcs() {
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
			"description": "The REST routes of the gateway's backends. " + access(identity, g.opts.Public),
		},
		"paths":      paths,
		"components": components,
	}
	if identity {
		// Either carries the session; the sign-in calls need none, so none is an option too.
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
