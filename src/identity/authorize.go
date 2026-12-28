package identity

import (
	"context"
	"encoding/hex"
	"slices"
	"strings"
	"sync"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/internal/repoglob"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// service is IdentityService's full name, as a method's parent names it.
const service protoreflect.FullName = "ahto.identity.v1.IdentityService"

var (
	errLease = status.Error(codes.Unavailable, "the network authority is not reachable; remote calls wait for its lease")
	// errNotVoter is for a node outside authority.voters: only voters sign and answer lease
	// renewals, so it never holds a lease, however well the authority is reachable.
	errNotVoter = status.Error(codes.FailedPrecondition, "this node is not an authority voter, so it holds no lease and serves no remote calls; add its peer ID to authority.voters when the network is founded (p2p ca init), or call a voter")
	errDenied   = status.Error(codes.PermissionDenied, "no grant of yours allows this call")
	errYours    = status.Error(codes.PermissionDenied, "this call names another person: you may make it for yourself only")
	errLocal    = status.Error(codes.PermissionDenied, "the one-time code works over loopback only")
	errReauth   = status.Error(codes.Unauthenticated, "the session is idle past its limit: reauthenticate with its key")
	// errNotShared is a member's read of a repository the node does not share with the network
	// (RFC 0034), or of a call that spans repositories the node may not share.
	errNotShared = status.Error(codes.PermissionDenied, "this repository is not shared with your network (p2p.networks share)")
	// errNeverShared is a call from off this machine that reaches a repository on the node's
	// never_share list, whatever role the caller holds (RFC 0062).
	errNeverShared = status.Error(codes.PermissionDenied, "this repository is private to this node (never_share); it is not served to other callers; a call that names no repository can reach one, so name the one it is about")
	// errNoRecord is a read whose one record is about such a repository: the caller learns no more
	// than of a record that does not exist.
	errNoRecord = status.Error(codes.NotFound, "no such record")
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
	// Who the call ran as and the grant it relied on go to the call log (c.Note), refused
	// calls with no grant.
	allow := func(person, grant string) (string, error) {
		if journal {
			c.Note(person, grant)
		}
		return person, nil
	}
	deny := func(m protoreflect.MethodDescriptor, person string, cred []byte, err error) error {
		if journal {
			c.Note(person, "")
			return s.refused(m, person, cred, err)
		}
		return err
	}
	if !s.on() {
		return "", nil
	}
	if journal {
		c.Note("", "")
	}
	// A caller on this machine's socket (Caller.LocalSocket, no forwarding header, not a
	// listed proxy) is answered without the lease, as before allow_remote asked for the write
	// token as proof of locality: the lease keeps a remote caller's view of the group current,
	// and the session is still checked below (atlas/adr/0071).
	if !c.LocalSocket() && (s.lease == nil || !s.lease.Serving()) {
		if s.lease != nil && !s.lease.Voter() {
			return "", errNotVoter
		}
		return "", errLease
	}
	m := rpc.Method
	own := m.Parent().FullName() == service
	// The need the rpc declares (atlas/rfc/0047), lowered for a built-in function call. An rpc
	// that declares none, or whose option cannot be read, is decided as admin only.
	need := protocol.NeedFor(rpc, req, s.Builtin)
	if own && need == optionsv1.Need_NEED_PUBLIC {
		if !c.LocalSocket() && local(m.Name(), req) {
			return "", deny(m, "", nil, errLocal)
		}
		return allow("", protocol.NeedName(need))
	}
	if own && m.Name() == "RekeyCA" && s.rekeyByKey(rekeyRequest(req)) {
		return "", nil // a guardian's own key proves the step, no session (RFC 0014)
	}
	cur, stale := s.callerSession(c)
	if cur == nil {
		// A visitor of a public gateway may call what only reads and needs only read, and may
		// not ask for what is private: that needs admin, as below.
		if s.Public && !own && !protocol.AsksPrivate(req) && need == optionsv1.Need_NEED_READ && protocol.ChangesNothing(rpc, req, s.Builtin) {
			if s.barredCall(c, nil, 0, rpc, req) {
				return "", deny(m, "", nil, errNeverShared)
			}
			return allow("", "public")
		}
		return "", errNoSession
	}
	g, ok := s.log.Snapshot().Credential(cur.cred)
	if !ok {
		_, _ = s.sessions.end(cur.id, endKeyRemoved)
		return "", errNoSession
	}
	if own && idleOK(m.Name()) {
		return allow(g.Person, "session")
	}
	if stale {
		return "", errReauth
	}
	if own && m.Name() == "SignQuorumRequest" {
		// The guardian's signature is the authority, checked by the log against the set in
		// force; the caller only hands it in, so any live session may.
		return allow(g.Person, "session")
	}
	// A repository on the never_share list leaves this node by no role: not a scoped grant, not a
	// remote admin, not a member (atlas/rfc/0062). The owner on this machine is not held to it.
	if !own && s.barredCall(c, cur.cred, g.Roles, rpc, req) {
		return "", deny(m, g.Person, cur.cred, errNeverShared)
	}
	roles := g.Roles
	scopedMember := false // a scoped grant of member covers the repository the call reaches
	if len(g.Scoped) > 0 {
		// A scoped role holds for the repository the call will reach, so the glob is matched on
		// that repository's identity key, not on the text the caller wrote. A repo that does
		// not resolve to exactly one repository gets no scoped role.
		if repo := field(req, "repo"); repo != "" && s.Resolve != nil {
			if id, key, ok := s.Resolve(repo); ok {
				held := false
				for _, sc := range g.Scoped {
					if repoglob.Allow(sc.Glob, key) {
						roles |= sc.Roles
						scopedMember = scopedMember || sc.Roles&RoleMember != 0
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
	if len(g.Scoped) > 0 && need == optionsv1.Need_NEED_TASKS_WRITE {
		roles |= s.scopedForTask(g.Scoped, req)
	}
	// A read that asks for what is private to somebody else (the lessons of a role) needs
	// admin, whatever the rpc itself needs (atlas/rfc/0068).
	if roles&RoleAdmin == 0 && protocol.AsksPrivate(req) {
		return "", deny(m, g.Person, cur.cred, errNeeds(optionsv1.Need_NEED_ADMIN, roles))
	}
	// One rule for every rpc: admin may call everything; a write grant is met by its bit and
	// an allowed call of one is journaled, so the journal says who moved a task (D7); a read
	// by read; a session need by any grant, for the caller's own person; the rest, and an rpc
	// that declares nothing, by admin only.
	switch bit, write := needBit(need); {
	case write:
		if roles&(RoleAdmin|bit) == 0 {
			return "", deny(m, g.Person, cur.cred, errNeeds(need, roles))
		}
		// A task write that also files a forge issue (AddTask's issue_create) writes outside
		// the node with its credentials: that part needs admin (atlas/rfc/0047, chunk 1).
		if roles&RoleAdmin == 0 && flag(req, "issue_create") {
			return "", deny(m, g.Person, cur.cred, errNeeds(optionsv1.Need_NEED_ADMIN, roles))
		}
		// The task form setting (UpdateTask's mask path "form") decides what every agent's
		// writes under a root are held to: admin only (atlas/rfc/0067).
		if roles&RoleAdmin == 0 && m.FullName() == "ahto.task.v1.TaskService.UpdateTask" && maskNames(req, "form") {
			return "", deny(m, g.Person, cur.cred, errNeeds(optionsv1.Need_NEED_ADMIN, roles))
		}
		// Only a call that changes state is noted: the reads of runs.dispatch (ListRuns,
		// GetRun) are reads, and reads are not journaled (D7).
		if journal && !protocol.ReadOnly(rpc) {
			s.note("call.write", g.Person, hex.EncodeToString(cur.cred), string(m.FullName()), nil)
		}
		return allow(g.Person, relied(roles, need))
	case roles&RoleAdmin != 0:
		return allow(g.Person, "network.admin")
	case need == optionsv1.Need_NEED_NETWORK_READ && roles&RoleNetworkRead != 0:
		return allow(g.Person, protocol.NeedName(need))
	case need == optionsv1.Need_NEED_READ && roles&RoleMember != 0, need == optionsv1.Need_NEED_SESSION && roles != 0:
		if own && !s.yours(g.Person, m.Name(), req) {
			return "", deny(m, g.Person, cur.cred, errYours)
		}
		// A member's read of a repository goes only as far as the node's share list (RFC 0034):
		// a caller on this machine (with the write token
		// when allow_remote is on), an admin (above), a scoped member grant that covers the repository and a
		// credential on this node's own agent list (LocalAgents) are not held to it.
		if need == optionsv1.Need_NEED_READ && !own && !scopedMember && !c.IsLoopback() && !s.LocalAgents.Has(cur.cred) && !s.sharedRead(m, req) {
			return "", deny(m, g.Person, cur.cred, errNotShared)
		}
		return allow(g.Person, protocol.NeedName(need))
	}
	return "", deny(m, g.Person, cur.cred, errNeeds(need, roles))
}

// barredCall says whether a call that the node's own owner does not make must be refused for the
// never_share list (atlas/rfc/0062). It is refused when it names a barred repository, or a task,
// an artifact or a blob of one, anywhere in the request (asksBarred). While the lake holds a barred
// repository it is also refused when it is a free SQL query (RunQuery, StreamQuery: no filter can
// narrow SQL), or a read that leaves its repository field empty ("every repository") and either
// has no list of repositories' rows in its answer to filter (Redact) or picks one repository by a
// commit (picksOne). Every other call is served and its answer is filtered by Redact. A caller on
// this machine (Loopback) and a credential on this node's own agent list are the owner and are not
// held to it. With no list it costs one atomic load.
func (s *Service) barredCall(c *protocol.Caller, cred []byte, roles p2p.RoleSet, rpc *transcode.Rpc, req proto.Message) bool {
	if !s.Shares.Barring() || s.ownerCall(c, cred) {
		return false
	}
	m := rpc.Method
	if freeSQL[m.FullName()] {
		return s.holdsBarred()
	}
	if req == nil || s.Resolve == nil {
		return false
	}
	r := req.ProtoReflect()
	spans := false
	for _, fd := range repoFields(r.Descriptor()) {
		spans = spans || !fd.IsList() && r.Get(fd).String() == ""
	}
	if m.Parent().FullName() == taskService && (s.TaskRepo != nil || s.TaskRepos != nil) {
		for _, fd := range taskFields(r.Descriptor()) {
			spans = spans || r.Get(fd).String() == ""
		}
	}
	if s.asksBarred(r, seesPrivate(roles)) {
		return true
	}
	return spans && (picksOne(r) || !filterable(m.Output())) && protocol.ChangesNothing(rpc, req, s.Builtin) && s.holdsBarred()
}

// taskService is TaskService's full name: its requests name tasks, and a task has a repository.
const taskService protoreflect.FullName = "ahto.task.v1.TaskService"

// artifactPackage is the package of ArtifactService, whose writes no scoped grant covers.
const artifactPackage protoreflect.FullName = "ahto.artifact.v1"

// taskFields are the string fields of a task request that name a task.
func taskFields(d protoreflect.MessageDescriptor) []protoreflect.FieldDescriptor {
	var out []protoreflect.FieldDescriptor
	for _, name := range [...]protoreflect.Name{"id", "task_id", "root_id", "parent_id"} {
		if fd := d.Fields().ByName(name); fd != nil && fd.Kind() == protoreflect.StringKind && !fd.IsList() {
			out = append(out, fd)
		}
	}
	return out
}

// asksBarred says whether a request names something of a barred repository: in a field an answer
// can carry as well (rowBarred, nameLists), in one only a request has (askFields), or in a message
// it holds, at any depth. private is seesPrivate of the caller.
func (s *Service) asksBarred(m protoreflect.Message, private bool) bool {
	p := planOf(m.Descriptor())
	if s.rowBarred(m, p, nil) {
		return true
	}
	for _, names := range [...][]named{p.names, p.asks} {
		for _, f := range names {
			if !m.Has(f.fd) {
				continue
			}
			if !f.fd.IsList() {
				if s.barredAs(f.kind, m.Get(f.fd).String(), private) {
					return true
				}
				continue
			}
			for l, i := m.Get(f.fd).List(), 0; i < l.Len(); i++ {
				if s.barredAs(f.kind, l.Get(i).String(), private) {
					return true
				}
			}
		}
	}
	for _, fd := range p.below {
		if !m.Has(fd) {
			continue
		}
		if !fd.IsList() {
			if s.asksBarred(m.Get(fd).Message(), private) {
				return true
			}
			continue
		}
		for l, i := m.Get(fd).List(), 0; i < l.Len(); i++ {
			if s.asksBarred(l.Get(i).Message(), private) {
				return true
			}
		}
	}
	return false
}

// picksOne says whether a request picks a repository by a commit. A read that does and leaves its
// repository empty is about the one repository that has the commit, and its error can name it.
func picksOne(m protoreflect.Message) bool {
	for _, name := range [...]protoreflect.Name{"commit", "rev"} {
		if fd := stringField(m.Descriptor(), name); fd != nil {
			if v := m.Get(fd).String(); v != "" && v != "HEAD" {
				return true
			}
		}
	}
	return false
}

// nameKind is what a name in a call or an answer names.
type nameKind uint8

const (
	ofRepo     nameKind = iota // a repository: its name or id
	ofTaskRepo                 // a repository a task or its issue names, which may never have been in this lake
	ofTask                     // a task, a project (a root task) or a role ("project/name")
	ofArtifact                 // an artifact
	ofBlob                     // a stored blob: its sha256
	ofSkip                     // "name: reason", a repository a sync left out
	ofBuild                    // a build's repository, as openCached keeps it
)

// named is a field that holds a name, or a list of names, of one kind.
type named struct {
	fd   protoreflect.FieldDescriptor
	kind nameKind
}

// barredAs says whether a name belongs to a barred repository. private is seesPrivate of the
// caller, which only a blob is judged by; no answer is judged by its blobs.
func (s *Service) barredAs(k nameKind, name string, private bool) bool {
	switch k {
	case ofTaskRepo:
		return s.barredRepo(name)
	case ofTask:
		return s.barredTask(name)
	case ofArtifact:
		return s.ArtifactRepos != nil && s.anyBarred(s.ArtifactRepos(name))
	case ofBlob:
		return s.BlobBarred != nil && s.BlobBarred(name, private, s.barredRepo)
	case ofSkip:
		name, _, _ = strings.Cut(name, ": ")
	}
	return s.barredName(name)
}

// barredRepo is barredName for a repository a task's record holds by its id or its identity key: a
// linked issue's can be on the list without ever having been in this lake.
func (s *Service) barredRepo(ref string) bool {
	return s.Shares.Barred(ref) || s.barredName(ref)
}

// anyBarred says whether one of repos is barred. When they could not be read, it says yes.
func (s *Service) anyBarred(repos []string, err error) bool {
	return err != nil || slices.ContainsFunc(repos, s.barredRepo)
}

// barredTask says whether a task is about a barred repository: any of TaskRepos, or without it
// the one of TaskRepo. A role id is judged by its project. An unknown task or one with no
// repository is not barred.
func (s *Service) barredTask(id string) bool {
	id, _, _ = strings.Cut(id, "/")
	if s.TaskRepos != nil {
		return s.anyBarred(s.TaskRepos(id))
	}
	if s.TaskRepo == nil {
		return false
	}
	r, ok := s.TaskRepo(id)
	return ok && r != "" && s.barredName(r)
}

// ownerCall says whether the call is the node's own owner: a caller on this machine, or a
// credential on this node's agent list. Neither is held to never_share or the share list.
func (s *Service) ownerCall(c *protocol.Caller, cred []byte) bool {
	return c.IsLoopback() || (cred != nil && s.LocalAgents.Has(cred))
}

// holdsBarred says whether the lake holds rows of a repository on the never_share list, removed
// ones included until a gc takes their rows out. Without AnyRepoKey it assumes it does.
func (s *Service) holdsBarred() bool {
	return s.AnyRepoKey == nil || s.AnyRepoKey("", s.Shares.Barred)
}

// barredName says whether a repository name or id is one on the never_share list. A name that
// several repositories carry, or a removed one, is barred when any repository carrying it is, also
// after a gc. One that no repository ever carried is not.
func (s *Service) barredName(name string) bool {
	if name == "" || s.Resolve == nil {
		return false
	}
	if _, key, ok := s.Resolve(name); ok {
		return s.Shares.Barred(key)
	}
	return s.AnyRepoKey != nil && s.AnyRepoKey(name, s.Shares.Barred)
}

// repoFields are the string fields of a request that name repositories (a list for
// repositories), in the order sharedRead, barredCall and Redact read them.
func repoFields(d protoreflect.MessageDescriptor) []protoreflect.FieldDescriptor {
	var out []protoreflect.FieldDescriptor
	for _, name := range [...]protoreflect.Name{"repo", "repository", "repository_id", "repositories"} {
		if fd := d.Fields().ByName(name); fd != nil && fd.Kind() == protoreflect.StringKind {
			out = append(out, fd)
		}
	}
	return out
}

// Redact is protocol.Options.Redact: for a call the never_share list applies to (a caller off
// this machine and not on the agent list, on a node with a list) it returns the function that
// takes the records of barred repositories out of each answer, and nil otherwise. A record is
// about a barred repository when it, or a message it holds, carries an identity_key or a field of
// refFields that belongs to one. An element of a list is dropped, and so is a name in a list of
// names (nameLists), so one entry never refuses ListRepositories, WatchSnapshots, Search and the
// lists of tasks and activity. An answer that is itself such a record is refused as not found on a read, and comes
// back empty on a write, which has happened by then and must not read as failed. Totals and
// counts that a backend summed over every repository are not recomputed (atlas/rfc/0062).
// For a stream the function is returned with no list too, so a list set while it is open holds.
// The gateway gives it the details of the call's error as well, so an error follows these rules.
func (s *Service) Redact(c *protocol.Caller, rpc *transcode.Rpc) func(proto.Message) error {
	// A stream outlives the list it was opened under, so it always gets the function and asks
	// about the list for each message.
	stream := rpc.Streaming()
	if !s.on() || s.Shares == nil || !stream && !s.Shares.Barring() || rpc.Method.Parent().FullName() == service {
		return nil
	}
	var cred []byte
	if c != nil && c.HasSession {
		idle, life := s.limits()
		if cur, _ := s.session(c.Session, idle, life); cur != nil {
			cred = cur.cred
		}
	}
	if s.ownerCall(c, cred) {
		return nil
	}
	read := protocol.ReadOnly(rpc)
	edit := func(m proto.Message) error {
		if !s.scrub(m.ProtoReflect(), map[nameKey]bool{}) {
			return nil
		}
		if read {
			return errNoRecord
		}
		proto.Reset(m)
		return nil
	}
	if !stream {
		return edit
	}
	return func(m proto.Message) error {
		if !s.Shares.Barring() {
			return nil
		}
		return edit(m)
	}
}

// nameKey is a name one answer carries.
type nameKey struct {
	kind nameKind
	name string
}

// scrub says whether m is about a barred repository: its own fields (rowBarred) or those of a
// message it holds, at any depth. It drops the elements that are from the lists below m. seen
// caches the answer for each name, since one answer names a repository many times. What a Task is
// judged as also goes into seen under its id: it holds for the tasks below it, and a list has a
// parent before its children, so they are judged without asking the store.
func (s *Service) scrub(m protoreflect.Message, seen map[nameKey]bool) bool {
	p := planOf(m.Descriptor())
	barred := s.scrubPlanned(m, p, seen)
	if p.self != nil {
		if id := m.Get(p.self).String(); id != "" {
			seen[nameKey{ofTask, id}] = barred
		}
	}
	return barred
}

func (s *Service) scrubPlanned(m protoreflect.Message, p *scrubPlan, seen map[nameKey]bool) bool {
	if s.rowBarred(m, p, seen) {
		return true
	}
	for _, fd := range p.one {
		if m.Has(fd) && s.scrub(m.Get(fd).Message(), seen) {
			return true
		}
	}
	for _, fd := range p.unbuilt {
		if !m.Has(fd) {
			continue
		}
		sub := m.Get(fd).Message()
		q := *planOf(sub.Descriptor())
		q.builds = nil
		if s.scrubPlanned(sub, &q, seen) {
			return true
		}
	}
	for _, f := range p.lists {
		if !m.Has(f.fd) {
			continue
		}
		l := m.Get(f.fd).List()
		var kept []protoreflect.Value // allocated at the first drop
		for i := 0; i < l.Len(); i++ {
			e := l.Get(i)
			if s.scrub(e.Message(), seen) {
				if f.part {
					return true
				}
				if kept == nil {
					kept = make([]protoreflect.Value, 0, l.Len()-1)
					for j := 0; j < i; j++ {
						kept = append(kept, l.Get(j))
					}
				}
				continue
			}
			if kept != nil {
				kept = append(kept, e)
			}
		}
		if kept != nil {
			out := m.Mutable(f.fd).List()
			out.Truncate(0)
			for _, e := range kept {
				out.Append(e)
			}
			if f.whole && len(kept) == 0 {
				return true
			}
		}
	}
	for _, f := range p.names {
		if m.Has(f.fd) {
			s.scrubNames(m.Mutable(f.fd).List(), f.kind, seen)
		}
	}
	return false
}

// scrubNames takes the names that belong to barred repositories out of a list of names.
func (s *Service) scrubNames(l protoreflect.List, kind nameKind, seen map[nameKey]bool) {
	n := 0
	for i := 0; i < l.Len(); i++ {
		v := l.Get(i)
		if s.barredCached(seen, kind, v.String()) {
			continue
		}
		if n < i {
			l.Set(n, v)
		}
		n++
	}
	l.Truncate(n)
}

// rowBarred says whether the fields of one message put it in a barred repository: its
// identity_key is on the list, or a field of refFields belongs to a repository that is. seen may
// be nil: then nothing is cached.
func (s *Service) rowBarred(e protoreflect.Message, p *scrubPlan, seen map[nameKey]bool) bool {
	if p.key != nil && s.Shares.Barred(e.Get(p.key).String()) {
		return true
	}
	for _, f := range p.builds {
		if f.text != nil && e.Get(f.text).String() == "" || !s.Shares.Barring() {
			continue
		}
		from := e.Get(f.from).List()
		if from.Len() == 0 {
			return true
		}
		for i := range from.Len() {
			if !s.openCached(seen, from.Get(i).String()) {
				return true
			}
		}
	}
	for _, f := range p.refs {
		if v := e.Get(f.fd).String(); v != "" && s.barredCached(seen, f.kind, v) {
			return true
		}
	}
	if p.info != nil {
		md := e.Get(p.info).Map()
		for _, key := range infoRepos {
			v := md.Get(protoreflect.ValueOfString(key).MapKey())
			if !v.IsValid() { // not there
				continue
			}
			for name := range strings.SplitSeq(v.String(), ",") {
				if name != "" && s.barredCached(seen, ofRepo, name) {
					return true
				}
			}
		}
	}
	return false
}

// OpenRepository says whether what a record names as its repository, by the lake's id, may reach
// a caller whose answers Redact edits. It is the judgement Redact makes, for a backend that has to
// make it before it counts, searches or pages (protocol.Filtered).
func (s *Service) OpenRepository(id string) bool { return s.openCached(nil, id) }

// openCached says whether ref is a repository the lake holds that is not on the list, asked
// once for each name of an answer. No name, and one the lake no longer holds, are not.
func (s *Service) openCached(seen map[nameKey]bool, ref string) bool {
	k := nameKey{ofBuild, ref}
	barred, ok := seen[k]
	if !ok {
		barred = true
		if ref != "" && s.Resolve != nil {
			if _, key, held := s.Resolve(ref); held {
				barred = s.Shares.Barred(key)
			}
		}
		if seen != nil {
			seen[k] = barred
		}
	}
	return !barred
}

// barredCached is barredAs, asked once for each name of an answer.
func (s *Service) barredCached(seen map[nameKey]bool, kind nameKind, name string) bool {
	if seen == nil {
		return s.barredAs(kind, name, false)
	}
	k := nameKey{kind, name}
	b, ok := seen[k]
	if !ok {
		b = s.barredAs(kind, name, false)
		seen[k] = b
	}
	return b
}

// scrubPlan is what scrub and asksBarred read of one message type: the fields that name something
// of a repository, the lists of such names, and the message fields below which one can be named.
// The rest of an answer is never visited.
type scrubPlan struct {
	key   protoreflect.FieldDescriptor
	self  protoreflect.FieldDescriptor // a Task's id
	refs  []named
	one   []protoreflect.FieldDescriptor
	lists []scrubList
	names []named
	// Read in requests only: askFields, and the message fields below which one, or a name an
	// answer has too, can be.
	asks  []named
	below []protoreflect.FieldDescriptor
	// The repositories a record of a service's text must name (buildRecords).
	builds []buildRef
	// Single messages judged as any other, but not by buildRecords.
	unbuilt []protoreflect.FieldDescriptor
	// The metadata of an error's ErrorInfo, a map: infoRepos are its keys that name repositories.
	info protoreflect.FieldDescriptor
}

// infoRepos are the keys of an ErrorInfo's metadata that name a repository, or several with a
// comma between them (source's repoStatus and ambiguousStatus).
var infoRepos = [...]string{"repo", "repository", "candidates"}

type buildRef struct {
	from protoreflect.FieldDescriptor
	text protoreflect.FieldDescriptor // nil, or the field the name is only needed with
}

// buildRecords are the records that carry what a running service said, by the list of the
// repositories that hold the commit it was built from. While there is a list, one that names none is
// barred, as what it says cannot be judged, and so is one that names one the lake does not hold or
// that is barred (atlas/rfc/0062). A second field is needed only when the text field it goes with is
// set.
var buildRecords = map[protoreflect.FullName][][2]protoreflect.Name{
	"ahto.debug.v1.TraceSummary":          {{"built_from", ""}, {"error_built_from", "error_message"}},
	"ahto.debug.v1.CrashSummary":          {{"built_from", ""}},
	"ahto.debug.v1.Span":                  {{"built_from", ""}},
	"ahto.debug.v1.LogRecord":             {{"built_from", ""}},
	"ahto.debug.v1.Probe":                 {{"built_from", ""}},
	"ahto.debug.v1.GetProbeSitesResponse": {{"built_from", ""}},
	"ahto.debug.v1.Build":                 {{"built_from", ""}},
}

type scrubList struct {
	fd   protoreflect.FieldDescriptor
	part bool // recordParts: a barred element bars the message that holds the list
	// whole is recordWholes: the message is barred when every element was.
	whole bool
}

// recordParts are the lists whose elements are parts of one record and not records of their own.
// A crash without the frames of a barred repository would still show its panic and raw text.
var recordParts = map[protoreflect.FullName]bool{
	"ahto.debug.v1.Goroutine.frames":        true,
	"ahto.debug.v1.GoroutineGroup.frames":   true,
	"ahto.debug.v1.GetCrashResponse.groups": true,
	"ahto.debug.v1.GetTraceResponse.spans":  true,
	"ahto.debug.v1.GetTraceResponse.logs":   true,
}

// recordWholes are the lists that are all their record is about: a service with no build left to
// show would still show its name.
var recordWholes = map[protoreflect.FullName]bool{
	"ahto.debug.v1.Target.builds": true,
}

// scrubPlans is keyed by descriptor and not by name: a message only takes the field descriptors
// of its own type, and a generated and a dynamic message of one name have different ones.
var scrubPlans sync.Map // protoreflect.MessageDescriptor -> *scrubPlan

func planOf(d protoreflect.MessageDescriptor) *scrubPlan {
	if v, ok := scrubPlans.Load(d); ok {
		return v.(*scrubPlan)
	}
	p := &scrubPlan{key: stringField(d, "identity_key"), refs: refFields(d), names: nameLists(d), asks: askFields(d)}
	if d.FullName() == taskService.Parent().Append("Task") {
		p.self = stringField(d, "id")
	}
	if d.FullName() == "google.rpc.ErrorInfo" {
		p.info = d.Fields().ByName("metadata")
	}
	for _, f := range buildRecords[d.FullName()] {
		ref := buildRef{from: d.Fields().ByName(f[0])}
		if f[1] != "" {
			ref.text = stringField(d, f[1])
		}
		p.builds = append(p.builds, ref)
	}
	for i := 0; i < d.Fields().Len(); i++ {
		fd := d.Fields().Get(i)
		if fd.IsMap() || fd.Message() == nil {
			continue
		}
		names := namesRepo(fd.Message(), map[protoreflect.FullName]bool{})
		if names || asksRepo(fd.Message(), map[protoreflect.FullName]bool{}) {
			p.below = append(p.below, fd)
		}
		if !names {
			continue
		}
		if fd.FullName() == agentSpan {
			p.unbuilt = append(p.unbuilt, fd)
		} else if fd.IsList() {
			p.lists = append(p.lists, scrubList{fd: fd, part: recordParts[fd.FullName()], whole: recordWholes[fd.FullName()]})
		} else {
			p.one = append(p.one, fd)
		}
	}
	v, _ := scrubPlans.LoadOrStore(d, p)
	return v.(*scrubPlan)
}

// agentSpan is made from an agent's traffic and not from what a service sent, so it has no build
// to name. What it does name is judged as anywhere.
const agentSpan protoreflect.FullName = "ahto.debug.v1.GetAgentTurnResponse.span"

// stringField is d's single string field of that name, or nil.
func stringField(d protoreflect.MessageDescriptor, name protoreflect.Name) protoreflect.FieldDescriptor {
	if fd := d.Fields().ByName(name); fd != nil && fd.Kind() == protoreflect.StringKind && !fd.IsList() {
		return fd
	}
	return nil
}

// refFields are d's single fields that name a repository, or a task or an artifact of one: the
// repoFields and task_id everywhere, and in the packages of tasks and artifacts the ends of a
// link, a parent, a project and an artifact's id. A record is judged by every one of them. A
// Task carries its repository and its issue, and its parent_id stands for the tasks above it
// (every answer that holds a Task fills them), so its own id is not here. A repository there is
// judged as barredTask judges it, so a task and those below it get one verdict.
func refFields(d protoreflect.MessageDescriptor) []named {
	var out []named
	repo := ofRepo
	if d.ParentFile().Package() == taskService.Parent() {
		repo = ofTaskRepo
	}
	for _, fd := range repoFields(d) {
		if !fd.IsList() {
			out = append(out, named{fd, repo})
		}
	}
	out = addNamed(out, d, ofTask, "task_id")
	switch d.ParentFile().Package() {
	case taskService.Parent():
		out = addNamed(out, d, ofTask, "from_id", "to_id", "project", "parent", "parent_id")
	case artifactPackage:
		out = addNamed(out, d, ofTask, "project")
		out = addNamed(out, d, ofArtifact, "artifact_id")
	}
	return out
}

// askFields are the fields that name such a thing in a request and something else, or nothing, in
// an answer: an artifact request's id is an artifact, an answer's is its own row.
func askFields(d protoreflect.MessageDescriptor) []named {
	switch d.ParentFile().Package() {
	case taskService.Parent():
		return addNamed(nil, d, ofTask, "id", "root_id", "before_id", "after_id")
	case artifactPackage:
		out := addNamed(nil, d, ofArtifact, "id", "artifact")
		if d.Name() == "PutBlobRequest" { // it brings the bytes: only its project is judged
			return out
		}
		return addNamed(out, d, ofBlob, "sha256")
	}
	if fd := d.Fields().ByName("repos"); fd != nil && fd.Kind() == protoreflect.StringKind {
		return []named{{fd, ofRepo}}
	}
	return nil
}

func addNamed(out []named, d protoreflect.MessageDescriptor, kind nameKind, names ...protoreflect.Name) []named {
	for _, name := range names {
		if fd := stringField(d, name); fd != nil {
			out = append(out, named{fd, kind})
		}
	}
	return out
}

// syncSkipped is the list of repositories a version sync left out, each with its reason.
const syncSkipped protoreflect.FullName = "ahto.deps.v1.SyncVersionsResponse.skipped"

// nameLists are d's lists of names of repositories or of tasks.
func nameLists(d protoreflect.MessageDescriptor) []named {
	var out []named
	for i := 0; i < d.Fields().Len(); i++ {
		fd := d.Fields().Get(i)
		if fd.Kind() != protoreflect.StringKind || !fd.IsList() {
			continue
		}
		switch name := fd.Name(); {
		case name == "repositories" || name == "partial_repos":
			out = append(out, named{fd, ofRepo})
		case name == "task_ids" || name == "cycle_ids" || name == "waits_for":
			out = append(out, named{fd, ofTask})
		case fd.FullName() == syncSkipped:
			out = append(out, named{fd, ofSkip})
		}
	}
	return out
}

// namesRepo says whether d, or a message below it, has a field that names a repository, or is one of
// buildRecords.
func namesRepo(d protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool) bool {
	if seen[d.FullName()] {
		return false
	}
	seen[d.FullName()] = true
	if stringField(d, "identity_key") != nil || len(refFields(d)) > 0 || len(nameLists(d)) > 0 || len(buildRecords[d.FullName()]) > 0 {
		return true
	}
	for i := 0; i < d.Fields().Len(); i++ {
		if fd := d.Fields().Get(i); !fd.IsMap() && fd.Message() != nil && namesRepo(fd.Message(), seen) {
			return true
		}
	}
	return false
}

// asksRepo says whether d, or a message below it, has one of askFields.
func asksRepo(d protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool) bool {
	if seen[d.FullName()] {
		return false
	}
	seen[d.FullName()] = true
	if len(askFields(d)) > 0 {
		return true
	}
	for i := 0; i < d.Fields().Len(); i++ {
		if fd := d.Fields().Get(i); !fd.IsMap() && fd.Message() != nil && asksRepo(fd.Message(), seen) {
			return true
		}
	}
	return false
}

// filterable says whether Redact can narrow the answer of a call: it holds, at any depth, a list
// whose elements name a repository (namesRepo, which scrub's plan is made with too). An answer
// that is not (a count, a list of authors) cannot be narrowed to the repositories the
// caller may see, so a read that leaves its repository empty is refused instead.
func filterable(d protoreflect.MessageDescriptor) bool {
	if v, ok := filterableCache.Load(d.FullName()); ok {
		return v.(bool)
	}
	got := carriesRepos(d, map[protoreflect.FullName]bool{})
	filterableCache.Store(d.FullName(), got)
	return got
}

var filterableCache sync.Map // protoreflect.FullName -> bool

func carriesRepos(d protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool) bool {
	if seen[d.FullName()] {
		return false
	}
	seen[d.FullName()] = true
	for i := 0; i < d.Fields().Len(); i++ {
		fd := d.Fields().Get(i)
		if fd.IsMap() || (fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind) {
			continue
		}
		if fd.IsList() && namesRepo(fd.Message(), map[protoreflect.FullName]bool{}) || carriesRepos(fd.Message(), seen) {
			return true
		}
	}
	return false
}

// freeSQL names the reads that run the caller's SQL over every repository's views. No filter can
// narrow what SQL reads, so while the lake holds a never_share repository a remote caller is
// refused them (atlas/rfc/0062).
var freeSQL = map[protoreflect.FullName]bool{
	"ahto.source.v1.SourceService.RunQuery":    true,
	"ahto.source.v1.SourceService.StreamQuery": true,
}

// spansRepos names the reads that answer across repositories whatever their request says: the
// list, the free query and the folder and snapshot feeds. A member reaches them only if the
// node shares everything, which a glob cannot say here, so a member is refused them (RFC 0034).
var spansRepos = map[protoreflect.FullName]bool{
	"ahto.source.v1.SourceService.ListRepositories": true,
	"ahto.source.v1.SourceService.RunQuery":         true,
	"ahto.source.v1.SourceService.StreamQuery":      true,
	"ahto.source.v1.SourceService.ListFolders":      true,
	"ahto.source.v1.SourceService.WatchSnapshots":   true,
}

// nodeReads names the reads a remote member may make without naming a repository: they answer
// about the node itself and carry no repository data (RFC 0034). Every other read needs a
// repository the node shares.
var nodeReads = map[protoreflect.FullName]bool{
	"ahto.base.v1.BaseService.Ping":                       true,
	"ahto.base.v1.BaseService.GetInfo":                    true,
	"ahto.base.v1.BaseService.ListServices":               true,
	"ahto.base.v1.BaseService.WatchStatus":                true,
	"ahto.identity.v1.IdentityService.GetAuthorityStatus": true,
}

// sharedRead says whether a member whose read rests on the network-wide member role alone may
// make this call: it is one of nodeReads, or it names repositories (the repo, repository and
// repository_id fields, and every entry of repositories) that each resolve to one repository
// the node shares with the network for read (Shares.Allows). An empty naming field spans
// repositories and a call that names none is refused. The fields are then set to the
// repositories' ids, as for a scoped role, so the call is served for the repositories that
// were checked.
func (s *Service) sharedRead(m protoreflect.MethodDescriptor, req proto.Message) bool {
	if nodeReads[m.FullName()] {
		return true
	}
	if spansRepos[m.FullName()] || req == nil {
		return false
	}
	r := req.ProtoReflect()
	named := false
	for _, fd := range repoFields(r.Descriptor()) {
		if fd.IsList() {
			l := r.Get(fd).List()
			for i := 0; i < l.Len(); i++ {
				id, ok := s.shared(l.Get(i).String())
				if !ok {
					return false
				}
				l.Set(i, protoreflect.ValueOfString(id))
				named = true
			}
			continue
		}
		id, ok := s.shared(r.Get(fd).String())
		if !ok {
			return false
		}
		pin(req, fd.Name(), id)
		named = true
	}
	return named
}

// shared resolves a repository name to its id when it resolves to one repository that the
// node shares with the network for read.
func (s *Service) shared(name string) (id string, ok bool) {
	if name == "" || s.Resolve == nil {
		return "", false
	}
	id, key, ok := s.Resolve(name)
	if !ok || !s.Shares.Allows(s.Network, key, p2p.AccessRead) {
		return "", false
	}
	return id, true
}

// relied is the grant an allowed write relied on: network.admin when the caller holds it,
// else the need's own grant.
func relied(roles p2p.RoleSet, need optionsv1.Need) string {
	if roles&RoleAdmin != 0 {
		return "network.admin"
	}
	return protocol.NeedName(need)
}

// scopedForTask is the roles a scoped grant gives a task write: the roles of the grants whose
// glob matches the identity key of every repository the write touches, so a grant on a
// repository holds for that repository's tasks and no other's (atlas/rfc/0047, D3). The
// repositories are those of the tasks the request names (id, task_id, from_id, to_id,
// parent_id), read from the task itself and not from what the caller says, and the
// repository_id and the issue's repo the request sets (AddTask, UpdateTask's task). A task with no repository, an
// unknown task, a repository that does not resolve and a write that names none give nothing:
// only a network-wide grant covers them.
func (s *Service) scopedForTask(scoped []p2p.Scope, req proto.Message) p2p.RoleSet {
	if s.TaskRepo == nil || s.Resolve == nil || req == nil {
		return 0
	}
	// An artifact is project state, not a task: the scope of a grant is a repository's tasks,
	// and no artifact request is read as a task id (the id of an artifact request is an
	// artifact's, and a task id put there must not pass). Only a network-wide grant writes
	// artifacts (atlas/rfc/0066, phase 2).
	if req.ProtoReflect().Descriptor().ParentFile().Package() == artifactPackage {
		return 0
	}
	// A scoped caller may not clear a task's repository: UpdateTask naming repository_id in
	// its mask with an empty one would move the task out of every scope. PermissionDenied
	// (the caller lacks the right for this write), so only a network-wide writer may.
	if maskNames(req, "repository_id") && field(req, "task", "repository_id") == "" {
		return 0
	}
	var repos []string
	for _, name := range []protoreflect.Name{"id", "task_id", "from_id", "to_id", "parent_id"} {
		if v := field(req, name); v != "" {
			r, ok := s.TaskRepo(v)
			if !ok || r == "" {
				return 0
			}
			repos = append(repos, r)
		}
	}
	for _, v := range []string{field(req, "repository_id"), field(req, "task", "repository_id")} {
		if v != "" {
			repos = append(repos, v)
		}
	}
	// The issue a task is linked to is acted on with the node's credentials (the issue sync
	// comments on it and closes it), so its repository must be in scope too. One that does not
	// resolve fails closed in the loop below.
	for _, r := range []string{field(req, "issue", "repo"), field(req, "task", "issue", "repo")} {
		if r != "" {
			repos = append(repos, r)
		}
	}
	if len(repos) == 0 {
		return 0
	}
	common := ^p2p.RoleSet(0)
	for _, r := range repos {
		_, key, ok := s.Resolve(r)
		if !ok {
			return 0
		}
		var held p2p.RoleSet
		for _, sc := range scoped {
			if repoglob.Allow(sc.Glob, key) {
				held |= sc.Roles
			}
		}
		common &= held
	}
	// The write is then served for the repository that was checked: the repository_id of
	// AddTask or of UpdateTask's task becomes its id, as a repo field does, so a later alias
	// change cannot move the task's scope.
	if common != 0 {
		s.pinRepository(req, "repository_id")
		s.pinRepository(nestedMsg(req, "task"), "repository_id")
	}
	return common
}

// MayWriteTask says whether the caller of ctx may write the task id, by the rule the task
// service's writes meet: admin, a network-wide tasks.write, or a scoped one whose glob
// matches the task's repository (scopedForTask). With identity off every caller may. The
// agent service asks it before it ties a run to a task.
func (s *Service) MayWriteTask(ctx context.Context, id string) bool {
	if !s.on() {
		return true
	}
	cur, stale := s.current(ctx)
	if cur == nil || stale {
		return false
	}
	g, ok := s.log.Snapshot().Credential(cur.cred)
	if !ok {
		return false
	}
	if seesPrivate(g.Roles) {
		return true
	}
	return s.scopedForTask(g.Scoped, &taskv1.GetTaskRequest{Id: id})&RoleTasksWrite != 0
}

// seesPrivate says whether network-wide roles show private artifacts: admin or tasks.write.
func seesPrivate(roles p2p.RoleSet) bool { return roles&(RoleAdmin|RoleTasksWrite) != 0 }

// MayReadBlob says whether the never_share list lets the gateway caller of ctx have blob sha, by
// the rule of a GetBlob call. The task server asks it for a picture it adds to another answer.
func (s *Service) MayReadBlob(ctx context.Context, sha string) bool {
	if !s.on() || !s.Shares.Barring() {
		return true
	}
	c := protocol.CallerOf(ctx)
	var cred []byte
	private := false
	if c != nil && c.HasSession {
		idle, life := s.limits()
		if cur, stale := s.session(c.Session, idle, life); cur != nil && !stale {
			if g, ok := s.log.Snapshot().Credential(cur.cred); ok {
				cred, private = cur.cred, seesPrivate(g.Roles)
			}
		}
	}
	return s.ownerCall(c, cred) || !s.barredAs(ofBlob, sha, private)
}

// MayReadRepo says whether the gateway caller of ctx may be shown what this node asks another
// service about the repository name, which its own token may read past what the caller may
// see (GetPulls, atlas/rfc/0071). The node's own owner may for any name, as may an admin on a
// node with no never_share list; every other caller only when the lake holds the repository
// and never_share does not list it. now is the name the service gives the repository after a
// rename, or empty: the lake need not hold it, but never_share may not list it either.
func (s *Service) MayReadRepo(ctx context.Context, name, now string) bool {
	if !s.on() {
		return true
	}
	c := protocol.CallerOf(ctx)
	var cred []byte
	admin := false
	if c != nil && c.HasSession {
		idle, life := s.limits()
		if cur, stale := s.session(c.Session, idle, life); cur != nil && !stale {
			if g, ok := s.log.Snapshot().Credential(cur.cred); ok {
				cred, admin = cur.cred, g.Roles&RoleAdmin != 0
			}
		}
	}
	if s.ownerCall(c, cred) || admin && !s.Shares.Barring() {
		return true
	}
	if s.Resolve == nil {
		return false
	}
	_, key, held := s.Resolve(name)
	return held && !s.Shares.Barred(key) && !s.barredName(name) && (now == "" || !s.Shares.Barred(now) && !s.barredName(now))
}

// idleOK is the identity rpcs a session may call after it went idle: it reads what the
// session is and ends it, nothing else.
func idleOK(name protoreflect.Name) bool { return name == "GetSession" || name == "SignOut" }

// Hide says whether MCP's tools/list leaves rpc out for c (protocol.Options.Hide): with
// identity on, for a signed-in caller whose grants, network-wide or on any glob, do not
// meet what rpc declares it needs (atlas/rfc/0047, D6). Only a write grant or admin need
// hides a tool. It hides only, and journals nothing: Authorize decides the call.
func (s *Service) Hide(c *protocol.Caller, rpc *transcode.Rpc) bool {
	held, ok := s.heldBy(c)
	if !ok {
		return false
	}
	if protocol.LowersToRead(rpc) {
		return false // a built-in call needs only read, which the request decides
	}
	need := protocol.Needs(rpc)
	bit, write := needBit(need)
	if rb, ok := readBit(need); ok {
		bit, write = rb, true
	}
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

// Grants names the grants the caller of ctx holds, for GetInfo (atlas/rfc/0047, P5): those
// of its credential network-wide and on any glob, in table order, every grant for an
// admin. Empty with identity off, with no live session, and for a credential no longer in
// the log. It reads the log, not the call: it is no check.
func (s *Service) Grants(ctx context.Context) []string {
	if !s.on() {
		return nil
	}
	cur, stale := s.current(ctx)
	if cur == nil || stale {
		return nil
	}
	g, ok := s.log.Snapshot().Credential(cur.cred)
	if !ok {
		return nil
	}
	held := g.Roles
	for _, sc := range g.Scoped {
		held |= sc.Roles
	}
	if held&RoleAdmin != 0 {
		held = ^p2p.RoleSet(0)
	}
	return grantNames(held)
}

// MayListRepositories says whether the caller of ctx may list repositories, as Authorize
// decides ListRepositories (a read with no repository named): identity off, a public
// gateway, or a live fresh session whose credential holds admin network-wide, or holds
// member network-wide on this machine with the write token (a member elsewhere reads only the
// repositories the node shares, and a scoped role alone does not, as no repository is
// named). It reads the log and journals
// nothing: protocol.Options.NamesVisible uses it to leave repository names out of the build
// record for an anonymous caller.
func (s *Service) MayListRepositories(ctx context.Context) bool {
	if !s.on() || s.Public {
		return true
	}
	cur, stale := s.current(ctx)
	if cur == nil || stale {
		return false
	}
	g, ok := s.log.Snapshot().Credential(cur.cred)
	if !ok {
		return false
	}
	return g.Roles&RoleAdmin != 0 || g.Roles&RoleMember != 0 && (protocol.CallerOf(ctx).IsLoopback() || protocol.FromGateway(ctx, protocol.MDLoopback) == "1" || s.LocalAgents.Has(cur.cred))
}

// Recheck says whether the caller of a call that is still running, by the session the
// gateway's metadata in ctx names, may still call the agent service: its session is live
// and fresh, its credential is still in the log, and it still holds admin network-wide.
// A long call, such as a dispatched agent run, asks it again while it runs, so a caller
// removed or demoted midway is stopped (RFC 0030). It stays admin only: the call it
// guards, AgentService.Dispatch, is the one a peer makes with the node's key and declares
// network.admin (atlas/rfc/0047). With identity off it answers nil.
func (s *Service) Recheck(ctx context.Context) error {
	_, admin, err := s.Standing(ctx)
	if err == nil && !admin {
		return errDenied
	}
	return err
}

// Standing is who the caller of ctx is and what it holds, for a read that a member or a
// runs.dispatch holder may make of its own: the person, whether it holds admin
// network-wide, or why it holds nothing (no live fresh session, a credential no longer in
// the log, neither read nor runs.dispatch). With identity off it answers no person and
// admin, as Recheck answers nil.
func (s *Service) Standing(ctx context.Context) (person string, admin bool, err error) {
	if !s.on() {
		return "", true, nil
	}
	person, roles, err := s.standing(ctx)
	switch {
	case err != nil:
		return "", false, err
	case roles&RoleAdmin != 0:
		return person, true, nil
	case roles&(RoleMember|RoleRunsDispatch) == 0:
		return "", false, errDenied
	}
	return person, false, nil
}

// standing is the person of the live fresh session of ctx and the roles its credential
// holds network-wide, or why there is none. Identity must be on.
func (s *Service) standing(ctx context.Context) (string, p2p.RoleSet, error) {
	cur, stale := s.current(ctx)
	if cur == nil {
		return "", 0, errNoSession
	}
	g, ok := s.log.Snapshot().Credential(cur.cred)
	switch {
	case !ok:
		_, _ = s.sessions.end(cur.id, endKeyRemoved)
		return "", 0, errNoSession
	case stale:
		return "", 0, errReauth
	}
	return g.Person, g.Roles, nil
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

// fieldAt is the value and descriptor of the field at path in req: every name but the last is
// a singular message field that is set, the last is any singular field. It fails closed, a nil
// descriptor, for a nil req, an empty path, a missing field, a list, a map, a message that is
// not set and a step through a field that is not a message.
func fieldAt(req proto.Message, path ...protoreflect.Name) (protoreflect.Value, protoreflect.FieldDescriptor) {
	if req == nil || len(path) == 0 {
		return protoreflect.Value{}, nil
	}
	m := req.ProtoReflect()
	for i, name := range path {
		fd := m.Descriptor().Fields().ByName(name)
		if fd == nil || fd.IsList() || fd.IsMap() {
			return protoreflect.Value{}, nil
		}
		if i == len(path)-1 {
			return m.Get(fd), fd
		}
		if fd.Kind() != protoreflect.MessageKind || !m.Has(fd) {
			return protoreflect.Value{}, nil
		}
		m = m.Get(fd).Message()
	}
	return protoreflect.Value{}, nil
}

// field is the string field at path in req (one name, or message fields leading to it), ""
// when there is none.
func field(req proto.Message, path ...protoreflect.Name) string {
	if v, fd := fieldAt(req, path...); fd != nil && fd.Kind() == protoreflect.StringKind {
		return v.String()
	}
	return ""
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

// maskNames says whether the update_mask of req names path.
func maskNames(req proto.Message, path string) bool {
	mm := nestedMsg(req, "update_mask")
	if mm == nil {
		return false
	}
	mask, ok := mm.(*fieldmaskpb.FieldMask)
	if !ok {
		b, err := proto.Marshal(mm)
		if err != nil {
			return false
		}
		mask = &fieldmaskpb.FieldMask{}
		if proto.Unmarshal(b, mask) != nil {
			return false
		}
	}
	return slices.Contains(mask.GetPaths(), path)
}

// nestedMsg is the message field name of req, nil when there is none.
func nestedMsg(req proto.Message, name protoreflect.Name) proto.Message {
	v, fd := fieldAt(req, name)
	if fd == nil || fd.Kind() != protoreflect.MessageKind || !req.ProtoReflect().Has(fd) {
		return nil
	}
	return v.Message().Interface()
}

// pinRepository sets the repository field name of req, when it names one that resolves, to
// its id: the one place a scoped write's repository is pinned.
func (s *Service) pinRepository(req proto.Message, name protoreflect.Name) {
	if req == nil {
		return
	}
	if v := field(req, name); v != "" {
		if id, _, ok := s.Resolve(v); ok {
			pin(req, name, id)
		}
	}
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
