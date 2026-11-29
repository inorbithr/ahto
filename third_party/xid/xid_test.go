package xid

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

// TestID: the text is lower-case base32hex of the 12 bytes, as rs/xid writes it; IDs made in
// the same second are unique and sort in the order they were made; Time reads the second back.
func TestID(t *testing.T) {
	enc := base32.HexEncoding.WithPadding(base32.NoPadding)
	now := time.Unix(1764374400, 0)
	seen := map[string]bool{}
	prev := ""
	for range 10000 {
		id := NewWithTime(now)
		s := id.String()
		if want := strings.ToLower(enc.EncodeToString(id[:])); s != want || len(s) != 20 {
			t.Fatalf("String() = %q, want %q", s, want)
		}
		if seen[s] {
			t.Fatalf("duplicate %s", s)
		}
		seen[s] = true
		if prev != "" && s < prev && [3]byte(id[9:]) != [3]byte{0, 0, 0} {
			t.Fatalf("%s sorts before %s", s, prev)
		}
		prev = s
		if !id.Time().Equal(now) {
			t.Fatalf("Time() = %v, want %v", id.Time(), now)
		}
	}
	if allocs := testing.AllocsPerRun(100, func() { _ = New() }); allocs != 0 {
		t.Fatalf("New allocates %v times", allocs)
	}
}
