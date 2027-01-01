package monitor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

type nopProber struct{}

func (nopProber) Probe(context.Context, *Item, bool) Result {
	return Result{OK: true, LatencyMS: 9, StatusClass: 2}
}

// benchRunner holds n monitors; the loop never ticks by itself.
func benchRunner(b *testing.B, n int) *Runner {
	b.Helper()
	r := NewRunner(RunnerOptions{Dir: b.TempDir(), Prober: nopProber{}, Base: time.Hour})
	r.Start(b.Context())
	b.Cleanup(r.Close)
	for i := range n {
		it := newItem("m" + strconv.Itoa(i))
		it.ID = "mon_" + strconv.Itoa(i)
		it.IntervalSecs = 60
		if err := r.Add(it); err != nil {
			b.Fatal(err)
		}
	}
	return r
}

// The steady-state scan: 64 monitors, none due. This is what runs once a second.
func BenchmarkScanIdle64(b *testing.B) {
	r := benchRunner(b, 64)
	now := time.Now().UnixNano()
	b.ReportAllocs()
	for b.Loop() {
		r.scan(now)
	}
}

// A scan that finds every monitor due: queues 64 and the 8 workers run them (nop prober).
func BenchmarkScanDue64(b *testing.B) {
	r := benchRunner(b, 64)
	now := time.Now().UnixNano()
	b.ReportAllocs()
	for b.Loop() {
		now += int64(time.Hour)
		r.scan(now)
		r.Drain()
	}
}

// Recording one sample: the ring write and the state machine.
func BenchmarkRecord(b *testing.B) {
	r := benchRunner(b, 1)
	m := r.Monitors()[0]
	at := time.Now()
	res := Result{OK: true, LatencyMS: 9, StatusClass: 2}
	b.ReportAllocs()
	for b.Loop() {
		r.record(m, res, at)
	}
}

func BenchmarkRingRecord(b *testing.B) {
	ring, err := OpenRing(filepath.Join(b.TempDir(), "r"), 20160, 1)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = ring.Close() }()
	b.ReportAllocs()
	for b.Loop() {
		_ = ring.Record(Sample{At: 1, LatencyMS: 9, Class: 2 << 4, Flags: 1})
	}
}

// What a real check costs, with the network call in it: net/http builds the request, the
// transport and the connection, and the context for the timeout allocates. This is the
// part the monitor does not own.
func BenchmarkProbeHTTPLoopback(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	p, it := NewNetProber(), &Item{Kind: KindHTTP, Target: srv.URL, TimeoutMS: 2000}
	b.ReportAllocs()
	for b.Loop() {
		if r := p.Probe(b.Context(), it, true); !r.OK {
			b.Fatal("check failed")
		}
	}
}

func BenchmarkProbeTCPLoopback(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	p, it := NewNetProber(), &Item{Kind: KindTCP, Target: u.Host, TimeoutMS: 2000}
	b.ReportAllocs()
	for b.Loop() {
		if r := p.Probe(b.Context(), it, true); !r.OK {
			b.Fatal("check failed")
		}
	}
}

// Recording with 10 watchers, each drained by a goroutine like a stream: the fan-out's cost.
func BenchmarkRecordWatched10(b *testing.B) {
	r := benchRunner(b, 1)
	m := r.Monitors()[0]
	for range 10 {
		w, stop := r.watch("")
		b.Cleanup(stop)
		go func() {
			for {
				select {
				case <-w.ch:
				case <-b.Context().Done():
					return
				}
			}
		}()
	}
	at := time.Now()
	res := Result{OK: true, LatencyMS: 9, StatusClass: 2}
	b.ReportAllocs()
	for b.Loop() {
		r.record(m, res, at)
	}
}
