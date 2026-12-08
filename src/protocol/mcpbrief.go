package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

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
	req, _ := in["required"].([]any)
	brief := make(map[string]any, len(props))
	for name, p := range props {
		if name == ArgMaxBytes || name == ArgSkip {
			continue
		}
		s, _ := p.(map[string]any)
		bp := map[string]any{} // a Value or Struct: any JSON
		if typ, ok := s["type"]; ok {
			bp["type"] = typ
		}
		// A required argument and an enum keep the first sentence of the full schema's
		// description, and an enum its names, so a model need not call describe_tools to
		// know what to send (issue 299). The other arguments stay type-only.
		_, isEnum := s["enum"]
		if d, _ := s["description"].(string); d != "" && (isEnum || slices.Contains(req, any(name))) {
			bp["description"] = firstSentence(d)
		}
		if names, _ := s["enum"].([]any); isEnum {
			bp["enum"] = shortNames(names)
		}
		brief[name] = bp
	}
	schema := map[string]any{"type": "object", "properties": brief}
	if r, ok := in["required"]; ok {
		schema["required"] = r
	}
	t.InputSchema = schema
	t.OutputSchema = nil // the brief answer is text only (see call)
	if t.Annotations != nil {
		a := *t.Annotations
		a.Title = ""
		t.Annotations = &a
	}
	return &t
}

// briefToolOut is briefTool with the outputSchema of full, for the brief list of
// ?tools=schema (issue 387). The default brief list lists none: the schemas take it from
// 64.7 KB to 179.6 KB, and with one, every answer is also sent as structuredContent. A client
// that validates structuredContent asks for it; describe_tools gives any tool's schema.
func briefToolOut(full *mcp.Tool) *mcp.Tool {
	t := briefTool(full)
	t.OutputSchema = full.OutputSchema
	return t
}

// unlistedNote is what describe_tools says of a tool the list does not show.
const unlistedNote = "A tool the tool list does not show is called by name only by a client that lets the model send any tool name. " +
	"A client that offers only listed tools (Claude Code among them) cannot call it. To list a group, connect with /mcp?tools=core+group " +
	"(for example core+task); ahto setup --tools core+task writes that address."

func describeTool() *mcp.Tool {
	no := false
	return &mcp.Tool{
		Name:  DescribeTools,
		Title: "Describe tools",
		Description: "The full description and input schema of the tools named, as the full tool list gives them. " +
			"With no names, the names of every tool the server answers, listed or not. An unlisted tool is not callable from a client that offers only listed tools (Claude Code): connect with /mcp?tools=core+group, such as core+task, to list a group.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"names": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
					"description": "Tool names; empty for the names of every tool."},
			},
			"additionalProperties": false,
		},
		Annotations: &mcp.ToolAnnotations{Title: "Describe tools", ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: &no, OpenWorldHint: &no},
	}
}

// describe answers describe_tools from the current table: the full tool of each name,
// and the names it does not know; with no names, the name of every tool, so a client of
// a view that lists a few (core) can find the rest and call them by name.
func (g *Gateway) describe(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Names []string `json:"names"`
	}
	if len(req.Params.Arguments) > 0 {
		if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
			return toolError(invalid(errors.New("names: a list of tool names"))), nil //nolint:nilerr // a bad argument is a tool result the model reads
		}
	}
	tools := g.table.Load().tools
	if len(in.Names) == 0 {
		names := make([]string, 0, len(tools))
		for _, t := range tools {
			names = append(names, t.Name)
		}
		raw, err := json.Marshal(struct {
			Names []string `json:"names"`
			Note  string   `json:"note"`
		}{names, unlistedNote})
		if err != nil {
			return toolError(err), nil
		}
		return toolResult(raw), nil
	}
	byName := map[string]*mcp.Tool{}
	for _, t := range tools {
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

// shortNames keeps the lower-case names of an enum's list, which transcode.Schema writes
// after the full names, and all of them when none is lower-case.
func shortNames(names []any) []any {
	var short []any
	for _, n := range names {
		if s, _ := n.(string); s != "" && s == strings.ToLower(s) {
			short = append(short, n)
		}
	}
	if len(short) == 0 {
		return names
	}
	return short
}
