package protocol

import (
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/reflect/protoreflect"

	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"github.com/inorbithr/ahto/src/testmcp"
)

// Every TaskService rpc declares what it needs (atlas/rfc/0047), and the need agrees with
// what the rpc does: a read need is a read-only rpc, a write grant is never one, so a
// write cannot pass as a read. Its tool names the need in _meta.
func TestTaskRpcsDeclareANeed(t *testing.T) {
	svc := taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService")
	rpcs, err := transcode.Rpcs("task", []protoreflect.ServiceDescriptor{svc})
	if err != nil {
		t.Fatal(err)
	}
	if len(rpcs) != svc.Methods().Len() {
		t.Fatalf("%d rpcs of %d methods", len(rpcs), svc.Methods().Len())
	}
	g, _ := serve(t, Settings{})
	writes := 0
	for i := range rpcs {
		rpc := &rpcs[i]
		n := Needs(rpc)
		switch n {
		case optionsv1.Need_NEED_UNSPECIFIED:
			t.Errorf("%s declares no (ahto.options.v1.needs)", rpc.Method.FullName())
		case optionsv1.Need_NEED_READ:
			if !ReadOnly(rpc) {
				t.Errorf("%s needs read but is not read-only", rpc.Method.FullName())
			}
		case optionsv1.Need_NEED_TASKS_WRITE:
			writes++
			if ReadOnly(rpc) {
				t.Errorf("%s needs tasks.write but is read-only", rpc.Method.FullName())
			}
		}
		if got := g.tool(rpc).Meta[NeedsMeta]; got != NeedName(n) {
			t.Errorf("%s: _meta %s = %v, want %q", rpc.Tool, NeedsMeta, got, NeedName(n))
		}
	}
	// The 7 RFC 0047 names, and the role's claim, release and note (RFC 0056, 2026-12-18)
	// and forget (RFC 0068); taking a role from a live holder needs admin.
	if writes != 11 {
		t.Errorf("%d rpcs need tasks.write, want 11", writes)
	}
	for v := range optionsv1.Need_name {
		if n := optionsv1.Need(v); n != optionsv1.Need_NEED_UNSPECIFIED && NeedName(n) == "" {
			t.Errorf("%v has no name", n)
		}
	}
}

// sessionHeader is a transport that sends a session secret on every request.
type sessionHeader struct{ secret string }

func (h sessionHeader) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set(SessionHeader, h.secret)
	return http.DefaultTransport.RoundTrip(r)
}

// tools/list leaves out what Identity.Hide says the caller may not call, on every view,
// and only for that caller; a call of a hidden tool by name still reaches Authorize.
func TestMCPHideTools(t *testing.T) {
	var hidden atomic.Int32
	_, url := serveWith(t, Settings{}, Options{Identity: Identity{Hide: func(c *Caller, rpc *transcode.Rpc) bool {
		hidden.Add(1)
		return c != nil && c.HasSession && rpc.Tool == "base_ping"
	}}})
	signedIn := &http.Client{Transport: sessionHeader{strings.Repeat("ab", 32)}}
	for _, view := range []string{"/mcp?tools=full", "/mcp?tools=brief"} {
		anon := toolNames(t, connectTo(t, url+view))
		mine := toolNames(t, testmcp.Session(t, url+view, signedIn))
		if !slices.Contains(anon, "base_ping") || slices.Contains(mine, "base_ping") || len(mine) != len(anon)-1 {
			t.Errorf("%s: without a session %v; with one %v", view, anon, mine)
		}
	}
	if hidden.Load() == 0 {
		t.Fatal("Hide was never asked")
	}
	s := testmcp.Session(t, url+"/mcp?tools=full", signedIn)
	if res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{}}); err != nil || res.IsError {
		t.Errorf("a hidden tool called by name: %v %+v", err, res)
	}
}

// A caller that holds the grant of a tool the view does not list sees it: the core list
// adds the write tools Identity.Holds says the caller may call, briefly, once, and a caller
// without the grant (or without a session) sees the plain core list.
func TestMCPListsHeldTools(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo")}, Identity: Identity{Holds: func(c *Caller, rpc *transcode.Rpc) bool {
		return c != nil && c.HasSession && rpc.Tool == "echo_say"
	}}})
	signedIn := &http.Client{Transport: sessionHeader{strings.Repeat("ab", 32)}}
	for _, view := range []string{"/mcp", "/mcp?tools=core+echo", "/mcp?tools=all"} {
		anon := toolNames(t, connectTo(t, url+view))
		mine := toolNames(t, testmcp.Session(t, url+view, signedIn))
		held := slices.Contains(mine, "echo_say")
		if !held || slices.Contains(anon, "echo_say") != (view != "/mcp") || strings.Count(strings.Join(mine, ","), "echo_say") != 1 {
			t.Errorf("%s: without a session %v; with one %v", view, anon, mine)
		}
	}
	s := testmcp.Session(t, url+"/mcp", signedIn)
	if res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "echo_say", Arguments: map[string]any{"text": "hi"}}); err != nil || res.IsError {
		t.Errorf("a held tool called: %v %+v", err, res)
	}
}
