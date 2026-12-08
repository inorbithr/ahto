package identity

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// taskRpc is a TaskService rpc as the gateway would serve it: a read with its GET route,
// a write with POST.
func taskRpc(t *testing.T, name string) *transcode.Rpc {
	t.Helper()
	md := taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService").Methods().ByName(protoreflect.Name(name))
	if md == nil {
		t.Fatalf("no TaskService.%s", name)
	}
	verb := http.MethodPost
	switch name {
	case "ListTasks", "GetTask", "GetTree", "ListHistory", "ListNext", "PlanTasks", "GetChain", "ListLate", "WatchTasks", "Export":
		verb = http.MethodGet
	}
	return &transcode.Rpc{Backend: "task", Method: md, Bindings: []transcode.Binding{{Verb: verb}}}
}

// The tasks.write grant (atlas/rfc/0047): it lets a credential write tasks and nothing
// else; read is its own grant; a refusal names what was needed and what is held; an
// allowed task write is journaled; the MCP tool list hides what the caller may not call.
func TestTasksWriteGrant(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	reader := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	tasks := caller(t, f.session(t, f.person(t, "p2", RoleMember|RoleTasksWrite, "")))
	only := caller(t, f.session(t, f.person(t, "p3", RoleTasksWrite, "")))
	admin := caller(t, f.session(t, f.person(t, "p4", RoleAdmin, "")))
	anon := &protocol.Caller{Loopback: true}
	admit := func() *transcode.Rpc {
		return &transcode.Rpc{Backend: "identity", Method: identityv1.File_ahto_identity_v1_identity_proto.Services().ByName("IdentityService").Methods().ByName("AdmitWorkload"), Bindings: []transcode.Binding{{Verb: http.MethodPost}}}
	}
	addRepo := &transcode.Rpc{Backend: "source", Method: sourcev1.File_ahto_source_v1_source_proto.Services().ByName("SourceService").Methods().ByName("AddRepository"), Bindings: []transcode.Binding{{Verb: http.MethodPost}}}

	type row struct {
		name   string
		c      *protocol.Caller
		rpc    *transcode.Rpc
		person string
		code   codes.Code
		text   string // in the refusal
		req    proto.Message
	}
	for _, r := range []row{
		{"read add", reader, taskRpc(t, "AddTask"), "", codes.PermissionDenied, "needs tasks.write; you hold read", nil},
		{"read set state", reader, taskRpc(t, "SetState"), "", codes.PermissionDenied, "needs tasks.write", nil},
		{"read list", reader, taskRpc(t, "ListTasks"), "p1", codes.OK, "", nil},
		{"tasks add", tasks, taskRpc(t, "AddTask"), "p2", codes.OK, "", nil},
		{"tasks set state", tasks, taskRpc(t, "SetState"), "p2", codes.OK, "", nil},
		{"tasks comment", tasks, taskRpc(t, "AddComment"), "p2", codes.OK, "", nil},
		{"tasks move", tasks, taskRpc(t, "MoveTask"), "p2", codes.OK, "", nil},
		{"tasks list", tasks, taskRpc(t, "ListTasks"), "p2", codes.OK, "", nil},
		{"tasks plan", tasks, taskRpc(t, "PlanTasks"), "p2", codes.OK, "", nil},
		// RemoveTask removes a subtree and Import can forge actor names: admin (D4).
		{"tasks remove", tasks, taskRpc(t, "RemoveTask"), "", codes.PermissionDenied, "needs network.admin; you hold read, tasks.write", nil},
		{"tasks import", tasks, taskRpc(t, "Import"), "", codes.PermissionDenied, "needs network.admin", nil},
		// Nothing outside the tasks.
		{"tasks admit", tasks, admit(), "", codes.PermissionDenied, "", nil},
		{"tasks add repository", tasks, addRepo, "", codes.PermissionDenied, "", nil},
		// A write grant does not imply read (D1).
		{"write only add", only, taskRpc(t, "AddTask"), "p3", codes.OK, "", nil},
		{"write only list", only, taskRpc(t, "ListTasks"), "", codes.PermissionDenied, "needs read; you hold tasks.write", nil},
		// Filing a forge issue with the node's credentials needs admin; CreateTaskIssue too.
		{"tasks add filing an issue", tasks, taskRpc(t, "AddTask"), "", codes.PermissionDenied, "needs network.admin", dyn(t, &taskv1.AddTaskRequest{IssueCreate: true})},
		{"tasks create issue", tasks, taskRpc(t, "CreateTaskIssue"), "", codes.PermissionDenied, "needs network.admin", nil},
		{"admin add filing an issue", admin, taskRpc(t, "AddTask"), "p4", codes.OK, "", dyn(t, &taskv1.AddTaskRequest{IssueCreate: true})},
		{"admin add", admin, taskRpc(t, "AddTask"), "p4", codes.OK, "", nil},
		{"admin remove", admin, taskRpc(t, "RemoveTask"), "p4", codes.OK, "", nil},
		{"anon add", anon, taskRpc(t, "AddTask"), "", codes.Unauthenticated, "", nil},
	} {
		person, err := f.svc.Authorize(r.c, r.rpc, r.req)
		if status.Code(err) != r.code || person != r.person || !strings.Contains(status.Convert(err).Message(), r.text) {
			t.Errorf("%s: %q %v; want %q %v %q", r.name, person, err, r.person, r.code, r.text)
		}
	}

	// Public mode opens reads, never a task write.
	f.svc.Public = true
	if _, err := f.svc.Authorize(anon, taskRpc(t, "AddTask"), nil); status.Code(err) != codes.Unauthenticated {
		t.Errorf("public add: %v", err)
	}
	f.svc.Public = false

	// The journal has who wrote, by which credential, which rpc; and the refusal's reason.
	var writes, denied int
	for _, e := range journaled(t, f) {
		switch {
		case e.GetAction() == "call.write" && e.GetTarget() == "ahto.task.v1.TaskService.AddTask":
			writes++
			if e.GetOutcome() != identityv1.AuditEvent_OUTCOME_OK || e.GetActorCredentialId() == "" {
				t.Errorf("call.write: %v", e)
			}
		case e.GetAction() == "call.denied" && e.GetActorPersonId() == "p1" && e.GetTarget() == "ahto.task.v1.TaskService.AddTask":
			denied++
			if !strings.Contains(e.GetReason(), "needs tasks.write; you hold read") {
				t.Errorf("call.denied reason: %q", e.GetReason())
			}
		}
	}
	if writes != 4 || denied != 1 { // p2, p3 and p4 (twice) added; p1 was refused
		t.Errorf("%d call.write and %d call.denied of AddTask, want 4 and 1", writes, denied)
	}

	// tools/list hides what the caller may not call (D6); with no session it hides nothing.
	for _, h := range []struct {
		name string
		c    *protocol.Caller
		rpc  string
		hide bool
	}{
		{"read add", reader, "AddTask", true},
		{"read remove", reader, "RemoveTask", true},
		{"read list", reader, "ListTasks", false},
		{"tasks add", tasks, "AddTask", false},
		{"tasks remove", tasks, "RemoveTask", true},
		{"admin remove", admin, "RemoveTask", false},
		{"anon add", anon, "AddTask", false},
		{"no caller", nil, "AddTask", false},
	} {
		if got := f.svc.Hide(h.c, taskRpc(t, h.rpc)); got != h.hide {
			t.Errorf("hide %s: %v, want %v", h.name, got, h.hide)
		}
	}
	if !f.svc.Hide(reader, admit()) || f.svc.Hide(admin, admit()) {
		t.Error("an admin-only rpc is hidden from a reader and not from an admin")
	}

	// tools/list adds a write tool for the caller that holds its grant (task_add_task for
	// tasks.write): not for a reader, an admin without the bit, nor without a session, and
	// not a read tool, which the list shows by its view.
	for _, h := range []struct {
		name string
		c    *protocol.Caller
		rpc  string
		adds bool
	}{
		{"read add", reader, "AddTask", false},
		{"tasks add", tasks, "AddTask", true},
		{"tasks remove", tasks, "RemoveTask", false},
		{"tasks list", tasks, "ListTasks", false},
		{"anon add", anon, "AddTask", false},
		{"no caller", nil, "AddTask", false},
	} {
		if got := f.svc.Holds(h.c, taskRpc(t, h.rpc)); got != h.adds {
			t.Errorf("holds %s: %v, want %v", h.name, got, h.adds)
		}
	}
}

