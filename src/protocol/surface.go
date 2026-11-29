package protocol

import (
	"net/http"
	"strings"

	basev1 "github.com/inorbithr/ahto/src/pb/ahto/base/v1"
)

// Surface is one way to reach the catalog over HTTP. REST, MCP, JSON-RPC and the
// OpenAPI document are surfaces; a program adds its own with Options.Surfaces.
//
// A handler finds rpcs with Gateway.Rpcs and Gateway.Lookup and calls them with
// Gateway.Call (or Gateway.Invoke, to carry a stream itself), so the allow and deny
// lists, the timeouts and the log line are the same on every surface.
type Surface interface {
	// Name is the key of the surface under protocol.surfaces and in the log lines.
	Name() string
	// Path is where the surface is mounted unless the config says otherwise. A path
	// that ends in "/" takes everything below it, and the handler sees the rest.
	Path() string
	// Handler serves the surface. It is called once per Router.
	Handler(g *Gateway) http.Handler
}

// surfaceFunc is a Surface from its three parts.
type surfaceFunc struct {
	name, path string
	handler    func(g *Gateway) http.Handler
}

func (s surfaceFunc) Name() string                    { return s.name }
func (s surfaceFunc) Path() string                    { return s.path }
func (s surfaceFunc) Handler(g *Gateway) http.Handler { return s.handler(g) }

// NewSurface makes a Surface from a name, a path and a handler.
func NewSurface(name, path string, handler func(g *Gateway) http.Handler) Surface {
	return surfaceFunc{name: name, path: path, handler: handler}
}

// Names of the built-in surfaces.
const (
	SurfaceREST = "rest"
	SurfaceMCP  = "mcp"
	// SurfaceMCPSSE is MCP over HTTP with server-sent events, the 2024-11-05 transport.
	SurfaceMCPSSE  = "mcp_sse"
	SurfaceJSONRPC = "jsonrpc"
	SurfaceOpenAPI = "openapi"
	SurfaceWS      = "ws"
	SurfaceGraphQL = "graphql"
	SurfaceMQTT    = "mqtt"
	// SurfaceGRPC is gRPC on the gateway's own port. It has no path: a gRPC call is
	// told by its content type, so config can turn it off but not move it.
	SurfaceGRPC = "grpc"
)

// Mounted is a surface that is on, and where.
type Mounted struct {
	Surface
	// At is the path the surface is mounted at.
	At string
}

// Surfaces returns the surfaces that are on: the built-in ones and those of the
// options, without the ones the config turns off, each at its path.
func (g *Gateway) Surfaces() []Mounted {
	all := []Surface{
		NewSurface(SurfaceMCP, "/mcp", (*Gateway).mcpHandler),
		NewSurface(SurfaceMCPSSE, "/sse", (*Gateway).sseHandler),
		NewSurface(SurfaceJSONRPC, "/rpc", (*Gateway).jsonrpcHandler),
		NewSurface(SurfaceOpenAPI, "/openapi.json", (*Gateway).openapiHandler),
		NewSurface(SurfaceWS, "/ws", (*Gateway).wsHandler),
		NewSurface(SurfaceGraphQL, "/graphql", (*Gateway).graphqlHandler),
		NewSurface(SurfaceMQTT, "/mqtt", (*Gateway).mqttHandler),
		NewSurface(SurfaceLLMs, "/llms.txt", func(g *Gateway) http.Handler { return g.llmsHandler(false) }),
		NewSurface(SurfaceLLMsFull, "/llms-full.txt", func(g *Gateway) http.Handler { return g.llmsHandler(true) }),
		NewSurface(SurfaceAgent, "/agent", (*Gateway).agentHandler),
		NewSurface(SurfaceREST, "/", (*Gateway).restHandler),
	}
	for _, s := range g.opts.Surfaces {
		replaced := false
		for i := range all {
			if all[i].Name() == s.Name() {
				all[i], replaced = s, true
			}
		}
		if !replaced {
			all = append(all, s)
		}
	}
	var out []Mounted
	for _, s := range all {
		cfg := g.settings.Surfaces[s.Name()]
		if cfg.Enabled != nil && !*cfg.Enabled {
			continue
		}
		at := s.Path()
		if cfg.Path != "" {
			at = cfg.Path
		}
		out = append(out, Mounted{Surface: s, At: at})
	}
	return out
}

// enabled reports whether config leaves a surface on.
func (g *Gateway) enabled(name string) bool {
	on := g.settings.Surfaces[name].Enabled
	return on == nil || *on
}

// mounted returns the path of a surface that is on.
func (g *Gateway) mounted(name string) (string, bool) {
	for _, m := range g.Surfaces() {
		if m.Name() == name {
			return m.At, true
		}
	}
	return "", false
}

// mount puts the surfaces on the mux. Below a path that ends in "/" the handler sees
// the path without that prefix.
func (g *Gateway) mount(mux *http.ServeMux) {
	for _, m := range g.Surfaces() {
		h := m.Handler(g)
		if prefix := strings.TrimSuffix(m.At, "/"); prefix != "" && prefix != m.At {
			h = http.StripPrefix(prefix, h)
		}
		mux.Handle(m.At, h)
	}
}

// surfaceList is Surfaces for the base service's GetInfo, with grpc, which has no
// path, when it is on.
func (g *Gateway) surfaceList() []*basev1.Surface {
	var out []*basev1.Surface
	for _, m := range g.Surfaces() {
		out = append(out, &basev1.Surface{Name: m.Name(), Path: m.At})
	}
	if g.enabled(SurfaceGRPC) {
		out = append(out, &basev1.Surface{Name: SurfaceGRPC})
	}
	return out
}
