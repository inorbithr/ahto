package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	"github.com/inorbithr/ahto/src/internal/grants"
	"github.com/inorbithr/ahto/src/protocol/keyrule"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// ServerName is the name the MCP server gives itself.
const ServerName = "ahto"

// buildMCP lists the tools of a table on the gateway's MCP servers: one tool per listed
// rpc, on every view (mcpviews.go) that keeps its group. A view's server lasts as long
// as the gateway, so a session that stays open (stdio, SSE) sees the tools of a backend
// that loads later and is sent notifications/tools/list_changed. The caller holds g.mu.
func (g *Gateway) buildMCP(t *table) {
	var entries []toolEntry
	for _, rpc := range t.rpcs {
		if g.thisMachineOnly(rpc) {
			continue
		}
		if !(Policy{Allow: g.settings.MCP.Allow, Deny: g.settings.MCP.Deny}).Allows(rpc.Name, rpc.Short, rpc.Tool) {
			continue
		}
		tool := g.tool(rpc)
		entries = append(entries, toolEntry{rpc: rpc, full: tool, brief: briefTool(tool), briefOut: briefToolOut(tool), call: g.call(rpc, false), fullCall: g.call(rpc, true)})
		t.tools = append(t.tools, tool)
	}
	entries = append(entries, g.directEntries(entries)...)
	g.setEntries(entries)
	slices.SortFunc(t.tools, func(a, b *mcp.Tool) int { return strings.Compare(a.Name, b.Name) })
}

// newMCP is one MCP server of the gateway, with its instructions (the short ones for a
// core view); a brief or core one also has describe_tools, which gives the full schema
// of any tool, listed or not. Every tool Allow and Deny keep can be called on every view.
func (g *Gateway) newMCP(v view) *mcp.Server {
	text := instructions
	if v.core {
		text = coreInstructions
	}
	s := mcp.NewServer(&mcp.Implementation{Name: ServerName, Version: g.opts.Version}, &mcp.ServerOptions{Instructions: text, Capabilities: skillCapabilities()})
	addPrompts(s)
	addSkills(s)
	// Added first, so it runs innermost and the call log sees the call: a tool the view
	// does not list, but that Allow and Deny keep, still answers when it is called by name.
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if call, ok := req.(*mcp.CallToolRequest); ok && method == "tools/call" && call.Params != nil {
				if h := g.hiddenCall(v, call.Params.Name); h != nil {
					return h(ctx, call)
				}
			}
			return next(ctx, method, req)
		}
	})
	// A session that stays open passes the HTTP guard once, or never (stdio), so every
	// message retries a backend that is down, as the guard does per request.
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			g.refreshSoon()
			return next(ctx, method, req)
		}
	})
	if g.opts.Hide != nil || g.opts.Holds != nil {
		s.AddReceivingMiddleware(g.shapeList(v))
	}
	if g.opts.Calls != nil {
		s.AddReceivingMiddleware(g.opts.Calls.middleware)
	}
	if v.repo != "" {
		// Added after the call log, so it runs first and the log has the filled repository.
		s.AddReceivingMiddleware(g.scopeRepo(v.repo, v.pin))
	}
	// Added last, so it runs first: the alias is the advertised name before scopeRepo and the call log see it.
	s.AddReceivingMiddleware(g.aliasRepo)
	if v.brief || v.core {
		s.AddTool(describeTool(), g.describe)
	}
	return s
}

// NeedsMeta is the key of a tool's _meta that names what a caller must hold to call it.
const NeedsMeta = "ahto/needs"

// NeedName is the grant a need names, as the API, the refusal text and the docs spell it
// (atlas/rfc/0047): "tasks.write" for NEED_TASKS_WRITE; "public" and "session" for the two
// needs that are not grants. It reads the one table in src/internal/grants.
func NeedName(n optionsv1.Need) string { return grants.NeedName(n) }

