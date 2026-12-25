package identity

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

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
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"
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
		// The form setting of a project needs admin; a text edit does not (atlas/rfc/0067).
		{"tasks set form", tasks, taskRpc(t, "UpdateTask"), "", codes.PermissionDenied, "needs network.admin", dyn(t, &taskv1.UpdateTaskRequest{UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"form"}}})},
		{"tasks edit body", tasks, taskRpc(t, "UpdateTask"), "p2", codes.OK, "", dyn(t, &taskv1.UpdateTaskRequest{UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"body"}}})},
		// The lessons of a role are private: a read that asks for them needs admin (atlas/rfc/0068).
		{"tasks export", tasks, taskRpc(t, "Export"), "p2", codes.OK, "", dyn(t, &taskv1.ExportRequest{})},
		{"tasks export private", tasks, taskRpc(t, "Export"), "", codes.PermissionDenied, "needs network.admin", dyn(t, &taskv1.ExportRequest{IncludePrivate: true})},
		{"tasks role private", tasks, taskRpc(t, "GetRole"), "", codes.PermissionDenied, "needs network.admin", dyn(t, &taskv1.GetRoleRequest{IncludePrivate: true})},
		{"tasks history private", tasks, taskRpc(t, "ListHistory"), "", codes.PermissionDenied, "needs network.admin", dyn(t, &taskv1.ListHistoryRequest{IncludePrivate: true})},
		{"tasks watch private", tasks, taskRpc(t, "WatchTasks"), "", codes.PermissionDenied, "needs network.admin", dyn(t, &taskv1.WatchTasksRequest{IncludePrivate: true})},
		{"admin export private", admin, taskRpc(t, "Export"), "p4", codes.OK, "", dyn(t, &taskv1.ExportRequest{IncludePrivate: true})},
		{"admin set form", admin, taskRpc(t, "UpdateTask"), "p4", codes.OK, "", dyn(t, &taskv1.UpdateTaskRequest{UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"form"}}})},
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
	// A visitor reads the task tree, and never what is private to a role (atlas/rfc/0068).
	for name, r := range map[string]struct{ plain, private proto.Message }{
		"Export":      {&taskv1.ExportRequest{}, &taskv1.ExportRequest{IncludePrivate: true}},
		"GetRole":     {&taskv1.GetRoleRequest{}, &taskv1.GetRoleRequest{IncludePrivate: true}},
		"ListHistory": {&taskv1.ListHistoryRequest{}, &taskv1.ListHistoryRequest{IncludePrivate: true}},
		"WatchTasks":  {&taskv1.WatchTasksRequest{}, &taskv1.WatchTasksRequest{IncludePrivate: true}},
	} {
		if _, err := f.svc.Authorize(anon, taskRpc(t, name), dyn(t, r.plain)); err != nil {
			t.Errorf("public %s: %v", name, err)
		}
		if _, err := f.svc.Authorize(anon, taskRpc(t, name), dyn(t, r.private)); status.Code(err) != codes.Unauthenticated {
			t.Errorf("public %s, private: %v", name, err)
		}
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
		{PrincipalId: "p2", Grants: []string{"admin"}},
		{PrincipalId: "p2", Grants: []string{"tasks.write"}, Ttl: durationpb.New(-time.Hour)},
		{PrincipalId: "p2", Grants: []string{"tasks.write"}, Ttl: durationpb.New(grantMax + time.Hour)},
		{PrincipalId: "p2", Grants: []string{"network.admin"}, Ttl: durationpb.New(time.Hour)}, // admin does not expire
	} {
		_, err := f.client.GrantRole(as, bad)
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%v: %v", bad, err)
		}
	}
	_, err = f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Grants: []string{"nope"}})
	if msg := status.Convert(err).Message(); !strings.Contains(msg, "network.admin, read, network.read, phone.link, tasks.write, source.write, runs.dispatch") {
		t.Errorf("unknown grant: %q", msg)
	}
}

