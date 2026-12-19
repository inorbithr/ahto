package p2p

import (
	"testing"
	"time"
)

// The needs-a-code flag rides in the invite's arg beside the roles and the access seconds, and
// changes neither.
func TestInviteArgCode(t *testing.T) {
	for _, c := range []struct {
		roles  RoleSet
		access time.Duration
		code   bool
	}{
		{RoleSet(1 << 1), 0, false}, {RoleSet(1 << 1), 0, true}, {RoleSet(1 << 1), 365 * 24 * time.Hour, true}, {RoleSet(1 << 1), 90 * 24 * time.Hour, false},
	} {
		arg := InviteArgCode(c.roles, c.access, c.code)
		roles, access := SplitInviteArg(arg)
		if roles != c.roles || time.Duration(access)*time.Second != c.access || InviteNeedsCode(arg) != c.code {
			t.Errorf("%v: roles %v access %v code %v", c, roles, access, InviteNeedsCode(arg))
		}
		if !c.code && arg != InviteArg(c.roles, c.access) {
			t.Errorf("%v: an invite with no code changed its arg", c)
		}
	}
}
