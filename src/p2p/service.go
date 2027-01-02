package p2p

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/inorbithr/ahto/sdk/go"
	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// Name is the service's name on the gateway.
const Name = "p2p"

// Server implements p2pv1.P2PServiceServer over the nodes this process runs, one per
// network, and what it shares with each (RFC 0034). Every method is read only.
type Server struct {
	p2pv1.UnimplementedP2PServiceServer

	// WatchEvery is how often WatchPeers compares; DefaultWatchEvery when zero.
	WatchEvery time.Duration

	// nodes is an immutable slice, replaced whole by Swap (RFC 0051 section 7): a reader
	// loads it once and holds no lock.
	nodes     atomic.Pointer[[]*Node]
	shares    *Shares
	ops       Ops
	phone     *PhoneLink
	rl        reloader
	applied   atomic.Pointer[Settings] // SetApplied
	appliedMu sync.Mutex               // orders SetApplied and OnApplied
	onApplied []func(Settings)
	signIn    atomic.Value // string, the network that carries the gateway's sign-in: SetSignIn
	// revoked is the revoked invite ids, set by WithOps when Ops.RevokedPath is.
	revoked *Revoked
}

// WithPhone sets the phone link the gateway serves beside this service (p2p.phone.enabled)
// and returns the server.
func (s *Server) WithPhone(p *PhoneLink) *Server { s.phone = p; return s }

// Phone is the phone link, nil when p2p.phone.enabled is off.
func (s *Server) Phone() *PhoneLink { return s.phone }

// Undo undoes a change that saved network id: see Ops.Begin.
type Undo func(id string, reload func() error) error

// Ops is what CreateNetwork, CreateInvite, JoinNetwork, AdmitMember, PublishLog and FinishJoin do. The command line owns the code (the CA key,
// the saved settings file), so the gateway is given it here, and the command and the
// service run the same functions. Unset, each answers UNIMPLEMENTED.
type Ops struct {
	// Begin is called before each change the server may have to undo (Create, Join, Finish,
	// Forget), under the server's lock; the function it returns undoes the change for the
	// network it saved, and calls reload between putting the settings back and removing files.
	// Unset, a change whose networks do not start stays saved.
	Begin  func() (undo Undo)
	Create func(context.Context, *p2pv1.CreateNetworkRequest) (*p2pv1.CreateNetworkResponse, error)
	Invite func(context.Context, *p2pv1.CreateInviteRequest) (*p2pv1.CreateInviteResponse, error)
	// BeginFirstKey and FinishFirstKey turn sign-in on with a person's first key (RFC 0059).
	BeginFirstKey  func(context.Context, *p2pv1.BeginFirstKeyRequest) (*p2pv1.BeginFirstKeyResponse, error)
	FinishFirstKey func(context.Context, *p2pv1.FinishFirstKeyRequest) (*p2pv1.FinishFirstKeyResponse, error)
	// DiscardFirstKey sets the founding of one that did not finish aside.
	DiscardFirstKey func(context.Context, *p2pv1.DiscardFirstKeyRequest) (*p2pv1.DiscardFirstKeyResponse, error)
	Join            func(context.Context, *p2pv1.JoinNetworkRequest) (*p2pv1.JoinNetworkResponse, error)
	// Admit, Publish and Finish finish a join: the admin admits the joiner (and seals the
	// pre-shared key to it) and publishes the log; the joiner opens the grant.
	Admit   func(context.Context, *p2pv1.AdmitMemberRequest) (*p2pv1.AdmitMemberResponse, error)
	Publish func(context.Context, *p2pv1.PublishLogRequest) (*p2pv1.PublishLogResponse, error)
	Finish  func(context.Context, *p2pv1.FinishJoinRequest) (*p2pv1.FinishJoinResponse, error)
	// Revoke signs the revoke entry of peer id into the network's log: what DeclineJoinRequest
	// does to a waiting request, RevokeMember to a member, and what `ahto p2p revoke` does. It
	// answers the entry's index.
	Revoke func(ctx context.Context, network string, id peer.ID) (index int64, err error)
	// Saved reads the saved settings again, for ListNetworks to list a network that is
	// saved and not running. Unset, only the running networks are listed.
	Saved func(context.Context) (Settings, error)
	// Forget saves the settings without network id (an atomic rename), for LeaveNetwork.
	Forget func(ctx context.Context, id string) error
	// SetBootstrap adds and removes bootstrap peers of one saved network (ChangeBootstrap
	// does the list), for SetNetworkBootstrap.
	SetBootstrap func(context.Context, *p2pv1.SetNetworkBootstrapRequest) (*p2pv1.SetNetworkBootstrapResponse, error)
	// RevokedPath is the file of network id's revoked invite ids, beside its log, for
	// RevokeInvite and AdmitMember. Unset, both answer as if no invite were revoked.
	RevokedPath func(id string) string
	// OpenInvite checks an invite (the invite package's Open): CreateInvite counts the
	// invite it made as live, and the join protocol opens an announce's invite with it. Unset,
	// no invite opens the pairing gate.
	OpenInvite InviteOpener
}

