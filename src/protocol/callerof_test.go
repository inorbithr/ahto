package protocol

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// BenchmarkCallerOf is what the guard reads of every request, as a program and as a page send it.
func BenchmarkCallerOf(b *testing.B) {
	for name, h := range map[string][]string{
		"none":    nil,
		"program": {SessionHeader, strings.Repeat("ab", 32)},
		"page":    {"Cookie", "ahto_session=" + strings.Repeat("ab", 32) + "; ahto_session_8088=" + strings.Repeat("ab", 32), "ahto-page", strings.Repeat("ef", 32), "Sec-Fetch-Site", "same-origin"},
	} {
		b.Run(name, func(b *testing.B) {
			r := httptest.NewRequestWithContext(b.Context(), "GET", "http://localhost:8088/v1/base/ping", nil)
			for i := 0; i < len(h); i += 2 {
				r.Header.Set(h[i], h[i+1])
			}
			b.ReportAllocs()
			for b.Loop() {
				if c := callerOf(nil, r, true); c.HasSession != (name != "none") {
					b.Fatal(c.HasSession)
				}
			}
		})
	}
}
