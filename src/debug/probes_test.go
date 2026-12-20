package debug

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// browser is a call the gateway forwarded from a page in the browser, by person ("" for
// none).
func browser(ctx context.Context, person string) context.Context {
	return metadata.NewIncomingContext(ctx, metadata.Pairs(protocol.MDOrigin, "http://127.0.0.1:8081", protocol.MDPerson, person))
}

// hitLogs is an OTLP log export of build shop v1.2.0 with n hits of probe id and one
// ordinary log line.
func hitLogs(t *testing.T, id string, n int) []byte {
	t.Helper()
	recs := []*logspb.LogRecord{{TimeUnixNano: uint64(time.Now().UnixNano()), Body: str("not a hit")}}
	for i := range n {
		recs = append(recs, &logspb.LogRecord{TimeUnixNano: uint64(time.Now().UnixNano()) + uint64(i), SeverityText: "INFO",
			Body: str("cart total"), Attributes: []*commonpb.KeyValue{{Key: "ahto.probe.id", Value: str(id)},
				{Key: "code.file.path", Value: str("/build/shop/internal/cart/total.go")},
				{Key: "code.line.number", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: 17}}}}})
	}
	b, err := proto.Marshal(&logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{Key: "service.name", Value: str("shop")},
			{Key: "service.version", Value: str("v1.2.0")}}},
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: recs}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func poll(t *testing.T, url string) (int, []polledProbe) {
	t.Helper()
	res, err := http.Get(url) //nolint:noctx // a test against httptest
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var out struct {
		Probes []polledProbe `json:"probes"`
	}
	if res.StatusCode == http.StatusOK {
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
	}
	return res.StatusCode, out.Probes
}

