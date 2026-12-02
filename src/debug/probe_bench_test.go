package debug

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/inorbithr/ahto/sdk/go/probe"
)

// What a live probe costs a busy service (issue 276, PRD 0005 chunk 3). BenchmarkProbeOverhead
// runs one service at a fixed request rate with zero, one and two probes armed, with the real
// Go SDK agent polling and exporting over HTTP, and reports the latency each request adds and
// the CPU the process spends.
//
//	mise run bench:probe
//
// The gateway is a stub that answers the poll with the probes the arm wants and takes the
// exports, so the store and its DuckDB work do not land on the service's CPU. TestSDKProbe
// covers that the real gateway answers the same way.
//
// Two kinds of arm. "limit" is the product: a probe takes ProbeHits hits and is done, and the
// bench asks for a new one (as a person would) every benchRearm, so a probe is armed for
// five requests at a time. "every" is the worst case the limit prevents: a probe that never
// finishes, so every request takes a hit at every armed site. The hit columns are the
// requests that took a hit, apart from all requests.
const (
	benchRate     = 1000                  // requests a second, fixed
	benchDuration = 5 * time.Second       // of one arm
	benchRearm    = 50 * time.Millisecond // how often a finished probe is replaced
	benchWork     = 200                   // sha256 rounds in a request
)

// benchGateway is the stub: GET /v1/probes answers the probes of the current generation, and
// a POST of hits is read and dropped.
type benchGateway struct {
	probes int   // how many probes it lists, one per site
	maxHit int32 // each probe's hit budget
	gen    atomic.Int64
}

func (g *benchGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		_, _ = io.Copy(io.Discard, r.Body)
		return
	}
	ps := make([]probe.Probe, 0, g.probes)
	for i := range g.probes {
		ps = append(ps, probe.Probe{ID: fmt.Sprintf("p%d-%d", i, g.gen.Load()), File: "internal/cart/total.go", Line: []int32{17, 30}[i],
			Kind: "snapshot", MaxHits: g.maxHit, ExpireTime: time.Now().Add(ProbeTTL)})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"probes": ps})
}

// benchService is the service under load: a request does some work, then passes the sites.
type benchService struct {
	sites []*probe.Site
	buf   [1024]byte
}

// serve is one request and says whether it took a probe hit. The sites sit on the request path
// as the SDK README shows: behind On, with the values made only when a probe is set.
//
//go:noinline
func (b *benchService) serve(ctx context.Context, i int) bool {
	var sum [32]byte
	for range benchWork {
		sum = sha256.Sum256(append(b.buf[:0:0], sum[:]...))
	}
	hit := false
	for n, s := range b.sites {
		if s.On() {
			hit = true
			s.Hit(ctx, probe.Int("request", i), probe.String("user", "ada"), probe.Any("cart", map[string]int{"items": n + 2, "cents": 1200}))
		}
	}
	benchSink.Store(uint32(sum[0]))
	return hit
}

// benchSink keeps the work of a request from being optimised away.
var benchSink atomic.Uint32

// cpuTime is the user and system CPU time this process has used.
func cpuTime() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// pct is the p-th percentile (0 to 1) of sorted, in microseconds.
func pct(sorted []time.Duration, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return float64(sorted[min(int(p*float64(len(sorted))), len(sorted)-1)].Nanoseconds()) / 1e3
}

func BenchmarkProbeOverhead(b *testing.B) {
	for _, c := range []struct {
		kind   string
		armed  int
		maxHit int32
	}{{"limit", 0, ProbeHits}, {"limit", 1, ProbeHits}, {"limit", 2, ProbeHits}, {"every", 1, math.MaxInt32}, {"every", 2, math.MaxInt32}} {
		b.Run(fmt.Sprintf("%s/probes=%d", c.kind, c.armed), func(b *testing.B) { benchArm(b, c.armed, c.maxHit) })
	}
}

func benchArm(b *testing.B, armed int, maxHit int32) {
	gw := &benchGateway{probes: armed, maxHit: maxHit}
	hs := httptest.NewServer(gw)
	b.Cleanup(hs.Close)
	ctx := b.Context()
	a, err := probe.Start(ctx, probe.Config{Service: "shop", Version: "v1.2.0", Endpoint: hs.URL})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = a.Close(context.WithoutCancel(ctx)) })
	svc := &benchService{sites: []*probe.Site{a.Site("/build/shop/internal/cart/total.go", 17), a.Site("/build/shop/internal/cart/total.go", 30)}}
	if err := a.Refresh(ctx); err != nil {
		b.Fatal(err)
	}
	// Warm up the service and the first probes, outside the measured time.
	for i := range 200 {
		svc.serve(ctx, i)
	}
	stop := make(chan struct{})
	var rearm sync.WaitGroup
	if armed > 0 && maxHit == ProbeHits {
		rearm.Add(1)
		go func() {
			defer rearm.Done()
			t := time.NewTicker(benchRearm)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
				}
				if slices.ContainsFunc(svc.sites[:armed], func(s *probe.Site) bool { return !s.On() }) {
					gw.gen.Add(1) // a new probe, as a person asks for one when the last is done
					if err := a.Refresh(ctx); err != nil {
						b.Error(err)
					}
				}
			}
		}()
	}
	total := int(benchRate * benchDuration / time.Second)
	all, hits := make([]time.Duration, total), make([]bool, total)
	var wg sync.WaitGroup
	b.ResetTimer()
	cpu0, start := cpuTime(), time.Now()
	for i := range total {
		due := start.Add(time.Duration(i) * time.Second / benchRate)
		time.Sleep(time.Until(due))
		wg.Add(1)
		go func() {
			defer wg.Done()
			t0 := time.Now()
			hits[i] = svc.serve(ctx, i)
			all[i] = time.Since(t0) // the request's own time: timer wake-up jitter is not the probe's
		}()
	}
	wg.Wait()
	cpu, wall := cpuTime()-cpu0, time.Since(start)
	b.StopTimer()
	close(stop)
	rearm.Wait()

	var hit []time.Duration
	for i, h := range hits {
		if h {
			hit = append(hit, all[i])
		}
	}
	slices.Sort(all)
	slices.Sort(hit)
	b.ReportMetric(pct(all, 0.5), "p50-us")
	b.ReportMetric(pct(all, 0.99), "p99-us")
	b.ReportMetric(pct(hit, 0.5), "hit-p50-us")
	b.ReportMetric(pct(hit, 0.99), "hit-p99-us")
	b.ReportMetric(float64(len(hit)), "hits")
	b.ReportMetric(100*float64(cpu)/float64(wall), "cpu-%")
	b.ReportMetric(float64(a.Dropped()), "dropped")
}
