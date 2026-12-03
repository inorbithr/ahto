package probe_test

import (
	"context"
	"testing"

	"github.com/inorbithr/ahto/sdk/go/probe"
)

// The cost of a site that is off on a tiny hot function (issue 435). The guarded functions
// are written the way the rewriter (src/debug/rewrite) writes them: one guard in front of
// every statement, on the same line.

var benchSites = [...]*probe.Site{
	probe.SiteAt("bench.go", 1), probe.SiteAt("bench.go", 2), probe.SiteAt("bench.go", 3), probe.SiteAt("bench.go", 4),
}

type benchSess struct {
	id   int
	user byte
	live bool
}

var benchSink int

//go:noinline
func plainGet(m []benchSess, i int) int {
	s := m[i&7]
	if s.live {
		return s.id
	}
	return -1
}

//go:noinline
func guardedGet(ctx context.Context, m []benchSess, i int) int {
	if benchSites[0].On() {
		benchSites[0].Hit(ctx)
	}
	s := m[i&7]
	if benchSites[1].On() {
		benchSites[1].Hit(ctx)
	}
	if s.live {
		if benchSites[2].On() {
			benchSites[2].Hit(ctx)
		}
		return s.id
	}
	if benchSites[3].On() {
		benchSites[3].Hit(ctx)
	}
	return -1
}

func BenchmarkSitePlain(b *testing.B) {
	m := make([]benchSess, 8)
	for i := range m {
		m[i] = benchSess{id: i, live: i%2 == 0, user: 1}
	}
	n := 0
	for i := 0; i < b.N; i++ {
		n += plainGet(m, i)
	}
	benchSink = n
}

func BenchmarkSiteOff(b *testing.B) {
	m := make([]benchSess, 8)
	for i := range m {
		m[i] = benchSess{id: i, live: i%2 == 0, user: 1}
	}
	ctx := context.Background()
	n := 0
	for i := 0; i < b.N; i++ {
		n += guardedGet(ctx, m, i)
	}
	benchSink = n
}
