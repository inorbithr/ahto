package probe

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
)

// sites is a small service: checkout calls price once per item, and each has a site.
type sites struct {
	entry, item, total, after, other *Site
	between                          func() // runs between the entry site and the items
}

//go:noinline
func (s *sites) checkout(ctx context.Context, items int) {
	s.entry.Hit(ctx, Int("items", items))
	if s.between != nil {
		s.between()
	}
	sum := 0
	for i := range items {
		sum += s.price(ctx, i)
	}
	s.total.Hit(ctx, Int("sum", sum))
}

//go:noinline
func (s *sites) price(ctx context.Context, i int) int {
	s.item.Hit(ctx, Int("i", i))
	return i * 10
}

func newSites(t *testing.T, maxHits int32) (*Agent, *sites) {
	t.Helper()
	a := &Agent{q: make(chan *logspb.LogRecord, queueSize)}
	s := &sites{
		entry: a.Site("/b/shop/cart.go", 10),
		item:  a.Site("/b/shop/price.go", 20),
		total: a.Site("/b/shop/cart.go", 16),
		after: a.Site("/b/shop/main.go", 30),
		other: a.Site("/b/shop/worker.go", 40),
	}
	a.apply([]Probe{{ID: "r1", File: "shop/cart.go", Line: 10, Kind: "record", MaxHits: maxHits, ExpireTime: time.Now().Add(time.Minute)}})
	return a, s
}

func drain(a *Agent) []*logspb.LogRecord {
	var out []*logspb.LogRecord
	for {
		select {
		case r := <-a.q:
			out = append(out, r)
		default:
			return out
		}
	}
}

func attr(r *logspb.LogRecord, key string) string {
	for _, kv := range r.GetAttributes() {
		if kv.GetKey() != key {
			continue
		}
		v := kv.GetValue()
		switch {
		case v.GetArrayValue() != nil:
			var parts []string
			for _, e := range v.GetArrayValue().GetValues() {
				parts = append(parts, e.GetStringValue())
			}
			return strings.Join(parts, "|")
		case v.GetStringValue() != "":
			return v.GetStringValue()
		default:
			return strings.TrimSpace(strings.Trim(v.String(), "int_value:"))
		}
	}
	return ""
}

