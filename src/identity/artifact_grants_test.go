package identity

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"

	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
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
	if writes != 11 || reads != 5 {
		t.Errorf("%d writes and %d reads, want 11 and 5", writes, reads)
	}
}
