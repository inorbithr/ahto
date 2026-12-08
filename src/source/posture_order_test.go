package source

import (
	"slices"
	"testing"

	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	"github.com/inorbithr/ahto/src/query"
)

// TestSortFindingsPublished: oldest and newest are each other's reverse for the dated findings, and both put a
// finding with no date last, so a client paging through either never meets the undated ones first.
func TestSortFindingsPublished(t *testing.T) {
	ts := func(v int64) *int64 { return &v }
	mk := func() []query.Finding {
		return []query.Finding{
			{Package: "none"},
			{Package: "mid", PublishedTS: ts(200)},
			{Package: "old", PublishedTS: ts(100)},
			{Package: "new", PublishedTS: ts(300)},
		}
	}
	names := func(fs []query.Finding) []string {
		var out []string
		for _, f := range fs {
			out = append(out, f.Package)
		}
		return out
	}
	oldest, newest := mk(), mk()
	sortFindings(oldest, securityv1.FindingOrder_FINDING_ORDER_PUBLISHED)
	sortFindings(newest, securityv1.FindingOrder_FINDING_ORDER_NEWEST)
	if got, want := names(oldest), []string{"old", "mid", "new", "none"}; !slices.Equal(got, want) {
		t.Errorf("oldest = %v, want %v", got, want)
	}
	if got, want := names(newest), []string{"new", "mid", "old", "none"}; !slices.Equal(got, want) {
		t.Errorf("newest = %v, want %v", got, want)
	}
}
