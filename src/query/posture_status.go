package query

import (
	"fmt"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/lake"
)

// The posture status is the one answer to "is this repository safe?": the worst of five
// checks (findings, risky code, maintenance, ownership, advisory data). GetPosture sends it
// and `ahto security posture` prints it from this file, so the page's badge and the CLI
// cannot disagree. Ownership is "watch" when one person makes half of the commits or more
// (bus factor 1), which is "needs attention" by the owner's decision of 2026-12-09.

// CheckLevel is how one check came out.
type CheckLevel string

// The levels, worst first (the order of Levels).
const (
	LevelRisk      CheckLevel = "risk"
	LevelWatch     CheckLevel = "watch"
	LevelGood      CheckLevel = "good"
	LevelUnchecked CheckLevel = "unchecked"
)

// Levels is the levels, worst first.
var Levels = []CheckLevel{LevelRisk, LevelWatch, LevelGood, LevelUnchecked}

// PostureStatus is the words a person reads.
type PostureStatus string

// The statuses. Risk and watch both read "needs attention"; the check that drives it says which.
const (
	StatusLooksSafe      PostureStatus = "looks_safe"
	StatusNeedsAttention PostureStatus = "needs_attention"
	StatusNotChecked     PostureStatus = "not_checked"
)

// Text is the status as the UI and the CLI word it.
func (s PostureStatus) Text() string {
	switch s {
	case StatusLooksSafe:
		return "Looks safe"
	case StatusNeedsAttention:
		return "Needs attention"
	}
	return "Not checked yet"
}

// The keys of the five checks.
const (
	CheckFindings    = "vulns"
	CheckCode        = "code"
	CheckMaintenance = "maintenance"
	CheckOwnership   = "ownership"
	CheckFeeds       = "feeds"
)

// PostureCheck is one check behind the status: its level, its answer in a few words and why.
type PostureCheck struct {
	Key    string     `json:"key"`
	Name   string     `json:"name"`
	Level  CheckLevel `json:"level"`
	Answer string     `json:"answer"`
	Why    string     `json:"why"`
}

// Posture is a repository's status at a commit with the checks it comes from.
type Posture struct {
	// Grade and Reason are the summary letter kept for API clients ("unknown" when feeds
	// never synced or are stale over a would-be A).
	Grade, Reason string
	Status        PostureStatus
	// Driver is the key of the first check at the worst level when that is risk or watch (so
	// the status is needs attention); empty otherwise.
	Driver string
	// Ran is how many checks ran (were not unchecked).
	Ran    int
	Checks []PostureCheck
}

// PostureFacts is what the checks need besides the analysis.
type PostureFacts struct {
	Feeds       FeedState
	FeedsAt     time.Time // when the latest feed was checked, zero when never
	FailedFeeds []string  // feeds whose last sync failed (FailedFeeds)
	FeedCount   int       // feeds in advisory_sources
	Upkeep      *Upkeep   // of the whole repository at the commit; nil when it could not be read
	Now         time.Time
}

// FailedFeeds names the feeds whose last sync failed.
func FailedFeeds(rows []lake.AdvisorySourceRow) []string {
	var out []string
	for _, r := range rows {
		if r.Error != nil && *r.Error != "" || r.Status != "" && r.Status != "ok" && r.Status != "unchanged" {
			out = append(out, r.Name)
		}
	}
	return out
}

// Upkeep thresholds in whole months without a change.
const (
	upkeepSlowing      = 6
	upkeepUnmaintained = 18
)

