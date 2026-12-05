package query

import (
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake"
)

// TestFeedGrade is the one feed-state rule of the CLI and the gateway (#939): only a would-be
// grade A is downgraded, never synced and stale each name their cause, 0 turns the age off.
func TestFeedGrade(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	at := now.Add(-48 * time.Hour)
	rows := []lake.AdvisorySourceRow{{Name: "a", Fetched: at.Add(-time.Hour).UnixMicro()}, {Name: "b", Fetched: at.UnixMicro()}}
	for _, c := range []struct {
		name   string
		rows   []lake.AdvisorySourceRow
		maxAge time.Duration
		state  FeedState
		grade  string
		reason string
	}{
		{"never", nil, time.Hour, FeedNeverSynced, "unknown", "never synced"},
		{"stale", rows, time.Hour, FeedStale, "unknown", "last synced 2026-12-03"},
		{"fresh", rows, 72 * time.Hour, FeedSynced, "A", ""},
		{"off", rows, 0, FeedSynced, "A", ""},
	} {
		st, when := FeedStateOf(c.rows, c.maxAge, now)
		if st != c.state {
			t.Fatalf("%s: state %d, want %d", c.name, st, c.state)
		}
		g, r := FeedGrade("A", "no finding", st, when)
		if g != c.grade || !strings.Contains(r, c.reason) || !strings.Contains(r, "no finding") {
			t.Errorf("%s: %s %q", c.name, g, r)
		}
		if g, _ := FeedGrade("C", "x", st, when); g != "C" {
			t.Errorf("%s: a finding grade changed to %s", c.name, g)
		}
	}
	if _, when := FeedStateOf(rows, time.Hour, now); !when.Equal(at) {
		t.Errorf("latest = %v, want %v", when, at)
	}
}
