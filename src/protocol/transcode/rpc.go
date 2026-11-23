// Package transcode turns protobuf descriptors into what the gateway's surfaces need:
// the list of callable rpcs, their REST bindings from google.api.http, a JSON Schema per
// message, and request messages built from JSON, URL paths and query strings.
//
// It knows nothing about HTTP servers, MCP or gRPC connections.
package transcode

import (
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Rpc is one method of one backend that the gateway can forward.
type Rpc struct {
	// Backend is the name of the backend in the config.
	Backend string
	// Method is the method's descriptor.
	Method protoreflect.MethodDescriptor
	// Bindings are the REST routes from google.api.http. Empty when the method has none.
	Bindings []Binding
	// Name is the canonical name: "<backend>.<Service>.<Method>".
	Name string
	// Short is "<backend>.<Method>". The gateway empties it when two services of the
	// backend have a method of that name.
	Short string
	// Tool is the MCP tool name: "<backend>_<method in snake case>".
	Tool string
	// Comment is the leading comment of the method in the .proto file.
	Comment string
}

// FullMethod returns the gRPC method path, "/package.Service/Method".
func (r Rpc) FullMethod() string {
	return "/" + string(r.Method.Parent().FullName()) + "/" + string(r.Method.Name())
}

// Streaming reports whether the server answers with a stream.
func (r Rpc) Streaming() bool { return r.Method.IsStreamingServer() }

// Binding is one REST route of an rpc.
type Binding struct {
	// Verb is the HTTP method, for example "GET".
	Verb string
	// Template matches the URL path and names the fields it fills.
	Template *Template
	// Body says where the HTTP body goes: "*" is the whole request message, a field name
	// is that field, and "" means the body is not read.
	Body string
}

// Rpcs lists the forwardable methods of the given services. Methods where the client
// streams are left out: no surface of the gateway can carry them.
func Rpcs(backend string, services []protoreflect.ServiceDescriptor) ([]Rpc, error) {
	var out []Rpc
	for _, sd := range services {
		methods := sd.Methods()
		for i := range methods.Len() {
			md := methods.Get(i)
			if md.IsStreamingClient() {
				continue
			}
			bindings, err := bindings(md)
			if err != nil {
				return nil, err
			}
			out = append(out, Rpc{
				Backend:  backend,
				Method:   md,
				Bindings: bindings,
				Name:     backend + "." + string(sd.Name()) + "." + string(md.Name()),
				Short:    backend + "." + string(md.Name()),
				Tool:     backend + "_" + Snake(string(md.Name())),
				Comment:  Comment(md),
			})
		}
	}
	return out, nil
}

func bindings(md protoreflect.MethodDescriptor) ([]Binding, error) {
	opts := md.Options()
	if opts == nil || !proto.HasExtension(opts, annotations.E_Http) {
		return nil, nil
	}
	rule, ok := proto.GetExtension(opts, annotations.E_Http).(*annotations.HttpRule)
	if !ok || rule == nil {
		return nil, nil
	}
	var out []Binding
	for _, r := range append([]*annotations.HttpRule{rule}, rule.GetAdditionalBindings()...) {
		var verb, path string
		switch p := r.GetPattern().(type) {
		case *annotations.HttpRule_Get:
			verb, path = http.MethodGet, p.Get
		case *annotations.HttpRule_Post:
			verb, path = http.MethodPost, p.Post
		case *annotations.HttpRule_Put:
			verb, path = http.MethodPut, p.Put
		case *annotations.HttpRule_Patch:
			verb, path = http.MethodPatch, p.Patch
		case *annotations.HttpRule_Delete:
			verb, path = http.MethodDelete, p.Delete
		case *annotations.HttpRule_Custom:
			verb, path = strings.ToUpper(p.Custom.GetKind()), p.Custom.GetPath()
		default:
			continue
		}
		t, err := ParseTemplate(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", md.FullName(), err)
		}
		out = append(out, Binding{Verb: verb, Template: t, Body: r.GetBody()})
	}
	return out, nil
}

// Comment returns the leading comment of a descriptor, or "" when the descriptor set was
// built without source info.
func Comment(d protoreflect.Descriptor) string {
	loc := d.ParentFile().SourceLocations().ByDescriptor(d)
	lines := strings.Split(strings.TrimSpace(loc.LeadingComments), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	return strings.Join(lines, "\n")
}

// Snake turns "GetHTTPInfo" into "get_http_info".
func Snake(s string) string {
	rs := []rune(s)
	var b strings.Builder
	for i, r := range rs {
		if unicode.IsUpper(r) && i > 0 {
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}