func TestRecordFollowsTheCall(t *testing.T) {
	a, s := newSites(t, 64)
	ctx := context.Background()
	if s.after.On() {
		t.Fatal("a site with no probe is on before a recording")
	}
	s.checkout(ctx, 3)
	if !s.after.On() {
		t.Fatal("during a recording an unarmed site is off")
	}
	s.after.Hit(ctx) // the call returned: this ends the recording
	if a.rec.Load() != nil {
		t.Fatal("the recording outlived its call")
	}
	if s.after.On() {
		t.Error("after the recording an unarmed site is on")
	}

	recs := drain(a)
	type step struct{ step, depth, fn, body, file string }
	want := []step{
		{"1", "0", "checkout", "step", "/b/shop/cart.go"},
		{"2", "1", "price", "step", "/b/shop/price.go"},
		{"3", "1", "price", "step", "/b/shop/price.go"},
		{"4", "1", "price", "step", "/b/shop/price.go"},
		{"5", "0", "checkout", "step", "/b/shop/cart.go"},
	}
	if len(recs) != len(want) {
		t.Fatalf("%d steps, want %d", len(recs), len(want))
	}
	id := attr(recs[0], "ahto.record.id")
	if len(id) != 16 {
		t.Errorf("record id %q", id)
	}
	for i, r := range recs {
		got := step{attr(r, "ahto.record.step"), attr(r, "ahto.record.depth"), attr(r, "code.function.name"), r.GetBody().GetStringValue(), attr(r, "code.file.path")}
		if got.step != want[i].step || got.depth != want[i].depth || !strings.HasSuffix(got.fn, "."+want[i].fn) || got.body != want[i].body || got.file != want[i].file {
			t.Errorf("step %d = %+v, want %+v", i+1, got, want[i])
		}
		if attr(r, "ahto.probe.id") != "r1" || attr(r, "ahto.probe.kind") != "record" || attr(r, "ahto.record.id") != id {
			t.Errorf("step %d belongs to probe %q record %q", i+1, attr(r, "ahto.probe.id"), attr(r, "ahto.record.id"))
		}
	}
	if attr(recs[1], "var.i") != "0" || attr(recs[3], "var.i") != "2" || attr(recs[4], "var.sum") != "30" {
		t.Errorf("step values: i=%q i=%q sum=%q", attr(recs[1], "var.i"), attr(recs[3], "var.i"), attr(recs[4], "var.sum"))
	}

	frames := attr(recs[0], "ahto.probe.frames")
	if !strings.Contains(frames, ".checkout record_test.go:") || !strings.Contains(frames, "TestRecordFollowsTheCall record_test.go:") {
		t.Errorf("frames %q", frames)
	}
	if strings.Contains(frames, "/sdk/go/probe/record_test.go") || strings.Contains(frames, "/Users/") {
		t.Errorf("frames hold a local path: %q", frames)
	}
	if attr(recs[1], "ahto.probe.frames") != "" {
		t.Error("a later step names the frames again")
	}
	// Every step names its goroutine, not only the first (record.go step calls at with the
	// recording's goroutine); the UI's step strip reads it from any step.
	g := attr(recs[0], "ahto.probe.goroutine")
	if g == "" {
		t.Error("step 1 names no goroutine")
	}
	for i, r := range recs {
		if got := attr(r, "ahto.probe.goroutine"); got != g {
			t.Errorf("step %d goroutine %q, want %q", i+1, got, g)
		}
	}

	// The next call starts a new recording with its own id.
	s.checkout(ctx, 1)
	recs = drain(a)
	if len(recs) == 0 || attr(recs[0], "ahto.record.id") == id || attr(recs[0], "ahto.record.step") != "1" {
		t.Errorf("a second call did not start a new recording")
	}
}

func TestRecordIgnoresOtherGoroutines(t *testing.T) {
	a, s := newSites(t, 64)
	ctx := context.Background()
	s.between = func() {
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.other.Hit(ctx, Int("job", 7))
			s.entry.Hit(ctx, Int("items", 99)) // a second recording does not start meanwhile
		}()
		wg.Wait()
	}
	s.checkout(ctx, 1)
	recs := drain(a)
	if len(recs) != 3 {
		t.Fatalf("%d steps, want 3 (entry, one item, total)", len(recs))
	}
	for _, r := range recs {
		if attr(r, "var.job") != "" || attr(r, "var.items") == "99" {
			t.Errorf("another goroutine's hit was recorded: %v", r.GetAttributes())
		}
	}
}

func TestRecordLimits(t *testing.T) {
	a, s := newSites(t, 40)
	ctx := context.Background()
	s.checkout(ctx, 50) // 1 + 50 + 1 sites, cut at RecordSteps
	if a.rec.Load() != nil {
		t.Error("a recording at its step limit still runs")
	}
	if n := len(drain(a)); n != RecordSteps {
		t.Errorf("%d steps, want %d", n, RecordSteps)
	}
	s.checkout(ctx, 50) // the probe has 40-32 = 8 steps left
	if n := len(drain(a)); n != 8 {
		t.Errorf("%d steps from the probe's last 8, want 8", n)
	}
	s.checkout(ctx, 1)
	if n := len(drain(a)); n != 0 {
		t.Errorf("a spent probe recorded %d steps", n)
	}

	// A recording past RecordFor ends at its next site.
	a2, s2 := newSites(t, 64)
	s2.between = func() { a2.rec.Load().until = time.Now().Add(-time.Millisecond) }
	s2.checkout(ctx, 3)
	if n := len(drain(a2)); n != 1 || a2.rec.Load() != nil {
		t.Errorf("a recording past its time kept %d steps", n)
	}

	// A probe removed from the gateway ends its recording.
	a3, s3 := newSites(t, 64)
	s3.between = func() { a3.apply(nil) }
	s3.checkout(ctx, 3)
	if n := len(drain(a3)); n != 1 || a3.rec.Load() != nil {
		t.Errorf("a removed probe's recording kept %d steps", n)
	}
}