// shapeList makes tools/list fit the caller (atlas/rfc/0047, D6): it leaves out the tools
// Options.Hide says the caller may not call, so an agent does not try what it would be
// refused, and adds the tools the view does not list that Options.Holds says the caller
// holds the grant for (task_add_task for a credential with tasks.write), so a client that
// calls only listed tools can call what it may. A call by name still reaches
// Options.Authorize, which decides it.
func (g *Gateway) shapeList(v view) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			list, ok := res.(*mcp.ListToolsResult)
			if method != "tools/list" || err != nil || !ok {
				return res, err
			}
			c := CallerOf(ctx)
			hide := map[string]bool{}
			var add []*mcp.Tool
			g.viewsMu.Lock()
			for _, e := range g.entries {
				switch {
				case e.rpc == nil:
				case g.opts.Hide != nil && g.opts.Hide(c, e.rpc):
					hide[e.full.Name] = true
				case g.opts.Holds != nil && !v.has(e.full.Name) && g.opts.Holds(c, e.rpc):
					t, _ := v.form(e)
					add = append(add, t)
				}
			}
			g.viewsMu.Unlock()
			if len(hide) > 0 || len(add) > 0 {
				tools := slices.DeleteFunc(slices.Clone(list.Tools), func(t *mcp.Tool) bool { return hide[t.Name] })
				tools = append(tools, add...)
				slices.SortFunc(tools, func(a, b *mcp.Tool) int { return strings.Compare(a.Name, b.Name) })
				out := *list
				out.Tools = tools
				return &out, nil
			}
			return res, err
		}
	}
}

// hiddenCall is the handler of a tool the view leaves out but the gateway serves (Allow
// and Deny keep it), answering as the view's own tools do; nil for a listed or unknown name.
func (g *Gateway) hiddenCall(v view, name string) mcp.ToolHandler {
	if name == DescribeTools || v.has(name) {
		return nil
	}
	e, ok := g.entry(name)
	if !ok {
		return nil
	}
	call := e.fullCall
	if v.brief && !v.schema {
		call = e.call
	}
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return call(context.WithValue(ctx, unlistedKey{}, true), req)
	}
}

// unlistedKey marks the call of a tool the view does not list. Agents' harnesses call what
// their list shows; Ahto Term and other programs read such tools on /mcp?tools=core. The
// client's name cannot tell them apart: stateless HTTP forgets initialize.
type unlistedKey struct{}

// entry is the tool the gateway serves by that name, listed on a view or not.
func (g *Gateway) entry(name string) (toolEntry, bool) {
	g.viewsMu.Lock()
	defer g.viewsMu.Unlock()
	for _, e := range g.entries {
		if e.full.Name == name {
			return e, true
		}
	}
	return toolEntry{}, false
}

// tool describes an rpc as an MCP tool: the proto comment is the description, the
// request message is the input schema, and the hints come from the rpc's
// (ahto.base.v1.tool) option, else from its route and name. The title comes from the
// tool's name ("Source: get file"). The config overrides each of them.
func (g *Gateway) tool(rpc *transcode.Rpc) *mcp.Tool {
	over := g.settings.MCP.Tools[rpc.Tool]
	title := over.Title
	if title == "" {
		title = toolTitle(rpc.Tool)
	}
	destructive := over.Destructive
	if destructive == nil {
		destructive = mayDestroy(rpc)
	}
	ow := over.OpenWorld
	if ow == nil {
		ow = openWorld(rpc)
	}
	tool := &mcp.Tool{
		Name:        rpc.Tool,
		Title:       title,
		Description: rpc.Comment,
		InputSchema: withSizeArgs(withoutPrivate(transcode.Schema(rpc.Method.Input())), linePaged(rpc)),
		Annotations: &mcp.ToolAnnotations{
			Title:           over.Title, // the tool's own title says it; this one is the older place
			ReadOnlyHint:    ReadOnly(rpc),
			IdempotentHint:  idempotent(rpc),
			DestructiveHint: destructive,
			OpenWorldHint:   ow,
		},
	}
	tool.OutputSchema = outputSchema(rpc)
	if tool.Description == "" {
		tool.Description = strings.TrimPrefix(rpc.FullMethod(), "/")
	}
	if over.Description != "" {
		tool.Description = over.Description
	}
	if rpc.FullMethod() == functionCall {
		callHints(tool.Annotations)
	}
	if over.ReadOnly != nil {
		tool.Annotations.ReadOnlyHint = *over.ReadOnly
	}
	if over.Idempotent != nil {
		tool.Annotations.IdempotentHint = *over.Idempotent
	}
	if n := Needs(rpc); n != optionsv1.Need_NEED_UNSPECIFIED {
		// What a caller must hold to call it with identity on (atlas/rfc/0047, D6).
		tool.Meta = mcp.Meta{NeedsMeta: NeedName(n)}
	}
	return tool
}

