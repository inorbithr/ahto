package protocol

import (
	"context"
	"net/http"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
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

// How a surface answers to Identity.Authorize. With it set, a surface that has none of these
// is not served (mount).
type authKind uint8

const (
	// The zero value is a surface that did not say: NewSurface.
	//
	// authInvokes: every call it makes goes through Gateway.Call or Invoke, which authorize.
	authInvokes authKind = iota + 1
	// authPublic: it answers nothing a session guards, or proves the caller itself.
	authPublic
	// authRoutes: the gateway authorizes each request as the rpc its route names, before
	// the handler runs.
	authRoutes
)

// Route says which rpc an HTTP request stands for and the request of that rpc, as the
// request would be made over REST: the repository the path names is in the repo field, so
// the rules that follow it (a scoped grant, the share list) hold for the surface too. It
// answers an error for a path that is no route of the surface.
type Route func(r *http.Request) (rpc string, req proto.Message, err error)

// surfaceFunc is a Surface from its parts.
type surfaceFunc struct {
	name, path string
	handler    func(g *Gateway) http.Handler
	auth       authKind
	route      Route
}

func (s surfaceFunc) Name() string                    { return s.name }
func (s surfaceFunc) Path() string                    { return s.path }
func (s surfaceFunc) Handler(g *Gateway) http.Handler { return s.handler(g) }
func (s surfaceFunc) how() (authKind, Route)          { return s.auth, s.route }

// authorizes is how a surface answers to Identity.Authorize. Only the constructors below
// make one, so a Surface of a program that has none of them is refused.
type authorizes interface{ how() (authKind, Route) }

// NewSurface makes a Surface from a name, a path and a handler. With Identity.Authorize set it
// is not served: one of the three below says how the surface answers to it.
func NewSurface(name, path string, handler func(g *Gateway) http.Handler) Surface {
	return surfaceFunc{name: name, path: path, handler: handler}
}

// NewInvokingSurface is NewSurface for a handler whose every call goes through Gateway.Call,
// Gateway.Invoke or another surface's handler (the REST handler), so Identity.Authorize
// decides it there.
func NewInvokingSurface(name, path string, handler func(g *Gateway) http.Handler) Surface {
	return surfaceFunc{name: name, path: path, handler: handler, auth: authInvokes}
}

// NewPublicSurface is NewSurface for a handler that answers the same to everyone, or proves
// its caller on its own (a signed delivery). It is the explicit list of what needs no session.
func NewPublicSurface(name, path string, handler func(g *Gateway) http.Handler) Surface {
	return surfaceFunc{name: name, path: path, handler: handler, auth: authPublic}
}

// NewRoutedSurface is NewSurface for a handler that reads without Invoke. With Identity.Authorize
// set the gateway runs route on each request and authorizes the rpc it names (AuthorizeHTTP)
// before the handler: a refusal is answered as REST answers it, and the handler finds what
// the decision pinned with Authorized.
func NewRoutedSurface(name, path string, route Route, handler func(g *Gateway) http.Handler) Surface {
	return surfaceFunc{name: name, path: path, handler: handler, auth: authRoutes, route: route}
}

// routedKey is the context key of the request a routed surface was authorized for.
type routedKey struct{}

// Authorized is the request of the rpc the gateway admitted a routed surface's request as,
// with the fields Identity.Authorize pinned (the repository, as its id): a handler serves the
// repository this holds, never the text of the path.
func Authorized(ctx context.Context) proto.Message {
	m, _ := ctx.Value(routedKey{}).(proto.Message)
	return m
}

// Authorizing reports whether Identity.Authorize decides each call: sign-in is on.
func (g *Gateway) Authorizing() bool { return g.identity().on() }

// AuthorizeHTTP admits an HTTP request as the rpc it reads, as Invoke admits a call on any
// other surface: the rpc must be one the gateway serves (protocol.rpcs), a call that changes
// state, runs the caller's code or asks for what is private passes the write gate, and with Identity.Authorize set that
// runs with the Caller the guard built for the request (the one REST hands Invoke). It
// answers whom the request runs as. The error is a gRPC status for FromError: NotFound for an
// rpc the policy leaves out, Unauthenticated without a session, PermissionDenied when a
// grant does not allow it. Authorize may rewrite fields of req (a scoped grant pins repo to
// the repository's id); the handler serves req.
func (g *Gateway) AuthorizeHTTP(r *http.Request, rpc string, req proto.Message) (string, error) {
	rp, ok := g.Lookup(rpc)
	if !ok {
		return "", status.Errorf(codes.NotFound, "the rpc %s is not served", rpc)
	}
	c, id := CallerOf(r.Context()), g.identity()
	visitOf(r.Context()).decidedBy(id)
	if err := g.gate(r.Context(), id, "http", c, rp, req); err != nil {
		return "", err
	}
	if !id.on() {
		return "", nil
	}
	return id.Authorize(c, rp, req)
}

// ImmutableCache is the Cache-Control of an answer that never changes, with sign-in off.
const ImmutableCache = "public, max-age=31536000, immutable"

// SetImmutable sets the cache headers of an answer to the request of ctx that never changes (it is
// named by object or commit id).
func (g *Gateway) SetImmutable(ctx context.Context, h http.Header) {
	g.setCache(ctx, h, ImmutableCache, "private, max-age=31536000, immutable")
}

// SetRevalidate sets the cache headers of an answer to the request of ctx that may change though its name stays: a cache
// asks with the ETag before it uses it again. The web app drops such an answer when the lake moves (ui/app/src/source.ts).
func (g *Gateway) SetRevalidate(ctx context.Context, h http.Header) {
	g.setCache(ctx, h, "no-cache", "private, no-cache")
}

// setCache sets the Cache-Control open with sign-in off, and signedIn with what an answer varies by with it on: then the
// answer is for the caller's grants alone, so a shared cache must not keep it for another. What counts is the sign-in that
// let the request of ctx in, not the one in force when its answer is written.
func (g *Gateway) setCache(ctx context.Context, h http.Header, open, signedIn string) {
	if !g.admittedBy(ctx).on() {
		h.Set("Cache-Control", open)
		return
	}
	h.Set("Cache-Control", signedIn)
	h.Add("Vary", "Cookie")
	h.Add("Vary", "Authorization")
	h.Add("Vary", SessionHeader)
	h.Add("Vary", PageHeader)
}

// guardSurface is h as mount serves it: a routed surface behind its rpc policy and, with sign-in
// on, its authorization; with sign-in on, another surface as it says it authorizes, or a
// refusal for one that says none.
func (g *Gateway) guardSurface(s Surface, h http.Handler) http.Handler {
	var (
		kind  authKind
		route Route
	)
	if a, ok := s.(authorizes); ok {
		kind, route = a.how()
	}
	switch kind {
	case authInvokes, authPublic:
		return h
	case authRoutes:
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rpc, req, err := route(r)
			if err == nil {
				_, err = g.AuthorizeHTTP(r, rpc, req)
			}
			if err != nil {
				writeProblem(w, FromError(err))
				return
			}
			// The one place a routed surface's answer passes after the decision: a filter of
			// the answer (as Invoke's stream has) wraps w here, for every routed surface.
			ctx := context.WithValue(r.Context(), routedKey{}, req)
			// A routed surface calls its backend with no Invoke, so it is told here.
			if why := g.noFiles(s.Name()); why != "" {
				ctx = metadata.NewIncomingContext(ctx, metadata.Pairs(MDNoFiles, why))
			}
			h.ServeHTTP(w, r.WithContext(ctx))
		})
	}
	if g.identity().on() {
		g.opts.Logger.Warn().Str("surface", s.Name()).Msg("protocol: a surface that does not authorize is not served while sign-in is on")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !g.identity().on() {
			h.ServeHTTP(w, r)
			return
		}
		writeProblem(w, FromError(status.Error(codes.PermissionDenied, "this surface does not run the sign-in check, so it is not served while sign-in is on")))
	})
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
		NewInvokingSurface(SurfaceMCP, "/mcp", (*Gateway).mcpHandler),
		NewInvokingSurface(SurfaceMCPSSE, "/sse", func(g *Gateway) http.Handler { return g.whileInForce(g.sseHandler()) }),
		NewInvokingSurface(SurfaceJSONRPC, "/rpc", (*Gateway).jsonrpcHandler),
		NewPublicSurface(SurfaceOpenAPI, "/openapi.json", (*Gateway).openapiHandler),
		NewInvokingSurface(SurfaceWS, "/ws", func(g *Gateway) http.Handler { return g.whileInForce(g.wsHandler()) }),
		NewInvokingSurface(SurfaceGraphQL, "/graphql", (*Gateway).graphqlHandler),
		NewInvokingSurface(SurfaceMQTT, "/mqtt", func(g *Gateway) http.Handler { return g.whileInForce(g.mqttHandler()) }),
		NewPublicSurface(SurfaceLLMs, "/llms.txt", func(g *Gateway) http.Handler { return g.llmsHandler(false) }),
		NewPublicSurface(SurfaceLLMsFull, "/llms-full.txt", func(g *Gateway) http.Handler { return g.llmsHandler(true) }),
		NewPublicSurface(SurfaceAgent, "/agent", (*Gateway).agentHandler),
		NewInvokingSurface(SurfaceREST, "/", (*Gateway).restHandler),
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
		h := g.guardSurface(m.Surface, m.Handler(g))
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