// PostureOf is the one rule: the five checks of a (with its code scan, WithCode) under facts,
// and the worst of those that ran as the status.
func PostureOf(a *Analysis, f PostureFacts) Posture {
	p := Posture{}
	p.Grade, p.Reason = a.Grade()
	p.Grade, p.Reason = FeedGrade(p.Grade, p.Reason, f.Feeds, f.FeedsAt)
	p.Checks = []PostureCheck{findingsCheck(a, p.Grade, p.Reason, f), codeCheck(a), maintenanceCheck(f.Upkeep), ownershipCheck(f.Upkeep), feedsCheck(f)}
	if a.Code != nil && a.Code.Truncated { // after findingsCheck, whose words are about packages
		p.Reason += "; the code scan stopped at its bound"
		if p.Grade == "A" {
			p.Grade = "unknown" // what was not read may hold a secret
		}
	}
	counts := map[CheckLevel]int{}
	for _, c := range p.Checks {
		counts[c.Level]++
	}
	p.Ran = len(p.Checks) - counts[LevelUnchecked]
	worst := LevelUnchecked
	for _, l := range Levels {
		if l != LevelUnchecked && counts[l] > 0 {
			worst = l
			break
		}
	}
	for _, c := range p.Checks {
		if c.Level == worst && (worst == LevelRisk || worst == LevelWatch) {
			p.Driver = c.Key
			break
		}
	}
	// Advisory feeds never synced or stale: nothing "good" can stand (the UI's underFeeds).
	if worst == LevelGood {
		switch f.Feeds {
		case FeedNeverSynced:
			worst = LevelUnchecked
		case FeedStale:
			worst, p.Driver = LevelWatch, CheckFeeds
		}
	}
	switch worst {
	case LevelRisk, LevelWatch:
		p.Status = StatusNeedsAttention
	case LevelGood:
		p.Status = StatusLooksSafe
	default:
		p.Status = StatusNotChecked
	}
	return p
}

func findingsCheck(a *Analysis, grade, reason string, f PostureFacts) PostureCheck {
	c := PostureCheck{Key: CheckFindings, Name: "Findings"}
	level := map[string]CheckLevel{"A": LevelGood, "B": LevelGood, "C": LevelWatch, "D": LevelWatch, "E": LevelRisk, "F": LevelRisk}[grade]
	unread := a.unread()
	if unread != "" && level != LevelRisk && f.Feeds == FeedSynced {
		level = LevelWatch // what was not read may hold any flaw
	}
	if level == "" {
		c.Level, c.Answer, c.Why = LevelUnchecked, "Not checked yet", reason
		return c
	}
	n, kev, fixable, dev := 0, 0, 0, 0
	for _, x := range a.Findings {
		if x.InDevelopment() && (x.VEX == nil || x.VEX.Lapsed) {
			dev++
		}
		if !x.Graded() {
			continue
		}
		n++
		if x.KEV {
			kev++
		}
		if x.Fixable() {
			fixable++
		}
	}
	if level == LevelGood && f.Feeds == FeedStale {
		level = LevelWatch
	}
	c.Level = level
	switch {
	case n == 0 && dev > 0:
		c.Answer = words.Count(dev, "finding") + " in development tools only"
	case n == 0:
		c.Answer = "No known flaws"
	case kev > 0:
		c.Answer = words.Count(n, "finding") + fmt.Sprintf(", %d exploited", kev)
	default:
		c.Answer = words.Count(n, "finding")
	}
	if unread != "" && n == 0 {
		c.Answer = "Not all packages checked"
	}
	c.Why = reason
	if fixable > 0 {
		c.Why += fmt.Sprintf(" · %d have a known fix", fixable)
	}
	return c
}

func codeCheck(a *Analysis) PostureCheck {
	c := PostureCheck{Key: CheckCode, Name: "Risky code"}
	if a.Code == nil || a.Code.Files == 0 {
		c.Level, c.Answer, c.Why = LevelUnchecked, "Not checked yet", "ahto's code scan has not read this commit"
		return c
	}
	secrets, sensitive, calls := 0, 0, 0
	for _, x := range a.Findings {
		if x.Aside != "" {
			continue
		}
		switch x.Kind {
		case KindSecret:
			secrets++
		case KindSensitive:
			sensitive++
		case KindDangerous:
			calls++
		}
	}
	switch {
	case secrets > 0:
		c.Level = LevelRisk
	case sensitive > 0 || a.Code.Truncated:
		c.Level = LevelWatch
	default:
		c.Level = LevelGood
	}
	var found []string
	if secrets > 0 {
		found = append(found, words.Count(secrets, "secret"))
	}
	if sensitive > 0 {
		found = append(found, words.Count(sensitive, "sensitive file"))
	}
	c.Answer = "No secrets found"
	if len(found) > 0 {
		c.Answer = strings.Join(found, ", ")
	}
	var why []string
	if calls > 0 {
		why = append(why, words.Count(calls, "dangerous call")+" to review, not counted")
	}
	scanned := words.Count(a.Code.Files, "file") + " scanned"
	if a.Code.Skipped > 0 {
		scanned += fmt.Sprintf(", %d skipped", a.Code.Skipped)
	}
	why = append(why, scanned)
	if a.Code.Truncated {
		why = append(why, "the scan stopped at its bound, so some files were not read")
	}
	c.Why = strings.Join(why, " · ")
	return c
}

