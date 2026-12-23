package protocol

import (
	"os"
	"slices"
	"testing"

	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
)

// grantsFile is generated like the api catalog: `mise run proto` rewrites it.
const grantsFile = "../../docs/grants.md"

// Every rpc the gateway can serve declares what a caller needs (atlas/rfc/0047, P3), so a
// new rpc cannot merge without a stated choice, and the need agrees with what the rpc does.
func TestEveryRpcDeclaresANeed(t *testing.T) {
	// The identity rpcs a signed-in person calls on its own, and the ones a visitor without
	// a session may: named here so adding one is a visible change.
	session := []string{"GetSession", "SignOut", "SignQuorumRequest", "RevokeSession", "AddCredential", "GetPerson", "ListCredentials", "ListSessions", "LiftSuspension"}
	// The history rpcs serve only the caller's own rows, so any signed-in person calls them
	// (atlas/rfc/0053).
	history := []string{"GetHistoryStatus", "HasHistoryParts", "PutHistoryBatch", "ListHistorySessions", "ListHistoryEvents", "GetHistoryPart", "GetHistoryParts", "ForgetHistory"}
	public := []string{"CreateSignInChallenge", "VerifySignIn", "CreateOneTimeCode", "AcceptInvite", "PeekInvite",
		"StartProviderSignIn", "FinishProviderSignIn", "CompleteSignIn", "WatchSignIn", "CancelSignIn", "BindDeviceKey"} // RFC 0059
	rpcs := CatalogRpcs()
	if len(rpcs) < 150 {
		t.Fatalf("only %d rpcs", len(rpcs))
	}
	for _, rpc := range rpcs {
		full, n := string(rpc.Method.FullName()), Needs(rpc)
		name := string(rpc.Method.Name())
		own := rpc.Method.Parent().FullName() == "ahto.identity.v1.IdentityService"
		theirs := rpc.Method.Parent().FullName() == "ahto.history.v1.HistoryService" && slices.Contains(history, name)
		if n == optionsv1.Need_NEED_UNSPECIFIED || NeedName(n) == "" {
			t.Errorf("%s declares no (ahto.options.v1.needs)", full)
			continue
		}
		// A write that says read is the escalation the grants exist to prevent.
		if n == optionsv1.Need_NEED_READ && !ReadOnly(rpc) {
			t.Errorf("%s needs read but is not read-only", full)
		}
		// A write grant on a read-only rpc is wrong, except the run reads (runs.dispatch).
		if ReadOnly(rpc) {
			switch n {
			case optionsv1.Need_NEED_TASKS_WRITE, optionsv1.Need_NEED_SOURCE_WRITE:
				t.Errorf("%s is read-only but needs %s", full, NeedName(n))
			case optionsv1.Need_NEED_RUNS_DISPATCH:
				if rpc.Method.Parent().FullName() != "ahto.agent.v1.AgentService" {
					t.Errorf("%s is read-only but needs runs.dispatch", full)
				}
			}
		}
		if n == optionsv1.Need_NEED_PUBLIC != (own && slices.Contains(public, name)) {
			t.Errorf("%s: public is the sign-in rpcs and no other, has %s", full, NeedName(n))
		}
		if n == optionsv1.Need_NEED_SESSION != (own && slices.Contains(session, name) || theirs) {
			t.Errorf("%s: session is the listed identity and history rpcs and no other, has %s", full, NeedName(n))
		}
		if !own && (n == optionsv1.Need_NEED_PUBLIC || n == optionsv1.Need_NEED_SESSION && !theirs) {
			t.Errorf("%s is not an identity rpc but needs %s", full, NeedName(n))
		}
	}
	// FunctionService.Call is the one rpc whose need the code lowers, for a built-in.
	for _, rpc := range rpcs {
		if rpc.FullMethod() == functionCall && Needs(rpc) != optionsv1.Need_NEED_RUNS_DISPATCH {
			t.Errorf("function call needs %s, want runs.dispatch (lowered to read for a built-in)", NeedName(Needs(rpc)))
		}
	}
}

// Every Need value has a name, and the one table of grants in src/identity has a row for each
// grant need (checked there); here the names are the docs' and the refusal's.
func TestNeedNames(t *testing.T) {
	for v := range optionsv1.Need_name {
		if n := optionsv1.Need(v); n != optionsv1.Need_NEED_UNSPECIFIED && NeedName(n) == "" {
			t.Errorf("%v has no name", n)
		}
	}
}

// docs/grants.md lists every rpc with its need, and is current.
func TestGrantsDoc(t *testing.T) {
	want := GrantsDoc()
	if *update {
		if err := os.WriteFile(grantsFile, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(grantsFile)
	if err != nil || string(got) != string(want) {
		t.Fatalf("%s is stale (%v): run `mise run proto`", grantsFile, err)
	}
}
