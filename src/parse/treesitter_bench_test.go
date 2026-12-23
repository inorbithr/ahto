//go:build cgo

package parse

import (
	"strings"
	"testing"
)

// BenchmarkTreeSitter parses about 64 KB of each language's sample and reports the speed per
// megabyte, so that one language can be set beside another and a change beside main.
func BenchmarkTreeSitter(b *testing.B) {
	for _, s := range tsSamples {
		src := []byte(strings.Repeat(s.src, 1+64<<10/len(s.src)))
		b.Run(s.lang, func(b *testing.B) {
			b.SetBytes(int64(len(src)))
			b.ReportAllocs()
			for b.Loop() {
				Parse(s.lang, src, Options{Nodes: true, Tables: true})
			}
		})
	}
}
