package cli

import (
	"bytes"
	"io"
	"testing"
	"text/tabwriter"
)

// tabwrite is the table as text/tabwriter wrote it before writeTable had its own aligner.
func tabwrite(t table) string {
	var b bytes.Buffer
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	for _, row := range append([][]string{t.Header}, t.Rows...) {
		for i, c := range row {
			if i > 0 {
				_, _ = io.WriteString(tw, "\t")
			}
			_, _ = io.WriteString(tw, c)
		}
		_, _ = io.WriteString(tw, "\n")
	}
	_ = tw.Flush()
	return b.String()
}

func TestWriteTableMatchesTabwriter(t *testing.T) {
	tb := newTable(3, "PATH", "MODE", "LANGUAGE")
	tb.Add("src/runtime/proc.go", "100644", "Go")
	tb.Add("šđčćž/ünïcode.md", "", "-")
	tb.Add("", "120000", "a much longer last cell than the header")
	var b bytes.Buffer
	if err := writeTable(&b, tb); err != nil {
		t.Fatal(err)
	}
	if want := tabwrite(tb); b.String() != want {
		t.Fatalf("got\n%q\nwant\n%q", b.String(), want)
	}
	// add copies into one backing array: a later add must not change an earlier row
	if tb.Rows[0][0] != "src/runtime/proc.go" || len(tb.Rows[0]) != 3 || cap(tb.Rows[0]) != 3 {
		t.Fatalf("row 0 = %q cap %d", tb.Rows[0], cap(tb.Rows[0]))
	}
}

func BenchmarkWriteTable(b *testing.B) {
	tb := newTable(16_513, "PATH", "MODE", "KIND", "OID", "LANGUAGE")
	for range 16_513 {
		tb.Add("src/cmd/compile/internal/ssa/rewriteAMD64.go", "100644", "file", "0123456789abcdef0123456789abcdef01234567", "Go")
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = writeTable(io.Discard, tb)
	}
}

func BenchmarkTabwriter(b *testing.B) {
	tb := newTable(16_513, "PATH", "MODE", "KIND", "OID", "LANGUAGE")
	for range 16_513 {
		tb.Add("src/cmd/compile/internal/ssa/rewriteAMD64.go", "100644", "file", "0123456789abcdef0123456789abcdef01234567", "Go")
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = tabwrite(tb)
	}
}
