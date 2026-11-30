package ulid

import (
	"strings"
	"testing"
	"time"
)

func TestNew(t *testing.T) {
	at := time.UnixMilli(1_700_000_000_000)
	a, b := New(at), New(at.Add(time.Millisecond))
	if len(a) != 26 || strings.Trim(a, crockford) != "" {
		t.Fatalf("New = %q, want 26 Crockford characters", a)
	}
	if a >= b {
		t.Errorf("an id of a later millisecond sorts first: %q >= %q", a, b)
	}
	if c := New(at); c == New(at) {
		t.Error("two ids of one millisecond are equal")
	}
	if a[:10] != New(at)[:10] {
		t.Error("the time part of one millisecond differs")
	}
}