func TestParseAgentGrants(t *testing.T) {
	for in, want := range map[string]struct {
		key    string
		grants string
	}{
		"member": {"member", "read"}, "read": {"member", "read"}, "tasks": {"tasks", "read,tasks.write"},
		"tasks.write,read": {"tasks", "read,tasks.write"}, "network": {"network", "read,network.read"},
		"network.read,read": {"network", "read,network.read"}, "phone": {"phone", "read,phone.link"},
		"phone.link,read": {"phone", "read,phone.link"}, " read , tasks.write ": {"tasks", "read,tasks.write"},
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
		{"p4", RoleAdmin, "", []string{"network.admin", "read", "network.read", "phone.link", "tasks.write", "source.write", "runs.dispatch"}},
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

// A bit an invite gave is taken back like a grant's (atlas/rfc/0047, P2, issue 1190): by the
// join's id, or by naming the person and the grant, which takes it from every entry that
// gives it and keeps what else that entry gave. The first ungrant of a join fences the log to
// reader 6.
func TestRevokeRoleOfAJoin(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	join := func() (person string, key []byte, joinID string) {
		inv, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, Grants: []string{"tasks.write"}})
		if err != nil {
			t.Fatal(err)
		}
		dev := newDevice(t)
		resp, _, err := f.accept(ctx(origin, ""), inv.GetToken(), dev, possession)
		if err != nil {
			t.Fatal(err)
		}
		key, _ = p2p.KeyV2(dev)
		person = resp.GetPerson().GetId()
		for _, g := range resp.GetPerson().GetGrants() {
			joinID = g.GetId()
		}
		return
	}
	held := func(key []byte) p2p.RoleSet { g, _ := f.log.Snapshot().Credential(key); return g.Roles }
	kinds := func(n int) (out []uint8) {
		all := f.log.Since(uint64(len(f.log.Since(0)) - n))
		for _, raw := range all {
			e, _ := p2p.ParseV2(raw)
			out = append(out, e.Kind)
		}
		return
	}

	// By name: the join's tasks.write goes, read stays (granted again), the person stays.
	bob, bobKey, joinID := join()
	if held(bobKey) != RoleMember|RoleTasksWrite || joinID == "" {
		t.Fatalf("after the join: %b %q", held(bobKey), joinID)
	}
	if got := f.log.Snapshot().Rotation().MinReader; got >= p2p.UngrantJoinReader {
		t.Fatalf("the log needs reader %d before any ungrant of a join", got)
	}
	resp, err := f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{PrincipalId: bob, Grants: []string{"tasks.write"}})
	if err != nil || !slices.Equal(resp.GetGrantIds(), []string{joinID}) {
		t.Fatalf("revoke by name: %v %v", resp, err)
	}
	if got := held(bobKey); got != RoleMember {
		t.Fatalf("bob holds %b after, want read only", got)
	}
	if g, _ := f.log.Snapshot().Credential(bobKey); !g.Live {
		t.Error("the person was revoked, not only the bit")
	}
	if got := kinds(3); !slices.Equal(got, []uint8{p2p.KindMinReader, p2p.KindGrant, p2p.KindUngrant}) {
		t.Errorf("entries written: %v, want the reader fence, the roles kept, the ungrant", got)
	}
	if got := f.log.Snapshot().Rotation().MinReader; got != p2p.UngrantJoinReader {
		t.Errorf("min reader %d, want %d", got, p2p.UngrantJoinReader)
	}
	// Nothing left to take: NotFound. And no second fence for a later ungrant.
	if _, err := f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{PrincipalId: bob, Grants: []string{"tasks.write"}}); status.Code(err) != codes.NotFound {
		t.Errorf("a grant the person no longer holds: %v", err)
	}

	// Two sources of one bit: a grant and the join. Revoking the bit takes both.
	carl, carlKey, _ := join()
	if _, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: carl, Grants: []string{"tasks.write"}}); err != nil {
		t.Fatal(err)
	}
	if resp, err := f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{PrincipalId: carl, Grants: []string{"tasks.write"}}); err != nil || len(resp.GetGrantIds()) != 2 {
		t.Fatalf("revoke a bit from two sources: %v %v", resp, err)
	}
	if got := held(carlKey); got != RoleMember {
		t.Errorf("carl holds %b, a bit survived in a source", got)
	}

	// By the join's id.
	dan, danKey, danJoin := join()
	if _, err := f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{GrantId: danJoin}); err != nil {
		t.Fatal(err)
	}
	if got := held(danKey); got != 0 {
		t.Errorf("%s holds %b after its join was taken back", dan, got)
	}

	// The last admin keeps admin, and a refused ungrant loses nothing.
	if _, err := f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{PrincipalId: "p1", Grants: []string{"network.admin"}}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("the last admin's admin: %v", err)
	}
	if got, _ := f.log.Snapshot().Credential(mustKey(t, admin)); got.Roles&RoleAdmin == 0 {
		t.Error("the last admin lost admin")
	}

	for name, req := range map[string]*identityv1.RevokeRoleRequest{
		"neither":       {},
		"both":          {GrantId: danJoin, PrincipalId: bob, Grants: []string{"read"}},
		"no grants":     {PrincipalId: bob},
		"no person":     {Grants: []string{"read"}},
		"unknown grant": {PrincipalId: bob, Grants: []string{"nope"}},
		"not a hash":    {GrantId: "zz"},
	} {
		if _, err := f.client.RevokeRole(as, req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{PrincipalId: "nobody", Grants: []string{"read"}}); status.Code(err) != codes.NotFound {
		t.Errorf("an unknown person: %v", err)
	}
}

