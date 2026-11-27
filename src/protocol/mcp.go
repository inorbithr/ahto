package protocol

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/0x19/ahto/src/protocol/transcode"
)

// ServerName is the name the MCP server gives itself.
const ServerName = "ahto"

// buildMCP makes the MCP server of a table: one tool per listed rpc.
func (g *Gateway) buildMCP(t *table) {
	t.mcp = mcp.NewServer(&mcp.Implementation{Name: ServerName, Version: g.opts.Version}, nil)
	for _, rpc := range t.rpcs {
		if !(Policy{Allow: g.settings.MCP.Allow, Deny: g.settings.MCP.Deny}).Allows(rpc.Name, rpc.Short, rpc.Tool) {
			continue
		}
		tool := g.tool(rpc)
		t.mcp.AddTool(tool, g.call(rpc))
		t.tools = append(t.tools, tool)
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
			ReadOnlyHint:    ReadOnly(rpc),
			IdempotentHint:  ReadOnly(rpc) || level(rpc) == descriptorpb.MethodOptions_IDEMPOTENT,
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

// mcpHandler serves MCP over streamable HTTP: stateless, answers as JSON. Each request
// gets the server of the current table.
func (g *Gateway) mcpHandler() http.Handler {
	return mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return g.table.Load().mcp },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: g.settings.AllowRemote},
	)
}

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

// ReadOnly says whether an rpc changes nothing: a GET binding, or the proto option
// idempotency_level = NO_SIDE_EFFECTS on a read sent as POST (RunQuery, a stream). The
// MCP hints and the authorization of a member and of public mode all use it.
func ReadOnly(rpc *transcode.Rpc) bool {
	if len(rpc.Bindings) > 0 && rpc.Bindings[0].Verb == http.MethodGet {
		return true
	}
	return level(rpc) == descriptorpb.MethodOptions_NO_SIDE_EFFECTS
}

func level(rpc *transcode.Rpc) descriptorpb.MethodOptions_IdempotencyLevel {
	opts, _ := rpc.Method.Options().(*descriptorpb.MethodOptions)
	return opts.GetIdempotencyLevel()
}