// codedError is an error from an Op that names its gRPC code.
type codedError struct {
	code   codes.Code
	reason string            // the ErrorInfo reason, "" for none
	meta   map[string]string // the ErrorInfo metadata, nil for none
	err    error
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }

// Coded tags an Op's error with the gRPC code the service answers with. An error with no
// tag is a request that does not hold (INVALID_ARGUMENT).
func Coded(code codes.Code, err error) error { return &codedError{code: code, err: err} }

// CodedReason is Coded with a stable ErrorInfo reason a program tests instead of the message.
func CodedReason(code codes.Code, reason string, err error) error {
	return &codedError{code: code, reason: reason, err: err}
}

// ReasonOf is the reason a CodedReason error carries, "" for any other error: what code that
// calls an Op's function directly reads, since the ErrorInfo is made only at the service.
func ReasonOf(err error) string {
	var c *codedError
	if errors.As(err, &c) {
		return c.reason
	}
	return ""
}

// CodedReasonMeta is CodedReason with ErrorInfo metadata, for a fact the caller acts on
// (can_move_announce).
func CodedReasonMeta(code codes.Code, reason string, meta map[string]string, err error) error {
	return &codedError{code: code, reason: reason, meta: meta, err: err}
}

// opError is the gRPC status of an Op's error: its tag, else INVALID_ARGUMENT. An answer of
// the server itself, which names its reason, stays as it is.
func opError(err error) error {
	if protocol.Reason(err) != "" {
		return err
	}
	var c *codedError
	if errors.As(err, &c) {
		if c.reason != "" {
			return protocol.ReasonStatus(c.code, c.reason, err.Error(), c.meta)
		}
		return status.Error(c.code, err.Error())
	}
	return status.Error(codes.InvalidArgument, err.Error())
}

// WithOps sets the invite and join functions and returns the server.
func (s *Server) WithOps(o Ops) *Server {
	s.ops = o
	if o.RevokedPath != nil {
		s.revoked = NewRevoked(o.RevokedPath)
	}
	for _, nd := range s.Nodes() { // nodes started before the ops were set
		s.Attach(nd)
	}
	return s
}

// CreateNetwork makes a Personal network on this node.
func (s *Server) CreateNetwork(ctx context.Context, req *p2pv1.CreateNetworkRequest) (*p2pv1.CreateNetworkResponse, error) {
	if s.ops.Create == nil {
		return nil, status.Error(codes.Unimplemented, "this gateway cannot make networks")
	}
	if req.GetNetwork() == "" {
		return nil, status.Error(codes.InvalidArgument, "network is required")
	}
	var res *p2pv1.CreateNetworkResponse
	before := s.runningIDs()
	running, err := s.Reconfigure(ctx, func() (id string, err error) {
		res, err = s.ops.Create(ctx, req)
		return res.GetNetwork(), err
	})
	restart, err := reconfigured("create", running, err)
	if err != nil {
		return nil, err
	}
	res.RestartRequired, res.AlsoStarted = restart, s.startedSince(before, res.GetNetwork())
	return res, nil
}

// fromThisMachine refuses a caller on another machine and any web page, also one of this gateway:
// a page could be made to begin in the name of whoever has it open.
func fromThisMachine(ctx context.Context) error {
	if protocol.FromGateway(ctx, protocol.MDLoopback) != "1" || protocol.FromGateway(ctx, protocol.MDOrigin) != "" || protocol.FromGateway(ctx, protocol.MDPage) != "" {
		return protocol.ReasonStatus(codes.PermissionDenied, protocol.ReasonNotThisMachine, "only a program on the gateway's machine may do this", nil)
	}
	return nil
}

// thisMachine runs op, one of the calls of a first key, for a program on this machine.
func thisMachine[Req, Res any](ctx context.Context, req Req, op func(context.Context, Req) (Res, error)) (res Res, err error) {
	if op == nil {
		return res, status.Error(codes.Unimplemented, "this gateway cannot turn sign-in on")
	}
	if err := fromThisMachine(ctx); err != nil {
		return res, err
	}
	if res, err = op(ctx, req); err != nil {
		return res, opError(err)
	}
	return res, nil
}

