package protocol

import (
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// An MCP answer leaves out what prune leaves out (empty strings, nulls, empty lists); REST keeps writing
// every field, and a count of 0 still reads and a false is left out.
func TestMCPLeavesOutEmptyFields(t *testing.T) {
	out := &taskv1.AddTaskResponse{Task: &taskv1.Task{Id: "t1", Title: "proj", Version: "v1"}}
	raw, err := mcpJSON(dynamic(t, out))
	if err != nil {
		t.Fatal(err)
	}
	raw = prune(raw)
	for _, f := range []string{`"body"`, `"size"`, `"start_on"`, `"assignee"`, `"repository_id"`, `"pr"`} {
		if strings.Contains(string(raw), f) {
			t.Errorf("MCP answer has %s: %s", f, raw)
		}
	}
	// A 0 stays: a missing key must never stand for a value that was written. A false is
	// the proto default and is left out.
	if !strings.Contains(string(raw), `"hours":0`) || strings.Contains(string(raw), `"deleted"`) {
		t.Errorf("MCP answer lost a zero or kept a false: %s", raw)
	}
	if !strings.Contains(string(raw), `"title":"proj"`) {
		t.Errorf("MCP answer lost the title: %s", raw)
	}
	rest, err := transcode.ToJSON(out)
	if err != nil || !strings.Contains(string(rest), `"body":""`) {
		t.Errorf("REST answer = %s, %v; want the empty body kept", rest, err)
	}
	t.Logf("bare task: MCP %d B, REST %d B", len(raw), len(rest))
	if len(raw) > 150 {
		t.Errorf("a bare task is %d B over MCP: %s", len(raw), raw)
	}
}

// Error details use the field names of the .proto file, like the body.
func TestRefusalDetailsSnakeCase(t *testing.T) {
	st, err := status.New(codes.FailedPrecondition, "dependencies: x").WithDetails(&taskv1.Refusal{Guard: "dependencies", TaskIds: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	p := FromError(st.Err())
	if len(p.Details) != 1 || !strings.Contains(string(p.Details[0]), `"task_ids":["a"]`) || strings.Contains(string(p.Details[0]), "taskIds") {
		t.Fatalf("details = %s", p.Details)
	}
}
