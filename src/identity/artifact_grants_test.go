package identity

import (
	"testing"

	"google.golang.org/protobuf/types/dynamicpb"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"

	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// ArtifactService takes the grants of RFC 0066: every write needs tasks.write and every read
// needs read, and a write grant does not imply read. The test walks the service's own rpc
// list with its needs, so an rpc added later is held to the rule too.
func TestArtifactServiceGrants(t *testing.T) {
	f := newFixture(t)
	reader := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	writer := caller(t, f.session(t, f.person(t, "p2", RoleMember|RoleTasksWrite, "")))
	only := caller(t, f.session(t, f.person(t, "p3", RoleTasksWrite, "")))
	anon := &protocol.Caller{Loopback: true}

	svc := artifactv1.File_ahto_artifact_v1_artifact_proto.Services().ByName("ArtifactService")
	rpcs, err := transcode.Rpcs("artifact", []protoreflect.ServiceDescriptor{svc})
	if err != nil {
		t.Fatal(err)
	}
	if len(rpcs) != svc.Methods().Len() {
		t.Fatalf("%d rpcs of %d methods", len(rpcs), svc.Methods().Len())
	}
	var writes, reads int
	for i := range rpcs {
		rpc := &rpcs[i]
		name := rpc.Method.FullName()
		check := func(who string, c *protocol.Caller, want codes.Code) {
			t.Helper()
			if _, err := f.svc.Authorize(c, rpc, nil); status.Code(err) != want {
				t.Errorf("%s as %s: %v, want %v", name, who, err, want)
			}
		}
		check("anonymous", anon, codes.Unauthenticated)
		switch need := protocol.Needs(rpc); need {
		case optionsv1.Need_NEED_TASKS_WRITE:
			writes++
			check("reader", reader, codes.PermissionDenied)
			check("tasks.write", writer, codes.OK)
			check("write only", only, codes.OK)
		case optionsv1.Need_NEED_READ:
			reads++
			check("reader", reader, codes.OK)
			check("tasks.write", writer, codes.OK)
			check("write only", only, codes.PermissionDenied) // a write grant does not imply read
		default:
			t.Errorf("%s needs %v: an artifact rpc needs tasks.write or read", name, need)
		}
	}
	if writes != 12 || reads != 7 {
		t.Errorf("%d writes and %d reads, want 12 and 7", writes, reads)
	}
}

// A tasks.write grant scoped to a repository covers that repository's tasks and no artifact:
// every artifact write is refused to its holder, also with a task id of its repository as the
// id (or as the project of CreateArtifact), even when the task lookup answers for every id.
// A network-wide holder writes them.
func TestScopedTasksWriteIsRefusedForArtifacts(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	f.svc.TaskRepo = func(string) (string, bool) { return "1", true } // github.com/acme/x for any id
	scoped := caller(t, f.session(t, f.person(t, "p1", RoleTasksWrite, "github.com/acme/*")))
	whole := caller(t, f.session(t, f.person(t, "p2", RoleTasksWrite, "")))
	// The same holder is allowed the task write the lookup covers.
	if _, err := f.svc.Authorize(scoped, taskRpc(t, "SetState"), dyn(t, &taskv1.SetStateRequest{Id: "t1"})); err != nil {
		t.Fatalf("a scoped task write: %v", err)
	}

	svc := artifactv1.File_ahto_artifact_v1_artifact_proto.Services().ByName("ArtifactService")
	rpcs, err := transcode.Rpcs("artifact", []protoreflect.ServiceDescriptor{svc})
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	for i := range rpcs {
		rpc := &rpcs[i]
		if protocol.Needs(rpc) != optionsv1.Need_NEED_TASKS_WRITE {
			continue
		}
		writes++
		for _, field := range []protoreflect.Name{"id", "project"} {
			fd := rpc.Method.Input().Fields().ByName(field)
			if fd == nil {
				continue
			}
			req := dynamicpb.NewMessage(rpc.Method.Input())
			req.Set(fd, protoreflect.ValueOfString("t1")) // a task id of the grant's repository
			if _, err := f.svc.Authorize(scoped, rpc, req); status.Code(err) != codes.PermissionDenied {
				t.Errorf("%s with a task id as %s, scoped: %v, want PermissionDenied", rpc.Method.Name(), field, err)
			}
			if _, err := f.svc.Authorize(whole, rpc, req); err != nil {
				t.Errorf("%s with %s, network-wide: %v", rpc.Method.Name(), field, err)
			}
		}
	}
	if writes != 12 {
		t.Errorf("%d artifact writes, want 12", writes)
	}
}

// A caller outside the role view (the case WatchArtifacts and every artifact read hide private
// artifacts from) never reaches an artifact write: a read-only grant lacks tasks.write, and a
// scoped one is refused by scopedForTask. So a write cannot reveal that a private artifact exists.
func TestArtifactWritesAreRefusedBeforeTheStore(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	f.svc.TaskRepo = func(string) (string, bool) { return "1", true }
	readOnly := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	scoped := caller(t, f.session(t, f.person(t, "p2", RoleTasksWrite, "github.com/acme/*")))
	svc := artifactv1.File_ahto_artifact_v1_artifact_proto.Services().ByName("ArtifactService")
	rpcs, err := transcode.Rpcs("artifact", []protoreflect.ServiceDescriptor{svc})
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	for i := range rpcs {
		rpc := &rpcs[i]
		if protocol.Needs(rpc) != optionsv1.Need_NEED_TASKS_WRITE {
			continue
		}
		writes++
		req := dynamicpb.NewMessage(rpc.Method.Input())
		for name, c := range map[string]*protocol.Caller{"read-only": readOnly, "scoped": scoped} {
			if _, err := f.svc.Authorize(c, rpc, req); status.Code(err) != codes.PermissionDenied {
				t.Errorf("%s, %s: %v, want PermissionDenied", rpc.Method.Name(), name, err)
			}
		}
	}
	if writes != 12 {
		t.Errorf("%d artifact writes, want 12", writes)
	}
}
