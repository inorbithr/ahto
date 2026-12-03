package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
)

type inner struct {
	Name     string
	APIToken string
	deep     *level
}

type level struct {
	Next *level
	N    int
}

type cart struct {
	ID       int64
	Items    []string
	Password string
	Owner    inner
	Meta     map[string]any
	When     time.Time
	when     time.Time
	note     string
	Raw      []byte
	Err      error
	Fn       func()
	Self     *cart
}

// kv is the field key of a kvlist value, nil when it is not there.
func kv(v *commonpb.AnyValue, key string) *commonpb.AnyValue {
	for _, e := range v.GetKvlistValue().GetValues() {
		if e.GetKey() == key {
			return e.GetValue()
		}
	}
	return nil
}

func TestCapture(t *testing.T) {
	when := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	c := &cart{
		ID: 7, Items: []string{"a", "b"}, Password: "hunter2", note: "private note",
		Owner: inner{Name: "ada", APIToken: "tok-1", deep: &level{N: 1, Next: &level{N: 2, Next: &level{N: 3}}}},
		Meta:  map[string]any{"session_id": "s-1", "b": 2, "a": []int{1}},
		When:  when, when: when, Raw: []byte("hi"), Err: errors.New("boom"), Fn: func() {},
	}
	c.Self = c
	cp := capture{left: MaxBytes, redact: func(n string) bool { return n == "note" }}
	v := cp.value(Any("cart", c))

	for key, want := range map[string]string{"Password": redacted, "note": redacted, "Err": "boom", "When": "2026-11-30T12:00:00Z", "when": "time.Time", "Fn": "func()"} {
		if got := kv(v, key).GetStringValue(); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := kv(v, "ID").GetIntValue(); got != 7 {
		t.Errorf("ID = %d", got)
	}
	if got := string(kv(v, "Raw").GetBytesValue()); got != "hi" {
		t.Errorf("Raw = %q", got)
	}
	owner := kv(v, "Owner")
	if got := kv(owner, "APIToken").GetStringValue(); got != redacted {
		t.Errorf("nested APIToken = %q, want redacted", got)
	}
	// cart (0) → Owner (1) → deep level (2) → Next level (3) is cut to its type.
	if got := kv(kv(owner, "deep"), "N").GetIntValue(); got != 1 {
		t.Errorf("deep.N = %d", got)
	}
	if got := kv(kv(owner, "deep"), "Next").GetStringValue(); got != "probe.level" {
		t.Errorf("past MaxDepth = %q, want the type name", got)
	}
	// The cycle ends at MaxDepth too.
	if got := kv(kv(kv(v, "Self"), "Self"), "Self").GetStringValue(); got != "probe.cart" {
		t.Errorf("cycle = %q", got)
	}
	meta := kv(v, "Meta").GetKvlistValue().GetValues()
	if len(meta) != 3 || meta[0].GetKey() != "a" || meta[1].GetKey() != "b" || meta[2].GetValue().GetStringValue() != redacted {
		t.Errorf("Meta = %v, want sorted with session_id redacted", meta)
	}

	var b strings.Builder
	render(&b, v, true)
	if s := b.String(); strings.Contains(s, "hunter2") || strings.Contains(s, "tok-1") || strings.Contains(s, "s-1") || strings.Contains(s, "private note") {
		t.Errorf("a secret leaked: %s", s)
	}
}

type sub struct {
	hidden int
	Name   string
}

type outer struct {
	ID    int
	in    sub
	Token string
	deep  struct { //nolint:unused // read by reflection
		a struct{ b struct{ c struct{ d int } } }
	}
}

type panicErr struct{}

func (*panicErr) Error() string { panic("boom") }

func TestCaptureErrorAndStruct(t *testing.T) {
	cp := capture{left: MaxBytes}
	var b strings.Builder
	render(&b, cp.value(Err("err", fmt.Errorf("load: %w", io.EOF))), true)
	if got := b.String(); got != `{"type":"*fmt.wrapError","error":"load: EOF"}` {
		t.Errorf("error = %s", got)
	}
	if got := cp.value(Err("err", nil)).GetStringValue(); got != "nil" {
		t.Errorf("nil error = %q", got)
	}
	b.Reset()
	render(&b, cp.value(Err("err", &panicErr{})), true)
	if !strings.Contains(b.String(), "[Error panicked]") {
		t.Errorf("a panicking Error = %s", b.String())
	}
	if got := cp.value(Err("token", io.EOF)).GetStringValue(); got != redacted {
		t.Errorf("secret name = %q", got)
	}
	b.Reset()
	render(&b, cp.value(Any("o", outer{ID: 7, in: sub{3, "x"}, Token: "t"})), true)
	want := `{"ID":7,"in":{"hidden":3,"Name":"x"},"Token":"[redacted]","deep":{"a":{"b":"struct { c struct { d int } }"}}}`
	if got := b.String(); got != want {
		t.Errorf("struct = %s\nwant     %s", got, want)
	}
}

func TestCaptureLimits(t *testing.T) {
	cp := capture{left: MaxBytes}
	long := strings.Repeat("é", MaxString) // 2 bytes a rune
	s := cp.value(String("s", long)).GetStringValue()
	if !strings.HasSuffix(s, "…") || len(s) > MaxString+len("…") || !strings.HasPrefix(long, strings.TrimSuffix(s, "…")) {
		t.Errorf("long string = %d bytes, not cut on a rune", len(s))
	}
	if got := cp.value(String("bad", "a\xffb")).GetStringValue(); got != "a\uFFFDb" {
		t.Errorf("invalid UTF-8 = %q", got)
	}

	items := make([]int, 100)
	l := cp.value(Any("items", items)).GetArrayValue().GetValues()
	if len(l) != maxItems+1 || l[maxItems].GetStringValue() != "[+36 more]" {
		t.Errorf("100 items gave %d values, last %v", len(l), l[len(l)-1])
	}

	// The budget runs out: later values are cut.
	small := capture{left: 10}
	if got := small.value(String("a", strings.Repeat("x", 20))).GetStringValue(); got != strings.Repeat("x", 10)+"…" {
		t.Errorf("at the budget = %q, want 10 bytes and …", got)
	}
	if got := small.value(Any("b", []string{"y"})).GetStringValue(); got != cutMark {
		t.Errorf("past the budget = %q, want %q", got, cutMark)
	}
	if got := small.value(String("c", "zz")).GetStringValue(); got != cutMark {
		t.Errorf("past the budget = %q, want %q", got, cutMark)
	}

	var nilPtr *cart
	if got := cp.value(Any("p", nilPtr)).GetStringValue(); got != "nil" {
		t.Errorf("nil pointer = %q", got)
	}
	if got := cp.value(Any("n", nil)).GetStringValue(); got != "nil" {
		t.Errorf("nil = %q", got)
	}
	if got := cp.value(Any("u", ^uint64(0))).GetStringValue(); got != "18446744073709551615" {
		t.Errorf("max uint64 = %q", got)
	}
}

func TestInterpolate(t *testing.T) {
	cp := capture{left: MaxBytes}
	vars := []Var{Int("total", 42), String("user", "ada"), String("token", "t-1"), Any("items", []string{"a", `b"`}), Bool("ok", true)}
	got := cp.interpolate("total {total} for {user} {token} {items} {ok} {missing} {", vars)
	want := `total 42 for ada [redacted] ["a","b\""] true {missing} {`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestMatches(t *testing.T) {
	for _, c := range []struct {
		file, rel string
		want      bool
	}{
		{"/build/shop/internal/cart/total.go", "internal/cart/total.go", true},
		{"/build/shop/internal/cart/total.go", "/internal/cart/total.go", true},
		{"internal/cart/total.go", "internal/cart/total.go", true},
		{`C:\build\shop\internal\cart\total.go`, "internal/cart/total.go", true},
		{"/build/shop/xinternal/cart/total.go", "internal/cart/total.go", false},
		{"/build/shop/internal/cart/total.go", "", false},
	} {
		if got := matches(c.file, c.rel); got != c.want {
			t.Errorf("matches(%q, %q) = %v", c.file, c.rel, got)
		}
	}
}

func TestOffSiteCostsNothing(t *testing.T) {
	a := &Agent{}
	s := a.Site("/x/total.go", 3)
	ctx := context.Background()
	n := 0
	allocs := testing.AllocsPerRun(1000, func() {
		if s.On() {
			s.Hit(ctx, Int("n", n), Any("big", make([]byte, 1<<20)))
		}
		n++
	})
	if allocs != 0 {
		t.Errorf("an off site allocates %v times a call", allocs)
	}

	var nilSite *Site
	var nilAgent *Agent
	if nilSite.On() || nilAgent.Site("f.go", 1).On() {
		t.Error("a nil site is on")
	}
	nilSite.Hit(ctx, Int("n", 1))
}

func TestArm(t *testing.T) {
	base := hot.Load()
	s := &Site{file: "/b/internal/cart/total.go", line: 17}
	exp := time.Now().Add(time.Minute)
	live := []Probe{
		{ID: "other", File: "internal/cart/total.go", Line: 18, Kind: "snapshot", MaxHits: 5, ExpireTime: exp},
		{ID: "trace", File: "internal/cart/total.go", Line: 17, Kind: "trace", MaxHits: 5, ExpireTime: exp},
		{ID: "p1", File: "internal/cart/total.go", Line: 17, Kind: "snapshot", Hits: 3, MaxHits: 5, ExpireTime: exp},
	}
	s.arm(live)
	if p := s.armed.Load(); p == nil || p.id != "p1" || p.left.Load() != 2 {
		t.Fatalf("armed = %+v, want p1 with 2 hits left", p)
	}
	if got := hot.Load() - base; got != 1 || !s.On() {
		t.Fatalf("an armed site counts %d in hot, on = %v; want 1 and on", got, s.On())
	}
	s.armed.Load().left.Store(1) // one hit since; the next poll keeps the count
	s.arm(live)
	if p := s.armed.Load(); p.left.Load() != 1 {
		t.Errorf("re-arming the same probe reset its count to %d", p.left.Load())
	}
	s.arm(live[:1])
	if s.On() {
		t.Error("a probe no longer listed is still on")
	}
	if got := hot.Load() - base; got != 0 {
		t.Errorf("a disarmed site leaves %d in hot, want 0 (the fast path would stay slow)", got)
	}
	s.arm([]Probe{{ID: "spent", File: "internal/cart/total.go", Line: 17, Kind: "logpoint", Hits: 5, MaxHits: 5}})
	if s.On() {
		t.Error("a probe with no hits left is on")
	}
}

func TestStartChecksConfig(t *testing.T) {
	ctx := context.Background()
	if _, err := Start(ctx, Config{}); err == nil {
		t.Error("Start without a service worked")
	}
	if _, err := Start(ctx, Config{Service: "shop", Endpoint: "file:///etc/passwd"}); err == nil {
		t.Error("Start with a file: endpoint worked")
	}
}

// A site made with SiteAt before the service starts its agent follows the agent from then
// on, and one made after Start joins it at once.
func TestSiteAtFollowsTheAgent(t *testing.T) {
	early := SiteAt("/b/shop/cart.go", 17)
	if early.On() {
		t.Fatal("a site with no agent is on")
	}
	early.Hit(context.Background()) // no agent: nothing happens, no panic
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/probes" {
			_ = json.NewEncoder(w).Encode(map[string]any{"probes": []Probe{
				{ID: "p1", File: "shop/cart.go", Line: 17, Kind: "snapshot", MaxHits: 5, ExpireTime: time.Now().Add(time.Minute)},
				{ID: "p2", File: "shop/cart.go", Line: 18, Kind: "snapshot", MaxHits: 5, ExpireTime: time.Now().Add(time.Minute)},
			}})
		}
	}))
	defer srv.Close()
	a, err := Start(context.Background(), Config{Service: "shop", Endpoint: srv.URL, Poll: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	late := SiteAt("/b/shop/cart.go", 18)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && (!early.On() || !late.On()) {
		time.Sleep(10 * time.Millisecond)
	}
	if !early.On() || !late.On() {
		t.Fatalf("early on = %v, late on = %v; both follow the agent", early.On(), late.On())
	}
	cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.Close(cctx); err != nil {
		t.Logf("close: %v", err)
	}
	if early.On() || late.On() {
		t.Error("a site is on after its agent closed")
	}
}
