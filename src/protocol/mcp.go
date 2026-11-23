package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/0x19/ahto/src/protocol/transcode"
)

// ServerName is the name the MCP server gives itself.
const ServerName = "ahto"

// listed reports whether a tool passes the allow and deny globs.
func (m MCP) listed(tool string) bool {
	match := func(globs []string) bool {
		return slices.ContainsFunc(globs, func(g string) bool {
			ok, _ := path.Match(g, tool)
			return ok
		})
	}
	return !match(m.Deny) && (len(m.Allow) == 0 || match(m.Allow))
}

// buildMCP makes the MCP server of a table: one tool per listed rpc.
func (g *Gateway) buildMCP(t *table) {
	t.mcp = mcp.NewServer(&mcp.Implementation{Name: ServerName, Version: g.opts.Version}, nil)
	for _, rpc := range t.rpcs {
		if !g.settings.MCP.listed(rpc.Tool) {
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
			ReadOnlyHint:    len(rpc.Bindings) > 0 && rpc.Bindings[0].Verb == http.MethodGet,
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

// Tools returns the tools the MCP surface lists, by name.
func (g *Gateway) Tools() []*mcp.Tool { return g.table.Load().tools }

// mcpHandler serves MCP over streamable HTTP: stateless, answers as JSON. Each request
// gets the server of the current table.
func (g *Gateway) mcpHandler() http.Handler {
	return mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return g.table.Load().mcp },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: g.settings.AllowRemote},
	)
}

// collected is what a tool call answers for a server stream.
type collected struct {
	Items []json.RawMessage `json:"items"`
	// Truncated says the stream had more: Reason is "max_items" or "timeout".
	Truncated bool   `json:"truncated"`
	Reason    string `json:"reason,omitempty"`
}

// call returns the handler of a tool. A failed call is a tool result with IsError, so
// the model reads the reason; it is never a protocol error.
func (g *Gateway) call(rpc *transcode.Rpc) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		msg, err := transcode.FromJSON(rpc.Method.Input(), req.Params.Arguments)
		if err != nil {
			return toolError(invalid(err)), nil
		}
		parent := ctx
		if rpc.Streaming() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, g.settings.MCP.StreamTimeout)
			defer cancel()
		}
		stream, err := g.Invoke(ctx, "mcp", rpc, msg)
		if err != nil {
			return toolError(err), nil
		}
		defer stream.Close()

		if !rpc.Streaming() {
			out, err := stream.Recv()
			if err != nil {
				return toolError(err), nil
			}
			raw, err := transcode.ToJSON(out)
			if err != nil {
				return toolError(err), nil
			}
			return toolResult(raw), nil
		}

		res := collected{Items: []json.RawMessage{}}
		for {
			if len(res.Items) == g.settings.MCP.MaxStreamItems {
				res.Truncated, res.Reason = true, "max_items"
				break
			}
			out, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				// Our own deadline is the collection limit, not a failure. The backend
				// can report it a moment before the local timer fires.
				expired := errors.Is(ctx.Err(), context.DeadlineExceeded) || status.Code(err) == codes.DeadlineExceeded
				if expired && parent.Err() == nil {
					res.Truncated, res.Reason = true, "timeout"
					stream.err = nil
					break
				}
				return toolError(err), nil
			}
			raw, err := transcode.ToJSON(out)
			if err != nil {
				return toolError(err), nil
			}
			res.Items = append(res.Items, raw)
		}
		raw, err := json.Marshal(res)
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
