package identity

import (
	"net/http"
	"strings"
	"testing"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// An error follows the same rules as an answer: its details go through Redact, and one that lost
// something has a fixed message. The owner's error is the store's own.
func TestErrorFollowsTheRulesOfAnAnswer(t *testing.T) {
	f, _, _, _, _ := neverFixture(t)
	owner := caller(t, f.session(t, f.person(t, "p5", RoleMember|RoleTasksWrite, "")))
	x := *caller(t, f.session(t, f.person(t, "p3", RoleAdmin|RoleTasksWrite, "")))
	x.Loopback = false
	admin := &x
	st, srv := neverStore(t, f)
	local, err := srv.Local()
	if err != nil {
		t.Fatal(err)
	}
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{Version: "test", Environment: "development", Logger: f.logger,
		Local: []protocol.Local{f.svc.Local(), local}, Identity: protocol.Identity{Authorize: f.svc.Authorize, Redact: f.svc.Redact}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	add := func(repo, parent string) string {
		t.Helper()
		x, err := st.AddTask(t.Context(), &taskv1.AddTaskRequest{Title: "t", RepositoryId: repo, ParentId: parent, State: taskv1.State_STATE_READY})
		if err != nil {
			t.Fatal(err)
		}
		return x.GetTask().GetId()
	}
	depends := func(from, to string) {
		t.Helper()
		if _, err := st.AddLink(t.Context(), &taskv1.AddLinkRequest{FromId: from, ToId: to, Kind: taskv1.LinkKind_LINK_KIND_DEPENDS_ON}); err != nil {
			t.Fatal(err)
		}
	}
	// waits depends on a shared task and on a barred one; plain on a shared task only.
	waits, plain, dep := add("1", ""), add("1", ""), add("1", "")
	barred := add("3", "")
	depends(waits, dep)
	depends(waits, barred)
	depends(plain, dep)

	call := func(c *protocol.Caller, name string, req proto.Message) error {
		t.Helper()
		s, err := g.Invoke(protocol.WithCaller(t.Context(), c), "test", taskRPC(t, name, http.MethodPost), req)
		if err != nil {
			return err
		}
		defer s.Close()
		_, err = s.Recv()
		return err
	}
	refused := func(c *protocol.Caller, id string) (string, *taskv1.Refusal) {
		t.Helper()
		err := call(c, "SetState", &taskv1.SetStateRequest{Id: id, State: taskv1.State_STATE_DOING})
		s := status.Convert(err)
		if s.Code() != codes.FailedPrecondition || len(s.Details()) != 1 {
			t.Fatalf("want one refusal: %v", err)
		}
		r, ok := s.Details()[0].(*taskv1.Refusal)
		if !ok {
			t.Fatalf("want a refusal: %v", s.Details()[0])
		}
		return s.Message(), r
	}

	const deps = "dependencies_done"
	msg, r := refused(admin, waits)
	if strings.Contains(msg+r.String(), barred) {
		t.Errorf("the error names a barred task: %s %v", msg, r)
	}
	if want := deps + ": "; !strings.HasPrefix(msg, want) || strings.Contains(msg+r.GetMessage(), dep) {
		t.Errorf("want a fixed message after %q: %s / %s", want, msg, r.GetMessage())
	}
	if r.GetGuard() != deps || !r.GetForceable() || len(r.GetTaskIds()) != 1 || r.GetTaskIds()[0] != dep {
		t.Errorf("want the rule and the shared task kept: %v", r)
	}
	// Nothing to take out: the caller's message is the owner's.
	for _, id := range []string{plain, waits} {
		all, _ := refused(owner, id)
		if id == waits && !strings.Contains(all, barred) {
			t.Errorf("the owner's error names every task: %s", all)
		}
		if got, _ := refused(admin, id); id == plain && got != all {
			t.Errorf("nothing taken out, but the message changed: %q, %q", got, all)
		}
	}

	// A role keeps its parent; the refusal to move it names the one it has.
	open, shut := add("1", ""), add("3", "")
	claim := func(project, name, parent string) *taskv1.ClaimRoleResponse {
		t.Helper()
		r, err := st.ClaimRole(t.Context(), &taskv1.ClaimRoleRequest{Project: project, Name: name, Parent: parent, Session: "s-" + name})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	claim(shut, "lead", "")
	claim(open, "other", "")
	held := claim(open, "worker", shut+"/lead")
	move := &taskv1.ClaimRoleRequest{Project: open, Name: "worker", Parent: open + "/other", Session: "s-worker",
		Token: held.GetToken(), Epoch: held.GetRole().GetLease().GetEpoch()}
	for _, c := range []struct {
		who   *protocol.Caller
		named bool
	}{{admin, false}, {owner, true}} {
		err := call(c.who, "ClaimRole", proto.Clone(move))
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("want the move refused: %v", err)
		}
		s := status.Convert(err)
		if got := strings.Contains(s.Message()+s.Proto().String(), shut); got != c.named {
			t.Errorf("names the parent's project: %v, want %v: %s", got, c.named, s.Message())
		}
	}
}

// An ErrorInfo names repositories in its metadata, which is a map: the function that edits the
// answers judges those keys like a field that names a repository, one name or several.
func TestErrorInfoIsJudgedByItsRepositories(t *testing.T) {
	f, rpc, admin, _, visitor := neverFixture(t)
	f.svc.Public = true
	const barred, open = "github.com/other/secret", "github.com/acme/x"
	for who, c := range map[string]*protocol.Caller{"admin": admin, "visitor": visitor} {
		redact := f.svc.Redact(c, rpc("GetFile"))
		if redact == nil {
			t.Fatalf("%s: no redaction for a call off this machine", who)
		}
		for name, tc := range map[string]struct {
			md  map[string]string
			cut bool
		}{
			"repo":             {map[string]string{"repo": barred}, true},
			"repository":       {map[string]string{"repository": barred}, true},
			"first candidate":  {map[string]string{"repo": "", "candidates": barred + "," + open}, true},
			"last candidate":   {map[string]string{"candidates": open + "," + barred}, true},
			"open repository":  {map[string]string{"repo": open, "candidates": open}, false},
			"no repository":    {map[string]string{"path": "a/b.go", "candidates": ""}, false},
			"no metadata":      {nil, false},
			"commits as names": {map[string]string{"candidates": "0a1b2c,0a1b2d"}, false},
		} {
			in := &errdetails.ErrorInfo{Reason: "repository_not_found", Domain: "ahto", Metadata: tc.md}
			got := proto.Clone(in).(*errdetails.ErrorInfo)
			err := redact(got)
			if cut := err != nil || !proto.Equal(got, in); cut != tc.cut {
				t.Errorf("%s, %s: cut = %v (%v), want %v: %v", who, name, cut, err, tc.cut, got)
			}
			if err == nil && strings.Contains(got.String(), barred) {
				t.Errorf("%s, %s: still names it: %v", who, name, got)
			}
		}
	}
}
