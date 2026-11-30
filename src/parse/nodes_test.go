package parse

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// TestNodeRowsChunks: rows made in chunks, as the parse workers write them, are the rows
// NodeRows makes for the whole tree, across every chunk boundary.
func TestNodeRowsChunks(t *testing.T) {
	var b strings.Builder
	b.WriteString("package p\n")
	for i := range 600 {
		fmt.Fprintf(&b, "func f%d(a, b int) int { return a + b*%d }\n", i, i)
	}
	r := Parse("Go", []byte(b.String()), Options{Nodes: true})
	if len(r.Nodes) <= 2*nodeChunk {
		t.Fatalf("want more than %d nodes, got %d", 2*nodeChunk, len(r.Nodes))
	}
	w := &worker{}
	var got []lake.SyntaxNodeRow
	for rows := range w.nodeRows("b", r.Nodes) {
		if len(rows) > nodeChunk {
			t.Fatalf("chunk of %d rows", len(rows))
		}
		got = append(got, rows...)
	}
	if want := NodeRows("b", r.Nodes); !reflect.DeepEqual(got, want) {
		t.Errorf("chunked rows differ from NodeRows")
	}
	if !reflect.DeepEqual(NodesFromRows(got), r.Nodes) {
		t.Errorf("chunked rows do not rebuild the tree")
	}
}