// GrantRole and CreateInvite take grants by name; the log keeps their bits in the grant
// entry, the API shows them, and the Snapshot authorizes with them. A name the node does
// not serve is refused and the refusal lists the names.
func TestGrantByName(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	agent := f.person(t, "p2", RoleMember, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	key, _ := p2p.KeyV2(agent)

	g, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Grants: []string{"tasks.write"}})
	if err != nil {
		t.Fatal(err)
	}
	if e := f.lastEntry(t); e.Kind != p2p.KindGrant || p2p.RoleSet(e.Arg) != RoleTasksWrite {
		t.Fatalf("the grant entry is %v with bits %b", e.Kind, e.Arg)
	}
	if gr := g.GetGrant(); !slices.Equal(gr.GetGrants(), []string{"tasks.write"}) || gr.GetRole() != identityv1.Role_ROLE_UNSPECIFIED {
		t.Fatalf("grant %v", gr) // write grants alone are no role (rolePB)
	}
	if got, _ := f.log.Snapshot().Credential(key); got.Roles != RoleMember|RoleTasksWrite {
		t.Fatalf("p2 holds %b", got.Roles)
	}
	persons, err := f.client.ListPersons(as, &identityv1.ListPersonsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var shown []string
	for _, p := range persons.GetPersons() {
		if p.GetId() == "p2" {
			for _, gr := range p.GetGrants() {
				shown = append(shown, gr.GetGrants()...)
			}
		}
	}
	if !slices.Contains(shown, "tasks.write") || !slices.Contains(shown, "read") {
		t.Errorf("p2's grants listed: %v", shown)
	}

	// Revoking the grant takes tasks.write back and leaves read.
	if _, err := f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{GrantId: g.GetGrant().GetId()}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.log.Snapshot().Credential(key); got.Roles != RoleMember {
		t.Fatalf("p2 holds %b after the revoke", got.Roles)
	}

	// A role and grants together are their union; an invite carries them to the joiner.
	inv, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, Grants: []string{"tasks.write"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := inv.GetInvite().GetGrants(); !slices.Equal(got, []string{"read", "tasks.write"}) {
		t.Errorf("invite grants %v", got)
	}
	if e := f.lastEntry(t); e.Kind != p2p.KindInvite || p2p.RoleSet(e.Arg) != RoleMember|RoleTasksWrite {
		t.Errorf("the invite entry is %v with bits %b", e.Kind, e.Arg)
	}

	for _, bad := range []*identityv1.GrantRoleRequest{
		{PrincipalId: "p2", Grants: []string{"runs.dispatch"}, Resource: "github.com/acme/*"}, // network-wide, like tasks.write (D3)
		{PrincipalId: "p2", Grants: []string{"tasks"}},
		{PrincipalId: "p2"},
		{Grants: []string{"read"}},
		{PrincipalId: "p2", Grants: []string{"tasks.write"}, Resource: "github.com/acme/*"}, // network-wide (D3)
	} {
		_, err := f.client.GrantRole(as, bad)
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%v: %v", bad, err)
		}
	}
	_, err = f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Grants: []string{"nope"}})
	if msg := status.Convert(err).Message(); !strings.Contains(msg, "network.admin, read, tasks.write, source.write, runs.dispatch") {
		t.Errorf("unknown grant: %q", msg)
	}
}

