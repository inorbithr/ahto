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
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// ServerName is the name the MCP server gives itself.
const ServerName = "ahto"

// buildMCP puts the tools of a table on the gateway's MCP server: one tool per listed
// rpc. There is one server for the life of the gateway, so a session that stays open
// (stdio, SSE) sees the tools of a backend that loads later and is sent
// notifications/tools/list_changed. The caller holds g.mu.
func (g *Gateway) buildMCP(t *table) {
	if g.mcp == nil {
		g.mcp = mcp.NewServer(&mcp.Implementation{Name: ServerName, Version: g.opts.Version}, nil)
		// A session that stays open passes the HTTP guard once, or never (stdio), so
		// every message retries a backend that is down, as the guard does per request.
		g.mcp.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				g.refreshSoon()
				return next(ctx, method, req)
			}
		})
	}
	t.mcp = g.mcp
	listed := map[string]bool{}
	for _, rpc := range t.rpcs {
		if !(Policy{Allow: g.settings.MCP.Allow, Deny: g.settings.MCP.Deny}).Allows(rpc.Name, rpc.Short, rpc.Tool) {
			continue
		}
		tool := g.tool(rpc)
		t.mcp.AddTool(tool, g.call(rpc))
		t.tools = append(t.tools, tool)
		listed[tool.Name] = true
	}
	if old := g.table.Load(); old != nil {
		var gone []string
		for _, tool := range old.tools {
			if !listed[tool.Name] {
				gone = append(gone, tool.Name)
			}
		}
		t.mcp.RemoveTools(gone...)
	}
	slices.SortFunc(t.tools, func(a, b *mcp.Tool) int { return strings.Compare(a.Name, b.Name) })
}

// tool describes an rpc as an MCP tool: the proto comment is the description, the
// request message is the input schema, and a GET route marks it read-only. The config
// overrides each of them.
func (g *Gateway) tool(rpc *transcode.Rpc) *mcp.Tool {
	over := g.settings.MCP.Tools[rpc.Tool]
	tool := &mcp.Tool{
		Name:        rpc.Tool,
		Title:       over.Title,
		Description: rpc.Comment,
		InputSchema: transcode.Schema(rpc.Method.Input()),
		Annotations: &mcp.ToolAnnotations{
			Title:           over.Title,
			ReadOnlyHint:    readOnly(rpc),
			IdempotentHint:  readOnly(rpc) || level(rpc) == descriptorpb.MethodOptions_IDEMPOTENT,
			DestructiveHint: over.Destructive,
		},
	}
	if tool.Description == "" {
		tool.Description = strings.TrimPrefix(rpc.FullMethod(), "/")
	}
	if over.Description != "" {
		tool.Description = over.Description
	}
	if over.ReadOnly != nil {
		tool.Annotations.ReadOnlyHint = *over.ReadOnly
	}
	if over.Idempotent != nil {
		tool.Annotations.IdempotentHint = *over.Idempotent
	}
	return tool
}

// Tools returns the tools the MCP surface lists, by name: the catalog without what
// protocol.mcp refuses.
func (g *Gateway) Tools() []*mcp.Tool { return g.table.Load().tools }

// mcpHandler serves MCP over streamable HTTP: stateless, answers as JSON.
func (g *Gateway) mcpHandler() http.Handler {
	return mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return g.table.Load().mcp },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: g.settings.AllowRemote},
	)
}

// sseHandler serves MCP over HTTP with server-sent events, the transport of the
// 2024-11-05 specification that streamable HTTP replaced, for clients that speak only
// that: a GET opens the event stream and names the endpoint the client POSTs its
// messages to. A session lasts as long as its stream.
func (g *Gateway) sseHandler() http.Handler {
	return mcp.NewSSEHandler(
		func(*http.Request) *mcp.Server { return g.table.Load().mcp },
		&mcp.SSEOptions{DisableLocalhostProtection: g.settings.AllowRemote, MaxRequestBodyBytes: MaxBodyBytes},
	)
}

// ServeMCP serves one MCP session over in and out as the stdio transport of the MCP
// specification says: one JSON-RPC message per line, and nothing else on out. It
// returns when the client closes in or ctx ends. The client has the rights of a
// loopback client: every tool that protocol.mcp lists.
func (g *Gateway) ServeMCP(ctx context.Context, in io.Reader, out io.Writer) error {
	err := g.table.Load().mcp.Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: nopWriteCloser{out}})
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
func (g *Gateway) call(rpc *transcode.Rpc) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		msg, err := Decode(rpc, req.Params.Arguments)
		if err != nil {
			return toolError(err), nil
		}
		raw, err := g.Call(ctx, SurfaceMCP, rpc, msg)
		if err != nil {
			return toolError(err), nil
		}
		return toolResult(raw), nil
	}
}

func toolResult(raw []byte) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: string(raw)}},
		StructuredContent: json.RawMessage(raw),
	}
}

func toolError(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(FromError(err).JSON())}},
		IsError: true,
	}
}

// readOnly says whether an rpc changes nothing: a GET binding, or the proto option
// idempotency_level = NO_SIDE_EFFECTS on a read sent as POST (RunQuery, a stream).
func readOnly(rpc *transcode.Rpc) bool {
	if len(rpc.Bindings) > 0 && rpc.Bindings[0].Verb == http.MethodGet {
		return true
	}
	return level(rpc) == descriptorpb.MethodOptions_NO_SIDE_EFFECTS
}

func level(rpc *transcode.Rpc) descriptorpb.MethodOptions_IdempotencyLevel {
	opts, _ := rpc.Method.Options().(*descriptorpb.MethodOptions)
	return opts.GetIdempotencyLevel()
}