func maintenanceCheck(u *Upkeep) PostureCheck {
	c := PostureCheck{Key: CheckMaintenance, Name: "Maintenance"}
	switch {
	case u == nil:
		c.Level, c.Answer, c.Why = LevelUnchecked, "Could not ask", "the upkeep of the repository could not be read"
	case u.Last == nil:
		c.Level, c.Answer, c.Why = LevelUnchecked, "No history yet", "the lake has no commits for this repository"
	case u.MonthsIdle >= upkeepUnmaintained:
		c.Level, c.Answer = LevelRisk, "Not maintained"
	case u.MonthsIdle >= upkeepSlowing:
		c.Level, c.Answer = LevelWatch, "Slowing down"
	default:
		c.Level, c.Answer = LevelGood, "Maintained"
	}
	if u != nil && u.Last != nil {
		c.Why = "last change " + time.Unix(*u.Last, 0).UTC().Format("2006-01-02")
		if u.MonthsIdle > 0 {
			c.Why += ", " + words.Count(u.MonthsIdle, "month") + " ago"
		} else {
			c.Why += ", this month"
		}
	}
	return c
}

// ownershipCheck is the bus factor of the people who changed the repository in the last 12
// months: the fewest of them who made at least half of their commits. One person is "watch";
// nobody changing it is not judged here (maintenance says so).
func ownershipCheck(u *Upkeep) PostureCheck {
	c := PostureCheck{Key: CheckOwnership, Name: "Ownership"}
	if u == nil {
		c.Level, c.Answer, c.Why = LevelUnchecked, "Could not ask", "the upkeep of the repository could not be read"
		return c
	}
	var total int64
	for _, o := range u.Active {
		total += o.Commits
	}
	if total == 0 {
		c.Level, c.Answer, c.Why = LevelUnchecked, "No changes in 12 months", "nobody to judge: maintenance covers it"
		return c
	}
	n, sum := 0, int64(0)
	for sum*2 < total { // Active is the most commits first (ByName)
		sum += u.Active[n].Commits
		n++
	}
	active := len(u.Active)
	if n == 1 {
		c.Level = LevelWatch
		c.Answer = "One person"
		if active > 1 {
			c.Answer = fmt.Sprintf("Bus factor 1 of %d", active)
		}
		c.Why = fmt.Sprintf("%d%% of the commits of the people still changing it come from one person", int(float64(u.Active[0].Commits)/float64(total)*100+0.5))
		return c
	}
	c.Level = LevelGood
	c.Answer = fmt.Sprintf("Bus factor %d of %d", n, active)
	c.Why = fmt.Sprintf("%d people make half of the commits of those still changing it", n)
	return c
}

func feedsCheck(f PostureFacts) PostureCheck {
	c := PostureCheck{Key: CheckFeeds, Name: "Advisory data"}
	failed := ""
	if len(f.FailedFeeds) > 0 {
		failed = "failed: " + strings.Join(f.FailedFeeds, ", ")
	}
	switch f.Feeds {
	case FeedNeverSynced:
		c.Level, c.Answer, c.Why = LevelUnchecked, "Never synced", "advisory feeds never synced · run ahto security sync"
	case FeedStale:
		c.Level, c.Answer, c.Why = LevelWatch, "Stale", "advisory feeds last synced "+f.FeedsAt.Format("2006-01-02")+" · run ahto security sync"
	default:
		days := int(f.Now.Sub(f.FeedsAt).Hours() / 24)
		switch {
		case len(f.FailedFeeds) > 0:
			c.Level, c.Answer = LevelWatch, fmt.Sprintf("%d of %d feeds failed", len(f.FailedFeeds), f.FeedCount)
		case days >= 1:
			c.Level, c.Answer = LevelGood, fmt.Sprintf("Latest feed %d d old", days)
		default:
			c.Level, c.Answer = LevelGood, "Feeds fresh"
		}
	}
	if failed != "" {
		if c.Why != "" {
			c.Why += " · "
		}
		c.Why += failed
	}
	return c
}
