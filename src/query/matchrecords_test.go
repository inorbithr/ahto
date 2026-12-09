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
