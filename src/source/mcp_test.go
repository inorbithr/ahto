package source

import (
	"bytes"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/lake"
	sourcev1 "github.com/inorbithr/ahto/src/pb/ahto/source/v1"
)

// The answers an MCP client reads in place of a file or a schema (atlas/studies/0009).

func TestFileText(t *testing.T) {
	data := []byte("one\ntwo\nthree\n")
	for _, c := range []struct {
		start, end int
		want       string
	}{{0, 0, "one\ntwo\nthree\n"}, {2, 0, "two\nthree\n"}, {1, 2, "one\ntwo\n"}, {3, 9, "three\n"}} {
		if text, bin, total, cut := fileText(data, c.start, c.end); text != c.want || bin || total != 3 || cut {
			t.Errorf("lines %d to %d: %q %v %d %v, want %q", c.start, c.end, text, bin, total, cut, c.want)
		}
	}
	if text, _, total, _ := fileText([]byte("no newline"), 0, 0); text != "no newline" || total != 1 {
		t.Errorf("a last line without a newline: %q %d", text, total)
	}
	if _, _, total, _ := fileText(nil, 0, 0); total != 0 {
		t.Errorf("an empty file has %d lines", total)
	}
	if text, bin, _, _ := fileText([]byte("a\x00b"), 0, 0); !bin || text != "" {
		t.Errorf("binary: %q %v", text, bin)
	}
	big := bytes.Repeat([]byte(strings.Repeat("x", 1023)+"\n"), 300)
	if text, _, total, cut := fileText(big, 0, 0); !cut || total != 300 || len(text) != maxText {
		t.Errorf("a big file: %d bytes, %d lines, truncated %v", len(text), total, cut)
	}
}

func TestGetSchema(t *testing.T) {
	s := &Server{}
	all, err := s.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{})
	if err != nil || len(all.GetTables()) != len(lake.Tables) {
		t.Fatalf("GetSchema: %d tables, %v; want %d", len(all.GetTables()), err, len(lake.Tables))
	}
	one, err := s.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "commits"})
	if err != nil || len(one.GetTables()) != 1 {
		t.Fatalf("GetSchema commits: %v %v", one, err)
	}
	if c := one.GetTables()[0].GetColumns()[0]; c.GetName() != "commit_oid" || c.GetType() != "VARCHAR" || c.GetDescription() == "" {
		t.Errorf("GetSchema commits, first column: %v", c)
	}
	if _, err := s.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "nope"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("GetSchema of no table: %v, want InvalidArgument", err)
	}
}
