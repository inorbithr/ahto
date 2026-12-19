package identity

import (
	"context"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// On a public node the start and the finish of a sign-in and an invite's redemption share the
// provider sign-in's bucket, so a crowd of strangers or a guesser is slowed after signInRate.Burst
// tries; another node is not held to it (atlas/rfc/0059, section of 2026-12-17).
func TestPublicNodeThrottlesSignInSteps(t *testing.T) {
	from := func(addr string) context.Context {
		return metadata.NewIncomingContext(context.Background(), metadata.Pairs(protocol.MDAddr, addr))
	}
	steps := map[string]func(*Service, context.Context) error{
		"start":  func(s *Service, c context.Context) error { _, err := s.CreateSignInChallenge(c, nil); return err },
		"finish": func(s *Service, c context.Context) error { _, err := s.VerifySignIn(c, codeReq("000000")); return err },
		"invite": func(s *Service, c context.Context) error {
			_, err := s.AcceptInvite(c, &identityv1.AcceptInviteRequest{})
			return err
		},
	}
	for name, step := range steps {
		for _, public := range []bool{true, false} {
			f := newFixture(t)
			f.svc.Public = public
			limited := false
			for range signInRate.Burst + 3 {
				if status.Code(step(f.svc, from("203.0.113.7"))) == codes.ResourceExhausted {
					limited = true
				}
			}
			if limited != public {
				t.Errorf("%s, public=%v: limited=%v", name, public, limited)
			}
			// A stranger who drained his own bucket leaves another client's whole.
			if public && status.Code(step(f.svc, from("198.51.100.9"))) == codes.ResourceExhausted {
				t.Errorf("%s: one client's tries drained another's", name)
			}
		}
	}
}

// The rpcs that start, bind or end a person's access are declared admin only, and a member with
// every other grant is refused them, so a tester's read-only role reaches none of them.
func TestIdentityAdminRpcsRefuseNonAdmins(t *testing.T) {
	f := newFixture(t)
	reader := caller(t, f.session(t, f.person(t, "r", RoleMember|RoleNetworkRead|RoleTasksWrite|RoleSourceWrite|RoleRunsDispatch, "")))
	admin := caller(t, f.session(t, f.person(t, "a", RoleAdmin, "")))
	want := []string{"CreateInvite", "ListInvites", "GrantRole", "RevokeRole", "Revoke", "AdmitWorkload", "SetNetworkPolicy", "SetGuardians", "AddCredential"}
	seen := map[string]bool{}
	for _, rpc := range protocol.CatalogRpcs() {
		name := string(rpc.Method.Name())
		if rpc.Method.Parent().FullName() != service {
			continue
		}
		for _, w := range want {
			if name != w {
				continue
			}
			seen[w] = true
			if w == "AddCredential" {
				continue // a session need: a person adds a key to their own account only
			}
			if n := protocol.Needs(rpc); n != optionsv1.Need_NEED_ADMIN {
				t.Errorf("%s needs %s, want admin", name, protocol.NeedName(n))
			}
			if _, err := f.svc.Authorize(reader, rpc, nil); status.Code(err) != codes.PermissionDenied {
				t.Errorf("%s: a member with every grant but admin got %v", name, err)
			}
			if _, err := f.svc.Authorize(admin, rpc, nil); err != nil && status.Code(err) == codes.PermissionDenied {
				t.Errorf("%s: admin refused: %v", name, err)
			}
		}
	}
	for _, w := range want {
		if !seen[w] {
			t.Errorf("rpc %s not found", w)
		}
	}
}
