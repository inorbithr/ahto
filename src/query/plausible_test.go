package query

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

func TestPlausible(t *testing.T) {
	for ts, want := range map[int64]bool{-5: false, 0: false, 1: false, MinPlausibleTS - 1: false, MinPlausibleTS: true, 1735689600: true} {
		if Plausible(ts) != want {
			t.Errorf("Plausible(%d) = %v, want %v", ts, !want, want)
		}
	}
	if got, want := PlausibleSQL("c.author_ts"), "c.author_ts >= "+strconv.FormatInt(MinPlausibleTS, 10); got != want {
		t.Errorf("PlausibleSQL = %q, want %q", got, want)
	}
}

// TestPlausibleFloorMatchesUI ties MinPlausibleTS to the UI's MIN_PLAUSIBLE_MS (1971-01-01 UTC):
// the two floors are written once in each language and must read the same.
func TestPlausibleFloorMatchesUI(t *testing.T) {
	src, err := os.ReadFile("../../ui/app/src/format.ts")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`MIN_PLAUSIBLE_MS = Date\.UTC\((\d+), (\d+), (\d+)\)`).FindSubmatch(src)
	if m == nil {
		t.Fatal("MIN_PLAUSIBLE_MS = Date.UTC(y, m, d) not found in ui/app/src/format.ts")
	}
	if string(m[1]) != "1971" || string(m[2]) != "0" || string(m[3]) != "1" {
		t.Fatalf("format.ts floor is Date.UTC(%s, %s, %s), want 1971-01-01", m[1], m[2], m[3])
	}
	if MinPlausibleTS != 365*24*3600 { // 1971-01-01 UTC: 1970 is not a leap year
		t.Fatalf("MinPlausibleTS = %d, want 31536000 (1971-01-01 UTC)", MinPlausibleTS)
	}
}
