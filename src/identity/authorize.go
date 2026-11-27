package identity

import (
	"github.com/0x19/ahto/src/p2p"
	"github.com/0x19/ahto/src/protocol"
	"github.com/0x19/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The application roles the gateway reads, one bit each of a grant (RFC 0014). A
// network's method table names them the same way.
const (
	RoleAdmin  p2p.RoleSet = 1 << 0 // may call everything
	RoleMember p2p.RoleSet = 1 << 1 // reads, and its own sessions and credentials
)

// service is IdentityService's full name, as a method's parent names it.
const service protoreflect.FullName = "ahto.identity.v1.IdentityService"

var (
	errLease  = status.Error(codes.Unavailable, "the network authority is not reachable; remote calls wait for its lease")
	errDenied = status.Error(codes.PermissionDenied, "no grant of yours allows this call")
)

// Authorize is the gateway's default-deny check (protocol.Options.Authorize): the person a
// call runs as, or why it is refused. With identity off every call passes and the
// gateway's loopback rule is all there is. It takes no lock and allocates nothing on a
// call that passes.
func (s *Service) Authorize(c *protocol.Caller, rpc *transcode.Rpc, req proto.Message) (string, error) {
	if !s.on() {
		return "", nil
	}
	if (c == nil || !c.Loopback) && (s.lease == nil || !s.lease.Serving()) {
		return "", errLease
	}
	m := rpc.Method
	own := m.Parent().FullName() == service
	if own && open(m.Name()) {
		return "", nil
	}
	var cur *session
	if c != nil && c.HasSession {
		cur = s.sessions.get(c.Session, s.now(), s.idle())
	}
	if cur == nil {
		if s.Public && !own && protocol.ReadOnly(rpc) {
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
	roles := g.Roles
	if len(g.Scoped) > 0 {
		if repo := field(req, "repo"); repo != "" {
			for _, sc := range g.Scoped {
				if (protocol.Policy{Allow: []string{sc.Glob}}).Allows(repo) {
					roles |= sc.Roles
				}
			}
		}
	}
	switch {
	case roles&RoleAdmin != 0:
		return g.Person, nil
	case roles&RoleMember == 0:
		return "", errDenied
	case own && !s.yours(g.Person, m.Name(), req):
		return "", errDenied
	case protocol.ReadOnly(rpc) || (own && (m.Name() == "RevokeSession" || m.Name() == "AddCredential")):
		return g.Person, nil
	}
	return "", errDenied
}

// open is the fixed list of identity methods a caller without a session may call.
func open(name protoreflect.Name) bool {
	return name == "CreateSignInChallenge" || name == "VerifySignIn" || name == "AcceptInvite"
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
