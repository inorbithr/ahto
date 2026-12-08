package identity

import (
	"strings"
	"testing"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The runs.dispatch grant (atlas/rfc/0047, P3 "Runs", D4): it starts an agent run and reads
// the caller's own runs; the call a peer makes (Dispatch) and everything else stay with
// admin; a function call needs it unless the function is a built-in, which needs read.
func TestRunsDispatchGrant(t *testing.T) {
	f := newFixture(t)
	f.svc.Builtin = func(name string) bool { return name == "builtin" }
	ag := agentv1.File_ahto_agent_v1_agent_proto.Services().ByName("AgentService").Methods()
	fn := functionv1.File_ahto_function_v1_service_proto.Services().ByName("FunctionService").Methods()
	secrets := map[string]string{} // person id to its session secret
	sign := func(id string, roles p2p.RoleSet) *protocol.Caller {
		secrets[id] = f.session(t, f.person(t, id, roles, ""))
		return caller(t, secrets[id])
	}
	reader, runs, only := sign("p1", RoleMember), sign("p2", RoleMember|RoleRunsDispatch), sign("p3", RoleRunsDispatch)
	tasks, admin := sign("p4", RoleMember|RoleTasksWrite), sign("p5", RoleAdmin)
	call := rpcOf(t, "function", fn.ByName("Call"))
	type row struct {
		name   string
		c      *protocol.Caller
		rpc    string
		req    proto.Message
		person string
		code   codes.Code
		text   string
	}
	rows := []row{}
	for _, name := range []string{"Run", "Ask", "ListRuns", "GetRun", "ListRunEvents", "ListAgents"} {
		rows = append(rows,
			row{"read " + name, reader, name, nil, "", codes.PermissionDenied, "needs runs.dispatch; you hold read"},
			row{"tasks " + name, tasks, name, nil, "", codes.PermissionDenied, "needs runs.dispatch; you hold read, tasks.write"},
			row{"runs " + name, runs, name, nil, "p2", codes.OK, ""},
			row{"admin " + name, admin, name, nil, "p5", codes.OK, ""},
		)
	}
	rows = append(rows,
		// A write grant does not imply read: a runs-only credential starts runs and lists no tasks.
		row{"runs only ask", only, "Ask", nil, "p3", codes.OK, ""},
		// Dispatch is the call a peer makes with the node's key: admin, even for a holder.
		row{"runs dispatch", runs, "Dispatch", nil, "", codes.PermissionDenied, "needs network.admin; you hold read, runs.dispatch"},
		row{"admin dispatch", admin, "Dispatch", nil, "p5", codes.OK, ""},
	)
	for _, r := range rows {
		person, err := f.svc.Authorize(r.c, rpcOf(t, "agent", ag.ByName(protoreflect.Name(r.rpc))), r.req)
		if status.Code(err) != r.code || person != r.person || !strings.Contains(status.Convert(err).Message(), r.text) {
			t.Errorf("%s: %q %v; want %q %v %q", r.name, person, err, r.person, r.code, r.text)
		}
	}

	// FunctionService.Call: a wasm function needs runs.dispatch, a built-in needs read.
	for _, r := range []struct {
		name string
		c    *protocol.Caller
		fn   string
		ok   bool
	}{
		{"reader wasm", reader, "wasm", false}, {"reader built-in", reader, "builtin", true},
		{"runs wasm", runs, "wasm", true}, {"runs built-in", runs, "builtin", true},
		{"runs only wasm", only, "wasm", true}, {"runs only built-in", only, "builtin", false}, // no read
		{"tasks wasm", tasks, "wasm", false},
	} {
		_, err := f.svc.Authorize(r.c, call, &functionv1.CallRequest{Name: r.fn})
		if (err == nil) != r.ok {
			t.Errorf("function call, %s: %v, want allowed %v", r.name, err, r.ok)
		}
	}

	// Only a run that starts is journaled as a write: a read of runs is a read (D7).
	var asks, lists int
	for _, e := range journaled(t, f) {
		switch {
		case e.GetAction() == "call.write" && e.GetTarget() == "ahto.agent.v1.AgentService.Ask":
			asks++
		case e.GetAction() == "call.write" && e.GetTarget() == "ahto.agent.v1.AgentService.ListRuns":
			lists++
		}
	}
	if asks != 3 || lists != 0 { // p2, p3 and p5
		t.Errorf("%d call.write of Ask (want 3) and %d of ListRuns (want 0)", asks, lists)
	}

	// Hide and Holds: the tools of AgentService are hidden from a reader, listed for a holder.
	for _, h := range []struct {
		name string
		c    *protocol.Caller
		hide bool
	}{{"reader", reader, true}, {"tasks", tasks, true}, {"runs", runs, false}, {"admin", admin, false}} {
		if got := f.svc.Hide(h.c, rpcOf(t, "agent", ag.ByName("Ask"))); got != h.hide {
			t.Errorf("Hide(%s, Ask) = %v, want %v", h.name, got, h.hide)
		}
	}
	if f.svc.Hide(reader, call) || !f.svc.Holds(runs, rpcOf(t, "agent", ag.ByName("Ask"))) || f.svc.Holds(reader, rpcOf(t, "agent", ag.ByName("Ask"))) {
		t.Error("function_call is hidden from a reader, or agent_ask is not listed for a holder")
	}

	// Standing: a holder of runs.dispatch is a person that is not an admin; a task writer without read is nobody.
	for _, s := range []struct {
		name   string
		id     string
		person string
		admin  bool
		code   codes.Code
	}{{"runs", "p2", "p2", false, codes.OK}, {"runs only", "p3", "p3", false, codes.OK}, {"reader", "p1", "p1", false, codes.OK},
		{"admin", "p5", "p5", true, codes.OK}, {"tasks only", "p6", "", false, codes.PermissionDenied}} {
		if s.id == "p6" {
			sign("p6", RoleTasksWrite)
		}
		person, isAdmin, err := f.svc.Standing(incoming(sessionID(t, secrets[s.id])))
		if person != s.person || isAdmin != s.admin || status.Code(err) != s.code {
			t.Errorf("Standing(%s) = %q %v %v", s.name, person, isAdmin, err)
		}
	}
	// The call a peer makes keeps asking for admin: a holder is not let through Recheck.
	if err := f.svc.Recheck(incoming(sessionID(t, secrets["p2"]))); status.Code(err) != codes.PermissionDenied {
		t.Errorf("Recheck of a runs.dispatch holder: %v", err)
	}
	if err := f.svc.Recheck(incoming(sessionID(t, secrets["p5"]))); err != nil {
		t.Errorf("Recheck of an admin: %v", err)
	}
}
