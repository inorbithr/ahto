package debug

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/protocol"
)

// Audit journals one action on a probe: the identity journal when identity is on
// (identity.Service.Note), else the gateway log. person is "" for none.
type Audit func(action, person, target string, err error)

// SetAudit sets where probe actions are journaled; nil journals nothing.
func (s *Server) SetAudit(a Audit) {
	s.mu.Lock()
	s.audit = a
	s.mu.Unlock()
}

func (s *Server) note(action, person, target string, err error) {
	s.mu.Lock()
	a := s.audit
	s.mu.Unlock()
	if a != nil {
		a(action, person, target, err)
	}
}

// RequireSignIn says whether approving a probe needs a signed-in person: true when the
// gateway has identity on. Without it, any page this machine's browser opens on the
// gateway's own origin may approve.
func (s *Server) RequireSignIn(on bool) { s.signIn.Store(on) }

// who names the caller in a probe: the signed-in person, else "local".
func who(ctx context.Context) string {
	if p := protocol.FromGateway(ctx, protocol.MDPerson); p != "" {
		return p
	}
	return "local"
}

func (s *Server) probe(ctx context.Context, c *coder, p probeRow) *debugv1.Probe {
	return &debugv1.Probe{BuiltFrom: c.from(ctx, p.Service, p.Version), Id: p.ID, Service: p.Service, Version: p.Version, File: p.File, Line: p.Line, Kind: p.Kind,
		Message: p.Message, State: p.State, RequestedBy: p.RequestedBy, ApprovedBy: p.ApprovedBy, CreateTime: ts(p.CreatedUS),
		ApproveTime: ts(p.ApprovedUS), EndTime: ts(p.EndedUS), ExpireTime: ts(p.ExpiresUS), Hits: p.Hits, MaxHits: p.MaxHits,
		Code: c.ref(ctx, p.Service, p.Version, p.File, p.Line, "")}
}

// ownProbe is errNotFound for a filtered call that names a probe on a build it may not read.
func (c *coder) ownProbe(ctx context.Context, id string) (probeRow, error) {
	if !protocol.Filtered(ctx) {
		return probeRow{}, nil
	}
	r, err := c.st.probe(ctx, id)
	if err != nil {
		return r, err
	}
	only, err := c.visible(ctx)
	if err == nil && !only.has(r.Service, r.Version) {
		err = errNotFound
	}
	return r, err
}

// sites is what sitesOf keeps for this call: for a filtered one, the files whose table came from a
// commit the caller may read. A table is not a record of its build, so it is judged by itself, and
// one that names no commit is as if it had not been sent. The lake is asked for the tables' commits
// too: a build may name its commit in 12 digits, and its table the whole of it.
func (c *coder) sites(ctx context.Context, service, version string) (func(commit string) bool, error) {
	if !protocol.Filtered(ctx) {
		return nil, nil
	}
	commits, err := c.st.siteCommits(ctx, service, version)
	if err != nil {
		return nil, err
	}
	holders := map[string][]string{}
	if len(commits) > 0 && c.s.code != nil && c.s.code.src != nil {
		if holders, err = c.s.code.src.CommitHolders(ctx, commits); err != nil {
			return nil, err
		}
	}
	return func(commit string) bool { return c.opens([]string{commit}, holders) }, nil
}

// probeErr is a store error of a probe call as a status.
func probeErr(err error, id string, limit codes.Code) error {
	switch {
	case errors.Is(err, errNotFound):
		return status.Errorf(codes.NotFound, "probe %q is not in the debug store", id)
	case errors.Is(err, errProbeLimit):
		return status.Errorf(limit, "the build already has %d probes pending or live: remove one first", ProbesPerBuild)
	case errors.Is(err, errProbeState):
		return status.Errorf(codes.FailedPrecondition, "probe %q is no longer pending", id)
	}
	return internal(err)
}

func (s *Server) CreateProbe(ctx context.Context, req *debugv1.CreateProbeRequest) (*debugv1.CreateProbeResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	p := probeRow{Service: strings.TrimSpace(req.GetService()), Version: strings.TrimSpace(req.GetVersion()),
		File: strings.TrimSpace(req.GetFile()), Line: req.GetLine(), Kind: req.GetKind(), Message: req.GetMessage(),
		RequestedBy: who(ctx)}
	switch {
	case p.Service == "":
		return nil, status.Error(codes.InvalidArgument, "service is required")
	case p.File == "":
		return nil, status.Error(codes.InvalidArgument, "file is required, as the build reports code.file.path")
	case p.Line < 1:
		return nil, status.Error(codes.InvalidArgument, "line must be 1 or more")
	case p.Kind != "snapshot" && p.Kind != "logpoint" && p.Kind != "record":
		return nil, status.Error(codes.InvalidArgument, "kind must be snapshot, logpoint or record")
	case p.Kind == "logpoint" && strings.TrimSpace(p.Message) == "":
		return nil, status.Error(codes.InvalidArgument, "a logpoint needs a message")
	case p.Kind != "logpoint" && p.Message != "":
		return nil, status.Errorf(codes.InvalidArgument, "a %s takes no message", p.Kind)
	case len(p.Message) > ProbeMessageMax:
		return nil, status.Errorf(codes.InvalidArgument, "message is over %d bytes", ProbeMessageMax)
	}
	c := s.coder(st)
	if err := c.known(ctx, p.Service, p.Version); err != nil {
		return nil, err
	}
	keep, err := c.sites(ctx, p.Service, p.Version)
	if err != nil {
		return nil, internal(err)
	}
	if err := st.checkSite(ctx, p, keep); err != nil {
		var ns errNoSite
		if errors.As(err, &ns) {
			s.note("debug.probe.create", protocol.FromGateway(ctx, protocol.MDPerson), "", err)
			return nil, status.Error(codes.InvalidArgument, ns.msg)
		}
		return nil, internal(err)
	}
	r, err := st.createProbe(ctx, p)
	if err != nil {
		err = probeErr(err, "", codes.ResourceExhausted)
	}
	s.note("debug.probe.create", protocol.FromGateway(ctx, protocol.MDPerson), r.ID, err)
	if err != nil {
		return nil, err
	}
	return &debugv1.CreateProbeResponse{Probe: s.probe(ctx, c, r)}, nil
}

