package identity

import (
	"slices"
	"strings"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The grants the gateway reads, one bit each of a grant's role set in the membership log
// (RFC 0014, atlas/rfc/0047). A network's method table names them the same way. Bits 3
// and 4 are kept for source.write and runs.dispatch, 5 to 15 for ahto's later grants,
// and 16 to 31 for a network's own method table.
const (
	RoleAdmin                  = p2p.RoleAdmin // network.admin: may call everything; the log keeps one live admin
	RoleMember     p2p.RoleSet = 1 << 1        // read: reads, and its own sessions and credentials
	RoleTasksWrite p2p.RoleSet = 1 << 2        // tasks.write: the writes of TaskService
)

// grant is one row of the grants table: the name the API, the refusal text and the docs
// use, its bit in the log, and the need of an rpc it meets.
type grant struct {
	name string
	bit  p2p.RoleSet
	need basev1.Need
}

// grants is the one table of the grants this node serves, in the order a list of them is
// shown. No other file spells a bit (atlas/rfc/0047, P1).
var grants = []grant{
	{"network.admin", RoleAdmin, basev1.Need_NEED_ADMIN},
	{"read", RoleMember, basev1.Need_NEED_READ},
	{"tasks.write", RoleTasksWrite, basev1.Need_NEED_TASKS_WRITE},
}

// grantBits is the role set the grant names name, or an InvalidArgument that lists the
// names this node serves.
func grantBits(names []string) (p2p.RoleSet, error) {
	var set p2p.RoleSet
	for _, n := range names {
		i := slices.IndexFunc(grants, func(g grant) bool { return g.name == n })
		if i < 0 {
			return 0, status.Errorf(codes.InvalidArgument, "no grant %q: the grants are %s", n, strings.Join(grantNames(^p2p.RoleSet(0)), ", "))
		}
		set |= grants[i].bit
	}
	return set, nil
}

// grantNames is the names of the grants in set, in table order. Bits the table does not
// know (a network's own, or a newer node's) are left out.
func grantNames(set p2p.RoleSet) []string {
	var out []string
	for _, g := range grants {
		if set&g.bit != 0 {
			out = append(out, g.name)
		}
	}
	return out
}

// needBit is the bit a write grant need asks for: tasks.write for NEED_TASKS_WRITE. ok is
// false for every other need, which the older rules of Authorize decide (read, public,
// session, admin, and none declared).
func needBit(n basev1.Need) (p2p.RoleSet, bool) {
	if n == basev1.Need_NEED_TASKS_WRITE {
		return RoleTasksWrite, true
	}
	return 0, false
}

// adminNeed says whether a declared need is met by network.admin only: NEED_ADMIN, and
// the grants this node does not serve yet (source.write, runs.dispatch), so an rpc that
// declares one before its grant is served is closed, never open.
func adminNeed(n basev1.Need) bool {
	switch n {
	case basev1.Need_NEED_ADMIN, basev1.Need_NEED_SOURCE_WRITE, basev1.Need_NEED_RUNS_DISPATCH:
		return true
	}
	return false
}

// errNeeds is the refusal of a signed-in caller that holds roles but not what n needs. It
// names the grant needed and the caller's own grants, nothing about anyone else's.
func errNeeds(n basev1.Need, roles p2p.RoleSet) error {
	if adminNeed(n) {
		n = basev1.Need_NEED_ADMIN
	}
	held := "nothing"
	if names := grantNames(roles); len(names) > 0 {
		held = strings.Join(names, ", ")
	}
	return status.Errorf(codes.PermissionDenied, "needs %s; you hold %s", protocol.NeedName(n), held)
}
