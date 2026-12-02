package debug

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/sdk/go/probe"
)

// attr is a log record's attribute by key, and whether it is there.
func attr(r *debugv1.LogRecord, key string) (string, bool) {
	for _, a := range r.GetAttributes() {
		if a.GetKey() == key {
			return a.GetValue(), true
		}
	}
	return "", false
}

// TestSDKProbe runs the Go probe SDK against the gateway end to end: a site stays off
// until a person approves its probe, fires only the hits the probe takes, sends what it
// saw with secrets redacted and long values cut, and goes off again when the probe is
// done, removed, or the gateway cannot be reached.
func TestSDKProbe(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)
	s := NewServer(st, nil, lake{files: []string{"internal/cart/total.go"}})
	ctx := t.Context()

	a, err := probe.Start(ctx, probe.Config{Service: "shop", Version: "v1.2.0", Endpoint: hs.URL, Poll: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close(t.Context()) })
	site := a.Site("/build/shop/internal/cart/total.go", 17)
	other := a.Site("/build/shop/internal/cart/total.go", 30)

	c, err := s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", Version: "v1.2.0", File: "internal/cart/total.go", Line: 17, Kind: "snapshot"})
	if err != nil {
		t.Fatal(err)
	}
	id := c.GetProbe().GetId()
	if err := a.Refresh(ctx); err != nil || site.On() {
		t.Fatalf("a pending probe turned the site on (err %v)", err)
	}
	if _, err := s.ApproveProbe(browser(ctx, "p1"), &debugv1.ApproveProbeRequest{Id: id}); err != nil {
		t.Fatal(err)
	}
	if err := a.Refresh(ctx); err != nil || !site.On() || other.On() {
		t.Fatalf("after approval: site %v, other site %v, err %v", site.On(), other.On(), err)
	}

	// Seven passes over the line: the probe takes five.
	tid, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	sid, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	tctx := trace.ContextWithSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled}))
	type user struct {
		Name  string
		Token string
	}
	long := strings.Repeat("x", 1000)
	for i := range 7 {
		if site.On() {
			site.Hit(tctx, probe.Int("i", i), probe.String("password", "hunter2"), probe.Any("user", user{Name: "ada", Token: "tok-9"}), probe.String("note", long))
		}
	}
	if err := a.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	ls, err := s.ListLogs(ctx, &debugv1.ListLogsRequest{ProbeId: id, PageSize: 50})
	if err != nil || len(ls.GetLogs()) != ProbeHits {
		t.Fatalf("hits: %d logs, err %v", len(ls.GetLogs()), err)
	}
	for _, r := range ls.GetLogs() {
		if r.GetBody() != "snapshot" || r.GetTraceId() != tid.String() || r.GetSpanId() != sid.String() || r.GetCode().GetLine() != 17 ||
			r.GetCode().GetPath() != "internal/cart/total.go" {
			t.Fatalf("record %v", r)
		}
		if v, _ := attr(r, "var.password"); v != "[redacted]" {
			t.Errorf("var.password = %q", v)
		}
		if v, _ := attr(r, "var.user"); !strings.Contains(v, `"Name":"ada"`) || !strings.Contains(v, `"Token":"[redacted]"`) {
			t.Errorf("var.user = %q", v)
		}
		if v, _ := attr(r, "var.note"); len(v) > probe.MaxString+len("…") || !strings.HasSuffix(v, "…") {
			t.Errorf("var.note is %d bytes, not cut", len(v))
		}
		for _, at := range r.GetAttributes() {
			if strings.Contains(at.GetValue(), "hunter2") || strings.Contains(at.GetValue(), "tok-9") {
				t.Fatalf("a secret reached the gateway: %s=%s", at.GetKey(), at.GetValue())
			}
		}
	}
	if a.Dropped() != 0 {
		t.Errorf("dropped %d hits", a.Dropped())
	}
	got, _ := s.ListProbes(ctx, &debugv1.ListProbesRequest{Service: "shop"})
	if len(got.GetProbes()) != 1 || got.GetProbes()[0].GetState() != "done" {
		t.Fatalf("probe after five hits: %v", got)
	}
	if err := a.Refresh(ctx); err != nil || site.On() {
		t.Fatalf("a done probe left the site on (err %v)", err)
	}

	// A logpoint fills its message from the values passed.
	c, err = s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", Version: "v1.2.0", File: "internal/cart/total.go", Line: 17,
		Kind: "logpoint", Message: "total {total} for {user}"})
	if err != nil {
		t.Fatal(err)
	}
	id = c.GetProbe().GetId()
	if _, err := s.ApproveProbe(browser(ctx, "p1"), &debugv1.ApproveProbeRequest{Id: id}); err != nil {
		t.Fatal(err)
	}
	if err := a.Refresh(ctx); err != nil || !site.On() {
		t.Fatalf("logpoint not on (err %v)", err)
	}
	site.Hit(ctx, probe.Int("total", 42), probe.String("user", "ada"))
	if err := a.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	ls, err = s.ListLogs(ctx, &debugv1.ListLogsRequest{ProbeId: id})
	if err != nil || len(ls.GetLogs()) != 1 || ls.GetLogs()[0].GetBody() != "total 42 for ada" || ls.GetLogs()[0].GetTraceId() != "" {
		t.Fatalf("logpoint: %v %v", ls, err)
	}
	if _, err := s.RemoveProbe(ctx, &debugv1.RemoveProbeRequest{Id: id}); err != nil {
		t.Fatal(err)
	}
	if err := a.Refresh(ctx); err != nil || site.On() {
		t.Fatalf("a removed probe left the site on (err %v)", err)
	}

	// A record probe follows the call that ran its line: each site the call runs, in it or
	// in what it calls, is one step, until the call returns.
	c, err = s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", Version: "v1.2.0", File: "internal/cart/total.go", Line: 17, Kind: "record"})
	if err != nil || c.GetProbe().GetMaxHits() != RecordHits {
		t.Fatalf("record probe: %v %v", c, err)
	}
	id = c.GetProbe().GetId()
	if _, err := s.ApproveProbe(browser(ctx, "p1"), &debugv1.ApproveProbeRequest{Id: id}); err != nil {
		t.Fatal(err)
	}
	if err := a.Refresh(ctx); err != nil || !site.On() {
		t.Fatalf("record probe not on (err %v)", err)
	}
	after := a.Site("/build/shop/internal/cart/total.go", 40)
	if cartTotal(ctx, site, other, 2) != 10 {
		t.Fatal("cartTotal")
	}
	after.Hit(ctx, probe.Int("x", 1)) // the call returned: not a step
	if err := a.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	ls, err = s.ListLogs(ctx, &debugv1.ListLogsRequest{ProbeId: id})
	if err != nil || len(ls.GetLogs()) != 3 {
		t.Fatalf("recording: %v %v", ls, err)
	}
	steps := map[string]*debugv1.LogRecord{}
	for _, r := range ls.GetLogs() {
		n, _ := attr(r, "ahto.record.step")
		steps[n] = r
	}
	rid, _ := attr(steps["1"], "ahto.record.id")
	for n, want := range map[string]struct{ depth, fn, v, val string }{
		"1": {"0", ".cartTotal", "var.items", "2"}, "2": {"1", ".cartItem", "var.i", "0"}, "3": {"1", ".cartItem", "var.i", "1"},
	} {
		r := steps[n]
		d, _ := attr(r, "ahto.record.depth")
		v, _ := attr(r, want.v)
		gid, _ := attr(r, "ahto.record.id")
		if r == nil || r.GetBody() != "step" || d != want.depth || !strings.HasSuffix(r.GetCode().GetFunction(), want.fn) || v != want.val || gid != rid || len(rid) != 16 {
			t.Errorf("step %s: %v", n, r)
		}
	}
	frames, ok := attr(steps["1"], "ahto.record.frames")
	if !ok || !strings.Contains(frames, "cartTotal sdk_test.go:") || strings.Contains(frames, "/build/") || strings.Contains(frames, "/Users/") {
		t.Errorf("frames %q", frames)
	}
	if _, err := s.RemoveProbe(ctx, &debugv1.RemoveProbeRequest{Id: id}); err != nil {
		t.Fatal(err)
	}
	if err := a.Refresh(ctx); err != nil || site.On() {
		t.Fatalf("a removed record probe left the site on (err %v)", err)
	}

	// The gateway gone: the agent fails closed.
	c, err = s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", Version: "v1.2.0", File: "internal/cart/total.go", Line: 17, Kind: "snapshot"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApproveProbe(browser(ctx, "p1"), &debugv1.ApproveProbeRequest{Id: c.GetProbe().GetId()}); err != nil {
		t.Fatal(err)
	}
	if err := a.Refresh(ctx); err != nil || !site.On() {
		t.Fatalf("third probe not on (err %v)", err)
	}
	hs.Close()
	if err := a.Refresh(ctx); err == nil || site.On() {
		t.Fatalf("with the gateway gone: err %v, site on %v", err, site.On())
	}
	if err := a.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	if site.On() {
		t.Fatal("a closed agent left a site on")
	}
}

// cartTotal and cartItem are a call for a record probe to follow: the entry site, then
// one item site per item, one call deeper.
//
//go:noinline
func cartTotal(ctx context.Context, entry, item *probe.Site, n int) int {
	entry.Hit(ctx, probe.Int("items", n))
	sum := 0
	for i := range n {
		sum += cartItem(ctx, item, i)
	}
	return sum
}

//go:noinline
func cartItem(ctx context.Context, item *probe.Site, i int) int {
	item.Hit(ctx, probe.Int("i", i))
	return i * 10
}
