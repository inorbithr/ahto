package base

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/buildinfo"
	"github.com/inorbithr/ahto/src/inproc"
	"github.com/inorbithr/ahto/src/sandbox"
	"google.golang.org/protobuf/proto"
)

func TestUnary(t *testing.T) {
	at := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	s := &Service{Version: "1.2.3", Environment: "development", Now: func() time.Time { return at },
		Backends: func() []*basev1.Backend { return []*basev1.Backend{{Name: "base", Ready: true}} }}

	ping, err := s.Ping(t.Context(), &basev1.PingRequest{Message: "hi"})
	if err != nil || ping.GetMessage() != "hi" || ping.GetTime() != "2026-11-23T10:00:00Z" {
		t.Errorf("ping: %v, %v", ping, err)
	}
	info, err := s.GetInfo(t.Context(), &basev1.GetInfoRequest{})
	if err != nil || info.GetVersion() != "1.2.3" || info.GetEnvironment() != "development" || info.GetPublic() {
		t.Errorf("info: %v, %v", info, err)
	}
	s.Public = true
	if info, err := s.GetInfo(t.Context(), &basev1.GetInfoRequest{}); err != nil || !info.GetPublic() {
		t.Errorf("info in public mode: %v, %v", info, err)
	}
	list, err := s.ListServices(t.Context(), &basev1.ListServicesRequest{})
	if err != nil || len(list.GetBackends()) != 1 {
		t.Errorf("services: %v, %v", list, err)
	}
}

