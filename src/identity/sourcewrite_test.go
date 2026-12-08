package identity

import (
	"net/http"
	"strings"
	"testing"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/emptypb"
)

// rpcOf is the rpc of a service in the given file, as the gateway would serve it.
func rpcOf(t *testing.T, backend string, md protoreflect.MethodDescriptor) *transcode.Rpc {
	t.Helper()
	if md == nil {
		t.Fatal("no such method")
	}
	return &transcode.Rpc{Backend: backend, Method: md, Bindings: []transcode.Binding{{Verb: http.MethodPost}}}
}

// The source.write grant (atlas/rfc/0047, P3 "What source.write reaches"): adding and syncing
// repositories, sync schedules, adding a function, and the feed and version syncs; never a
// removal, settings, other people's tasks or the network. A scoped grant holds for the
// repositories its glob matches, where the request names one.
func TestSourceWriteGrant(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	src := sourcev1.File_ahto_source_v1_source_proto.Services().ByName("SourceService").Methods()
	fn := functionv1.File_ahto_function_v1_service_proto.Services().ByName("FunctionService").Methods()
	reader := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	source := caller(t, f.session(t, f.person(t, "p2", RoleMember|RoleSourceWrite, "")))
	only := caller(t, f.session(t, f.person(t, "p3", RoleSourceWrite, "")))
	tasks := caller(t, f.session(t, f.person(t, "p4", RoleMember|RoleTasksWrite, "")))
	admin := caller(t, f.session(t, f.person(t, "p5", RoleAdmin, "")))
	scoped := caller(t, f.session(t, f.person(t, "p6", RoleSourceWrite, "github.com/acme/*")))
	rpcs := map[string]*transcode.Rpc{
		"AddRepository":    rpcOf(t, "source", src.ByName("AddRepository")),
		"SyncRepository":   rpcOf(t, "source", src.ByName("SyncRepository")),
		"SetSyncSchedule":  rpcOf(t, "source", src.ByName("SetSyncSchedule")),
		"RemoveRepository": rpcOf(t, "source", src.ByName("RemoveRepository")),
		"ListRepositories": rpcOf(t, "source", src.ByName("ListRepositories")),
		"FunctionAdd":      rpcOf(t, "function", fn.ByName("Add")),
		"FunctionRemove":   rpcOf(t, "function", fn.ByName("Remove")),
	}
	repo := func(r string) proto.Message { return &sourcev1.SyncRepositoryRequest{Repo: r} }
	for _, r := range []struct {
		name   string
		c      *protocol.Caller
		rpc    string
		req    proto.Message
		person string
		code   codes.Code
		text   string
	}{
		{"read add", reader, "AddRepository", nil, "", codes.PermissionDenied, "needs source.write; you hold read"},
		{"read sync", reader, "SyncRepository", repo("acme/x"), "", codes.PermissionDenied, "needs source.write"},
		{"read function add", reader, "FunctionAdd", nil, "", codes.PermissionDenied, "needs source.write"},
		{"read list", reader, "ListRepositories", nil, "p1", codes.OK, ""},
		{"source add", source, "AddRepository", nil, "p2", codes.OK, ""},
		{"source sync", source, "SyncRepository", repo("github.com/acme/x"), "p2", codes.OK, ""},
		{"source schedule", source, "SetSyncSchedule", repo("github.com/acme/x"), "p2", codes.OK, ""},
		{"source function add", source, "FunctionAdd", nil, "p2", codes.OK, ""},
		{"source list", source, "ListRepositories", nil, "p2", codes.OK, ""},
		// Not removals: a repository's rows, a function others run.
		{"source remove", source, "RemoveRepository", nil, "", codes.PermissionDenied, "needs network.admin; you hold read, source.write"},
		{"source function remove", source, "FunctionRemove", nil, "", codes.PermissionDenied, "needs network.admin"},
		// A write grant does not imply read (D1).
		{"source only add", only, "AddRepository", nil, "p3", codes.OK, ""},
		{"source only list", only, "ListRepositories", nil, "", codes.PermissionDenied, "needs read; you hold source.write"},
		// The other write grant does not reach source.
		{"tasks add repository", tasks, "AddRepository", nil, "", codes.PermissionDenied, "needs source.write; you hold read, tasks.write"},
		{"admin add", admin, "AddRepository", nil, "p5", codes.OK, ""},
		{"admin remove", admin, "RemoveRepository", nil, "p5", codes.OK, ""},
		// A grant on a glob holds for the repositories it matches, by the resolved identity key.
		{"scoped sync inside", scoped, "SyncRepository", repo("github.com/acme/x"), "p6", codes.OK, ""},
		{"scoped sync by tail", scoped, "SyncRepository", repo("acme/api"), "p6", codes.OK, ""},
		{"scoped sync outside", scoped, "SyncRepository", repo("github.com/other/secret"), "", codes.PermissionDenied, "needs source.write"},
		// A request with no repo field cannot be matched against a glob: closed.
		{"scoped add", scoped, "AddRepository", nil, "", codes.PermissionDenied, "needs source.write"},
	} {
		person, err := f.svc.Authorize(r.c, rpcs[r.rpc], r.req)
		if status.Code(err) != r.code || person != r.person || !strings.Contains(status.Convert(err).Message(), r.text) {
			t.Errorf("%s: %q %v; want %q %v %q", r.name, person, err, r.person, r.code, r.text)
		}
	}

	// An allowed write of source.write is journaled like a task write (D7): who, which key, which rpc.
	var writes int
	for _, e := range journaled(t, f) {
		if e.GetAction() == "call.write" && e.GetTarget() == "ahto.source.v1.SourceService.AddRepository" && e.GetActorCredentialId() != "" {
			writes++
		}
	}
	if writes != 3 { // p2, p3 and p5
		t.Errorf("%d call.write of AddRepository, want 3", writes)
	}

	// tools/list hides a source write from a reader and a task writer, not from a holder.
	for _, h := range []struct {
		name string
		c    *protocol.Caller
		hide bool
	}{{"reader", reader, true}, {"tasks", tasks, true}, {"source", source, false}, {"scoped", scoped, false}, {"admin", admin, false}} {
		if got := f.svc.Hide(h.c, rpcs["AddRepository"]); got != h.hide {
			t.Errorf("Hide(%s, AddRepository) = %v, want %v", h.name, got, h.hide)
		}
	}
	if !f.svc.Holds(source, rpcs["AddRepository"]) || f.svc.Holds(reader, rpcs["AddRepository"]) || f.svc.Holds(admin, rpcs["AddRepository"]) {
		t.Error("Holds lists source_add_repository for the credential with source.write only")
	}
}