// argPrivate is the request field that asks for what is private to somebody else: a role's
// lessons (atlas/rfc/0068). It needs the admin grant, or with sign-in off on a gateway open to
// other machines the write token (gate).
const argPrivate = "include_private"

// AsksPrivate says whether the decoded request sets include_private.
func AsksPrivate(req proto.Message) bool {
	if req == nil {
		return false
	}
	m := req.ProtoReflect()
	fd := m.Descriptor().Fields().ByName(argPrivate)
	return fd != nil && fd.Kind() == protoreflect.BoolKind && !fd.IsList() && m.Get(fd).Bool()
}

// withoutPrivate is an input schema less include_private: it is for the owner's console, and
// no tool names it to an agent.
func withoutPrivate(schema map[string]any) map[string]any {
	if props, ok := schema["properties"].(map[string]any); ok {
		delete(props, argPrivate)
	}
	return schema
}

// Tools returns the tools the MCP surface lists, by name: the catalog without what
// protocol.mcp refuses.
func (g *Gateway) Tools() []*mcp.Tool { return g.table.Load().tools }

// mcpHandler serves MCP over streamable HTTP: stateless, answers as JSON.
func (g *Gateway) mcpHandler() http.Handler {
	return g.viewHandler(mcp.NewStreamableHTTPHandler(
		g.requestServer,
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: g.settings.AllowRemote},
	))
}

// sseHandler serves MCP over HTTP with server-sent events, the transport of the
// 2024-11-05 specification that streamable HTTP replaced, for clients that speak only
// that: a GET opens the event stream and names the endpoint the client POSTs its
// messages to. A session lasts as long as its stream.
func (g *Gateway) sseHandler() http.Handler {
	return g.viewHandler(mcp.NewSSEHandler(
		g.requestServer,
		&mcp.SSEOptions{DisableLocalhostProtection: g.settings.AllowRemote, MaxRequestBodyBytes: MaxBodyBytes},
	))
}

// ServeMCP serves one MCP session over in and out as the stdio transport of the MCP
// specification says: one JSON-RPC message per line, and nothing else on out. It
// returns when the client closes in or ctx ends. The client has the rights of a
// loopback client: the view protocol.mcp.default_tools names (core unless it says all),
// and every tool that Allow and Deny keep can be called by name.
func (g *Gateway) ServeMCP(ctx context.Context, in io.Reader, out io.Writer) error {
	err := g.server(g.settings.MCP.defaultView()).Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: nopWriteCloser{out}})
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// nopWriteCloser leaves out open when the session ends; the caller owns it.
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// call returns the handler of a tool. A failed call is a tool result with IsError, so
// the model reads the reason; it is never a protocol error. A server stream answers as
// a Collected.
//
// With structured set (the full view, which lists the tool's outputSchema) a JSON object
// answer is also sent as structuredContent, as the MCP specification asks of a tool that
// has an outputSchema. The brief view lists no outputSchema, so it sends the text only.
func (g *Gateway) call(rpc *transcode.Rpc, structured bool) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		paged := linePaged(rpc)
		a, _ := argsFor(ctx, req.Params.Arguments)
		args, maxBytes, skip, err := sizeOptions(a, paged)
		if err != nil {
			return toolError(invalid(err)), nil
		}
		msg, err := Decode(rpc, args)
		if err != nil {
			return toolError(err), nil
		}
		mcpDefaults(msg, ctx.Value(unlistedKey{}) == nil)
		if n, _ := ctx.Value(noteKey{}).(*CallNote); n != nil {
			n.Private = AsksPrivate(msg)
		}
		raw, err := g.Call(ctx, SurfaceMCP, rpc, msg)
		if err == nil && paged {
			raw, err = g.pageLines(ctx, rpc, msg, raw, maxBytes)
		}
		if err != nil {
			return toolError(err), nil
		}
		var extra []mcp.Content
		if g.opts.MCPResult != nil {
			raw, extra = g.opts.MCPResult(ctx, rpc, raw)
		}
		raw = prune(raw)
		if !paged {
			raw = fit(raw, maxBytes, skip)
		}
		res := toolResult(raw)
		if structured {
			res = structuredResult(raw)
		}
		res.Content = append(res.Content, extra...)
		return res, nil
	}
}

