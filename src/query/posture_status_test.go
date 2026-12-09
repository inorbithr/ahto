package query

import (
	"testing"
	"time"
)

func upkeepOf(now time.Time, monthsAgo int, commits ...int64) *Upkeep {
	last := now.AddDate(0, -monthsAgo, 0).Unix()
	u := &Upkeep{Last: &last, MonthsIdle: monthsAgo, Active: []Owner{}}
	for _, c := range commits {
		u.Active = append(u.Active, Owner{Commits: c, Last: &last})
	}
	return u
}

func TestPostureOf(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clean := func() *Analysis { return (&Analysis{}).WithCode(&CodeScan{Files: 12}) }
	fresh := PostureFacts{Feeds: FeedSynced, FeedsAt: now, FeedCount: 3, Now: now}
	cases := []struct {
		name   string
		facts  func(PostureFacts) PostureFacts
		status PostureStatus
		driver string
	}{
		// A clean repository, fresh feeds, two people share the commits.
		{"healthy", func(f PostureFacts) PostureFacts { f.Upkeep = upkeepOf(now, 1, 5, 4, 3); return f }, StatusLooksSafe, ""},
		// Bus factor 1: one person made half of the commits or more.
		{"bus factor 1", func(f PostureFacts) PostureFacts { f.Upkeep = upkeepOf(now, 1, 9, 2, 1); return f }, StatusNeedsAttention, CheckOwnership},
		{"one person", func(f PostureFacts) PostureFacts { f.Upkeep = upkeepOf(now, 0, 7); return f }, StatusNeedsAttention, CheckOwnership},
		{"slowing", func(f PostureFacts) PostureFacts { f.Upkeep = upkeepOf(now, 7, 5, 5); return f }, StatusNeedsAttention, CheckMaintenance},
		{"unmaintained", func(f PostureFacts) PostureFacts { f.Upkeep = upkeepOf(now, 20, 5, 5); return f }, StatusNeedsAttention, CheckMaintenance},
		{"feeds stale", func(f PostureFacts) PostureFacts {
			f.Upkeep, f.Feeds, f.FeedsAt = upkeepOf(now, 1, 5, 4, 3), FeedStale, now.AddDate(0, -1, 0)
			return f
		}, StatusNeedsAttention, CheckFeeds},
		{"feeds never synced", func(f PostureFacts) PostureFacts {
			f.Upkeep, f.Feeds, f.FeedsAt = upkeepOf(now, 1, 5, 4, 3), FeedNeverSynced, time.Time{}
			return f
		}, StatusNotChecked, ""},
		{"upkeep unreadable", func(f PostureFacts) PostureFacts { return f }, StatusLooksSafe, ""},
	}
	for _, c := range cases {
		p := PostureOf(clean(), c.facts(fresh))
		if p.Status != c.status || p.Driver != c.driver || len(p.Checks) != 5 {
			t.Errorf("%s: status %s driver %q checks %d, want %s %q 5: %+v", c.name, p.Status, p.Driver, len(p.Checks), c.status, c.driver, p.Checks)
		}
	}
	// No history and no code scan: nothing ran but the findings and the feeds, and an empty repo is safe only as far as they say.
	p := PostureOf(&Analysis{}, PostureFacts{Feeds: FeedNeverSynced, Now: now})
	if p.Status != StatusNotChecked || p.Ran != 0 {
		t.Errorf("nothing ran: %+v", p)
	}
}

func TestPostureStatusText(t *testing.T) {
	for s, want := range map[PostureStatus]string{StatusLooksSafe: "Looks safe", StatusNeedsAttention: "Needs attention", StatusNotChecked: "Not checked yet"} {
		if s.Text() != want {
			t.Errorf("%s: %q", s, s.Text())
		}
	}
}