// TestProbes runs a probe's life: asked for, approved in the browser, polled by its
// service, hit more often than it takes, done; and the limits, expiry and audit around it.
func TestProbes(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)
	s := NewServer(st, nil, lake{files: []string{"internal/cart/total.go"}})
	var mu sync.Mutex
	var notes []string
	s.SetAudit(func(action, person, target string, err error) {
		mu.Lock()
		defer mu.Unlock()
		notes = append(notes, action+" "+person+" "+status.Code(err).String())
	})
	ctx := t.Context()

	// An agent asks for a logpoint; it waits for a person.
	c, err := s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", Version: "v1.2.0", File: "internal/cart/total.go",
		Line: 17, Kind: "logpoint", Message: "cart total"})
	if err != nil {
		t.Fatal(err)
	}
	p := c.GetProbe()
	if p.GetState() != "pending" || p.GetRequestedBy() != "local" || p.GetMaxHits() != ProbeHits || p.GetCode().GetPath() != "internal/cart/total.go" ||
		p.GetExpireTime().AsTime().Sub(p.GetCreateTime().AsTime()) != ProbeTTL {
		t.Fatalf("created %v", p)
	}
	if code, live := poll(t, hs.URL+"/v1/probes?service=shop&version=v1.2.0"); code != http.StatusOK || len(live) != 0 {
		t.Fatalf("pending is not set: %d %v", code, live)
	}
	// A hit of a probe that is not live is dropped; the ordinary line is kept.
	if code, body := post(t, hs.URL+"/v1/logs", "application/x-protobuf", hitLogs(t, p.GetId(), 1), false); code != http.StatusOK {
		t.Fatalf("logs: %d %s", code, body)
	}
	if ls, _ := s.ListLogs(ctx, &debugv1.ListLogsRequest{ProbeId: p.GetId()}); len(ls.GetLogs()) != 0 {
		t.Fatalf("kept a hit of a pending probe: %v", ls)
	}

	// Approval takes a browser call, and with identity on, a person.
	if _, err := s.ApproveProbe(ctx, &debugv1.ApproveProbeRequest{Id: p.GetId()}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("approve without a browser: %v", err)
	}
	s.RequireSignIn(true)
	if _, err := s.ApproveProbe(browser(ctx, ""), &debugv1.ApproveProbeRequest{Id: p.GetId()}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("approve without a person: %v", err)
	}
	if _, err := s.ApproveProbe(browser(ctx, "p1"), &debugv1.ApproveProbeRequest{Id: "nope"}); status.Code(err) != codes.NotFound {
		t.Fatalf("approve a missing probe: %v", err)
	}
	a, err := s.ApproveProbe(browser(ctx, "p1"), &debugv1.ApproveProbeRequest{Id: p.GetId()})
	if err != nil || a.GetProbe().GetState() != "live" || a.GetProbe().GetApprovedBy() != "p1" {
		t.Fatalf("approve: %v %v", a, err)
	}
	if _, err := s.ApproveProbe(browser(ctx, "p1"), &debugv1.ApproveProbeRequest{Id: p.GetId()}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("approve twice: %v", err)
	}

	// Its service sees it, only on loopback and only for its build.
	code, live := poll(t, hs.URL+"/v1/probes?service=shop&version=v1.2.0")
	if code != http.StatusOK || len(live) != 1 || live[0].ID != p.GetId() || live[0].Message != "cart total" || live[0].Line != 17 || live[0].MaxHits != ProbeHits {
		t.Fatalf("poll: %d %v", code, live)
	}
	if _, live := poll(t, hs.URL+"/v1/probes?service=shop&version=v1.3.0"); len(live) != 0 {
		t.Fatalf("another build sees it: %v", live)
	}
	if code, _ := poll(t, hs.URL+"/v1/probes"); code != http.StatusBadRequest {
		t.Fatalf("no service: %d", code)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, hs.URL+"/v1/probes?service=shop&version=v1.2.0", nil)
	req.Host = "debug.example.com"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusForbidden || res.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("non-loopback host: %d", res.StatusCode)
	}

	// Seven hits in two exports: the probe keeps five, then it is done and no longer set.
	for _, n := range []int{3, 4} {
		if code, body := post(t, hs.URL+"/v1/logs", "application/x-protobuf", hitLogs(t, p.GetId(), n), false); code != http.StatusOK {
			t.Fatalf("logs: %d %s", code, body)
		}
	}
	ls, err := s.ListLogs(ctx, &debugv1.ListLogsRequest{ProbeId: p.GetId(), PageSize: 50})
	if err != nil || len(ls.GetLogs()) != ProbeHits || ls.GetLogs()[0].GetProbeId() != p.GetId() || ls.GetLogs()[0].GetCode().GetLine() != 17 {
		t.Fatalf("hits: %v %v", ls, err)
	}
	all, _ := s.ListLogs(ctx, &debugv1.ListLogsRequest{PageSize: 50})
	if len(all.GetLogs()) != ProbeHits+3 {
		t.Fatalf("ordinary lines: %d logs", len(all.GetLogs()))
	}
	got, err := s.ListProbes(ctx, &debugv1.ListProbesRequest{Service: "shop"})
	if err != nil || len(got.GetProbes()) != 1 || got.GetProbes()[0].GetState() != "done" || got.GetProbes()[0].GetHits() != ProbeHits ||
		got.GetProbes()[0].GetEndTime() == nil {
		t.Fatalf("done: %v %v", got, err)
	}
	if _, live := poll(t, hs.URL+"/v1/probes?service=shop&version=v1.2.0"); len(live) != 0 {
		t.Fatalf("a done probe is still set: %v", live)
	}

	// Two probes per build may wait or run; a third waits for one to go.
	var ids []string
	for range ProbesPerBuild {
		c, err := s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", Version: "v1.2.0", File: "internal/cart/total.go", Line: 20, Kind: "snapshot"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, c.GetProbe().GetId())
	}
	if _, err := s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", Version: "v1.2.0", File: "a.go", Line: 1, Kind: "snapshot"}); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("third probe: %v", err)
	}
	if _, err := s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", Version: "v1.3.0", File: "a.go", Line: 1, Kind: "snapshot"}); err != nil {
		t.Fatalf("another build has its own limit: %v", err)
	}
	r, err := s.RemoveProbe(ctx, &debugv1.RemoveProbeRequest{Id: ids[0]})
	if err != nil || r.GetProbe().GetState() != "removed" {
		t.Fatalf("remove: %v %v", r, err)
	}
	if r, err := s.RemoveProbe(ctx, &debugv1.RemoveProbeRequest{Id: ids[0]}); err != nil || r.GetProbe().GetState() != "removed" {
		t.Fatalf("remove twice: %v %v", r, err)
	}
	if _, err := s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", Version: "v1.2.0", File: "a.go", Line: 1, Kind: "snapshot"}); err != nil {
		t.Fatalf("after remove: %v", err)
	}

	// Half an hour on, the pending ones expire unapproved.
	st.now = func() time.Time { return time.Now().Add(ProbeTTL + time.Minute) }
	pend, err := s.ListProbes(ctx, &debugv1.ListProbesRequest{State: "pending"})
	if err != nil || len(pend.GetProbes()) != 0 {
		t.Fatalf("still pending: %v %v", pend, err)
	}
	if _, err := s.ApproveProbe(browser(ctx, "p1"), &debugv1.ApproveProbeRequest{Id: ids[1]}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("approve an expired probe: %v", err)
	}
	exp, _ := s.ListProbes(ctx, &debugv1.ListProbesRequest{State: "expired", PageSize: 2})
	if len(exp.GetProbes()) != 2 || exp.GetNextPageToken() == "" {
		t.Fatalf("expired page: %v", exp)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{"debug.probe.approve  PermissionDenied", "debug.probe.approve  PermissionDenied",
		"debug.probe.approve p1 NotFound", "debug.probe.approve p1 OK"}
	for _, w := range want {
		found := false
		for _, n := range notes {
			found = found || n == w
		}
		if !found {
			t.Fatalf("audit has no %q: %q", w, notes)
		}
	}
}