func TestGetInfoBuildAndRuntime(t *testing.T) {
	started := time.Date(2026, 11, 23, 9, 30, 0, 0, time.FixedZone("CET", 3600))
	s := &Service{Version: "dev", Environment: "development", Started: started,
		Listen: "127.0.0.1:8080", TLS: true,
		Surfaces:       func() []*basev1.Surface { return []*basev1.Surface{{Name: "mcp", Path: "/mcp"}, {Name: "grpc"}} },
		Parsed:         []*basev1.ParsedLanguage{{Name: "Go", Parser: "go/parser", Extensions: []string{".go"}}},
		RestartsRecent: 3, LastUncleanStop: "2026-11-23T08:30:00Z"}
	info, err := s.GetInfo(t.Context(), &basev1.GetInfoRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if info.GetRestartsRecent() != 3 || info.GetLastUncleanStop() != "2026-11-23T08:30:00Z" {
		t.Errorf("restart record: %d %q", info.GetRestartsRecent(), info.GetLastUncleanStop())
	}
	if info.GetGoVersion() != runtime.Version() || info.GetOs() != runtime.GOOS || info.GetArch() != runtime.GOARCH {
		t.Errorf("runtime: %q %q %q", info.GetGoVersion(), info.GetOs(), info.GetArch())
	}
	if info.GetStartedAt() != "2026-11-23T08:30:00Z" {
		t.Errorf("started_at = %q, want UTC", info.GetStartedAt())
	}
	if info.GetListen() != "127.0.0.1:8080" || info.GetAllowRemote() || !info.GetTls() {
		t.Errorf("listen: %q remote %v tls %v", info.GetListen(), info.GetAllowRemote(), info.GetTls())
	}
	if got := info.GetSurfaces(); len(got) != 2 || got[0].GetPath() != "/mcp" || got[1].GetName() != "grpc" {
		t.Errorf("surfaces: %v", got)
	}

	if got := info.GetParsedLanguages(); len(got) != 1 || got[0].GetName() != "Go" || got[0].GetExtensions()[0] != ".go" {
		t.Errorf("parsed_languages: %v", got)
	}

	if !info.GetLocal() {
		t.Error("a loopback gateway that refuses other machines is local")
	}

	// local: loopback only, no remote calls, not public. Public mode hides the listen
	// address, which is inside the server.
	for _, c := range []struct {
		s     *Service
		local bool
	}{
		{&Service{Listen: "localhost:8080"}, true},
		{&Service{Listen: "[::1]:8080"}, true},
		{&Service{Listen: ":8080"}, false},
		{&Service{Listen: "0.0.0.0:8080"}, false},
		{&Service{Listen: "127.0.0.1:8080", AllowRemote: true}, false},
		{&Service{Listen: "127.0.0.1:8080", Public: true}, false},
	} {
		got, _ := c.s.GetInfo(t.Context(), &basev1.GetInfoRequest{})
		if got.GetLocal() != c.local {
			t.Errorf("%+v: local = %v", c.s.Listen, got.GetLocal())
		}
		if c.s.Public && got.GetListen() != "" {
			t.Errorf("public mode shows listen %q", got.GetListen())
		}
	}

	// No start time and no surfaces: both are left out, not invented.
	empty, _ := (&Service{}).GetInfo(t.Context(), &basev1.GetInfoRequest{})
	if empty.GetStartedAt() != "" || len(empty.GetSurfaces()) != 0 {
		t.Errorf("empty: %v", empty)
	}
}

// GetInfo leaves repository names out of the build record for a caller who may not list
// repositories, and keeps the kind, counts and outcome.
func TestGetInfoBuildNames(t *testing.T) {
	builds := func() []*basev1.BuildHealth {
		return []*basev1.BuildHealth{{Kind: "search_index", Name: "acme/secret", ConsecutiveFailures: 2, LastOutcome: "spill_cap"}}
	}
	for _, c := range []struct {
		visible func(context.Context) bool
		name    string
	}{{nil, "acme/secret"}, {func(context.Context) bool { return true }, "acme/secret"}, {func(context.Context) bool { return false }, ""}} {
		s := &Service{Builds: builds, NamesVisible: c.visible}
		info, err := s.GetInfo(t.Context(), &basev1.GetInfoRequest{})
		if err != nil || len(info.GetBuilds()) != 1 {
			t.Fatalf("GetInfo: %v %v", info, err)
		}
		if b := info.GetBuilds()[0]; b.GetName() != c.name || b.GetKind() != "search_index" || b.GetConsecutiveFailures() != 2 || b.GetLastOutcome() != "spill_cap" {
			t.Errorf("build = %v, want name %q", b, c.name)
		}
	}
	if builds()[0].GetName() != "acme/secret" {
		t.Error("the source record was changed")
	}
}

// With names hidden the entries are merged per kind, so the number of entries does not count
// repositories: counts added, latest times, worst outcome.
func TestWithoutNamesMergesPerKind(t *testing.T) {
	in := []*basev1.BuildHealth{
		{Kind: "search_index", Name: "a", FailuresSinceStart: 2, ConsecutiveFailures: 1, LastOk: "2026-12-10T10:00:00Z", LastFailure: "2026-12-10T11:00:00Z", LastOutcome: "other"},
		{Kind: "warm_chain", Name: "a", LastOutcome: "ok"},
		{Kind: "search_index", Name: "b", FailuresSinceStart: 3, ConsecutiveFailures: 3, LastOk: "2026-12-10T09:00:00Z", LastFailure: "2026-12-10T12:00:00Z", LastOutcome: "spill_cap"},
		{Kind: "search_index", Name: "c", LastOk: "2026-12-10T10:30:00Z", LastOutcome: "ok"},
	}
	got := WithoutNames(in, false)
	if len(got) != 2 || got[0].GetKind() != "search_index" || got[1].GetKind() != "warm_chain" {
		t.Fatalf("entries = %v, want one per kind", got)
	}
	m := got[0]
	if m.GetName() != "" || m.GetFailuresSinceStart() != 5 || m.GetConsecutiveFailures() != 3 || m.GetLastOk() != "2026-12-10T10:30:00Z" ||
		m.GetLastFailure() != "2026-12-10T12:00:00Z" || m.GetLastOutcome() != "spill_cap" {
		t.Errorf("merged = %v", m)
	}
	if len(in) != 4 || in[0].GetName() != "a" || in[0].GetFailuresSinceStart() != 2 {
		t.Error("the source record was changed")
	}
}

// A streak is per repository: two repositories failing once each merge to a streak of 1, so
// the probe's 2-in-a-row rule does not fire; one repository with 2 merges to 2.
func TestWithoutNamesStreakIsTheMaximum(t *testing.T) {
	one := WithoutNames([]*basev1.BuildHealth{
		{Kind: "search_index", Name: "a", FailuresSinceStart: 1, ConsecutiveFailures: 1},
		{Kind: "search_index", Name: "b", FailuresSinceStart: 1, ConsecutiveFailures: 1},
	}, false)
	if len(one) != 1 || one[0].GetConsecutiveFailures() != 1 || one[0].GetFailuresSinceStart() != 2 {
		t.Errorf("two repositories failing once: %v, want streak 1 and 2 failures", one)
	}
	two := WithoutNames([]*basev1.BuildHealth{
		{Kind: "search_index", Name: "a", FailuresSinceStart: 2, ConsecutiveFailures: 2},
		{Kind: "search_index", Name: "b", ConsecutiveFailures: 0},
	}, false)
	if len(two) != 1 || two[0].GetConsecutiveFailures() != 2 {
		t.Errorf("one repository failing twice: %v, want streak 2", two)
	}
}

// GetInfo carries the fields `ahto version -o json` appends (RFC 0054), over a real gRPC
// connection, and they are the same values: both read src/buildinfo.
func TestGetInfoVersionFieldsOverBufconn(t *testing.T) {
	p, err := inproc.New()
	if err != nil {
		t.Fatal(err)
	}
	basev1.RegisterBaseServiceServer(p.Server, &Service{Version: "dev"})
	p.Serve()
	t.Cleanup(p.Close)
	info, err := basev1.NewBaseServiceClient(p.Conn).GetInfo(t.Context(), &basev1.GetInfoRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// A test binary is a build from source with no stamp.
	if info.GetChannel() != "source" || info.GetBuildOrigin() != "local" || info.GetSigner() != "none" || info.GetInstalledBy() == "" {
		t.Errorf("source defaults: %v", info)
	}
	if info.GetApiLevel() != buildinfo.APILevel || !slices.Equal(info.GetCapabilities(), buildinfo.Capabilities()) {
		t.Errorf("api level %d capabilities %v", info.GetApiLevel(), info.GetCapabilities())
	}
}

// A gateway older than the fields answers none of them; the new reader sees level 0 and no
// capabilities, which is below any range a client names.
func TestGetInfoOldGatewayAnswer(t *testing.T) {
	old, err := proto.Marshal(&basev1.GetInfoResponse{Version: "v0.2.4", Commit: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	var got basev1.GetInfoResponse
	if err := proto.Unmarshal(old, &got); err != nil {
		t.Fatal(err)
	}
	if got.GetApiLevel() != 0 || len(got.GetCapabilities()) != 0 || got.GetChannel() != "" || got.GetInstalledBy() != "" {
		t.Errorf("old answer read as %v", &got)
	}
}

// The hot path of a poll: GetInfo against a running service.
func BenchmarkGetInfo(b *testing.B) {
	s := &Service{Version: "v0.3.0", Environment: "production", Listen: "127.0.0.1:8080"}
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.GetInfo(ctx, &basev1.GetInfoRequest{}); err != nil {
			b.Fatal(err)
		}
	}
}

// Capabilities are the binary's plus what the settings switch on, sorted, with no duplicate.
func TestGetInfoFeaturesJoinCapabilities(t *testing.T) {
	s := &Service{Version: "dev", Features: func() []string { return []string{"p2p.phone", "identity", "version-fields"} }}
	info, err := s.GetInfo(t.Context(), &basev1.GetInfoRequest{})
	if err != nil {
		t.Fatal(err)
	}
	want := append(buildinfo.Capabilities(), "identity", "p2p.phone")
	slices.Sort(want)
	if got := info.GetCapabilities(); !slices.Equal(got, slices.Compact(want)) || info.GetApiLevel() != buildinfo.APILevel {
		t.Errorf("capabilities %v level %d, want %v", got, info.GetApiLevel(), want)
	}
}

func sandboxReport() *sandbox.Report {
	return &sandbox.Report{OS: "linux", Arch: "amd64", Kernel: "Linux 6.8.0", ProbedAt: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC), Items: []sandbox.Item{
		{Name: sandbox.ItemLandlock, Status: sandbox.StatusOK, Value: "abi 4", Reason: "landlock_create_ruleset reports ABI 4"},
		{Name: sandbox.ItemUserNS, Status: sandbox.StatusMissing, Reason: "clone(CLONE_NEWUSER) is refused"},
	}}
}

// GetSandbox answers the cached probe; a public gateway answers a caller who is no signed-in
// person nothing, and a signed-in person the names and statuses without the kernel and the reasons; GetInfo names no sandbox capability, since none is active.
func TestGetSandbox(t *testing.T) {
	s := &Service{Sandbox: sandboxReport}
	got, err := s.GetSandbox(t.Context(), &basev1.GetSandboxRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetOs() != "linux" || got.GetKernel() != "Linux 6.8.0" || got.GetProbedAt() != "2026-12-18T09:00:00Z" || len(got.GetItems()) != 2 {
		t.Fatalf("response %v", got)
	}
	if it := got.GetItems()[0]; it.GetName() != "landlock" || it.GetStatus() != "ok" || it.GetValue() != "abi 4" || it.GetReason() == "" {
		t.Errorf("item %v", it)
	}
	// A probe time in another zone is still answered in UTC (issue 1885).
	zoned := sandboxReport()
	zoned.ProbedAt = time.Date(2026, 12, 18, 11, 0, 0, 0, time.FixedZone("CEST", 2*60*60))
	if z, _ := (&Service{Sandbox: func() *sandbox.Report { return zoned }}).GetSandbox(t.Context(), &basev1.GetSandboxRequest{}); z.GetProbedAt() != "2026-12-18T09:00:00Z" {
		t.Errorf("probed_at %q, want 2026-12-18T09:00:00Z", z.GetProbedAt())
	}
	s.Public = true
	if anon, _ := s.GetSandbox(t.Context(), &basev1.GetSandboxRequest{}); anon.GetOs() != "" || anon.GetProbedAt() != "" || len(anon.GetItems()) != 0 {
		t.Errorf("a public gateway answered a caller who is no person: %v", anon)
	}
	s.Person = func(context.Context) bool { return false }
	if anon, _ := s.GetSandbox(t.Context(), &basev1.GetSandboxRequest{}); len(anon.GetItems()) != 0 {
		t.Errorf("a caller who is no person: %v", anon)
	}
	s.Person = func(context.Context) bool { return true }
	pub, _ := s.GetSandbox(t.Context(), &basev1.GetSandboxRequest{})
	if len(pub.GetItems()) != 2 || pub.GetKernel() != "" || pub.GetItems()[0].GetStatus() != "ok" || pub.GetItems()[0].GetReason() != "" || pub.GetItems()[0].GetValue() != "" {
		t.Errorf("public response %v", pub)
	}
	if got.GetItems()[0].GetReason() == "" {
		t.Error("the public answer changed the cached report")
	}
	none, _ := (&Service{}).GetSandbox(t.Context(), &basev1.GetSandboxRequest{})
	if len(none.GetItems()) != 0 {
		t.Errorf("no probe set: %v", none)
	}
	info, _ := (&Service{Sandbox: sandboxReport}).GetInfo(t.Context(), &basev1.GetInfoRequest{})
	for _, c := range info.GetCapabilities() {
		if strings.HasPrefix(c, "agent-sandbox") {
			t.Errorf("capability %q claims an active sandbox in phase 0", c)
		}
	}
}

// The hot path of a read of the probe: the cached report turned into the response.
func BenchmarkGetSandbox(b *testing.B) {
	r := sandboxReport()
	s := &Service{Sandbox: func() *sandbox.Report { return r }}
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.GetSandbox(ctx, &basev1.GetSandboxRequest{}); err != nil {
			b.Fatal(err)
		}
	}
}
