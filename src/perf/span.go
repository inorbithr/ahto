package perf

import (
	"context"
	"fmt"
	"io"
	"runtime/metrics"
	"runtime/trace"
	"sync"
	"text/tabwriter"
	"time"
)

// Recorder keeps the spans of one session in the order they ended, with the
// allocations made while each ran. Spans on several goroutines at once each count the
// whole process's allocations over their own time.
type Recorder struct {
	mu    sync.Mutex
	start time.Time
	base  counters
	spans []Record
	depth int
}

// Record is one ended span.
type Record struct {
	Name   string
	Depth  int           // how many spans were open around it when it started
	Start  time.Duration // since the recorder started
	Wall   time.Duration
	Allocs uint64 // heap objects allocated while it ran
	Bytes  uint64 // heap bytes allocated while it ran
}

// NewRecorder returns a recorder that starts now.
func NewRecorder() *Recorder { return &Recorder{start: time.Now(), base: read()} }

type recorderKey struct{}

// WithRecorder returns ctx carrying r, so Span records into it.
func WithRecorder(ctx context.Context, r *Recorder) context.Context {
	return context.WithValue(ctx, recorderKey{}, r)
}

// RecorderFrom is the recorder in ctx, or nil.
func RecorderFrom(ctx context.Context) *Recorder {
	r, _ := ctx.Value(recorderKey{}).(*Recorder)
	return r
}

func noop() {}

// Span starts a span named name and returns the function that ends it:
//
//	defer perf.Span(ctx, "lake.open")()
//
// It records into the recorder in ctx and marks a region in a running execution trace.
// With neither, it returns a shared no-op and allocates nothing.
func Span(ctx context.Context, name string) func() {
	r := RecorderFrom(ctx)
	if r == nil && !trace.IsEnabled() {
		return noop
	}
	var region *trace.Region
	if trace.IsEnabled() {
		region = trace.StartRegion(ctx, name)
	}
	if r == nil {
		return region.End
	}
	r.mu.Lock()
	depth := r.depth
	r.depth++
	r.mu.Unlock()
	t0, c0 := time.Now(), read()
	return func() {
		t1, c1 := time.Now(), read()
		if region != nil {
			region.End()
		}
		r.mu.Lock()
		r.depth--
		r.spans = append(r.spans, Record{
			Name: name, Depth: depth, Start: t0.Sub(r.start), Wall: t1.Sub(t0),
			Allocs: c1.objects - c0.objects, Bytes: c1.bytes - c0.bytes,
		})
		r.mu.Unlock()
	}
}

// Records are the ended spans, sorted by start time.
func (r *Recorder) Records() []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Record, len(r.spans))
	copy(out, r.spans)
	sortByStart(out)
	return out
}

func sortByStart(rs []Record) {
	for i := 1; i < len(rs); i++ { // insertion sort: spans end nearly in start order
		for j := i; j > 0 && rs[j].Start < rs[j-1].Start; j-- {
			rs[j], rs[j-1] = rs[j-1], rs[j]
		}
	}
}

// WriteReport writes the spans as an indented table, then the totals since the
// recorder started: wall time, heap allocations, GC cycles and GC pause.
func (r *Recorder) WriteReport(w io.Writer) error {
	now, c := time.Now(), read()
	total := now.Sub(r.start)
	// The numbers are right-aligned; the names are padded to one width first, so they stay
	// left-aligned and a nested span keeps its indent.
	rs := r.Records()
	width := len("total")
	for _, s := range rs {
		width = max(width, 2*s.Depth+len(s.Name))
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintf(tw, "%-*s\tstart ms\twall ms\t%% \tallocs\tbytes\t\n", width, "span")
	for _, s := range rs {
		name := fmt.Sprintf("%*s%-*s", 2*s.Depth, "", width-2*s.Depth, s.Name)
		_, _ = fmt.Fprintf(tw, "%s\t%.1f\t%.1f\t%.0f%%\t%d\t%s\t\n", name, ms(s.Start), ms(s.Wall),
			100*float64(s.Wall)/float64(max(total, 1)), s.Allocs, ByteSize(s.Bytes))
	}
	_, _ = fmt.Fprintf(tw, "%-*s\t\t%.1f\t100%%\t%d\t%s\t\n", width, "total", ms(total), c.objects-r.base.objects, ByteSize(c.bytes-r.base.bytes))
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "gc: %d cycles, at least %.2f ms paused; heap now %s, Go memory %s\n",
		c.cycles-r.base.cycles, c.pause.Seconds()*1000-r.base.pause.Seconds()*1000, ByteSize(c.heap), ByteSize(c.total))
	return err
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// ByteSize is n in the largest binary unit that keeps it at one or more.
func ByteSize(n uint64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// counters are the runtime/metrics a span and the report read. runtime/metrics does not
// stop the world, unlike runtime.ReadMemStats.
type counters struct {
	objects, bytes, cycles, heap, total uint64
	pause                               time.Duration
}

var sampleNames = [...]string{
	"/gc/heap/allocs:objects",
	"/gc/heap/allocs:bytes",
	"/gc/cycles/total:gc-cycles",
	"/memory/classes/heap/objects:bytes",
	"/memory/classes/total:bytes",
	"/sched/pauses/total/gc:seconds",
}

// GoMemory is the bytes of memory the Go runtime holds in total and the bytes of live heap
// objects, from the same runtime/metrics read the spans use. nodestats reports them.
func GoMemory() (total, heap uint64) {
	c := read()
	return c.total, c.heap
}

func read() counters {
	var s [len(sampleNames)]metrics.Sample
	for i, n := range sampleNames {
		s[i].Name = n
	}
	metrics.Read(s[:])
	u := func(i int) uint64 {
		if s[i].Value.Kind() == metrics.KindUint64 {
			return s[i].Value.Uint64()
		}
		return 0
	}
	c := counters{objects: u(0), bytes: u(1), cycles: u(2), heap: u(3), total: u(4)}
	if s[5].Value.Kind() == metrics.KindFloat64Histogram {
		h := s[5].Value.Float64Histogram()
		var sum float64
		for i, n := range h.Counts {
			// each bucket's lower bound, a floor on the time paused
			if lo := h.Buckets[i]; n > 0 && lo > 0 {
				sum += lo * float64(n)
			}
		}
		c.pause = time.Duration(sum * float64(time.Second))
	}
	return c
}
