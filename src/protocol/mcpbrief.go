package protocol

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DescribeTools is the tool of the brief list that gives the full description and
// schema of the tools it names.
const DescribeTools = "describe_tools"

// briefTool is a tool as the brief list shows it: the first sentence of the description,
// the title and the hints, and an input schema of the argument names and types only,
// with "required" kept. max_bytes and skip are left out, since every tool takes them and
// the server's instructions say so. describe_tools gives the rest.
func briefTool(full *mcp.Tool) *mcp.Tool {
	t := *full
	t.Description = firstSentence(full.Description)
	in, _ := full.InputSchema.(map[string]any)
	props, _ := in["properties"].(map[string]any)
	brief := make(map[string]any, len(props))
	for name, p := range props {
		if name == ArgMaxBytes || name == ArgSkip {
			continue
		}
		s, _ := p.(map[string]any)
		if typ, ok := s["type"]; ok {
			brief[name] = map[string]any{"type": typ}
		} else {
			brief[name] = map[string]any{} // a Value or Struct: any JSON
		}
	}
	schema := map[string]any{"type": "object", "properties": brief}
	if r, ok := in["required"]; ok {
		schema["required"] = r
	}
	t.InputSchema = schema
	if t.Annotations != nil {
		a := *t.Annotations
		a.Title = ""
		t.Annotations = &a
	}
	return &t
}

func describeTool() *mcp.Tool {
	no := false
	return &mcp.Tool{
		Name:        DescribeTools,
		Title:       "Describe tools",
		Description: "The full description and input schema of the tools named, as the full tool list gives them.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"names": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
					"description": "Tool names, as tools/list gives them."},
			},
			"required":             []any{"names"},
			"additionalProperties": false,
		},
		Annotations: &mcp.ToolAnnotations{Title: "Describe tools", ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: &no, OpenWorldHint: &no},
	}
}

// describe answers describe_tools from the current table: the full tool of each name,
// and the names it does not know.
func (g *Gateway) describe(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Names []string `json:"names"`
	}
	if err := json.Unmarshal(req.Params.Arguments, &in); err != nil || len(in.Names) == 0 {
		return toolError(invalid(errors.New("names: give at least one tool name"))), nil //nolint:nilerr // a bad argument is a tool result the model reads
	}
	byName := map[string]*mcp.Tool{}
	for _, t := range g.table.Load().tools {
		byName[t.Name] = t
	}
	out := struct {
		Tools   []*mcp.Tool `json:"tools"`
		Unknown []string    `json:"unknown,omitempty"`
	}{Tools: []*mcp.Tool{}}
	for _, n := range in.Names {
		if t, ok := byName[n]; ok {
			out.Tools = append(out.Tools, t)
		} else {
			out.Unknown = append(out.Unknown, n)
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return toolError(err), nil
	}
	return toolResult(raw), nil
}
