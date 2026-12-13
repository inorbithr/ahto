package records

import (
	"bytes"
	"testing"
)

// A header style changes the header's bytes only: the columns line up as they do without it,
// and with no style the table is as it was.
func TestWriteTableHeaderStyle(t *testing.T) {
	tb := Table{Header: []string{"NAME", "N"}, Rows: [][]string{{"alpha", "1"}}}
	var plain, styled bytes.Buffer
	if err := WriteTable(&plain, tb); err != nil {
		t.Fatal(err)
	}
	if got, want := plain.String(), "NAME   N\nalpha  1\n"; got != want {
		t.Fatalf("plain %q, want %q", got, want)
	}
	tb.HeaderStyle = func(s string) string { return "<" + s + ">" }
	if err := WriteTable(&styled, tb); err != nil {
		t.Fatal(err)
	}
	if got, want := styled.String(), "<NAME>   <N>\nalpha  1\n"; got != want {
		t.Fatalf("styled %q, want %q", got, want)
	}
}
