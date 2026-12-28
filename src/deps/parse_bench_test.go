package deps

import (
	"strconv"
	"strings"
	"testing"
)

// BenchmarkParsePackageLock times a lockfile of 1000 packages, half marked for development.
func BenchmarkParsePackageLock(b *testing.B) {
	var s strings.Builder
	s.WriteString(`{"lockfileVersion":3,"packages":{"":{"name":"app"}`)
	for i := range 1000 {
		n := strconv.Itoa(i)
		s.WriteString(`,"node_modules/p` + n + `":{"version":"1.0.0","resolved":"https://registry.npmjs.org/p` + n + `.tgz","integrity":"sha512-x"`)
		if i%2 == 0 {
			s.WriteString(`,"dev":true`)
		}
		s.WriteString(`}`)
	}
	s.WriteString(`}}`)
	data := []byte(s.String())
	b.ReportAllocs()
	for b.Loop() {
		ds, err := Parse("package-lock.json", data, nil)
		if err != nil || len(ds) != 1000 {
			b.Fatal(len(ds), err)
		}
	}
}
