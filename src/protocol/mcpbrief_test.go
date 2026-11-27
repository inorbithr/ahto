package protocol

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/inorbithr/ahto/src/pb"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// The brief list has the same tools, each with one sentence and the argument types,
// plus describe_tools, which gives a tool as the full list does; ?tools=full and the
// brief setting pick the list.
func TestMCPBrief(t *testing.T) {
	_, url := serve(t, Settings{})
	full, brief := connectTo(t, url+"/mcp?tools=full"), connectTo(t, url+"/mcp")
	fullList, err := full.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	briefList, err := brief.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if init := brief.InitializeResult(); !strings.Contains(init.Instructions, "max_bytes") || !strings.Contains(init.Instructions, DescribeTools) {
		t.Errorf("instructions: %q", init.Instructions)
	}
	names := toolNames(t, brief)
	if len(names) != len(fullList.Tools)+1 || !strings.Contains(strings.Join(names, ","), DescribeTools) {
		t.Fatalf("brief tools: %v", names)
	}
	fullJSON, _ := json.Marshal(fullList)
	briefJSON, _ := json.Marshal(briefList)
	t.Logf("tools/list: full %d bytes, brief %d bytes", len(fullJSON), len(briefJSON))
	for _, tool := range briefList.Tools {
		if tool.Name != "base_watch" {
			continue
		}
		schema, _ := json.Marshal(tool.InputSchema)
		if strings.Contains(string(schema), "description") || !strings.Contains(string(schema), `"count":{"type":"integer"}`) ||
			strings.Contains(tool.Description, "\n") || tool.Title != "Base: watch" || !tool.Annotations.ReadOnlyHint {
			t.Errorf("brief base_watch: %+v %s", tool, schema)
		}
	}

	res, err := brief.CallTool(t.Context(), &mcp.CallToolParams{Name: DescribeTools, Arguments: map[string]any{"names": []string{"base_watch", "nope"}}})
	var got struct {
		Tools   []*mcp.Tool `json:"tools"`
		Unknown []string    `json:"unknown"`
	}
	if err != nil || res.IsError || json.Unmarshal([]byte(text(t, res)), &got) != nil || len(got.Tools) != 1 ||
		got.Tools[0].Name != "base_watch" || !strings.Contains(got.Tools[0].Description, "\n") && len(got.Tools[0].Description) < 40 ||
		len(got.Unknown) != 1 {
		t.Errorf("describe_tools: %+v, %v", got, err)
	}
	if res, _ := brief.CallTool(t.Context(), &mcp.CallToolParams{Name: DescribeTools, Arguments: map[string]any{"names": []string{}}}); res == nil || !res.IsError {
		t.Errorf("describe_tools with no names: %+v", res)
	}
	// A brief tool still calls.
	if res, err := brief.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{"message": "hi"}}); err != nil || res.IsError {
		t.Errorf("brief ping: %+v, %v", res, err)
	}

	// protocol.mcp.brief false makes full the default; ?tools=brief still gives the brief list.
	_, url = serve(t, Settings{MCP: MCP{Brief: briefOff()}})
	if names := toolNames(t, connect(t, url)); strings.Contains(strings.Join(names, ","), DescribeTools) {
		t.Errorf("full when brief is false: %v", names)
	}
	if names := toolNames(t, connectTo(t, url+"/mcp?tools=brief")); !strings.Contains(strings.Join(names, ","), DescribeTools) {
		t.Errorf("brief on ask: %v", names)
	}
}

// A write that only adds is not destructive, any other write is, a read has no hint;
// a title comes from the tool's name.
func TestToolHints(t *testing.T) {
	files, err := pb.Files()
	if err != nil {
		t.Fatal(err)
	}
	d, err := files.FindDescriptorByName("ahto.source.v1.SourceService")
	if err != nil {
		t.Fatal(err)
	}
	rpcs, err := transcode.Rpcs("source", []protoreflect.ServiceDescriptor{d.(protoreflect.ServiceDescriptor)})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"source_add_repository": "false", "source_sync_repository": "false", "source_remove_repository": "true", "source_get_file": "nil"}
	for _, rpc := range rpcs {
		w, ok := want[rpc.Tool]
		if !ok {
			continue
		}
		delete(want, rpc.Tool)
		got := "nil"
		if h := mayDestroy(&rpc); h != nil {
			got = map[bool]string{true: "true", false: "false"}[*h]
		}
		if got != w {
			t.Errorf("%s destructive: %s, want %s", rpc.Tool, got, w)
		}
	}
	if len(want) > 0 {
		t.Errorf("not found: %v", want)
	}
	if got := toolTitle("source_get_file"); got != "Source: get file" {
		t.Errorf("title: %q", got)
	}
}

// briefOff is protocol.mcp.brief false: the tools listed in full by default.
func briefOff() *bool {
	off := false
	return &off
}
