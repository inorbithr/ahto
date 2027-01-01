package query

import (
	"encoding/json"
	"os"
	"strings"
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

// postureCase is a row of testdata/posture-status-cases.json, the table the UI's copy of the rule
// (ui/app/src/security-data.ts) is held to as well (#1419 removes that copy).
type postureCase struct {
	Name  string `json:"name"`
	Grade string `json:"grade"`
	Code  struct {
		Files, Secrets, Sensitive int
		Truncated                 bool
	} `json:"code"`
	Upkeep *struct {
		MonthsIdle    int     `json:"months_idle"`
		ActiveCommits []int64 `json:"active_commits"`
	} `json:"upkeep"`
	Feeds       string `json:"feeds"`
	FailedFeeds int    `json:"failed_feeds"`
	Status      string `json:"status"`
	StatusCheck string `json:"status_check"`
}

func TestPostureOfCaseTable(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/posture-status-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct{ Cases []postureCase }
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Cases) < 20 {
		t.Fatalf("only %d cases", len(table.Cases))
	}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	worst := map[string]Finding{"B": {Kind: KindDependency, Severity: "low"}, "C": {Kind: KindDependency, Severity: "medium"}, "D": {Kind: KindDependency, Severity: "high"}, "E": {Kind: KindDependency, Severity: "critical"}, "F": {Kind: KindDependency, Severity: "critical", KEV: true}}
	for _, c := range table.Cases {
		a := &Analysis{}
		if f, ok := worst[c.Grade]; ok {
			a.Findings = append(a.Findings, f)
		}
		for i := 0; i < c.Code.Secrets; i++ {
			a.Findings = append(a.Findings, Finding{Kind: KindSecret, Severity: "low"})
		}
		for i := 0; i < c.Code.Sensitive; i++ {
			a.Findings = append(a.Findings, Finding{Kind: KindSensitive, Severity: "low"})
		}
		a = a.WithCode(&CodeScan{Files: c.Code.Files, Truncated: c.Code.Truncated})
		if g, _ := a.Grade(); g != c.Grade {
			t.Fatalf("%s: the case's findings grade %s, not %s", c.Name, g, c.Grade)
		}
		f := PostureFacts{Feeds: map[string]FeedState{"synced": FeedSynced, "stale": FeedStale, "never": FeedNeverSynced}[c.Feeds], FeedsAt: now, FeedCount: 3, Now: now}
		if c.Feeds == "never" {
			f.FeedsAt = time.Time{}
		}
		for i := 0; i < c.FailedFeeds; i++ {
			f.FailedFeeds = append(f.FailedFeeds, "osv")
		}
		if c.Upkeep != nil {
			if c.Upkeep.MonthsIdle < 0 {
				f.Upkeep = &Upkeep{Active: []Owner{}}
			} else {
				f.Upkeep = upkeepOf(now, c.Upkeep.MonthsIdle, c.Upkeep.ActiveCommits...)
			}
		}
		p := PostureOf(a, f)
		if string(p.Status) != c.Status || p.Driver != c.StatusCheck {
			t.Errorf("%s: status %s check %q, want %s %q: %+v", c.Name, p.Status, p.Driver, c.Status, c.StatusCheck, p.Checks)
		}
	}
}

// While a manifest of the product was not read, the findings check is never good and says so.
func TestUnreadManifest(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	bad := ManifestStatus{Path: "web/package-lock.json", Error: "not JSON"}
	fine := ManifestStatus{Path: "package-lock.json", Dependencies: 1}
	finding := func(sev string) []Finding {
		return []Finding{{Kind: KindDependency, Advisory: Advisory{Severity: sev}}}
	}
	for _, c := range []struct {
		name          string
		a             Analysis
		feeds         FeedState
		level         CheckLevel
		answer, grade string
		why           string
	}{
		{"all read", Analysis{Manifests: []ManifestStatus{fine}}, FeedSynced, LevelGood, "No known flaws", "A", "no known vulnerable version among 0 packages"},
		{"one not read", Analysis{Manifests: []ManifestStatus{fine, bad}}, FeedSynced, LevelWatch, "Not all packages checked", "unknown", "1 manifest could not be read"},
		{"beside a low finding", Analysis{Manifests: []ManifestStatus{fine, bad}, Findings: finding("low")}, FeedSynced, LevelWatch, "1 finding", "B", "1 manifest could not be read"},
		{"beside a critical one", Analysis{Manifests: []ManifestStatus{fine, bad}, Findings: finding("critical")}, FeedSynced, LevelRisk, "1 finding", "E", "1 manifest could not be read"},
		{"a test's own", Analysis{Manifests: []ManifestStatus{fine, {Path: "test/a/package-lock.json", Error: "not JSON"}}}, FeedSynced, LevelGood, "No known flaws", "A", ""},
		{"more than the limit", Analysis{Manifests: []ManifestStatus{fine}, Truncated: true}, FeedSynced, LevelWatch, "Not all packages checked", "unknown", "only the first 5000"},
		{"feeds never synced", Analysis{Manifests: []ManifestStatus{bad}}, FeedNeverSynced, LevelUnchecked, "Not checked yet", "unknown", "ahto security sync"},
	} {
		p := PostureOf(&c.a, PostureFacts{Feeds: c.feeds, FeedsAt: now, FeedCount: 1, Now: now})
		k := p.Checks[0]
		if k.Level != c.level || k.Answer != c.answer || p.Grade != c.grade || !strings.Contains(k.Why, c.why) {
			t.Errorf("%s: grade %s, %s %q (%s)", c.name, p.Grade, k.Level, k.Answer, k.Why)
		}
		if c.level == LevelWatch && p.Status != StatusNeedsAttention {
			t.Errorf("%s: status %s", c.name, p.Status)
		}
	}
}
