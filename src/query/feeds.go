package query

import (
	"time"

	"github.com/inorbithr/ahto/src/lake"
)

// FeedState is how current the advisory feeds are, for a posture grade.
type FeedState int

const (
	// FeedSynced: a feed synced within lake.security.feed_max_age (or the check is off).
	FeedSynced FeedState = iota
	// FeedNeverSynced: advisory_sources has no row, so nothing was compared against.
	FeedNeverSynced
	// FeedStale: the latest check is older than lake.security.feed_max_age.
	FeedStale
)

// FeedStateOf reads the advisory_sources rows of AdvisorySources: whether any feed has
// synced, when the latest was checked (zero when never), and whether that is older than
// maxAge at now (0 turns the age check off). The one reader for the CLI and the gateway.
func FeedStateOf(rows []lake.AdvisorySourceRow, maxAge time.Duration, now time.Time) (FeedState, time.Time) {
	if len(rows) == 0 {
		return FeedNeverSynced, time.Time{}
	}
	var last int64
	for _, r := range rows {
		last = max(last, r.Fetched)
	}
	at := time.UnixMicro(last).UTC()
	if maxAge > 0 && now.Sub(at) > maxAge {
		return FeedStale, at
	}
	return FeedSynced, at
}

// FeedGrade is the one rule for a would-be grade A: "no finding" is not "safe" when nothing,
// or nothing recent, was compared against. It returns "unknown" and a reason that names the
// cause and keeps the old one; any other grade, or fresh feeds, pass through. Used by
// `ahto security posture` and GetPosture.
func FeedGrade(grade, reason string, state FeedState, at time.Time) (string, string) {
	if grade != "A" && grade != "unknown" { // unknown: no finding, but a manifest was not read
		return grade, reason
	}
	switch state {
	case FeedNeverSynced:
		return "unknown", "advisory feeds never synced, so nothing was checked; run `ahto security sync`; " + reason
	case FeedStale:
		return "unknown", "advisory feeds last synced " + at.Format("2006-01-02") +
			", older than lake.security.feed_max_age, so \"no finding\" is not current; run `ahto security sync`; " + reason
	}
	return grade, reason
}
