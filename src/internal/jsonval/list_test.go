package jsonval

import (
	"testing"
	"time"
)

// A row with a timestamp, bytes and NULL becomes RFC 3339 UTC text, base64 and null.
func TestList(t *testing.T) {
	l := List([]any{nil, time.Date(2026, 1, 2, 4, 4, 5, 0, time.FixedZone("x", 3600)), []byte("ab"), int64(7)})
	vs := l.GetValues()
	if len(vs) != 4 || vs[0].GetKind() == nil || vs[0].GetNullValue() != 0 {
		t.Fatalf("null: %v", l)
	}
	if got := vs[1].GetStringValue(); got != "2026-01-02T03:04:05Z" {
		t.Errorf("time: %q", got)
	}
	if got := vs[2].GetStringValue(); got != "YWI=" {
		t.Errorf("bytes: %q", got)
	}
	if vs[3].GetNumberValue() != 7 {
		t.Errorf("int: %v", vs[3])
	}
}