// ApproveProbe takes only a person at the browser: a call that carries a browser's
// Origin (the gateway's guard has already refused a cross-site one), and, with identity
// on, a signed-in person. MCP clients never see it (the cli denies debug.ApproveProbe on
// the MCP surface). With identity off a local program could still send an Origin header
// of its own; the debugger then trusts this machine, as it does for every other call.
func (s *Server) ApproveProbe(ctx context.Context, req *debugv1.ApproveProbeRequest) (*debugv1.ApproveProbeResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	person := protocol.FromGateway(ctx, protocol.MDPerson)
	switch {
	case protocol.FromGateway(ctx, protocol.MDOrigin) == "":
		err = status.Error(codes.PermissionDenied, "only a person in the browser approves a probe")
	case s.signIn.Load() && person == "":
		err = status.Error(codes.PermissionDenied, "sign in to approve a probe")
	case req.GetId() == "":
		err = status.Error(codes.InvalidArgument, "id is required")
	}
	if err != nil {
		s.note("debug.probe.approve", person, req.GetId(), err)
		return nil, err
	}
	c := s.coder(st)
	r, err := c.ownProbe(ctx, req.GetId())
	if err == nil {
		r, err = st.approveProbe(ctx, req.GetId(), who(ctx))
	}
	if err != nil {
		err = probeErr(err, req.GetId(), codes.FailedPrecondition)
	}
	s.note("debug.probe.approve", person, req.GetId(), err)
	if err != nil {
		return nil, err
	}
	return &debugv1.ApproveProbeResponse{Probe: s.probe(ctx, c, r)}, nil
}

func (s *Server) ListProbes(ctx context.Context, req *debugv1.ListProbesRequest) (*debugv1.ListProbesResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	n, offset, err := paging.Args(req, 50, 500)
	if err != nil {
		return nil, err
	}
	switch req.GetState() {
	case "", probePending, probeLive, probeDone, probeExpired, probeRemoved:
	default:
		return nil, status.Errorf(codes.InvalidArgument, "state %q is not one of pending, live, done, expired, removed", req.GetState())
	}
	c := s.coder(st)
	var rows []probeRow
	var total int
	if err := c.judged(ctx, func(only *buildSet) (err error) {
		rows, total, err = st.probes(ctx, only, req.GetService(), req.GetState(), offset, n)
		return err
	}); err != nil {
		return nil, err
	}
	resp := &debugv1.ListProbesResponse{NextPageToken: paging.Next(req, offset, n, total)}
	for _, r := range rows {
		resp.Probes = append(resp.Probes, s.probe(ctx, c, r))
	}
	return resp, nil
}

func (s *Server) RemoveProbe(ctx context.Context, req *debugv1.RemoveProbeRequest) (*debugv1.RemoveProbeResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	if req.GetId() == "" {
		return nil, status.Error(codes.InvalidArgument, "id is required")
	}
	c := s.coder(st)
	r, err := c.ownProbe(ctx, req.GetId())
	if err == nil {
		r, err = st.removeProbe(ctx, req.GetId())
	}
	if err != nil {
		err = probeErr(err, req.GetId(), codes.FailedPrecondition)
	}
	s.note("debug.probe.remove", protocol.FromGateway(ctx, protocol.MDPerson), req.GetId(), err)
	if err != nil {
		return nil, err
	}
	return &debugv1.RemoveProbeResponse{Probe: s.probe(ctx, c, r)}, nil
}

// GetProbeSites says which lines of a file the build can probe.
func (s *Server) GetProbeSites(ctx context.Context, req *debugv1.GetProbeSitesRequest) (*debugv1.GetProbeSitesResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	service, version, file := strings.TrimSpace(req.GetService()), strings.TrimSpace(req.GetVersion()), strings.TrimSpace(req.GetFile())
	switch {
	case service == "":
		return nil, status.Error(codes.InvalidArgument, "service is required")
	case version == "":
		return nil, status.Error(codes.InvalidArgument, "version is required")
	case file == "":
		return nil, status.Error(codes.InvalidArgument, "file is required")
	}
	c := s.coder(st)
	if err := c.known(ctx, service, version); err != nil {
		return nil, err
	}
	keep, err := c.sites(ctx, service, version)
	if err != nil {
		return nil, internal(err)
	}
	known, name, lines, _, err := st.sitesOf(ctx, service, version, file, keep)
	if err != nil {
		return nil, internal(err)
	}
	if known && name == "" {
		return nil, status.Errorf(codes.NotFound, "build %s of %s has no probe site in %s", version, service, file)
	}
	resp := &debugv1.GetProbeSitesResponse{Known: known, File: name,
		BuiltFrom: c.from(ctx, service, version)}
	for _, l := range lines {
		resp.Sites = append(resp.Sites, &debugv1.ProbeSite{Line: int32(l.Line), Function: l.Func, Variables: l.Vars}) //nolint:gosec // a line number
	}
	return resp, nil
}