// BeginFirstKey answers what a person's first key signs.
func (s *Server) BeginFirstKey(ctx context.Context, req *p2pv1.BeginFirstKeyRequest) (*p2pv1.BeginFirstKeyResponse, error) {
	return thisMachine(ctx, req, s.ops.BeginFirstKey)
}

// FinishFirstKey turns sign-in on with the key of req.
func (s *Server) FinishFirstKey(ctx context.Context, req *p2pv1.FinishFirstKeyRequest) (*p2pv1.FinishFirstKeyResponse, error) {
	return thisMachine(ctx, req, s.ops.FinishFirstKey)
}

// DiscardFirstKey sets the founding of a first key that did not finish aside.
func (s *Server) DiscardFirstKey(ctx context.Context, req *p2pv1.DiscardFirstKeyRequest) (*p2pv1.DiscardFirstKeyResponse, error) {
	return thisMachine(ctx, req, s.ops.DiscardFirstKey)
}

// CreateInvite makes an invite for a network. Its answer is never logged here.
func (s *Server) CreateInvite(ctx context.Context, req *p2pv1.CreateInviteRequest) (*p2pv1.CreateInviteResponse, error) {
	if s.ops.Invite == nil {
		return nil, status.Error(codes.Unimplemented, "this gateway cannot make invites")
	}
	if req.GetNetwork() == "" {
		return nil, status.Error(codes.InvalidArgument, "network is required")
	}
	if req.GetTtlSeconds() < 0 {
		return nil, status.Error(codes.InvalidArgument, "ttl_seconds must not be negative")
	}
	res, err := s.ops.Invite(ctx, req)
	if err != nil {
		return nil, opError(err)
	}
	s.noteInvite(req.GetNetwork(), res)
	return res, nil
}

// noteInvite counts the invite a node that serves join just made as live, which opens the
// pairing gate until it expires or is revoked. The invite is opened to read its id and expiry;
// it is not stored or logged.
func (s *Server) noteInvite(network string, res *p2pv1.CreateInviteResponse) {
	nd, err := s.node(network)
	if err != nil {
		return
	}
	defer nd.leave()
	if !nd.admin || s.ops.OpenInvite == nil {
		return
	}
	if info, err := s.ops.OpenInvite(res.GetInvite(), res.GetFingerprint(), time.Now()); err == nil {
		nd.pair.addInvite(info.ID, info.Expires)
	}
}

// Attach gives a node the invite opener and the revoked set the join protocol needs, and
// starts serving join when the node holds the CA key. The command line calls it for each node
// it makes.
func (s *Server) Attach(nd *Node) { nd.serveJoin(s.ops.OpenInvite, s.revoked) }

// Revoked is the set of revoked invite ids, nil until WithOps gave a path.
func (s *Server) Revoked() *Revoked { return s.revoked }

// JoinNetwork joins a network from an invite. Its request is never logged here.
func (s *Server) JoinNetwork(ctx context.Context, req *p2pv1.JoinNetworkRequest) (*p2pv1.JoinNetworkResponse, error) {
	if s.ops.Join == nil {
		return nil, status.Error(codes.Unimplemented, "this gateway cannot join networks")
	}
	// The fingerprint may be inside the invite, when that is an invite link: Join checks for it.
	if req.GetInvite() == "" {
		return nil, status.Error(codes.InvalidArgument, "invite and fingerprint are required")
	}
	var res *p2pv1.JoinNetworkResponse
	before := s.runningIDs()
	running, err := s.Reconfigure(ctx, func() (id string, err error) {
		res, err = s.ops.Join(ctx, req)
		return res.GetNetwork(), err
	})
	restart, err := reconfigured("join", running, err)
	if err != nil {
		return nil, err
	}
	res.RestartRequired, res.AlsoStarted = restart, s.startedSince(before, res.GetNetwork())
	return res, nil
}