// The role set a grant by name makes carries source.write, and the one table of grants
// (src/internal/grants) agrees with the bits the log's code uses.
func TestSourceWriteByName(t *testing.T) {
	bits, err := grantBits([]string{"read", "source.write"})
	if err != nil || bits != RoleMember|RoleSourceWrite {
		t.Fatalf("grantBits = %v %v", bits, err)
	}
	if got := strings.Join(grantNames(bits), ","); got != "read,source.write" {
		t.Errorf("grantNames = %q", got)
	}
	if RoleAdmin != p2p.RoleAdmin {
		t.Error("the admin bit of the table and the log's last-admin rule differ")
	}
	// runs.dispatch is declared but not served: a request that names it is refused.
	if _, err := grantBits([]string{"runs.dispatch"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("runs.dispatch before it is served: %v", err)
	}
	g, err := ParseAgentGrants("source")
	if err != nil || g.Key != "source" || strings.Join(g.Grants, ",") != "read,source.write" || g.Role() != identityv1.Role_ROLE_MEMBER {
		t.Errorf("the source preset: %+v %v", g, err)
	}
	if k, _ := ParseAgentGrants("source.write,read"); k.Key != "source" {
		t.Errorf("the same list as a preset has key %q", k.Key)
	}
}

// An rpc that declares no need, or one this build does not know, is decided as network.admin
// only, for every caller, in every mode (atlas/rfc/0047, P4: default deny). A new rpc that
// skips the option, or a backend whose option cannot be read, never opens by accident.
func TestRpcWithoutANeedIsAdminOnly(t *testing.T) {
	f := newFixture(t)
	f.svc.Public = true
	reader := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	writer := caller(t, f.session(t, f.person(t, "p2", RoleMember|RoleTasksWrite|RoleSourceWrite, "")))
	admin := caller(t, f.session(t, f.person(t, "p3", RoleAdmin, "")))
	visitor := &protocol.Caller{Loopback: true}
	for name, opts := range map[string]*descriptorpb.MethodOptions{
		"no option":         nil,
		"unspecified":       needOptions(optionsv1.Need_NEED_UNSPECIFIED),
		"a value not known": needOptions(optionsv1.Need(99)),
	} {
		// GET and NO_SIDE_EFFECTS: if the old read guess decided, a reader and a visitor would pass.
		rpc := syntheticRpc(t, opts)
		for who, c := range map[string]*protocol.Caller{"reader": reader, "writer": writer, "visitor": visitor} {
			if _, err := f.svc.Authorize(c, rpc, &emptypb.Empty{}); err == nil {
				t.Errorf("%s: %s may call it", name, who)
			}
		}
		if _, err := f.svc.Authorize(admin, rpc, &emptypb.Empty{}); err != nil {
			t.Errorf("%s: admin: %v", name, err)
		}
		if f.svc.Hide(reader, rpc) != true || f.svc.Holds(writer, rpc) {
			t.Errorf("%s: a reader still sees it listed, or a writer is offered it", name)
		}
		if _, err := f.svc.Authorize(reader, rpc, &emptypb.Empty{}); !strings.Contains(status.Convert(err).Message(), "needs network.admin; you hold read") {
			t.Errorf("%s: refusal %v", name, err)
		}
	}
}

func needOptions(n optionsv1.Need) *descriptorpb.MethodOptions {
	o := &descriptorpb.MethodOptions{IdempotencyLevel: descriptorpb.MethodOptions_NO_SIDE_EFFECTS.Enum()}
	proto.SetExtension(o, optionsv1.E_Needs, n)
	return o
}

// syntheticRpc is a read-looking rpc (GET, NO_SIDE_EFFECTS) of a service that exists only here.
func syntheticRpc(t *testing.T, opts *descriptorpb.MethodOptions) *transcode.Rpc {
	t.Helper()
	if opts == nil {
		opts = &descriptorpb.MethodOptions{IdempotencyLevel: descriptorpb.MethodOptions_NO_SIDE_EFFECTS.Enum()}
	}
	fd, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name: proto.String("synthetic.proto"), Package: proto.String("synthetic.v1"), Syntax: proto.String("proto3"),
		Dependency: []string{"google/protobuf/empty.proto"},
		Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("Svc"), Method: []*descriptorpb.MethodDescriptorProto{{
			Name: proto.String("Peek"), InputType: proto.String(".google.protobuf.Empty"), OutputType: proto.String(".google.protobuf.Empty"), Options: opts,
		}}}},
	}, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	return &transcode.Rpc{Backend: "synthetic", Method: fd.Services().Get(0).Methods().Get(0), Bindings: []transcode.Binding{{Verb: http.MethodGet}}}
}