func TestProbeRefusals(t *testing.T) {
	st := openStore(t)
	s := NewServer(st, nil, nil)
	ctx := t.Context()
	for name, req := range map[string]*debugv1.CreateProbeRequest{
		"no service":           {File: "a.go", Line: 1, Kind: "snapshot"},
		"no file":              {Service: "shop", Line: 1, Kind: "snapshot"},
		"line 0":               {Service: "shop", File: "a.go", Kind: "snapshot"},
		"record, a message":    {Service: "shop", File: "a.go", Line: 1, Kind: "record", Message: "x"},
		"unknown kind":         {Service: "shop", File: "a.go", Line: 1, Kind: "breakpoint"},
		"logpoint, no message": {Service: "shop", File: "a.go", Line: 1, Kind: "logpoint", Message: "  "},
		"snapshot, a message":  {Service: "shop", File: "a.go", Line: 1, Kind: "snapshot", Message: "x"},
		"long message":         {Service: "shop", File: "a.go", Line: 1, Kind: "logpoint", Message: string(make([]byte, ProbeMessageMax+1))},
	} {
		if _, err := s.CreateProbe(ctx, req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.ListProbes(ctx, &debugv1.ListProbesRequest{State: "sleeping"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("bad state: %v", err)
	}
	if _, err := s.RemoveProbe(ctx, &debugv1.RemoveProbeRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("remove no id: %v", err)
	}
	// A public gateway, or one remote callers reach, refuses the debugger outright.
	s.SetPublic(true)
	if _, err := s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", File: "a.go", Line: 1, Kind: "snapshot"}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("public: %v", err)
	}
}

// TestProbeHitsRace sends hits of one probe from several exports at once: the probe never
// keeps more than its limit.
func TestProbeHitsRace(t *testing.T) {
	st := openStore(t)
	ctx := t.Context()
	p, err := st.createProbe(ctx, probeRow{Service: "shop", Version: "v1.2.0", File: "a.go", Line: 1, Kind: "snapshot", RequestedBy: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.approveProbe(ctx, p.ID, "p1"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	kept := make([]int, 8)
	errs := make([]error, 8)
	for i := range kept {
		wg.Go(func() {
			got, err := st.admitHits(ctx, build{Service: "shop", Version: "v1.2.0"}, map[string]int{p.ID: 2, "other": 1})
			kept[i], errs[i] = got[p.ID], err
		})
	}
	wg.Wait()
	sum := 0
	for i, k := range kept {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		sum += k
	}
	r, err := st.probeRow(ctx, p.ID)
	if err != nil || sum != ProbeHits || r.Hits != ProbeHits || r.State != probeDone {
		t.Fatalf("kept %d, probe %+v %v", sum, r, err)
	}
	if _, err := st.removeProbe(ctx, "nope"); !errors.Is(err, errNotFound) {
		t.Fatalf("remove missing: %v", err)
	}
}

// TestNodeStatsRefusals: the handler refuses node stats on a public or remote gateway
// without sign-in itself, not only through the gateway's deny list; with sign-in on, or on
// loopback, the call reaches the collector (none here, so UNAVAILABLE).
func TestNodeStatsRefusals(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		public, remote, signIn bool
		want                   codes.Code
	}{
		{name: "loopback", want: codes.Unavailable},
		{name: "public", public: true, want: codes.PermissionDenied},
		{name: "remote", remote: true, want: codes.PermissionDenied},
		{name: "public, sign-in", public: true, signIn: true, want: codes.Unavailable},
		{name: "remote, sign-in", remote: true, signIn: true, want: codes.Unavailable},
	} {
		s := NewServer(openStore(t), nil, nil)
		s.SetPublic(tc.public)
		s.AllowRemote(tc.remote)
		s.RequireSignIn(tc.signIn)
		if _, err := s.GetNodeStats(t.Context(), &debugv1.GetNodeStatsRequest{WindowSeconds: 1}); status.Code(err) != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
}

// TestProbeCallerIsFromGateway gives a probe call two ahto-person values: the probe sees
// the first, the same person protocol.FromGateway reads.
func TestProbeCallerIsFromGateway(t *testing.T) {
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(protocol.MDOrigin, "http://127.0.0.1:8081", protocol.MDPerson, "alice", protocol.MDPerson, "mallory"))
	want := protocol.FromGateway(ctx, protocol.MDPerson)
	if want != "alice" {
		t.Fatalf("FromGateway = %q", want)
	}
	if got := who(ctx); got != want {
		t.Errorf("who = %q, want %q", got, want)
	}
	st := openStore(t)
	s := NewServer(st, nil, nil)
	r, err := s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", File: "a.go", Line: 1, Kind: "snapshot"})
	if err != nil {
		t.Fatal(err)
	}
	if r.GetProbe().GetRequestedBy() != "alice" {
		t.Errorf("requested by %q", r.GetProbe().GetRequestedBy())
	}
}