// AdmitMember admits a peer into a network's log and, for a psk network, seals the key to
// it. Its request and answer are never logged here.
func (s *Server) AdmitMember(ctx context.Context, req *p2pv1.AdmitMemberRequest) (*p2pv1.AdmitMemberResponse, error) {
	if s.ops.Admit == nil {
		return nil, status.Error(codes.Unimplemented, "this gateway cannot admit members")
	}
	if req.GetNetwork() == "" || req.GetPeerId() == "" {
		return nil, status.Error(codes.InvalidArgument, "network and peer_id are required")
	}
	if req.GetGrantTtlSeconds() < 0 {
		return nil, status.Error(codes.InvalidArgument, "grant_ttl_seconds must not be negative")
	}
	id, err := peer.Decode(req.GetPeerId()) // one peer has two text forms: compare the id, not the text
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "peer_id: %v", err)
	}
	// The pending join request of this peer decides what is checked (RFC 0052): its invite id
	// is the one tested against the revoked set, whatever the caller sent, and when it holds a
	// signing key the caller must echo that key. An admit of a peer with no request is a human act;
	// one that names another invite than the peer's request is refused.
	invite, key := req.GetInviteId(), req.GetSigningKey()
	var pend JoinRequest
	var found, other bool
	if nd, err := s.node(req.GetNetwork()); err == nil {
		pend, found = nd.pair.pending(id, invite)
		if !found && invite != "" {
			_, other = nd.pair.pending(id, "")
		}
		nd.leave()
	} else if key != "" {
		return nil, err // the key cannot be checked with no node to hold the request: refuse rather than skip it
	}
	if found {
		invite = pend.InviteID
		if EncodeSigningKey(pend.SigningKey) != key {
			return nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonSigningKeyChanged, "no pending join request of this peer holds that signing key now", nil)
		}
	} else if key != "" {
		return nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonSigningKeyChanged, "no pending join request of this peer holds that signing key now", nil)
	} else if other {
		return nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonJoinRequestUnknown, "the peer's join request came under another invite: leave invite_id empty, or send the request's own", nil)
	}
	if invite != "" && s.revoked != nil { // an admit with no invite id and no request is a human act (RFC 0051 S3)
		revoked, err := s.revoked.Has(req.GetNetwork(), invite, time.Now)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "the revoked invites do not read: %v", err)
		}
		if revoked {
			return nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonInviteRevoked, "the invite was revoked; no peer is admitted under it", nil)
		}
	}
	if found && p2pv1.DeviceKind(pend.Kind) == p2pv1.DeviceKind_DEVICE_KIND_PHONE {
		req = withClientRole(req) // the log keeps no device kind: the role tells the dial loop it is a phone
	}
	res, err := s.ops.Admit(ctx, req)
	if err != nil {
		return nil, opError(err)
	}
	// The running node takes the new entry in at once, as it does on SIGHUP.
	if nd, err := s.node(req.GetNetwork()); err == nil {
		defer nd.leave()
		if found { // one admit per request: a second finds none
			nd.pair.drop(id, invite)
			if h := s.phone.hubOf(req.GetNetwork()); h != nil {
				h.NoteSigningKey(id.String(), pend.SigningKey) // App Attest binds to this key
			}
		}
		if _, err := nd.ReloadLog(); err != nil {
			return nil, status.Errorf(codes.Internal, "admitted, but the node could not read its log: %v", err)
		}
	}
	return res, nil
}

// withClientRole is req with the client role added to its roles (member too when it named
// none, so the entry still reads as a member). req itself is not changed.
func withClientRole(req *p2pv1.AdmitMemberRequest) *p2pv1.AdmitMemberRequest {
	roles := req.GetRoles()
	if slices.Contains(roles, RoleClient) {
		return req
	}
	if len(roles) == 0 {
		roles = []string{RoleMember}
	}
	out := proto.Clone(req).(*p2pv1.AdmitMemberRequest)
	out.Roles = append(slices.Clone(roles), RoleClient)
	return out
}

