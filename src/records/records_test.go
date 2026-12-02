package records

import (
	"bytes"
	"strings"
	"testing"
	"text/tabwriter"
)

// TestWriteTableMatchesTabwriter checks the text table against text/tabwriter with a
// padding of two spaces, which its doc promises, on cells of mixed widths, an empty cell
// and runes wider than a byte.
func TestWriteTableMatchesTabwriter(t *testing.T) {
	tb := NewTable(4, "PATH", "MODE", "LANGUAGE")
	tb.Add("a.go", "100644", "Go")
	tb.Add("dir/über-long-name.md", "100644", "Markdown")
	tb.Add("", "040000", "-")
	tb.Add("日本.txt", "100755", "Text")

	var got bytes.Buffer
	if err := WriteTable(&got, tb); err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	tw := tabwriter.NewWriter(&want, 0, 0, 2, ' ', 0)
	for _, row := range append([][]string{tb.Header}, tb.Rows...) {
		_, _ = tw.Write([]byte(strings.Join(row, "\t") + "\n"))
	}
	_ = tw.Flush()
	if got.String() != want.String() {
		t.Fatalf("got\n%s\nwant\n%s", got.String(), want.String())
	}
}
