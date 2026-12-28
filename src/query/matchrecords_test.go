package query

import (
	"testing"

	"github.com/inorbithr/ahto/src/deps"
)

// The kad-dht pair of CVE-2023-26248 (2026-12-09): GHSA-mqr9-hjr8-2m9w ends at 0.20.0,
// GO-2024-3218 has no end. v0.43.1 matches through GO-2024-3218 only, and the finding says
// so and carries both ranges.
func TestMatchRecordsNamesTheMatchingAlias(t *testing.T) {
	entry := func(events ...deps.Event) *affectedEntry {
		return &affectedEntry{eco: "Go", pkg: "github.com/libp2p/go-libp2p-kad-dht",
			ranges: map[int64]*deps.Range{0: {Type: "SEMVER", Events: events}}}
	}
	facts := map[string]Advisory{
		"GHSA-mqr9-hjr8-2m9w": {ID: "GHSA-mqr9-hjr8-2m9w", Aliases: []string{"CVE-2023-26248", "GO-2024-3218"}},
		"GO-2024-3218":        {ID: "GO-2024-3218", Aliases: []string{"CVE-2023-26248", "GHSA-mqr9-hjr8-2m9w"}},
	}
	entries := []namedEntry{
		{"GHSA-mqr9-hjr8-2m9w", entry(deps.Event{Kind: "introduced", Value: "0"}, deps.Event{Kind: "last_affected", Value: "0.20.0"})},
		{"GO-2024-3218", entry(deps.Event{Kind: "introduced", Value: "0"})},
	}
	roots, hits := matchRecords("Go", "v0.43.1", entries, foldAliases(facts))
	if len(roots) != 1 {
		t.Fatalf("roots = %v, want one flaw", roots)
	}
	h := hits[roots[0]]
	want := []Record{
		{ID: "GHSA-mqr9-hjr8-2m9w", Range: "introduced 0, last_affected 0.20.0", Matched: false},
		{ID: "GO-2024-3218", Range: "introduced 0", Matched: true},
	}
	if len(h.ids) != 1 || h.ids[0] != "GO-2024-3218" || len(h.records) != 2 || h.records[0] != want[0] || h.records[1] != want[1] {
		t.Fatalf("ids = %v, records = %+v, want matched by GO-2024-3218 with %+v", h.ids, h.records, want)
	}
	// An old version matches both records.
	_, hits = matchRecords("Go", "v0.10.0", entries, foldAliases(facts))
	for _, h := range hits {
		if len(h.ids) != 2 || !h.records[0].Matched || !h.records[1].Matched {
			t.Fatalf("v0.10.0: ids = %v, records = %+v", h.ids, h.records)
		}
	}
}

// Each affected entry of a record is judged for itself: the one that matches the version
// says whether the finding is a vulnerability.
func TestMatchRecordsInformationalByEntry(t *testing.T) {
	entry := func(info, from, to string) *affectedEntry {
		return &affectedEntry{eco: "crates.io", pkg: "x", info: info, ranges: map[int64]*deps.Range{0: {Type: "SEMVER",
			Events: []deps.Event{{Kind: "introduced", Value: from}, {Kind: "fixed", Value: to}}}}}
	}
	facts := map[string]Advisory{"RUSTSEC-2026-0001": {ID: "RUSTSEC-2026-0001"}}
	entries := []namedEntry{
		{"RUSTSEC-2026-0001", entry("", "0.0.0", "1.0.0")},
		{"RUSTSEC-2026-0001", entry("unmaintained", "1.0.0", "2.0.0")},
		{"RUSTSEC-2026-0001", entry("unsound", "1.5.0", "2.0.0")},
	}
	for version, want := range map[string]struct {
		real bool
		info string
	}{"0.5.0": {true, ""}, "1.2.0": {false, "unmaintained"}, "1.7.0": {false, "unsound"}} {
		roots, hits := matchRecords("crates.io", version, entries, foldAliases(facts))
		if len(roots) != 1 || hits[roots[0]].real != want.real || hits[roots[0]].info != want.info {
			t.Errorf("%s: %v %+v", version, roots, hits)
		}
	}
}

// A GHSA twin of a RustSec notice follows it when rated low or not at all; rated higher,
// or matching where the notice does not, it counts.
func TestMatchRecordsNoticeTwin(t *testing.T) {
	const notice, twin = "RUSTSEC-2026-0001", "GHSA-aaaa-bbbb-cccc"
	entry := func(info, to string) *affectedEntry {
		return &affectedEntry{eco: "crates.io", pkg: "x", info: info, ranges: map[int64]*deps.Range{0: {Type: "SEMVER",
			Events: []deps.Event{{Kind: "introduced", Value: "0.0.0"}, {Kind: "fixed", Value: to}}}}}
	}
	for _, tc := range []struct {
		name, severity, noticeFixed string
		real                        bool
		info                        string
	}{
		{"low twin", "low", "2.0.0", false, "unsound"},
		{"unrated twin", "", "2.0.0", false, "unsound"},
		{"unknown severity", "unknown", "2.0.0", false, "unsound"},
		{"moderate twin", "medium", "2.0.0", true, "unsound"},
		{"critical twin", "critical", "2.0.0", true, "unsound"},
		{"only the twin matches this version", "low", "1.0.0", false, ""},
	} {
		facts := map[string]Advisory{notice: {ID: notice, Aliases: []string{twin}}, twin: {ID: twin, Severity: tc.severity}}
		entries := []namedEntry{{twin, entry("", "2.0.0")}, {notice, entry("unsound", tc.noticeFixed)}}
		roots, hits := matchRecords("crates.io", "1.5.0", entries, foldAliases(facts))
		// Set aside is: no record counts it and one calls it a notice.
		if len(roots) != 1 || hits[roots[0]].real != tc.real || hits[roots[0]].info != tc.info {
			t.Errorf("%s: %v %+v", tc.name, roots, hits[roots[0]])
		}
	}
}