// RevokeInvite makes AdmitMember refuse an admit under an invite id (RFC 0051 section 7).
// The id is on disk before the call answers. The node stores no invites, so a well-formed id
// it never saw is recorded and answers OK.
func (s *Server) RevokeInvite(_ context.Context, req *p2pv1.RevokeInviteRequest) (*p2pv1.RevokeInviteResponse, error) {
	if s.revoked == nil {
		return nil, status.Error(codes.Unimplemented, "this gateway cannot revoke invites")
	}
	// Under the reload mutex, taken before the node is held (a leave drains held nodes while
	// it holds the mutex): a revoke racing LeaveNetwork would write the revoked file again
	// after the leave deleted it. A revoke is rare, so waiting for a reload costs nothing.
	s.rl.mu.Lock()
	defer s.rl.mu.Unlock()
	nd, err := s.node(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	defer nd.leave()
	if !ValidInviteID(req.GetInviteId()) {
		return nil, protocol.ReasonStatus(codes.InvalidArgument, ReasonInviteUnknown, "invite_id is not an invite id", nil)
	}
	var exp time.Time
	if req.GetExpires() != nil {
		exp = req.GetExpires().AsTime()
	}
	until, err := s.revoked.Add(req.GetNetwork(), req.GetInviteId(), exp, time.Now())
	switch {
	case errors.Is(err, ErrRevokedFull):
		return nil, protocol.ReasonStatus(codes.ResourceExhausted, ReasonRevokedFull, err.Error(), nil)
	case err != nil:
		return nil, status.Errorf(codes.Internal, "the revoke could not be written: %v", err)
	}
	return &p2pv1.RevokeInviteResponse{Until: timestamppb.New(until), PendingDropped: uint32(nd.pair.revokeInvite(req.GetInviteId()))}, nil //nolint:gosec // at most MaxJoinRequests
}

// PublishLog hands the membership log to the bootstrap peers, or to the targets given.
func (s *Server) PublishLog(ctx context.Context, req *p2pv1.PublishLogRequest) (*p2pv1.PublishLogResponse, error) {
	if s.ops.Publish == nil {
		return nil, status.Error(codes.Unimplemented, "this gateway cannot publish a log")
	}
	if req.GetNetwork() == "" {
		return nil, status.Error(codes.InvalidArgument, "network is required")
	}
	// Without a target the running node's connected peers are the targets (the CLI has no
	// running node and falls back to the bootstrap peers).
	if len(req.GetTo()) == 0 {
		if nd, err := s.node(req.GetNetwork()); err == nil {
			req = &p2pv1.PublishLogRequest{Network: req.GetNetwork(), To: peerTargets(nd.Node)}
			nd.leave()
		}
	}
	res, err := s.ops.Publish(ctx, req)
	if err != nil {
		return nil, opError(err)
	}
	return res, nil
}

// peerTargets is the multiaddrs, each ending in /p2p/<peer id>, of the peers nd is connected to
// and knows an address of.
func peerTargets(nd *Node) []string {
	var out []string
	for _, p := range nd.Peers() {
		if len(p.Addrs) > 0 {
			out = append(out, p.Addrs[0].String()+"/p2p/"+p.ID.String())
		}
	}
	return out
}

// FinishJoin opens the grant an admin made for this node. Its request is never logged here.
func (s *Server) FinishJoin(ctx context.Context, req *p2pv1.FinishJoinRequest) (*p2pv1.FinishJoinResponse, error) {
	if s.ops.Finish == nil {
		return nil, status.Error(codes.Unimplemented, "this gateway cannot finish a join")
	}
	if strings.TrimSpace(req.GetGrant()) == "" {
		return nil, status.Error(codes.InvalidArgument, "grant is required")
	}
	var res *p2pv1.FinishJoinResponse
	running, err := s.Reconfigure(ctx, func() (id string, err error) {
		res, err = s.ops.Finish(ctx, req)
		return res.GetNetwork(), err
	})
	restart, err := reconfigured("finish", running, err)
	if err != nil {
		return nil, err
	}
	res.RestartRequired = restart
	return res, nil
}

// DefaultWatchEvery is how often WatchPeers looks for a change.
const DefaultWatchEvery = time.Second

// NewServer returns the service over nodes, in config order, and shares. With no nodes
// (p2p off) it lists no networks and finds none.
func NewServer(nodes []*Node, shares *Shares) *Server {
	if shares == nil {
		shares = NewShares(nil)
	}
	s := &Server{shares: shares}
	s.nodes.Store(&nodes)
	return s
}

// SetApplied records the settings that hold now, as the last Reload put them into effect.
// The node list does not say whether networking is on: a network can wait for its key file.
func (s *Server) SetApplied(c Settings) {
	s.appliedMu.Lock()
	defer s.appliedMu.Unlock()
	s.applied.Store(&c)
	for _, fn := range s.onApplied {
		fn(c)
	}
}

// OnApplied calls fn with the settings that hold now, and again after every Reload that puts
// others into effect, one call at a time and before the call that caused it answers. For what
// lives outside this service and follows it, such as the task store's identity.
func (s *Server) OnApplied(fn func(Settings)) {
	s.appliedMu.Lock()
	defer s.appliedMu.Unlock()
	s.onApplied = append(s.onApplied, fn)
	if c := s.applied.Load(); c != nil {
		fn(*c)
	}
}

// Applied is the settings that hold now; the zero value before any was put into effect.
func (s *Server) Applied() Settings {
	if c := s.applied.Load(); c != nil {
		return *c
	}
	return Settings{}
}

// SetSignIn names the network that carries the gateway's sign-in (authority.member); its node
// is not taken away while the gateway runs. Set once, before the server serves.
func (s *Server) SetSignIn(network string) { s.signIn.Store(network) }

// Hold runs f while no reload runs, for a change of what runs that is not one.
func (s *Server) Hold(f func() error) error {
	s.rl.mu.Lock()
	defer s.rl.mu.Unlock()
	return f()
}

// On reports whether networking is on in this process now.
func (s *Server) On() bool { return s.Applied().Enabled }

// Local is the service as the gateway serves it in this process.
func (s *Server) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	// An agent's BeginFirstKey would end the nonce the person is just signing, and none has a use for the three.
	return protocol.Local{Name: Name, Desc: &p2pv1.P2PService_ServiceDesc, Impl: s, Files: files,
		NoTools: []string{"BeginFirstKey", "FinishFirstKey", "DiscardFirstKey"}}, nil
}