// blameAuthorsLimit is how many authors an authors_only blame answers over MCP when the
// call names no limit: who owns a file is its first few authors, and a file of a
// long-lived project can have dozens. gRPC and REST keep the field's meaning, every
// author when 0 (authors_total says how many there are).
const blameAuthorsLimit = 10

// mcpDefaults sets the defaults only an MCP call has, in the one place every view
// (brief, full, core) shares. listed says the view's list shows the tool: only then is the
// answer short, so that a program that reads more than the short form keeps getting it.
func mcpDefaults(msg proto.Message, listed bool) {
	m := msg.ProtoReflect()
	if fd, short := shortValue(m); listed && fd != nil && m.Get(fd).Enum() == 0 {
		m.Set(fd, protoreflect.ValueOfEnum(short))
	}
	if m.Descriptor().FullName() != "ahto.source.v1.GetBlameRequest" {
		return
	}
	only, limit := m.Descriptor().Fields().ByName("authors_only"), m.Descriptor().Fields().ByName("limit")
	if only != nil && limit != nil && m.Get(only).Bool() && m.Get(limit).Int() == 0 {
		m.Set(limit, protoreflect.ValueOfInt32(blameAuthorsLimit))
	}
}

// structuredResult is toolResult, with the answer also as structuredContent when it is
// a JSON object, which is what an outputSchema describes.
func structuredResult(raw []byte) *mcp.CallToolResult {
	res := toolResult(raw)
	if len(raw) > 0 && raw[0] == '{' && json.Valid(raw) {
		res.StructuredContent = json.RawMessage(raw)
	}
	return res
}

// outputSchema is the schema of what a tool answers on MCP in the full list (issue 299,
// 377); the brief list lists none, and its calls send text only (see call). It is the message's
// schema (transcode.OutputSchema) except in two cases: a server stream answers as a
// Collected (its items, and whether the stream had more), and function_call and its kin
// answer their rows as mcpJSON does (columns, and rows as lists of values).
func outputSchema(rpc *transcode.Rpc) map[string]any {
	out := transcode.OutputSchema(rpc.Method.Output())
	if rpc.Streaming() {
		return map[string]any{"type": "object", "properties": map[string]any{
			"items":     map[string]any{"type": "array", "items": out},
			"truncated": map[string]any{"type": "boolean"},
			"reason":    map[string]any{"type": "string", "description": `Why the stream was cut: "max_items" or "timeout".`},
		}}
	}
	return mcpRowsSchema(rpc.Method.Output(), out)
}

// toolResult is the answer as one text part. The brief view does not also send it as
// structuredContent: that would put the same JSON in the answer twice, and a tool with
// no outputSchema needs only the text. The full view of a tool with an outputSchema does
// (see call).
func toolResult(raw []byte) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}
}

// withSizeArgs adds max_bytes and skip (paged: max_bytes only) to a tool's input schema.
func withSizeArgs(s map[string]any, paged bool) map[string]any {
	props, _ := s["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		s["properties"] = props
	}
	for k, v := range sizeArgs(paged) {
		props[k] = v
	}
	return s
}

func toolError(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(FromError(err).JSON())}},
		IsError: true,
	}
}

// ReadOnly says whether an rpc changes nothing: its (ahto.base.v1.tool) read_only when
// set, else a GET binding, or the proto option idempotency_level = NO_SIDE_EFFECTS on a
// read sent as POST (RunQuery, a stream). The MCP hints and the authorization of a member
// and of public mode all use it.
func ReadOnly(rpc *transcode.Rpc) bool { return keyrule.ReadOnly(rpc) }

// Secret says whether an rpc carries a secret in its request or answer: its
// (ahto.base.v1.tool) secret, or any identity_ tool. No replay store keeps its answer
// (keyed) and the call log keeps none of its arguments or result.
func Secret(rpc *transcode.Rpc) bool { return keyrule.Secret(rpc) }

// callHints sets the hints of function_call to what it can reach. A built-in only reads the
// lake, and a wasm function runs in a sandbox with no file system, network or real clock whose
// only host imports are read_blob, a read-only query and log (src/function/host.go,
// FunctionSQL), so every function a Call reaches reads. The hints say so, so a client that
// respects them does not ask before each call. This is the hint only: ReadOnly(rpc) stays as
// it was, and the write gate still refuses a wasm Call without a write grant (ChangesNothing).
// A config override of the tool still wins.
func callHints(a *mcp.ToolAnnotations) {
	a.ReadOnlyHint = true
	a.DestructiveHint = new(false)
}