func TestGoid(t *testing.T) {
	ids := make(chan int64, 2)
	go func() { ids <- goid() }()
	go func() { ids <- goid() }()
	x, y, me := <-ids, <-ids, goid()
	if x <= 0 || y <= 0 || me <= 0 || x == y || x == me || y == me {
		t.Errorf("goroutine ids %d %d %d", x, y, me)
	}
}

func TestRecordStepRedacts(t *testing.T) {
	a, s := newSites(t, 64)
	ctx := context.Background()
	type customer struct {
		ID           int
		PaymentToken string
	}
	s.between = func() { s.other.Hit(ctx, String("token", "tok-secret"), Any("c", customer{42, "pay-secret"})) }
	s.checkout(ctx, 0)
	recs := drain(a)
	if len(recs) < 2 || attr(recs[1], "ahto.record.step") != "2" {
		t.Fatalf("the call in between is not a step: %d steps", len(recs))
	}
	if got := attr(recs[1], "var.token"); got != redacted {
		t.Errorf("var.token = %q, want redacted", got)
	}
	for _, r := range recs {
		if s := r.String(); strings.Contains(s, "tok-secret") || strings.Contains(s, "pay-secret") {
			t.Errorf("step %s holds a secret: %s", attr(r, "ahto.record.step"), s)
		}
	}
}

func TestSnapshotNamesWhereItRan(t *testing.T) {
	a, s := newSites(t, 64)
	a.apply([]Probe{
		{ID: "s1", File: "shop/price.go", Line: 20, Kind: "snapshot", MaxHits: 1, ExpireTime: time.Now().Add(time.Minute)},
		{ID: "l1", File: "shop/cart.go", Line: 16, Kind: "logpoint", Message: "sum {sum}", MaxHits: 1, ExpireTime: time.Now().Add(time.Minute)},
	})
	s.checkout(context.Background(), 1)
	recs := drain(a)
	if len(recs) != 2 {
		t.Fatalf("%d hits, want 2", len(recs))
	}
	me := strconv.FormatInt(goid(), 10)
	for _, c := range []struct{ fn, first, second string }{
		{"price", ".price record_test.go:", ".checkout record_test.go:"},
		{"checkout", ".checkout record_test.go:", "TestSnapshotNamesWhereItRan record_test.go:"},
	} {
		var r *logspb.LogRecord
		for _, x := range recs {
			if strings.HasSuffix(attr(x, "code.function.name"), "."+c.fn) {
				r = x
			}
		}
		if r == nil {
			t.Fatalf("no hit in %s: %v", c.fn, recs)
		}
		if g := attr(r, "ahto.probe.goroutine"); g != me {
			t.Errorf("%s: goroutine %q, want %s", c.fn, g, me)
		}
		frames := attr(r, "ahto.probe.frames")
		i, j := strings.Index(frames, c.first), strings.Index(frames, c.second)
		if i < 0 || j < i {
			t.Errorf("%s: frames %q, want %q before %q", c.fn, frames, c.first, c.second)
		}
		if strings.Contains(frames, "/b/shop/") || strings.Contains(frames, "/Users/") || attr(r, "ahto.record.id") != "" {
			t.Errorf("%s: frames hold a path or the hit is a step: %q", c.fn, frames)
		}
		// Each frame is "function file:line": the place after the last space is a base name.
		for _, f := range strings.Split(frames, "|") {
			if place := f[strings.LastIndex(f, " ")+1:]; strings.ContainsAny(place, `/\`) {
				t.Errorf("%s: frame %q names a directory", c.fn, f)
			}
		}
	}
}
