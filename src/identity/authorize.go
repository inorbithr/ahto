package identity

import (
	"context"
	"encoding/hex"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/internal/repoglob"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// service is IdentityService's full name, as a method's parent names it.
const service protoreflect.FullName = "ahto.identity.v1.IdentityService"

// agentService, decideService and p2pService are the services only an admin may call (adminOnly).
const (
	agentService  protoreflect.FullName = "ahto.agent.v1.AgentService"
	decideService protoreflect.FullName = "ahto.decide.v1.DecideService"
	p2pService    protoreflect.FullName = "ahto.p2p.v1.P2PService"
)

// The debug methods only an admin may call. GetNodeStats names the machine's size and use,
// and the key of the node (atlas/rfc/0037); the agent traffic carries the headers, tools
// and, with bodies on, the prompts of every local agent's model calls, as the agent
// service's run table does; the agent session log keeps every MCP call an agent made and
// its arguments.
const (
	nodeStats       protoreflect.FullName = "ahto.debug.v1.DebugService.GetNodeStats"
	agentTraffic    protoreflect.FullName = "ahto.debug.v1.DebugService.ListAgentTraffic"
	agentWatching   protoreflect.FullName = "ahto.debug.v1.DebugService.WatchAgentTraffic"
	agentSessions   protoreflect.FullName = "ahto.debug.v1.DebugService.ListAgentSessions"
	agentSessionGet protoreflect.FullName = "ahto.debug.v1.DebugService.GetAgentSession"
	agentTurn       protoreflect.FullName = "ahto.debug.v1.DebugService.GetAgentTurn"
	agentEfficiency protoreflect.FullName = "ahto.debug.v1.DebugService.GetAgentEfficiency"
)

var (
	errLease = status.Error(codes.Unavailable, "the network authority is not reachable; remote calls wait for its lease")
	// errNotVoter is for a node outside authority.voters: only voters sign and answer lease
	// renewals, so it never holds a lease, however well the authority is reachable.
	errNotVoter = status.Error(codes.FailedPrecondition, "this node is not an authority voter, so it holds no lease and serves no remote calls; add its peer ID to authority.voters when the network is founded (p2p ca init), or call a voter")
	errDenied   = status.Error(codes.PermissionDenied, "no grant of yours allows this call")
	errLocal    = status.Error(codes.PermissionDenied, "the one-time code works over loopback only")
	errReauth   = status.Error(codes.Unauthenticated, "the session is idle past its limit: reauthenticate with its key")
)

// Local is the service as the gateway serves it in-process (protocol.Options.Local), under
// the name the routes and Authorize know it by.
func (s *Service) Local() protocol.Local {
	return protocol.Local{Name: "identity", Desc: &identityv1.IdentityService_ServiceDesc, Impl: s}
}

// Authorize is the gateway's default-deny check (protocol.Options.Authorize): the person a
// call runs as, or why it is refused. With identity off every call passes and the
// gateway's loopback rule is all there is. It takes no lock and allocates nothing on a
// call that passes.
func (s *Service) Authorize(c *protocol.Caller, rpc *transcode.Rpc, req proto.Message) (string, error) {
	return s.authorize(c, rpc, req, true)
}

// Reauthorize is Authorize for a stream that is still open (protocol.Options.Recheck): the
// same decision from the current log, with nothing noted in the journal, since the call
// was noted when it opened (atlas/rfc/0047, P4).
func (s *Service) Reauthorize(c *protocol.Caller, rpc *transcode.Rpc, req proto.Message) error {
	_, err := s.authorize(c, rpc, req, false)
	return err
}

// authorize is the one decision; journal says whether it notes a refusal and an allowed
// write.
func (s *Service) authorize(c *protocol.Caller, rpc *transcode.Rpc, req proto.Message, journal bool) (string, error) {
	deny := func(m protoreflect.MethodDescriptor, person string, cred []byte, err error) error {
		if journal {
			return s.refused(m, person, cred, err)
		}
		return err
	}
	if !s.on() {
		return "", nil
	}
	if (c == nil || !c.Loopback) && (s.lease == nil || !s.lease.Serving()) {
		if s.lease != nil && !s.lease.Voter() {
			return "", errNotVoter
		}
		return "", errLease
	}
	m := rpc.Method
	own := m.Parent().FullName() == service
	if own && open(m.Name()) {
		if (c == nil || !c.Loopback) && local(m.Name(), req) {
			return "", deny(m, "", nil, errLocal)
		}
		return "", nil
	}
	if own && m.Name() == "RekeyCA" && s.rekeyByKey(rekeyRequest(req)) {
		return "", nil // a guardian's own key proves the step, no session (RFC 0014)
	}
	var cur *session
	stale := false
	if c != nil && c.HasSession {
		idle, life := s.limits()
		cur, stale = s.session(c.Session, idle, life)
	}
	if cur == nil {
		if s.Public && !own && !adminOnly(m) && protocol.ChangesNothing(rpc, req, s.Builtin) {
			return "", nil
		}
		return "", errNoSession
	}
	g, ok := s.log.Snapshot().Credential(cur.cred)
	if !ok {
		_, _ = s.sessions.end(cur.id)
		return "", errNoSession
	}
	if own && (m.Name() == "GetSession" || m.Name() == "SignOut") {
		return g.Person, nil
	}
	if stale {
		return "", errReauth
	}
	if own && m.Name() == "SignQuorumRequest" {
		// The guardian's signature is the authority, checked by the log against the set in
		// force; the caller only hands it in, so any live session may.
		return g.Person, nil
	}
	roles := g.Roles
	if len(g.Scoped) > 0 {
		// A scoped role holds for the repository the call will reach, so the glob is matched on
		// that repository's identity key, not on the text the caller wrote. A repo that does
		// not resolve to exactly one repository gets no scoped role.
		if repo := field(req, "repo"); repo != "" && s.Resolve != nil {
			if id, key, ok := s.Resolve(repo); ok {
				held := false
				for _, sc := range g.Scoped {
					if repoglob.Match(sc.Glob, key) {
						roles |= sc.Roles
						held = true
					}
				}
				// The call is then served for the repository that was checked: its field
				// becomes the repository's id, which no later lookup can read as another.
				if held {
					pin(req, "repo", id)
				}
			}
		}
	}
	// An rpc that declares what it needs (atlas/rfc/0047) is decided by it: a write grant
	// below admin is met by its bit, and an allowed call of one is journaled, so the
	// journal says who moved a task (D7). The other rpcs keep the rules below.
	need := protocol.Needs(rpc)
	if bit, ok := needBit(need); ok {
		if roles&(RoleAdmin|bit) == 0 {
			return "", deny(m, g.Person, cur.cred, errNeeds(need, roles))
		}
		// A task write that also files a forge issue (AddTask's issue_create) writes outside
		// the node with its credentials: that part needs admin (atlas/rfc/0047, chunk 1).
		if roles&RoleAdmin == 0 && flag(req, "issue_create") {
			return "", deny(m, g.Person, cur.cred, errNeeds(basev1.Need_NEED_ADMIN, roles))
		}
		if journal {
			s.note("call.write", g.Person, hex.EncodeToString(cur.cred), string(m.FullName()), nil)
		}
		return g.Person, nil
	}
	if roles&RoleAdmin == 0 && (adminNeed(need) || (need == basev1.Need_NEED_READ && roles&RoleMember == 0)) {
		return "", deny(m, g.Person, cur.cred, errNeeds(need, roles))
	}
	switch {
	case roles&RoleAdmin != 0:
		return g.Person, nil
	case roles&RoleMember == 0, own && adminRead(m.Name()), adminOnly(m):
		return "", deny(m, g.Person, cur.cred, errDenied)
	case own && !s.yours(g.Person, m.Name(), req):
		return "", deny(m, g.Person, cur.cred, errDenied)
	case protocol.ChangesNothing(rpc, req, s.Builtin) || (own && (m.Name() == "RevokeSession" || m.Name() == "AddCredential")):
		return g.Person, nil
	}
	return "", deny(m, g.Person, cur.cred, errDenied)
}

// Hide says whether MCP's tools/list leaves rpc out for c (protocol.Options.Hide): with
// identity on, for a signed-in caller whose grants, network-wide or on any glob, do not
// meet what rpc declares it needs (atlas/rfc/0047, D6). Only a write grant or admin need
// hides a tool. It hides only, and journals nothing: Authorize decides the call.
func (s *Service) Hide(c *protocol.Caller, rpc *transcode.Rpc) bool {
	held, ok := s.heldBy(c)
	if !ok {
		return false
	}
	need := protocol.Needs(rpc)
	bit, write := needBit(need)
	if !write && !adminNeed(need) {
		return false
	}
	return held&RoleAdmin == 0 && (!write || held&bit == 0)
}

// Holds says whether MCP's tools/list adds rpc for c (protocol.Options.Holds): with
// identity on, a signed-in caller that holds the write grant rpc declares it needs, network-
// wide or on any glob, so a tool the short list does not show, such as task_add_task, is
// listed for the credential that may call it. A caller without the grant, an admin-only
// tool and a read tool are not added. It lists only: Authorize decides the call.
func (s *Service) Holds(c *protocol.Caller, rpc *transcode.Rpc) bool {
	held, ok := s.heldBy(c)
	if !ok {
		return false
	}
	bit, write := needBit(protocol.Needs(rpc))
	return write && held&bit != 0
}

// heldBy is every role the signed-in caller c holds, network-wide or on any glob; false
// with identity off, for a caller with no live session, or one whose credential is gone.
func (s *Service) heldBy(c *protocol.Caller) (p2p.RoleSet, bool) {
	if !s.on() || c == nil || !c.HasSession {
		return 0, false
	}
	idle, life := s.limits()
	cur, _ := s.session(c.Session, idle, life)
	if cur == nil {
		return 0, false
	}
	g, ok := s.log.Snapshot().Credential(cur.cred)
	if !ok {
		return 0, false
	}
	held := g.Roles
	for _, sc := range g.Scoped {
		held |= sc.Roles
	}
	return held, true
}

// Recheck says whether the caller of a call that is still running, by the session the
// gateway's metadata in ctx names, may still call the agent service: its session is live
// and fresh, its credential is still in the log, and it still holds admin network-wide.
// A long call, such as a dispatched agent run, asks it again while it runs, so a caller
// removed or demoted midway is stopped (RFC 0030). With identity off it answers nil.
func (s *Service) Recheck(ctx context.Context) error {
	_, admin, err := s.Standing(ctx)
	if err == nil && !admin {
		return errDenied
	}
	return err
}

// Standing is who the caller of ctx is and what it holds, for a read that a member may
// make of its own: the person, whether it holds admin network-wide, or why it holds
// nothing (no live fresh session, a credential no longer in the log, no member role).
// With identity off it answers no person and admin, as Recheck answers nil.
func (s *Service) Standing(ctx context.Context) (person string, admin bool, err error) {
	if !s.on() {
		return "", true, nil
	}
	cur, stale := s.current(ctx)
	if cur == nil {
		return "", false, errNoSession
	}
	g, ok := s.log.Snapshot().Credential(cur.cred)
	switch {
	case !ok:
		_, _ = s.sessions.end(cur.id)
		return "", false, errNoSession
	case stale:
		return "", false, errReauth
	case g.Roles&RoleAdmin != 0:
		return g.Person, true, nil
	case g.Roles&RoleMember == 0:
		return "", false, errDenied
	}
	return g.Person, false, nil
}

// adminRead is the fixed list of identity calls only an admin session may make, not a member
// on their own session: reads that show other people's invites, workloads and actions and the
// guardians who can recover the network, and two that also write, RekeyCA (an admin opens a
// rekey, redelegates) and CheckpointLog (an admin signs a checkpoint). The name stays for
// the reads it began with. A guardian's own signed step skips this check (rekeyByKey).
func adminRead(name protoreflect.Name) bool {
	switch name {
	case "ListInvites", "ListWorkloads", "ListAuditEvents", "ExportAuditEvents", "ListGuardians", "RekeyCA", "CheckpointLog":
		return true
	}
	return false
}

// adminOnly is the fixed list of services only an admin may call, reads included. The
// agent service runs models with the server's keys and keeps every prompt, tool call and
// answer in its run table, so a member may neither start a run nor read one. The decide
// service spends the same keys, may send a state to a hosted model and keeps a log of every
// call, so it is admin only too. The p2p
// service names this node's peer ID, addresses and peers in every network it is in, which
// links it across organizations (RFC 0034), so a member may not read it either. So are
// the debug service's GetNodeStats, the signed snapshot of what this node uses, and its
// agent traffic, which keeps what the agent service keeps for runs ahto did not start,
// and its agent session log, which keeps every MCP call a local agent made, and the
// efficiency report, which names every tool and model the local agents used.
func adminOnly(m protoreflect.MethodDescriptor) bool {
	switch m.Parent().FullName() {
	case agentService, decideService, p2pService:
		return true
	}
	switch m.FullName() {
	case nodeStats, agentTraffic, agentWatching, agentSessions, agentSessionGet, agentTurn, agentEfficiency:
		return true
	}
	return false
}

// open is the fixed list of identity methods a caller without a session may call.
func open(name protoreflect.Name) bool {
	return name == "CreateSignInChallenge" || name == "VerifySignIn" || name == "CreateOneTimeCode" || name == "AcceptInvite"
}

// local reports whether a call deals in the one-time code of `ahto ui`, which only a
// loopback caller may: minting it, or a sign-in that redeems it. The gateway hands req
// over as a dynamic message, so the oneof is read by name.
func local(name protoreflect.Name, req proto.Message) bool {
	if name == "CreateOneTimeCode" {
		return true
	}
	if name != "VerifySignIn" || req == nil {
		return false
	}
	m := req.ProtoReflect()
	fd := m.Descriptor().Fields().ByName("one_time_code")
	return fd != nil && m.Has(fd)
}

// yours reports whether a member's identity call names only that member: no other
// person_id, and only a session of its own to revoke.
func (s *Service) yours(person string, name protoreflect.Name, req proto.Message) bool {
	if p := field(req, "person_id"); p != "" && p != person {
		return false
	}
	if name != "RevokeSession" {
		return true
	}
	id, ok := parseID(field(req, "id"))
	if !ok {
		return true // the service answers InvalidArgument
	}
	n := (*s.sessions.all.Load())[id]
	return n == nil || n.person == person
}

// field is a string field of req by name, "" when it has none.
func field(req proto.Message, name protoreflect.Name) string {
	if req == nil {
		return ""
	}
	m := req.ProtoReflect()
	fd := m.Descriptor().Fields().ByName(name)
	if fd == nil || fd.Kind() != protoreflect.StringKind || fd.IsList() {
		return ""
	}
	return m.Get(fd).String()
}

// flag is a bool field of req by name, false when it has none.
func flag(req proto.Message, name protoreflect.Name) bool {
	if req == nil {
		return false
	}
	m := req.ProtoReflect()
	fd := m.Descriptor().Fields().ByName(name)
	return fd != nil && fd.Kind() == protoreflect.BoolKind && !fd.IsList() && m.Get(fd).Bool()
}

// pin sets the string field name of req to v.
func pin(req proto.Message, name protoreflect.Name, v string) {
	m := req.ProtoReflect()
	if fd := m.Descriptor().Fields().ByName(name); fd != nil && fd.Kind() == protoreflect.StringKind && !fd.IsList() {
		m.Set(fd, protoreflect.ValueOfString(v))
	}
}

// refused journals a call this node refused by rights and answers err.
func (s *Service) refused(m protoreflect.MethodDescriptor, person string, cred []byte, err error) error {
	s.note("call.denied", person, hex.EncodeToString(cred), string(m.FullName()), err)
	return err
}

// rekeyRequest is req as the generated type: the gateway hands Authorize a dynamic message.
func rekeyRequest(req proto.Message) *identityv1.RekeyCARequest {
	if r, ok := req.(*identityv1.RekeyCARequest); ok {
		return r
	}
	var r identityv1.RekeyCARequest
	if req != nil {
		if b, err := proto.Marshal(req); err == nil {
			_ = proto.Unmarshal(b, &r)
		}
	}
	return &r
}
