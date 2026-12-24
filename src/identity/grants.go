package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	"github.com/inorbithr/ahto/src/internal/grants"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The grants the gateway reads, one bit each of a grant's role set in the membership log
// (RFC 0014, atlas/rfc/0047). The one table is src/internal/grants; these are its bits as
// the log's type. 7 to 15 are kept for ahto's later grants, 16 to 31 for a network's own
// method table.
const (
	RoleAdmin                    = p2p.RoleAdmin                    // network.admin: may call everything; the log keeps one live admin
	RoleMember       p2p.RoleSet = p2p.RoleSet(grants.Read)         // read: reads, and its own sessions and credentials
	RoleTasksWrite   p2p.RoleSet = p2p.RoleSet(grants.TasksWrite)   // tasks.write: the writes of TaskService
	RoleSourceWrite  p2p.RoleSet = p2p.RoleSet(grants.SourceWrite)  // source.write: adding and syncing repositories, functions, feeds
	RoleRunsDispatch p2p.RoleSet = p2p.RoleSet(grants.RunsDispatch) // runs.dispatch: starting an agent run, and reading its own runs
	RoleNetworkRead  p2p.RoleSet = p2p.RoleSet(grants.NetworkRead)  // network.read: the listing calls of P2PService
	RolePhoneLink    p2p.RoleSet = p2p.RoleSet(grants.PhoneLink)    // phone.link: the calls of PhoneLinkService and PictureService
)

// grantBits is the role set the grant names name, or an InvalidArgument that lists the
// names this node serves.
func grantBits(names []string) (p2p.RoleSet, error) {
	var set p2p.RoleSet
	for _, n := range names {
		r, ok := grants.ByName(n)
		if !ok {
			return 0, status.Errorf(codes.InvalidArgument, "no grant %q: the grants are %s", n, strings.Join(grantNames(^p2p.RoleSet(0)), ", "))
		}
		set |= p2p.RoleSet(r.Bit)
	}
	return set, nil
}

// grantNames is the names of the grants in set, in table order. Bits the table does not
// know (a network's own, or a newer node's) are left out.
func grantNames(set p2p.RoleSet) []string {
	var out []string
	for _, r := range grants.Table {
		if r.Bit != 0 && set&p2p.RoleSet(r.Bit) != 0 {
			out = append(out, r.Name)
		}
	}
	return out
}

// needBit is the bit a write grant need asks for: tasks.write for NEED_TASKS_WRITE,
// source.write for NEED_SOURCE_WRITE. ok is false for every other need, which the older
// rules of Authorize decide (read, public, session, admin, none declared), and for a write
// grant this node does not serve yet (no bit), which adminNeed closes.
func needBit(n optionsv1.Need) (p2p.RoleSet, bool) {
	if r, ok := grants.ByNeed(n); ok && r.Write && r.Bit != 0 {
		return p2p.RoleSet(r.Bit), true
	}
	return 0, false
}

// readBit is the bit a read grant need other than read asks for (network.read): the need is met by
// the bit or by network.admin, and not journaled. ok is false for every other need.
func readBit(n optionsv1.Need) (p2p.RoleSet, bool) {
	if n == optionsv1.Need_NEED_NETWORK_READ {
		return RoleNetworkRead, true
	}
	return 0, false
}

// adminNeed says whether a need is met by network.admin only: NEED_ADMIN, no need declared
// (or an option that cannot be read), and a grant this node does not serve yet (a row with
// no bit that is not public or session), so an rpc that declares one before its grant is
// served is closed, never open.
func adminNeed(n optionsv1.Need) bool {
	r, ok := grants.ByNeed(n)
	return !ok || n == optionsv1.Need_NEED_ADMIN || (r.Bit == 0 && n != optionsv1.Need_NEED_PUBLIC && n != optionsv1.Need_NEED_SESSION)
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
	{"source", []string{"read", "source.write"}},
	{"network", []string{"read", "network.read"}},
	{"phone", []string{"read", "phone.link"}},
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