func mustKey(t *testing.T, dev crypto.Signer) []byte {
	t.Helper()
	k, err := p2p.KeyV2(dev)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// A grant may be given for a time (atlas/rfc/0047, D9): the first one fences the log to reader 7,
// the entry carries the end, the person listing shows it, and what the log's snapshot gives a
// call at that time is p2p's TestGrantExpiry.
func TestGrantWithATtl(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	agent := f.person(t, "p2", RoleMember, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	key, _ := p2p.KeyV2(agent)
	if got := f.log.Snapshot().Rotation().MinReader; got >= p2p.ExpiryReader {
		t.Fatalf("the log needs reader %d before any expiring grant", got)
	}
	g, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Grants: []string{"tasks.write"}, Ttl: durationpb.New(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	want := f.clock.Add(time.Hour)
	if !g.GetGrant().GetExpiresAt().AsTime().Equal(want.Truncate(time.Second)) {
		t.Errorf("the grant ends %v, want %v", g.GetGrant().GetExpiresAt().AsTime(), want)
	}
	e := f.lastEntry(t)
	if e.Kind != p2p.KindGrant || e.Expires != uint64(want.Unix()) {
		t.Errorf("the entry is %v ending %d, want a grant ending %d", e.Kind, e.Expires, want.Unix())
	}
	if got := f.log.Snapshot().Rotation().MinReader; got != p2p.ExpiryReader {
		t.Errorf("min reader %d, want %d", got, p2p.ExpiryReader)
	}
	if got, _ := f.log.Snapshot().Credential(key); got.Roles != RoleMember|RoleTasksWrite {
		t.Errorf("p2 holds %b while the grant runs", got.Roles)
	}
	persons, err := f.client.ListPersons(as, &identityv1.ListPersonsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var shown bool
	for _, p := range persons.GetPersons() {
		for _, gr := range p.GetGrants() {
			if p.GetId() == "p2" && gr.GetId() == g.GetGrant().GetId() && gr.GetExpiresAt() != nil {
				shown = true
			}
		}
	}
	if !shown {
		t.Error("ListPersons does not show when the grant ends")
	}
	// A second one does not write the fence again; the entry before it is the first grant.
	n := len(f.log.Since(0))
	if _, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Grants: []string{"tasks.write"}, Ttl: durationpb.New(time.Hour)}); err != nil || len(f.log.Since(0)) != n+1 {
		t.Errorf("a second expiring grant wrote %d entries (%v), want 1", len(f.log.Since(0))-n, err)
	}
}

// A tasks.write grant on a repository glob holds for the tasks of the repositories it matches,
// read from the task itself, and for no other (atlas/rfc/0047, D3 option B). A task with no
// repository, an unknown one and a write that names none need a network-wide grant.
func TestTasksWriteScopedToARepository(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	repoOf := map[string]string{"t1": "1", "t2": "2", "t3": "3", "t4": ""} // github.com/acme/x, acme/api, other/secret, none
	f.svc.TaskRepo = func(id string) (string, bool) { r, ok := repoOf[id]; return r, ok }
	scoped := caller(t, f.session(t, f.person(t, "p1", RoleTasksWrite, "github.com/acme/*")))
	whole := caller(t, f.session(t, f.person(t, "p2", RoleTasksWrite, "")))
	reader := caller(t, f.session(t, f.person(t, "p3", RoleMember, "")))
	type row struct {
		name string
		rpc  string
		req  proto.Message
		ok   bool
	}
	for _, r := range []row{
		{"set state in scope", "SetState", &taskv1.SetStateRequest{Id: "t1"}, true},
		{"set state in another scoped repository", "SetState", &taskv1.SetStateRequest{Id: "t2"}, true},
		{"set state out of scope", "SetState", &taskv1.SetStateRequest{Id: "t3"}, false},
		{"set state of a task with no repository", "SetState", &taskv1.SetStateRequest{Id: "t4"}, false},
		{"set state of an unknown task", "SetState", &taskv1.SetStateRequest{Id: "nope"}, false},
		{"comment in scope", "AddComment", &taskv1.AddCommentRequest{TaskId: "t1"}, true},
		{"comment out of scope", "AddComment", &taskv1.AddCommentRequest{TaskId: "t3"}, false},
		{"move in scope", "MoveTask", &taskv1.MoveTaskRequest{Id: "t1", ParentId: "t2"}, true},
		{"move under a task out of scope", "MoveTask", &taskv1.MoveTaskRequest{Id: "t1", ParentId: "t3"}, false},
		{"move to the root", "MoveTask", &taskv1.MoveTaskRequest{Id: "t1"}, true},
		{"link inside", "AddLink", &taskv1.AddLinkRequest{FromId: "t1", ToId: "t2"}, true},
		{"link to outside", "AddLink", &taskv1.AddLinkRequest{FromId: "t1", ToId: "t3"}, false},
		{"unlink from outside", "RemoveLink", &taskv1.RemoveLinkRequest{FromId: "t3", ToId: "t1"}, false},
		{"add in scope", "AddTask", &taskv1.AddTaskRequest{RepositoryId: "2"}, true},
		{"add out of scope", "AddTask", &taskv1.AddTaskRequest{RepositoryId: "3"}, false},
		{"add with no repository", "AddTask", &taskv1.AddTaskRequest{}, false},
		{"add in scope under a parent out of scope", "AddTask", &taskv1.AddTaskRequest{RepositoryId: "1", ParentId: "t3"}, false},
		{"update in scope", "UpdateTask", &taskv1.UpdateTaskRequest{Id: "t1"}, true},
		{"update moving a task out of scope", "UpdateTask", &taskv1.UpdateTaskRequest{Id: "t1", Task: &taskv1.Task{RepositoryId: "3"}}, false},
		{"update moving a task in", "UpdateTask", &taskv1.UpdateTaskRequest{Id: "t3", Task: &taskv1.Task{RepositoryId: "1"}}, false},
		{"add linked to an issue in scope", "AddTask", &taskv1.AddTaskRequest{RepositoryId: "1", Issue: &taskv1.IssueRef{Repo: "github.com/acme/api", Number: 3}}, true},
		{"add linked to an issue out of scope", "AddTask", &taskv1.AddTaskRequest{RepositoryId: "1", Issue: &taskv1.IssueRef{Repo: "github.com/other/secret", Number: 3}}, false},
		{"add linked to an issue that does not resolve", "AddTask", &taskv1.AddTaskRequest{RepositoryId: "1", Issue: &taskv1.IssueRef{Repo: "github.com/nobody/nothing", Number: 3}}, false},
		{"update linking an issue in scope", "UpdateTask", &taskv1.UpdateTaskRequest{Id: "t1", Task: &taskv1.Task{Issue: &taskv1.IssueRef{Repo: "github.com/acme/x", Number: 3}}}, true},
		{"update linking an issue out of scope", "UpdateTask", &taskv1.UpdateTaskRequest{Id: "t1", Task: &taskv1.Task{Issue: &taskv1.IssueRef{Repo: "github.com/other/secret", Number: 3}}}, false},
		{"a scoped holder removes", "RemoveTask", &taskv1.RemoveTaskRequest{Id: "t1"}, false},
	} {
		_, err := f.svc.Authorize(scoped, taskRpc(t, r.rpc), dyn(t, r.req))
		if (err == nil) != r.ok {
			t.Errorf("scoped, %s: %v, want allowed %v", r.name, err, r.ok)
		}
		// The network-wide holder passes everything the scoped one does and what it may not;
		// a reader passes none of them.
		if _, err := f.svc.Authorize(whole, taskRpc(t, r.rpc), dyn(t, r.req)); (err == nil) != (r.rpc != "RemoveTask") {
			t.Errorf("network-wide, %s: %v", r.name, err)
		}
		if _, err := f.svc.Authorize(reader, taskRpc(t, r.rpc), dyn(t, r.req)); err == nil {
			t.Errorf("reader, %s: allowed", r.name)
		}
	}
	// Without the task lookup no scoped task grant holds.
	f.svc.TaskRepo = nil
	if _, err := f.svc.Authorize(scoped, taskRpc(t, "SetState"), dyn(t, &taskv1.SetStateRequest{Id: "t1"})); status.Code(err) != codes.PermissionDenied {
		t.Errorf("no task lookup: %v", err)
	}
	// The grant is accepted with a resource, and the tool is listed for its holder.
	f.writes()
	admin := f.person(t, "p9", RoleAdmin, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	if _, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p1", Grants: []string{"tasks.write"}, Resource: "github.com/acme/*"}); err != nil {
		t.Errorf("a scoped tasks.write grant: %v", err)
	}
	if f.svc.Hide(scoped, taskRpc(t, "SetState")) || !f.svc.Holds(scoped, taskRpc(t, "SetState")) {
		t.Error("task_set_state is hidden from, or not listed for, a scoped holder")
	}
}

// A partial revoke of a timed grant keeps what stays for as long as the grant had left, and a
// grant that already ended brings nothing back (review of #1249).
func TestRevokeRoleKeepsTheExpiry(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	f.person(t, "p2", RoleMember, "")
	if _, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Grants: []string{"tasks.write", "runs.dispatch"}, Ttl: durationpb.New(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	end := uint64(f.clock.Add(time.Hour).Unix())
	if _, err := f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{PrincipalId: "p2", Grants: []string{"tasks.write"}}); err != nil {
		t.Fatal(err)
	}
	var kept p2p.EntryV2
	for _, raw := range f.log.Since(0) {
		if e, _ := p2p.ParseV2(raw); e.Kind == p2p.KindGrant && e.Arg == uint64(RoleRunsDispatch) {
			kept = e
		}
	}
	if kept.Expires != end {
		t.Errorf("the roles kept end at %d, want %d (the grant's own end)", kept.Expires, end)
	}

	// After the end: the grant gives nothing, so a revoke of one of its bits writes nothing.
	f.person(t, "p3", RoleMember, "")
	if _, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p3", Grants: []string{"tasks.write", "runs.dispatch"}, Ttl: durationpb.New(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(2 * time.Hour)
	n := len(f.log.Since(0))
	if _, err := f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{PrincipalId: "p3", Grants: []string{"tasks.write"}}); status.Code(err) != codes.NotFound {
		t.Errorf("revoke from an ended grant: %v, want NotFound", err)
	}
	if got := len(f.log.Since(0)); got != n {
		t.Errorf("an ended grant was written again: %d new entries", got-n)
	}
}

// A call is refused once the grant it relied on ended, and served while it runs: Authorize
// reads the log's snapshot at the time of the call.
func TestAuthorizeRefusedAfterGrantExpires(t *testing.T) {
	// The log's own clock is the real one, so the network is founded three hours ago.
	f := newFixtureAt(t, time.Now().Add(-3*time.Hour).Truncate(time.Second))
	f.writes()
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.ExpiryReader, Time: uint64(f.clock.Unix())})
	now := uint64(time.Now().Unix())
	// person adds p with a credential and a tasks.write grant ending at exp, all entered at
	// time at (0 is now).
	person := func(id string, at, exp uint64) crypto.Signer {
		_, dev, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		key, _ := p2p.KeyV2(dev)
		f.add(t, f.admin, p2p.Draft{Kind: p2p.KindPerson, Time: at, F: [][]byte{[]byte(id), []byte(id)}})
		f.add(t, f.admin, p2p.Draft{Kind: p2p.KindCredential, Time: at, F: [][]byte{[]byte(id), key, nil, nil}})
		f.add(t, f.admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(RoleMember | RoleTasksWrite), Time: at, Expires: exp, F: [][]byte{[]byte(id), nil}})
		return dev
	}
	over := caller(t, f.session(t, person("p2", uint64(f.clock.Unix())+1, now-3600)))
	live := caller(t, f.session(t, person("p1", 0, now+3600)))
	rpc, req := taskRpc(t, "SetState"), dyn(t, &taskv1.SetStateRequest{Id: "t1"})
	if _, err := f.svc.Authorize(live, rpc, req); err != nil {
		t.Errorf("a grant that runs: %v", err)
	}
	if _, err := f.svc.Authorize(over, rpc, req); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a grant that ended: %v, want PermissionDenied", err)
	}
}

// AddTask's repository_id is served as the id of the repository that was checked, so a later
// alias change cannot move the task's scope.
func TestScopedAddTaskPinsRepositoryID(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	f.svc.TaskRepo = func(string) (string, bool) { return "", false }
	scoped := caller(t, f.session(t, f.person(t, "p1", RoleTasksWrite, "github.com/acme/*")))
	req := dyn(t, &taskv1.AddTaskRequest{RepositoryId: "github.com/acme/api"})
	if _, err := f.svc.Authorize(scoped, taskRpc(t, "AddTask"), req); err != nil {
		t.Fatal(err)
	}
	if got := field(req, "repository_id"); got != "2" {
		t.Errorf("repository_id is %q after the check, want the resolved id 2", got)
	}
}

// A scoped caller cannot clear a task's repository with UpdateTask, and a repository it moves
// the task to is pinned to the resolved id like AddTask's; a network-wide writer may clear
// (issue #1326, atlas/adr/0066).
func TestScopedUpdateTaskRepositoryID(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	f.svc.TaskRepo = func(string) (string, bool) { return "1", true }
	scoped := caller(t, f.session(t, f.person(t, "p1", RoleTasksWrite, "github.com/acme/*")))
	whole := caller(t, f.session(t, f.person(t, "p2", RoleTasksWrite, "")))
	mask := &fieldmaskpb.FieldMask{Paths: []string{"repository_id"}}
	clear := func() proto.Message {
		return dyn(t, &taskv1.UpdateTaskRequest{Id: "t1", Task: &taskv1.Task{}, UpdateMask: mask})
	}
	if _, err := f.svc.Authorize(scoped, taskRpc(t, "UpdateTask"), clear()); status.Code(err) != codes.PermissionDenied {
		t.Errorf("scoped clear: %v, want PermissionDenied", err)
	}
	if _, err := f.svc.Authorize(whole, taskRpc(t, "UpdateTask"), clear()); err != nil {
		t.Errorf("network-wide clear: %v, want allowed", err)
	}
	req := dyn(t, &taskv1.UpdateTaskRequest{Id: "t1", Task: &taskv1.Task{RepositoryId: "github.com/acme/api"}, UpdateMask: mask})
	if _, err := f.svc.Authorize(scoped, taskRpc(t, "UpdateTask"), req); err != nil {
		t.Fatal(err)
	}
	if got := field(req, "task", "repository_id"); got != "2" {
		t.Errorf("task.repository_id is %q after the check, want the resolved id 2", got)
	}
}

// fieldAt walks a proto path and fails closed on anything that is not a singular field behind
// set singular messages (issue #1343).
func TestFieldAt(t *testing.T) {
	req := &taskv1.UpdateTaskRequest{
		Id:   "t1",
		Task: &taskv1.Task{RepositoryId: "r1", Labels: []string{"a"}, Issue: &taskv1.IssueRef{Repo: "acme/api"}},
	}
	for _, tc := range []struct {
		name string
		req  proto.Message
		path []protoreflect.Name
		want string // "" with ok false is a nil descriptor
		ok   bool
	}{
		{"top level", req, []protoreflect.Name{"id"}, "t1", true},
		{"one deep", req, []protoreflect.Name{"task", "repository_id"}, "r1", true},
		{"two deep", req, []protoreflect.Name{"task", "issue", "repo"}, "acme/api", true},
		{"nil request", nil, []protoreflect.Name{"id"}, "", false},
		{"empty path", req, nil, "", false},
		{"missing field", req, []protoreflect.Name{"nope"}, "", false},
		{"missing nested field", req, []protoreflect.Name{"task", "nope"}, "", false},
		{"message not set", &taskv1.UpdateTaskRequest{}, []protoreflect.Name{"task", "repository_id"}, "", false},
		{"inner message not set", &taskv1.UpdateTaskRequest{Task: &taskv1.Task{}}, []protoreflect.Name{"task", "issue", "repo"}, "", false},
		{"step through a string", req, []protoreflect.Name{"id", "x"}, "", false},
		{"list field", req, []protoreflect.Name{"task", "labels"}, "", false},
		{"step through a list", &taskv1.ListTasksResponse{Tasks: []*taskv1.Task{{Id: "x"}}}, []protoreflect.Name{"tasks", "id"}, "", false},
		{"map field", &structpb.Struct{Fields: map[string]*structpb.Value{"a": structpb.NewStringValue("b")}}, []protoreflect.Name{"fields"}, "", false},
		{"step through a map", &structpb.Struct{Fields: map[string]*structpb.Value{"a": structpb.NewStringValue("b")}}, []protoreflect.Name{"fields", "a"}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, fd := fieldAt(tc.req, tc.path...)
			if (fd != nil) != tc.ok {
				t.Fatalf("descriptor %v, want ok=%v", fd, tc.ok)
			}
			if tc.ok && v.String() != tc.want {
				t.Errorf("value %q, want %q", v.String(), tc.want)
			}
			if got := field(tc.req, tc.path...); got != tc.want {
				t.Errorf("field = %q, want %q", got, tc.want)
			}
		})
	}
	if nestedMsg(req, "task") == nil || nestedMsg(req, "id") != nil || nestedMsg(&taskv1.UpdateTaskRequest{}, "task") != nil {
		t.Error("nestedMsg must give the set message and nil for a string or an unset message")
	}
}