// ListNetworks lists every network this node runs, in config order, then each network the
// saved settings hold that no node runs, with restart_required, its peer ID from the key
// file and counts of 0.
func (s *Server) ListNetworks(ctx context.Context, _ *p2pv1.ListNetworksRequest) (*p2pv1.ListNetworksResponse, error) {
	nodes := s.Nodes()
	out := make([]*p2pv1.Network, 0, len(nodes))
	for _, nd := range nodes {
		h, ok := s.hold(nd)
		if !ok { // swapped out since the list was read
			continue
		}
		st := h.Self()
		h.leave()
		shares := s.shares.List(st.Network)
		ps := make([]*p2pv1.Share, len(shares))
		for i, sh := range shares {
			ps[i] = &p2pv1.Share{Repo: sh.Repo, Access: sh.Access}
		}
		out = append(out, &p2pv1.Network{
			Id:           st.Network,
			Admission:    st.Admission,
			Ca:           st.CA,
			Fingerprint:  st.Fingerprint,
			PeerId:       st.ID.String(),
			Mode:         st.Mode,
			Reachability: st.Reachability,
			Members:      uint32(st.Members), //nolint:gosec // a member count fits
			Connected:    uint32(st.Peers),   //nolint:gosec // a peer count fits
			Shares:       ps,
			IsMember:     st.Member,
			HoldsCaKey:   st.HoldsCA,
			Running:      proto.Bool(true),
		})
	}
	return &p2pv1.ListNetworksResponse{Networks: s.appendStopped(ctx, out)}, nil
}

// appendStopped adds the networks the saved settings hold that no node runs. Settings that
// do not load add nothing: the running networks are still true.
func (s *Server) appendStopped(ctx context.Context, out []*p2pv1.Network) []*p2pv1.Network {
	if s.ops.Saved == nil {
		return out
	}
	saved, err := s.ops.Saved(ctx)
	if err != nil {
		return out
	}
	for _, n := range saved.Networks {
		if s.running(n.ID) {
			continue
		}
		var peerID string
		if _, id, err := LoadKey(saved.KeyPath(n), false); err == nil {
			peerID = id.String()
		}
		out = append(out, &p2pv1.Network{
			Id:              n.ID,
			Admission:       n.Admit(),
			Ca:              n.CA,
			PeerId:          peerID,
			Mode:            saved.Mode,
			RestartRequired: true,
			Running:         proto.Bool(false),
			HoldsCaKey:      holdsCA(saved, n),
		})
	}
	return out
}

// runningIDs is the ids of the networks that run, in config order.
func (s *Server) runningIDs() []string {
	nodes := s.Nodes()
	ids := make([]string, len(nodes))
	for i, nd := range nodes {
		ids[i] = nd.n.ID
	}
	return ids
}

// startedSince is the networks that run now, were not in before and are not made.
func (s *Server) startedSince(before []string, made string) []string {
	return slices.DeleteFunc(s.runningIDs(), func(id string) bool { return id == made || slices.Contains(before, id) })
}

// running reports whether a node runs network id.
func (s *Server) running(id string) bool {
	for _, nd := range s.Nodes() {
		if nd.n.ID == id {
			return true
		}
	}
	return false
}

// Shares is the share lists this server reports, the same instance a reload swaps.
func (s *Server) Shares() *Shares { return s.shares }

