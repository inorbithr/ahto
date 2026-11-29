package perf

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSpanOffAllocatesNothing(t *testing.T) {
	ctx := context.Background()
	if n := testing.AllocsPerRun(100, func() { Span(ctx, "x")() }); n != 0 {
		t.Fatalf("Span with no recorder allocated %v times per run", n)
	}
}

func TestParse(t *testing.T) {
	var w bytes.Buffer
	for _, c := range []struct {
		in     string
		dir    string
		report bool
		trace  bool
	}{
		{"", "", false, false},
		{"report", "", true, false},
		{"out/prof", "out/prof", false, false},
		{"out/prof, report", "out/prof", true, false},
		{"out/prof,trace,report", "out/prof", true, true},
	} {
		o := Parse(c.in, &w)
		if o.Dir != c.dir || (o.Report != nil) != c.report || o.Trace != c.trace {
			t.Errorf("Parse(%q) = dir %q report %v trace %v, want %q %v %v", c.in, o.Dir, o.Report != nil, o.Trace, c.dir, c.report, c.trace)
		}
	}
}

func TestListenRefusesNonLoopback(t *testing.T) {
	_, s, err := Start(context.Background(), Options{Listen: "0.0.0.0:0"})
	if err == nil || !strings.Contains(err.Error(), "not a loopback") {
		t.Fatalf("Start on 0.0.0.0 = %v, want a loopback refusal", err)
	}
	_ = s.Stop()
}

func TestSessionWritesProfilesAndReport(t *testing.T) {
	dir := t.TempDir()
	var report bytes.Buffer
	ctx, s, err := Start(context.Background(), Options{Dir: dir, Trace: true, Report: &report, Listen: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Addr() == "" {
		t.Error("no pprof address")
	}
	end := Span(ctx, "outer")
	inner := Span(ctx, "inner")
	_ = make([]byte, 1<<20)
	inner()
	end()
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(); err != nil { // a second Stop is a no-op
		t.Fatal(err)
	}
	for _, f := range []string{"cpu", "allocs", "heap", "mutex", "block", "goroutine", "goroutineleak"} {
		if st, err := os.Stat(filepath.Join(dir, f+".pprof")); err != nil || st.Size() == 0 {
			t.Errorf("%s.pprof: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "trace.out")); err != nil {
		t.Error(err)
	}
	out := report.String()
	for _, want := range []string{"outer", "  inner", "total", "gc:"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	if rs := s.Recorder().Records(); len(rs) != 2 || rs[0].Name != "outer" || rs[1].Depth != 1 || rs[1].Bytes < 1<<20 {
		t.Errorf("records = %+v", rs)
	}
}

func TestSessionWritesNoTraceUnlessAsked(t *testing.T) {
	dir := t.TempDir()
	_, s, err := Start(context.Background(), Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "trace.out")); !os.IsNotExist(err) {
		t.Errorf("trace.out without Trace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "cpu.pprof")); err != nil {
		t.Error(err)
	}
}