func TestParseAgentGrants(t *testing.T) {
	for in, want := range map[string]struct {
		key    string
		grants string
	}{
		"member": {"member", "read"}, "read": {"member", "read"}, "tasks": {"tasks", "read,tasks.write"},
		"tasks.write,read": {"tasks", "read,tasks.write"}, " read , tasks.write ": {"tasks", "read,tasks.write"},
	} {
		g, err := ParseAgentGrants(in)
		if err != nil || g.Key != want.key || strings.Join(g.Grants, ",") != want.grants {
			t.Errorf("%q: %+v %v", in, g, err)
		}
	}
	a, _ := ParseAgentGrants("tasks.write")
	b, _ := ParseAgentGrants("tasks.write,tasks.write")
	if a.Key == "" || a.Key != b.Key || a.Key == "tasks" || a.Spec() != "tasks.write" {
		t.Errorf("a list's key: %+v %+v", a, b)
	}
	for _, bad := range []string{"", "owner", "bogus", "read,bogus", "network.admin", "read,network.admin", ","} {
		if _, err := ParseAgentGrants(bad); err == nil || !strings.Contains(err.Error(), "member, tasks") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if m, _ := ParseAgentGrants("member"); m.Role() != identityv1.Role_ROLE_MEMBER {
		t.Error("member's invite role")
	}
	if g, _ := ParseAgentGrants("tasks.write"); g.Role() != identityv1.Role_ROLE_UNSPECIFIED {
		t.Error("a write-only credential has no role")
	}
}

// GetInfo's grants and the call log's person and grant (atlas/rfc/0047, P5 and P7): what
// the caller holds, by name, and who a decision let through and by which grant.
func TestGrantsOfCallerAndCallNote(t *testing.T) {
	f := newFixture(t)
	for _, r := range []struct {
		id    string
		roles p2p.RoleSet
		glob  string
		want  []string
	}{
		{"p1", RoleMember, "", []string{"read"}},
		{"p2", RoleTasksWrite, "", []string{"tasks.write"}},
		{"p3", RoleMember | RoleTasksWrite, "", []string{"read", "tasks.write"}},
		{"p4", RoleAdmin, "", []string{"network.admin", "read", "tasks.write", "source.write", "runs.dispatch"}},
	} {
		if got := f.svc.Grants(incoming(sessionID(t, f.session(t, f.person(t, r.id, r.roles, r.glob))))); !slices.Equal(got, r.want) {
			t.Errorf("%s holds %v, want %v", r.id, got, r.want)
		}
	}
	if got := f.svc.Grants(incoming("")); got != nil {
		t.Errorf("no session holds %v", got)
	}

	// The note of an allowed call has the person and the grant relied on; a refused one the
	// person and no grant; an admin's write relies on network.admin.
	reader := caller(t, f.session(t, f.person(t, "n1", RoleMember, "")))
	admin := caller(t, f.session(t, f.person(t, "n2", RoleAdmin, "")))
	for _, r := range []struct {
		name          string
		c             *protocol.Caller
		rpc           string
		person, grant string
	}{
		{"read of a reader", reader, "ListTasks", "n1", "read"},
		{"write of a reader", reader, "AddTask", "n1", ""},
		{"write of an admin", admin, "AddTask", "n2", "network.admin"},
	} {
		var n protocol.CallNote
		_, _ = f.svc.Authorize(r.c.WithNote(&n), taskRpc(t, r.rpc), nil)
		if n.Person != r.person || n.Grant != r.grant {
			t.Errorf("%s: noted %+v, want %s and %q", r.name, n, r.person, r.grant)
		}
	}
}

// incoming is the context a service reads its caller's session from when the gateway calls it.
func incoming(session string) context.Context {
	md := metadata.Pairs()
	if session != "" {
		md.Set(protocol.MDSession, session)
	}
	return metadata.NewIncomingContext(context.Background(), md)
}