// Fingerprint is the public fingerprint, in hex, of network id's membership log.
func (s *Server) Fingerprint(id string) (string, error) {
	nd, err := s.node(id)
	if err != nil {
		return "", err
	}
	defer nd.leave()
	fp := nd.Self().Fingerprint
	if fp == "" {
		return "", status.Error(codes.FailedPrecondition, "the network has no membership log")
	}
	return fp, nil
}

// GetSelf is what this node knows about itself in one network.
func (s *Server) GetSelf(_ context.Context, req *p2pv1.GetSelfRequest) (*p2pv1.GetSelfResponse, error) {
	nd, err := s.node(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	defer nd.leave()
	st := nd.Self()
	boot := make([]*p2pv1.Bootstrap, 0, len(st.Bootstrap))
	configured := map[peer.ID][]string{} // the settings' own addresses, each with /p2p/<id>
	for _, ai := range nd.bootstrapInfos(st.ID) {
		if full, err := peer.AddrInfoToP2pAddrs(&ai); err == nil {
			configured[ai.ID] = append(configured[ai.ID], addrStrings(full)...)
		}
	}
	for id, up := range st.Bootstrap {
		boot = append(boot, &p2pv1.Bootstrap{PeerId: id.String(), Connected: up, Addrs: configured[id]})
	}
	slices.SortFunc(boot, func(a, b *p2pv1.Bootstrap) int { return strings.Compare(a.PeerId, b.PeerId) })
	return &p2pv1.GetSelfResponse{
		Network:        st.Network,
		PeerId:         st.ID.String(),
		Mode:           st.Mode,
		Listen:         addrStrings(st.Listen),
		Addrs:          addrStrings(st.Addrs),
		Reachability:   st.Reachability,
		Routing:        uint32(st.Routing), //nolint:gosec // a routing table size fits
		Bootstrap:      boot,
		LogEntries:     st.LogLen,
		PrivateOnly:    st.PrivateOnly,
		IsMember:       st.Member,
		HoldsCaKey:     st.HoldsCA,
		RelayAddresses: addrStrings(st.RelayAddrs),
		RelayClient:    st.RelayClient,
	}, nil
}

// ListPeers lists the peers connected in one network.
func (s *Server) ListPeers(_ context.Context, req *p2pv1.ListPeersRequest) (*p2pv1.ListPeersResponse, error) {
	nd, err := s.node(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	defer nd.leave()
	return &p2pv1.ListPeersResponse{Peers: peerList(nd.Node)}, nil
}

// peerList is the peers nd is connected to, as the service reports them.
func peerList(nd *Node) []*p2pv1.Peer {
	peers := nd.Peers()
	out := make([]*p2pv1.Peer, len(peers))
	for i, p := range peers {
		out[i] = &p2pv1.Peer{
			PeerId:    p.ID.String(),
			Name:      p.Name,
			Addrs:     addrStrings(p.Addrs),
			Direction: p.Direction,
			LatencyMs: uint32(p.Latency.Milliseconds()), //nolint:gosec // a round trip fits
		}
	}
	return out
}

// WatchPeers sends the connected peers of one network, then the whole list again each time
// a peer joins or leaves or one changes its name, addresses or direction. It compares once
// a second and ends when the caller goes away.
func (s *Server) WatchPeers(req *p2pv1.WatchPeersRequest, stream grpc.ServerStreamingServer[p2pv1.WatchPeersResponse]) error {
	nd, err := s.node(req.GetNetwork())
	if err != nil {
		return err
	}
	defer nd.leave()
	gone, ok := s.watching(nd.Node)
	if !ok {
		return nodeRestarted()
	}
	ctx := stream.Context()
	every := s.WatchEvery
	if every <= 0 {
		every = DefaultWatchEvery
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	var last *p2pv1.WatchPeersResponse
	for {
		msg := &p2pv1.WatchPeersResponse{Peers: peerList(nd.Node)}
		if last == nil || !samePeers(last, msg) {
			if err := stream.Send(msg); err != nil {
				return err
			}
			last = msg
		}
		select {
		case <-ctx.Done():
			return nil
		case <-gone:
			return nodeRestarted()
		case <-tick.C:
		}
	}
}

// samePeers reports whether a and b list the same peers, leaving latency out: it moves on
// every measurement and would send a message every tick.
func samePeers(a, b *p2pv1.WatchPeersResponse) bool {
	return slices.EqualFunc(a.GetPeers(), b.GetPeers(), func(x, y *p2pv1.Peer) bool {
		x, y = proto.Clone(x).(*p2pv1.Peer), proto.Clone(y).(*p2pv1.Peer)
		x.LatencyMs, y.LatencyMs = 0, 0
		return proto.Equal(x, y)
	})
}

// ListMembers lists every member the network's log names, connected or not. A network
// that does not admit by log has none.
func (s *Server) ListMembers(_ context.Context, req *p2pv1.ListMembersRequest) (*p2pv1.ListMembersResponse, error) {
	nd, err := s.node(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	defer nd.leave()
	out := []*p2pv1.Member{}
	if l := nd.Log(); l != nil {
		up := map[string]bool{}
		for _, p := range nd.Peers() {
			up[p.ID.String()] = true
		}
		now := time.Now()
		for _, m := range l.Members() {
			pm := &p2pv1.Member{
				PeerId: m.ID.String(), Name: m.Name, Roles: m.Roles,
				Revoked: m.Revoked, Live: m.Live(now), Connected: up[m.ID.String()],
			}
			pm.NoDialableAddress = m.ID != nd.ID() && !pm.Connected && m.Live(now) && len(nd.DialableAddrs(m.ID)) == 0
			if !m.Expires.IsZero() {
				pm.Expires = timestamppb.New(m.Expires)
			}
			if t, ok := nd.lastSeen(m.ID); ok && !pm.Connected {
				pm.LastSeen = timestamppb.New(t)
			}
			out = append(out, pm)
		}
	}
	return &p2pv1.ListMembersResponse{Members: out}, nil
}

// GetMemberAt is what the membership log held about one peer at a past time.
func (s *Server) GetMemberAt(_ context.Context, req *p2pv1.GetMemberAtRequest) (*p2pv1.GetMemberAtResponse, error) {
	nd, err := s.node(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	defer nd.leave()
	id, err := peer.Decode(req.GetPeerId())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "peer_id: %v", err)
	}
	if req.GetAt() == nil {
		return nil, status.Error(codes.InvalidArgument, "at is required")
	}
	at := req.GetAt().AsTime()
	if v2 := nd.LogV2(); v2 != nil {
		past := v2.SnapshotAt(at)
		live, named := past.AdmitsAt(id, at)
		res := &p2pv1.GetMemberAtResponse{Found: named, Live: live, Revoked: named && !live}
		if g, ok := past.Lookup(id); ok {
			if g.Person != string(id) { // a workload's person is its own peer id, raw bytes
				res.Name = g.Person
			}
			if g.Expires != 0 {
				res.Expires = timestamppb.New(time.Unix(g.Expires, 0))
			}
		}
		return res, nil
	}
	if nd.Log() == nil {
		return nil, status.Error(codes.FailedPrecondition, "the network has no membership log")
	}
	m, ok := nd.Log().MemberAt(id, at)
	if !ok {
		return &p2pv1.GetMemberAtResponse{}, nil
	}
	res := &p2pv1.GetMemberAtResponse{Found: true, Live: m.Live(at), Revoked: m.Revoked, Name: m.Name, Roles: m.Roles}
	if !m.Expires.IsZero() {
		res.Expires = timestamppb.New(m.Expires)
	}
	return res, nil
}

// node is the node of network id: INVALID_ARGUMENT for an empty id, NOT_FOUND for one this
// process does not run. The node is held: the caller defers h.leave(), and Drain waits for
// it before a retired node is closed. One atomic load of the list, one add to a stripe of
// the node's counter, and a second load that proves no Swap ran in between (else the add
// is undone and the lookup repeats), so Drain, which starts after its Swap, cannot miss the
// call. No lock, no allocation.
func (s *Server) node(id string) (held, error) {
	if id == "" {
		return held{}, status.Error(codes.InvalidArgument, "network is required")
	}
	for {
		p := s.nodes.Load()
		var found *Node
		if p != nil {
			for _, nd := range *p {
				if nd.n.ID == id {
					found = nd
					break
				}
			}
		}
		if found == nil {
			return held{}, status.Errorf(codes.NotFound, "this node is not in network %q", id)
		}
		i := found.inflight.add()
		if s.nodes.Load() == p {
			return held{found, i}, nil
		}
		held{found, i}.leave() // a Swap ran: look again
	}
}

// hold takes the hold on nd, a node from Nodes(), and reports false when nd is no longer
// running (then nothing is held).
func (s *Server) hold(nd *Node) (held, bool) {
	h := held{nd, nd.inflight.add()}
	if slices.Contains(s.Nodes(), nd) {
		return h, true
	}
	h.leave()
	return held{}, false
}

func addrStrings(as []ma.Multiaddr) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.String()
	}
	return out
}
