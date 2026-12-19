// Package base implements ahto.base.v1.BaseService, the service the gateway always
// carries. It answers from inside the process, so a gateway with no backend in its
// config still has tools to list and a stream to try.
package base

import (
	"context"
	"net/http"
	"runtime"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/buildinfo"
	"github.com/inorbithr/ahto/src/internal/hidden"
	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/internal/tick"
	"github.com/inorbithr/ahto/src/sandbox"
)

// Limits of Watch.
const (
	DefaultWatchCount    = 3
	MaxWatchCount        = 100
	DefaultWatchInterval = 100 * time.Millisecond
	MaxWatchInterval     = 10 * time.Second
	// DefaultStatusEvery is how often WatchStatus compares the status.
	DefaultStatusEvery = time.Second
)

// Service is the BaseService server.
type Service struct {
	basev1.UnimplementedBaseServiceServer

	// Version and Environment are what GetInfo answers.
	Version, Environment string
	// Started is when the process started, for GetInfo. Zero leaves it out.
	Started time.Time
	// Listen, AllowRemote, TLS and Surfaces are the gateway's listen settings, and
	// Public its public mode, for GetInfo. Surfaces is called on every GetInfo; nil means none.
	Listen                   string
	AllowRemote, TLS, Public bool
	Surfaces                 func() []*basev1.Surface
	// Denied lists the rpcs the gateway refuses, for GetInfo. Nil means none.
	Denied func() []string
	// Grants names the grants the caller of ctx holds, for GetInfo (identity.Service.Grants).
	// Nil leaves the list empty.
	Grants func(ctx context.Context) []string
	// Parsed are the languages the build parses, for GetInfo.
	Parsed []*basev1.ParsedLanguage
	// RestartsRecent and LastUncleanStop are what GetInfo says of the restart record
	// (internal/restartlog): starts with no clean stop in between, and when the last unclean
	// run was last seen alive (RFC 3339).
	RestartsRecent  int
	LastUncleanStop string
	// WritesNeedToken says whether every write needs the write token (protocol.Gateway.WritesNeedToken).
	WritesNeedToken func() bool
	// KeepsRecord says whether the request record is stored on disk (protocol.Gateway.KeepsRecord).
	KeepsRecord func() bool
	// Features names the optional things this gateway has switched on in its settings
	// ("identity", "p2p.phone"); GetInfo merges them into capabilities with the ones the
	// binary registers (buildinfo.Capabilities). Nil means none.
	Features func() []string
	// Sandbox is the host's sandbox probe, for GetSandbox (sandbox.Probe, cached after its
	// first run). Nil answers an empty report.
	Sandbox func() *sandbox.Report
	// Person says whether the caller of ctx is a signed-in person (the gateway's person
	// metadata is set). GetSandbox answers a public gateway's other callers nothing. Nil
	// means no caller is.
	Person func(ctx context.Context) bool
	// NodeCredential is the gateway's own node key as a credential id in hex
	// (identity.Service.Owner), for GetInfo. Nil, or "", leaves it out.
	NodeCredential func() string
	// Builds is the record of background builds and warm-ups, and SpillHits the spill cap
	// hits since start and in the last hour (buildhealth.Log), for GetInfo. Nil leaves them out.
	Builds    func() []*basev1.BuildHealth
	SpillHits func() (total, lastHour int)
	// NamesVisible says whether the caller of ctx may see repository names in Builds
	// (Options.NamesVisible). Nil shows them.
	NamesVisible func(ctx context.Context) bool
	// Backends answers ListServices. Nil means no backends.
	Backends func() []*basev1.Backend
	// Authority is the network authority WatchStatus reports (identity.Service.AuthorityStatus).
	// Nil leaves it out.
	Authority func() *identityv1.GetAuthorityStatusResponse
	// StatusEvery is how often WatchStatus compares the status. Zero means
	// DefaultStatusEvery.
	StatusEvery time.Duration
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// UpdateAPI and HTTP are where and how CheckUpdate asks; empty means the UpdateAPI
	// constant and a client with a 10 second timeout.
	UpdateAPI string
	HTTP      *http.Client

	// update is CheckUpdate's last answer and until when it holds.
	update struct {
		sync.Mutex
		last  *basev1.CheckUpdateResponse
		until time.Time
	}
}