// mayDestroy is the destructive hint of a write: its (ahto.base.v1.tool) destructive
// when set, else false for one that only adds (an Add or a Sync) and true for any other
// (a Remove, an Update, a Call or an agent's Run, which may change what is there). A
// read has none.
func mayDestroy(rpc *transcode.Rpc) *bool {
	if ReadOnly(rpc) {
		return nil
	}
	if h := hints(rpc); h != nil && h.Destructive != nil {
		v := h.GetDestructive()
		return &v
	}
	m := string(rpc.Method.Name())
	v := !strings.HasPrefix(m, "Add") && !strings.HasPrefix(m, "Sync")
	return &v
}

// openWorldTools are the tools that reach past the local lake to the network: cloning or
// fetching a remote, pulling advisories, checking for a new release, or asking an agent.
// Every other ahto tool works only on the local repositories, a closed world.
var openWorldTools = map[string]bool{
	"source_add_repository":    true,
	"source_sync_repository":   true,
	"security_sync_advisories": true,
	"base_check_update":        true,
	"agent_run":                true,
	"agent_ask":                true,
}

// openWorld is the open-world hint: whether the tool touches entities outside the local
// lake. ahto works on the repositories on the machine, so a tool is closed-world (false)
// unless it is one of the few that reach the network (openWorldTools). MCP reads an unset
// hint as open-world, so stating false on the local tools tells a host they go nowhere off
// the machine. The config (protocol.mcp.tools.open_world) still wins.
func openWorld(rpc *transcode.Rpc) *bool {
	v := openWorldTools[rpc.Tool]
	return &v
}

// toolTitle is a title from a tool's name: "source_get_file" is "Source: get file".
func toolTitle(name string) string {
	backend, method, ok := strings.Cut(name, "_")
	if !ok || backend == "" {
		return name
	}
	return strings.ToUpper(backend[:1]) + backend[1:] + ": " + strings.ReplaceAll(method, "_", " ")
}

// idempotent is the idempotent hint: the option's idempotent when set, else true for a
// read or an rpc marked idempotency_level = IDEMPOTENT.
func idempotent(rpc *transcode.Rpc) bool {
	if h := hints(rpc); h != nil && h.Idempotent != nil {
		return h.GetIdempotent()
	}
	return ReadOnly(rpc) || level(rpc) == descriptorpb.MethodOptions_IDEMPOTENT
}

// hints is the rpc's (ahto.base.v1.tool) option, nil when it has none. Options parsed
// before the extension was registered keep it as unknown bytes; those are read again.
func hints(rpc *transcode.Rpc) *basev1.ToolHints { return keyrule.Hints(rpc) }

// Needs is what a caller must hold to call rpc when identity is on: its
// (ahto.options.v1.needs) option, NEED_UNSPECIFIED when it declares none (atlas/rfc/0047).
// An rpc whose options cannot be read declares none, and the gateway's older rules
// decide it. It reads the option as hints does, so a backend served by reflection,
// whose options arrive as unknown bytes, is read the same way.
func Needs(rpc *transcode.Rpc) optionsv1.Need {
	opts := methodOptions(rpc, optionsv1.E_Needs)
	if opts == nil {
		return optionsv1.Need_NEED_UNSPECIFIED
	}
	n, _ := proto.GetExtension(opts, optionsv1.E_Needs).(optionsv1.Need)
	return n
}

// LongLived says the rpc is declared a server stream that stays open (the long_lived
// option); only those count against protocol.limits.streams.
func LongLived(rpc *transcode.Rpc) bool {
	opts := methodOptions(rpc, optionsv1.E_LongLived)
	if opts == nil {
		return false
	}
	v, _ := proto.GetExtension(opts, optionsv1.E_LongLived).(bool)
	return v
}

// methodOptions are the options of rpc with ext readable: a backend served by reflection
// sends its options as unknown bytes, which are parsed again here. Nil when unreadable.
func methodOptions(rpc *transcode.Rpc, ext protoreflect.ExtensionType) *descriptorpb.MethodOptions {
	return keyrule.MethodOptions(rpc, ext)
}

func level(rpc *transcode.Rpc) descriptorpb.MethodOptions_IdempotencyLevel { return keyrule.Level(rpc) }
