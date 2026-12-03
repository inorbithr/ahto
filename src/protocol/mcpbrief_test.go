package protocol

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/inorbithr/ahto/sdk/go"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// The brief list has the same tools, each with one sentence and the argument types,
// plus describe_tools, which gives a tool as the full list does; ?tools=full and the
// brief setting pick the list.
func TestMCPBrief(t *testing.T) {
	_, url := serve(t, Settings{})
	full, brief := connectTo(t, url+"/mcp?tools=full"), connectTo(t, url+"/mcp?tools=brief")
	fullList, briefList := listTools(t, full), listTools(t, brief)
	if init := brief.InitializeResult(); !strings.Contains(init.Instructions, "max_bytes") || !strings.Contains(init.Instructions, DescribeTools) {
		t.Errorf("instructions: %q", init.Instructions)
	}
	names := toolNames(t, brief)
	if len(names) != len(fullList)+1 || !strings.Contains(strings.Join(names, ","), DescribeTools) {
		t.Fatalf("brief tools: %v", names)
	}
	fullJSON, _ := json.Marshal(fullList)
	briefJSON, _ := json.Marshal(briefList)
	coreList := listTools(t, connectTo(t, url+"/mcp"))
	coreJSON, _ := json.Marshal(coreList)
	want := 1 // describe_tools
	for _, tool := range fullList {
		if slices.Contains(coreTools, tool.Name) {
			want++
		}
	}
	if len(coreList) != want {
		t.Errorf("bare /mcp lists %d tools, want the %d core tools this gateway has", len(coreList), want)
	}
	t.Logf("tools/list: full %d tools %d bytes, brief %d tools %d bytes, core (bare /mcp) %d tools %d bytes",
		len(fullList), len(fullJSON), len(briefList), len(briefJSON), len(coreList), len(coreJSON))
	for _, tool := range briefList {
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
	// With no names, describe_tools names every tool, listed or not.
	for _, args := range []map[string]any{{"names": []string{}}, nil} {
		res, err := brief.CallTool(t.Context(), &mcp.CallToolParams{Name: DescribeTools, Arguments: args})
		var all struct {
			Names []string `json:"names"`
		}
		if err != nil || res.IsError || json.Unmarshal([]byte(text(t, res)), &all) != nil ||
			!slices.Contains(all.Names, "base_watch") || !slices.Contains(all.Names, "base_ping") {
			t.Errorf("describe_tools with no names %v: %+v, %v", args, all, err)
		}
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

// The (ahto.base.v1.tool) option sets a tool's hints; without it they are guessed: a
// write that only adds is not destructive, any other write is, a read has no hint. A
// title comes from the tool's name.
func TestToolHints(t *testing.T) {
	files, err := pb.Files()
	if err != nil {
		t.Fatal(err)
	}
	var services []protoreflect.ServiceDescriptor
	for _, name := range []protoreflect.FullName{"ahto.source.v1.SourceService", "ahto.task.v1.TaskService"} {
		d, err := files.FindDescriptorByName(name)
		if err != nil {
			t.Fatal(err)
		}
		services = append(services, d.(protoreflect.ServiceDescriptor))
	}
	rpcs, err := transcode.Rpcs("x", services)
	if err != nil {
		t.Fatal(err)
	}
	// destructive, read-only and idempotent hints by tool.
	want := map[string]string{
		// No option: guessed from the name and the route.
		"x_add_repository": "false rw -", "x_sync_repository": "false rw -", "x_remove_repository": "true rw -",
		"x_get_file": "nil ro idem", "x_add_task": "false rw -", "x_add_comment": "false rw -",
		"x_list_history": "nil ro idem",
		// The option: an update, a move and a state change are not destructive though
		// their names say they may be; a remove is; links and imports are idempotent.
		"x_update_task": "false rw -", "x_move_task": "false rw -", "x_set_state": "false rw -",
		"x_remove_task": "true rw -", "x_remove_link": "true rw idem", "x_add_link": "false rw idem",
		"x_import": "false rw idem",
		// The planning reads only read.
		"x_plan_tasks": "nil ro idem", "x_get_chain": "nil ro idem", "x_list_late": "nil ro idem",
	}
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
		got += map[bool]string{true: " ro", false: " rw"}[ReadOnly(&rpc)] + map[bool]string{true: " idem", false: " -"}[idempotent(&rpc)]
		if got != w {
			t.Errorf("%s hints: %s, want %s", rpc.Tool, got, w)
		}
	}
	if len(want) > 0 {
		t.Errorf("not found: %v", want)
	}
	if got := toolTitle("source_get_file"); got != "Source: get file" {
		t.Errorf("title: %q", got)
	}
}

// A descriptor read before the option was known (it is unknown bytes in the method's
// options) gives the same hints.
func TestToolHintsUnknownOption(t *testing.T) {
	files, err := pb.Files()
	if err != nil {
		t.Fatal(err)
	}
	d, err := files.FindDescriptorByName("ahto.task.v1.TaskService")
	if err != nil {
		t.Fatal(err)
	}
	b, err := proto.Marshal(protodesc.ToFileDescriptorProto(d.ParentFile()))
	if err != nil {
		t.Fatal(err)
	}
	var raw descriptorpb.FileDescriptorProto
	if err := (proto.UnmarshalOptions{Resolver: new(protoregistry.Types)}).Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	fd, err := protodesc.NewFile(&raw, files)
	if err != nil {
		t.Fatal(err)
	}
	svc := fd.Services().ByName("TaskService")
	if opts := svc.Methods().ByName("UpdateTask").Options().(*descriptorpb.MethodOptions); len(opts.ProtoReflect().GetUnknown()) == 0 {
		t.Fatal("the option was resolved; the test needs it unknown")
	}
	rpcs, err := transcode.Rpcs("task", []protoreflect.ServiceDescriptor{svc})
	if err != nil {
		t.Fatal(err)
	}
	for _, rpc := range rpcs {
		if rpc.Tool == "task_update_task" {
			if h := mayDestroy(&rpc); h == nil || *h {
				t.Errorf("update_task destructive: %v, want false", h)
			}
			return
		}
	}
	t.Fatal("task_update_task not found")
}

// briefOff is protocol.mcp.brief false: the tools listed in full by default.
func briefOff() *bool {
	off := false
	return &off
}
