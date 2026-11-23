package protocol

import (
	"net/http"
	"strings"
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
	SurfaceREST    = "rest"
	SurfaceMCP     = "mcp"
	SurfaceJSONRPC = "jsonrpc"
	SurfaceOpenAPI = "openapi"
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
		NewSurface(SurfaceJSONRPC, "/rpc", (*Gateway).jsonrpcHandler),
		NewSurface(SurfaceOpenAPI, "/openapi.json", (*Gateway).openapiHandler),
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
