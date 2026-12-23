package protocol

import (
	"strings"
	"testing"
	"time"
)

// BenchmarkCallLogRecord is what the call log costs one MCP tool call: a small question with
// a 4 KiB answer, and one with 16 KiB of arguments.
func BenchmarkCallLogRecord(b *testing.B) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for name, args := range map[string]string{
		"small": `{"repo":"acme/web","path":"src/app.go","start_line":10,"end_line":80}`,
		"16KiB": `{"repo":"acme/web","text":"` + strings.Repeat("word ", 3300) + `"}`,
	} {
		b.Run(name, func(b *testing.B) {
			l := NewCallLog()
			req := request("source_get_file", args, "agent/1")
			res := textResult(`{"text":"`+strings.Repeat("line ", 800)+`"}`, false)
			b.ReportAllocs()
			for b.Loop() {
				l.record(b.Context(), req, now, time.Millisecond, res, nil)
			}
		})
	}
}
