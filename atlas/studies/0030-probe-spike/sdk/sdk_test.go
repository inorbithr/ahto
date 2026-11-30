// The build-time candidate: a guarded probe site per statement, as a rewriter would place it.
package sdk

import (
	"sync/atomic"
	"testing"
)

type order struct {
	ID    int
	Name  string
	Items []int
}

// sites is the compiled-in probe table: one flag per site, switched on remotely.
var sites [64]atomic.Uint32

type hit struct {
	site int
	vals [4]any
}

var ring [256]hit
var pos atomic.Uint64

//go:noinline
func capture(site int, a, b, c, d any) {
	n := pos.Add(1) & 255
	ring[n] = hit{site, [4]any{a, b, c, d}}
}

//go:noinline
func plain(i int, o *order) int {
	total := i * 3
	for _, it := range o.Items {
		total += it
	}
	label := o.Name + "!"
	total += len(label)
	return total
}

//go:noinline
func probed(i int, o *order) int {
	if sites[1].Load() != 0 {
		capture(1, i, o, nil, nil)
	}
	total := i * 3
	if sites[2].Load() != 0 {
		capture(2, i, total, nil, nil)
	}
	for _, it := range o.Items {
		if sites[3].Load() != 0 {
			capture(3, i, total, it, nil)
		}
		total += it
	}
	if sites[4].Load() != 0 {
		capture(4, i, total, nil, nil)
	}
	label := o.Name + "!"
	if sites[5].Load() != 0 {
		capture(5, i, total, label, o.ID)
	}
	total += len(label)
	return total
}

var sink int

func bench(b *testing.B, f func(int, *order) int) {
	o := &order{ID: 7, Name: "cart", Items: []int{1, 2, 3}}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		sink += f(i, o)
	}
}

func BenchmarkPlain(b *testing.B)     { bench(b, plain) }
func BenchmarkProbesOff(b *testing.B) { bench(b, probed) }
func BenchmarkProbeOnLine(b *testing.B) {
	sites[5].Store(1)
	defer sites[5].Store(0)
	bench(b, probed)
}