func (s *Service) clock() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) now() string { return s.clock().UTC().Format(time.RFC3339Nano) }

// Ping echoes the message with the server time.
func (s *Service) Ping(_ context.Context, req *basev1.PingRequest) (*basev1.PingResponse, error) {
	return &basev1.PingResponse{Message: req.GetMessage(), Time: s.now()}, nil
}

// GetInfo returns the version, the environment, the build and the runtime of the
// gateway, and where it listens.
func (s *Service) GetInfo(ctx context.Context, _ *basev1.GetInfoRequest) (*basev1.GetInfoResponse, error) {
	out := &basev1.GetInfoResponse{
		Version: s.Version, Environment: s.Environment,
		GoVersion: runtime.Version(), Os: runtime.GOOS, Arch: runtime.GOARCH,
		Listen: s.Listen, AllowRemote: s.AllowRemote, Tls: s.TLS, Public: s.Public,
		Local:           !s.Public && !s.AllowRemote && loopback.Addr(s.Listen),
		ParsedLanguages: s.Parsed,
		RestartsRecent:  int32(s.RestartsRecent), LastUncleanStop: s.LastUncleanStop,
	}
	if s.Public && hidden.OnPublic("protocol.listen", s.Listen) != "" {
		out.Listen = ""
	}
	if !s.Started.IsZero() {
		out.StartedAt = s.Started.UTC().Format(time.RFC3339)
	}
	out.Commit, out.BuildTime = buildinfo.VCS()
	out.Channel, out.InstalledBy, out.BuildOrigin = buildinfo.Channel(s.Version), buildinfo.InstalledBy(s.Version), buildinfo.Origin()
	out.Signer, out.ApiLevel, out.Capabilities = buildinfo.Signer(), buildinfo.APILevel, buildinfo.Capabilities()
	if s.Features != nil {
		out.Capabilities = append(out.Capabilities, s.Features()...)
		slices.Sort(out.Capabilities)
		out.Capabilities = slices.Compact(out.Capabilities)
	}
	if s.NodeCredential != nil {
		out.NodeCredentialId = s.NodeCredential()
	}
	if s.Surfaces != nil {
		out.Surfaces = s.Surfaces()
	}
	if s.Denied != nil {
		out.DeniedRpcs = s.Denied()
	}
	if s.WritesNeedToken != nil {
		out.WritesNeedToken = s.WritesNeedToken()
	}
	if s.KeepsRecord != nil {
		out.KeepsRequestRecord = s.KeepsRecord()
	}
	if s.Grants != nil {
		out.Grants = s.Grants(ctx)
	}
	if s.Builds != nil {
		out.Builds = WithoutNames(s.Builds(), s.NamesVisible == nil || s.NamesVisible(ctx))
	}
	if s.SpillHits != nil {
		total, hour := s.SpillHits()
		out.SpillCapHits, out.SpillCapHitsLastHour = int32(total), int32(hour) //nolint:gosec // bounded record
	}
	return out, nil
}

// GetSandbox answers the host's sandbox probe. It reads the cached report and runs no
// probe. A public gateway answers a caller who is not a signed-in person an empty response
// (the host's facts are not for a visitor), and a signed-in person the names and statuses
// without the kernel, the values and the reasons.
func (s *Service) GetSandbox(ctx context.Context, _ *basev1.GetSandboxRequest) (*basev1.GetSandboxResponse, error) {
	if s.Public && (s.Person == nil || !s.Person(ctx)) {
		return &basev1.GetSandboxResponse{}, nil
	}
	out := &basev1.GetSandboxResponse{Os: runtime.GOOS, Arch: runtime.GOARCH}
	if s.Sandbox == nil {
		return out, nil
	}
	r := s.Sandbox()
	out.Os, out.Arch, out.ProbedAt = r.OS, r.Arch, r.ProbedAt.UTC().Format(time.RFC3339)
	if !s.Public {
		out.Kernel = r.Kernel
	}
	out.Items = make([]*basev1.SandboxItem, len(r.Items))
	for i, it := range r.Items {
		out.Items[i] = &basev1.SandboxItem{Name: it.Name, Status: it.Status, Value: it.Value, Reason: it.Reason}
		if s.Public {
			out.Items[i].Value, out.Items[i].Reason = "", ""
		}
	}
	return out, nil
}

