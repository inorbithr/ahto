package agenttap

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/internal/racetest"
)

func TestRing(t *testing.T) {
	r := NewRing(4)
	dst := make([]Packet, 0, 8)
	if out, next, dropped := r.Since(0, dst); len(out) != 0 || next != 1 || dropped != 0 || r.Last() != 0 {
		t.Fatalf("empty ring: %d %d %d", len(out), next, dropped)
	}
	var p Packet
	for i := 1; i <= 3; i++ {
		sample(&p, i)
		if seq := r.Push(&p); seq != uint64(i) {
			t.Fatalf("seq %d, want %d", seq, i)
		}
	}
	out, next, dropped := r.Since(0, dst)
	if len(out) != 3 || next != 4 || dropped != 0 || out[0].Seq != 1 || out[2].Turn != 3 {
		t.Fatalf("since 0: %d %d %d", len(out), next, dropped)
	}
	// The copy is the ring's: changing the pushed packet does not change it.
	p.Agent[0] = 'X'
	if out, _, _ := r.Since(3, dst); string(out[0].Agent) != "claude" || string(out[0].Headers[1].Value) != "Bearer [masked]" {
		t.Fatalf("ring shares the caller's buffers: %q", out[0].Agent)
	}
	for i := 4; i <= 10; i++ {
		sample(&p, i)
		r.Push(&p)
	}
	// It holds 7..10; a reader at 4 lost 4, 5 and 6.
	out, next, dropped = r.Since(4, dst)
	if len(out) != 4 || out[0].Seq != 7 || next != 11 || dropped != 3 {
		t.Fatalf("since 4: len %d first %d next %d dropped %d", len(out), out[0].Seq, next, dropped)
	}
	// A small dst reads a page; the next call goes on from where it stopped.
	out, next, _ = r.Since(7, dst[:0:2])
	if len(out) != 2 || out[1].Seq != 8 || next != 9 {
		t.Fatalf("page: %d %d", len(out), next)
	}
	// A cursor from a ring that started again reads on from the newest.
	if out, next, dropped := r.Since(99, dst); len(out) != 0 || next != 11 || dropped != 0 {
		t.Fatalf("future cursor: %d %d %d", len(out), next, dropped)
	}
	if NewRing(0).Push(&p) != 1 {
		t.Fatal("a ring of 0 holds one")
	}
}

// TestRingWakes: a watcher that took C before reading wakes on the next Push.
func TestRingWakes(t *testing.T) {
	r := NewRing(8)
	c := r.C()
	var wg sync.WaitGroup
	wg.Go(func() {
		select {
		case <-c:
		case <-time.After(5 * time.Second):
			t.Error("no wake")
		}
	})
	var p Packet
	sample(&p, 1)
	r.Push(&p)
	wg.Wait()
}

// TestRingConcurrent: writers and readers at once keep Seq dense; run under -race.
func TestRingConcurrent(t *testing.T) {
	r := NewRing(16)
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Go(func() {
			var p Packet
			for i := range 200 {
				sample(&p, w*1000+i)
				r.Push(&p)
			}
		})
	}
	wg.Go(func() {
		dst := make([]Packet, 0, 8)
		var from uint64
		for from <= 800 {
			var out []Packet
			out, from, _ = r.Since(from, dst)
			for i := 1; i < len(out); i++ {
				if out[i].Seq != out[i-1].Seq+1 {
					t.Errorf("gap %d → %d", out[i-1].Seq, out[i].Seq)
				}
			}
			if r.Last() == 800 && from == 801 {
				return
			}
		}
	})
	wg.Wait()
	if r.Last() != 800 {
		t.Fatalf("last %d", r.Last())
	}
}

func TestRingZeroAlloc(t *testing.T) {
	if racetest.Enabled {
		t.Skip("the race detector allocates")
	}
	r := NewRing(64)
	var p Packet
	dst := make([]Packet, 0, 64)
	for i := range 128 { // every slot and every dst entry holds a packet once
		sample(&p, i)
		r.Push(&p)
	}
	dst, _, _ = r.Since(0, dst)
	if n := testing.AllocsPerRun(200, func() {
		sample(&p, 7)
		r.Push(&p)
		dst, _, _ = r.Since(0, dst)
	}); n != 0 {
		t.Errorf("a warm ring allocates %v times", n)
	}
}

func BenchmarkRingPush(b *testing.B) {
	r := NewRing(1024)
	var p Packet
	sample(&p, 1)
	b.ReportAllocs()
	for b.Loop() {
		r.Push(&p)
	}
}

func BenchmarkRingSince(b *testing.B) {
	r := NewRing(1024)
	var p Packet
	for i := range 2048 {
		sample(&p, i)
		r.Push(&p)
	}
	dst := make([]Packet, 0, 64)
	b.ReportAllocs()
	for b.Loop() {
		dst, _, _ = r.Since(r.Last()-63, dst)
	}
}

// TestSinceKeptIsSinceThenFilter holds SinceKept to what copying with Since and filtering
// after gives, on a ring that wrapped, for every bound and every dst capacity: the same
// packets, the same next and the same dropped. keep sees only packets up to to.
func TestSinceKeptIsSinceThenFilter(t *testing.T) {
	r := NewRing(16)
	var p Packet
	for i := range 50 {
		sample(&p, i)
		SetField(&p.Session, []string{"a", "b", "c"}[i%3])
		r.Push(&p)
	}
	keeps := map[string]func(*Packet) bool{
		"all":  nil,
		"b":    func(p *Packet) bool { return string(p.Session) == "b" },
		"none": func(*Packet) bool { return false },
	}
	for name, keep := range keeps {
		for _, from := range []uint64{0, 1, 34, 35, 40, 50, 51, 60} {
			for _, to := range []uint64{0, 30, 40, 50, 70} {
				for _, c := range []int{1, 3, 16} {
					// The old way: copy every packet from from on, then bound and filter.
					ref, sinceNext, wantDropped := r.Since(from, make([]Packet, 0, 64))
					start := sinceNext - uint64(len(ref))
					last := r.Last()
					if to > 0 {
						last = min(last, to)
					}
					var want []uint64
					wantNext := max(start, last+1)
					for i := range ref {
						q := &ref[i]
						if q.Seq > last || keep != nil && !keep(q) {
							continue
						}
						want = append(want, q.Seq)
						if len(want) == c { // a full dst: the ring stops looking here
							wantNext = q.Seq + 1
							break
						}
					}
					var seen uint64
					wrapped := keep
					if keep != nil {
						wrapped = func(q *Packet) bool {
							seen = max(seen, q.Seq)
							return keep(q)
						}
					}
					out, next, dropped := r.SinceKept(from, to, make([]Packet, 0, c), wrapped)
					got := make([]uint64, len(out))
					for i := range out {
						got[i] = out[i].Seq
					}
					if !slices.Equal(got, want) || next != wantNext || dropped != wantDropped || seen > last {
						t.Errorf("%s from %d to %d cap %d: %v next %d dropped %d (keep saw up to %d); want %v next %d dropped %d (up to %d)",
							name, from, to, c, got, next, dropped, seen, want, wantNext, wantDropped, last)
					}
				}
			}
		}
	}
}
