package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1/options"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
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
	need optionsv1.Need
}

// grants is the one table of the grants this node serves, in the order a list of them is
// shown. No other file spells a bit (atlas/rfc/0047, P1).
var grants = []grant{
	{"network.admin", RoleAdmin, optionsv1.Need_NEED_ADMIN},
	{"read", RoleMember, optionsv1.Need_NEED_READ},
	{"tasks.write", RoleTasksWrite, optionsv1.Need_NEED_TASKS_WRITE},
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
func needBit(n optionsv1.Need) (p2p.RoleSet, bool) {
	if n == optionsv1.Need_NEED_TASKS_WRITE {
		return RoleTasksWrite, true
	}
	return 0, false
}

// adminNeed says whether a need is met by network.admin only: NEED_ADMIN, no need declared
// (or an option that cannot be read), and the grants this node does not serve yet
// (source.write, runs.dispatch), so an rpc that declares one before its grant is served is
// closed, never open.
func adminNeed(n optionsv1.Need) bool {
	switch n {
	case optionsv1.Need_NEED_UNSPECIFIED, optionsv1.Need_NEED_ADMIN, optionsv1.Need_NEED_SOURCE_WRITE, optionsv1.Need_NEED_RUNS_DISPATCH:
		return true
	}
	return false
}

// errNeeds is the refusal of a signed-in caller that holds roles but not what n needs. It
// names the grant needed and the caller's own grants, nothing about anyone else's.
func errNeeds(n optionsv1.Need, roles p2p.RoleSet) error {
	if adminNeed(n) {
		n = optionsv1.Need_NEED_ADMIN
	}
	held := "nothing"
	if names := grantNames(roles); len(names) > 0 {
		held = strings.Join(names, ", ")
	}
	return status.Errorf(codes.PermissionDenied, "needs %s; you hold %s", protocol.NeedName(n), held)
}

// AgentGrants is the rights an agent credential carries, as `ahto setup --agent-role`, `ahto
// mcp-headers --grants` and `ahto mcp-proxy --grants` name them: a preset or a list of grant
// names (atlas/rfc/0047, P6). Key names the credential: its device key is agent-key (member)
// or agent-key-<Key> and its session mcp-session-<Key>, so two agents with different
// rights never share a key or a session.
type AgentGrants struct {
	Key    string   // "member", a preset's name, or a short hash of the sorted list
	Grants []string // the grant names, in table order
}

// preset is a named set of grants an agent credential can be set up with. member is the
// default and its credential files keep the names they had before presets existed.
type preset struct {
	name   string
	grants []string
}

// presets are the values of --agent-role other than owner (the node's key) and a list.
// "runs" is not shipped until asked for (RFC 0047, D4).
var presets = []preset{
	{"member", []string{"read"}},
	{"tasks", []string{"read", "tasks.write"}},
}

// AgentPresets names the presets, for help text and an error that lists the valid values.
func AgentPresets() []string {
	out := make([]string, len(presets))
	for i, p := range presets {
		out[i] = p.name
	}
	return out
}

// ParseAgentGrants reads a preset name (read is an alias of member) or a comma list of
// grant names. A list that is exactly a preset's grants is that preset, so it shares its
// key. network.admin is refused: that is the node's key, `owner`. An unknown word is an
// error that lists the presets and the grants.
func ParseAgentGrants(v string) (AgentGrants, error) {
	v = strings.TrimSpace(v)
	if v == "read" {
		v = "member"
	}
	if i := slices.IndexFunc(presets, func(p preset) bool { return p.name == v }); i >= 0 {
		return AgentGrants{Key: v, Grants: presets[i].grants}, nil
	}
	var names []string
	for _, n := range strings.Split(v, ",") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	bits, err := grantBits(names)
	if err == nil && (len(names) == 0 || bits&RoleAdmin != 0) {
		err = status.Error(codes.InvalidArgument, "a list names grants other than network.admin (that is owner)")
	}
	if err != nil {
		return AgentGrants{}, errUnknownAgentGrants(v, err)
	}
	g := AgentGrants{Grants: grantNames(bits)}
	for _, p := range presets {
		if slices.Equal(p.grants, g.Grants) {
			g.Key = p.name
			return g, nil
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(g.Grants, ",")))
	g.Key = hex.EncodeToString(sum[:4])
	return g, nil
}

func errUnknownAgentGrants(v string, cause error) error {
	return status.Errorf(codes.InvalidArgument, "%q is not a preset (%s) or a list of grants: %s", v, strings.Join(AgentPresets(), ", "), status.Convert(cause).Message())
}

// Role is the invite or grant request's role for the credential: member when it holds read,
// so a node that reads only the role still admits the credential with read; the grant names
// carry the rest.
func (g AgentGrants) Role() identityv1.Role {
	if slices.Contains(g.Grants, "read") {
		return identityv1.Role_ROLE_MEMBER
	}
	return identityv1.Role_ROLE_UNSPECIFIED
}

// Spec is the value of --grants that names these grants again: the preset's name, else the
// list.
func (g AgentGrants) Spec() string {
	if slices.Contains(AgentPresets(), g.Key) {
		return g.Key
	}
	return strings.Join(g.Grants, ",")
}