// WithoutNames is builds as they are when names is true. Otherwise it is one entry per kind
// with no repository name: the failure count added, the longest streak, the latest times and the worst outcome (spill
// cap, then memory, then other, then ok), so a caller that may not list repositories cannot
// count them from the number of entries. /healthz?verbose and GetInfo answer such callers.
func WithoutNames(builds []*basev1.BuildHealth, names bool) []*basev1.BuildHealth {
	if names {
		return builds
	}
	var out []*basev1.BuildHealth
	at := map[string]*basev1.BuildHealth{}
	for _, b := range builds {
		m := at[b.GetKind()]
		if m == nil {
			m = &basev1.BuildHealth{Kind: b.GetKind(), LastOutcome: b.GetLastOutcome()}
			at[m.Kind] = m
			out = append(out, m)
		}
		m.FailuresSinceStart += b.GetFailuresSinceStart()
		// A streak belongs to one repository: the longest, never the sum, or two repositories
		// failing once each would read as two in a row.
		m.ConsecutiveFailures = max(m.ConsecutiveFailures, b.GetConsecutiveFailures())
		// RFC 3339 UTC strings of one layout order as text; "" (never) is the least.
		m.LastOk = max(m.LastOk, b.GetLastOk())
		m.LastFailure = max(m.LastFailure, b.GetLastFailure())
		if outcomeRank(b.GetLastOutcome()) > outcomeRank(m.LastOutcome) {
			m.LastOutcome = b.GetLastOutcome()
		}
	}
	return out
}

// outcomeRank orders the outcomes of buildhealth by how bad they are.
func outcomeRank(o string) int {
	switch o {
	case "spill_cap":
		return 3
	case "memory":
		return 2
	case "ok", "":
		return 0
	}
	return 1
}

// ListServices returns the backends of the gateway and whether each is ready.
func (s *Service) ListServices(context.Context, *basev1.ListServicesRequest) (*basev1.ListServicesResponse, error) {
	var backends []*basev1.Backend
	if s.Backends != nil {
		backends = s.Backends()
	}
	return &basev1.ListServicesResponse{Backends: backends}, nil
}

// Watch sends count ticks, one per interval, and ends.
func (s *Service) Watch(req *basev1.WatchRequest, stream grpc.ServerStreamingServer[basev1.WatchResponse]) error {
	count := int(req.GetCount())
	interval := time.Duration(req.GetIntervalMs()) * time.Millisecond
	if count == 0 {
		count = DefaultWatchCount
	}
	if interval == 0 {
		interval = DefaultWatchInterval
	}
	if count < 0 || count > MaxWatchCount {
		return status.Errorf(codes.InvalidArgument, "count must be between 1 and %d", MaxWatchCount)
	}
	if interval < 0 || interval > MaxWatchInterval {
		return status.Errorf(codes.InvalidArgument, "interval_ms must be between 1 and %d", MaxWatchInterval.Milliseconds())
	}
	ctx := stream.Context()
	for i := 1; i <= count; i++ {
		if i > 1 {
			if err := tick.Sleep(ctx, interval); err != nil {
				return status.FromContextError(err).Err()
			}
		}
		if err := stream.Send(&basev1.WatchResponse{Sequence: int32(i), Time: s.now()}); err != nil { //nolint:gosec // i is at most MaxWatchCount
			return err
		}
	}
	return nil
}

// WatchStatus sends the status of the gateway, GetInfo and ListServices together, then
// the whole status again each time it changes. It ends when the caller goes away.
func (s *Service) WatchStatus(_ *basev1.WatchStatusRequest, stream grpc.ServerStreamingServer[basev1.WatchStatusResponse]) error {
	ctx := stream.Context()
	every := s.StatusEvery
	if every <= 0 {
		every = DefaultStatusEvery
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	var last *basev1.WatchStatusResponse
	for {
		info, err := s.GetInfo(ctx, &basev1.GetInfoRequest{})
		if err != nil {
			return err
		}
		list, err := s.ListServices(ctx, &basev1.ListServicesRequest{})
		if err != nil {
			return err
		}
		msg := &basev1.WatchStatusResponse{Info: info, Backends: list.GetBackends()}
		if s.Authority != nil {
			msg.Authority = s.Authority()
		}
		if last == nil || !proto.Equal(last, msg) {
			if err := stream.Send(msg); err != nil {
				return err
			}
			last = msg
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}
