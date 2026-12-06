package source

import (
	"database/sql"
	"slices"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"

	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/advisory/severity"
	"github.com/inorbithr/ahto/src/query"
)

// There is one list of severities (src/advisory/severity) and one rank. Every copy the
// packages keep, the query list and rank, the facet keys, the enum mapping and the SQL
// CASE rank of the fix-commit queries, must agree with it; a drift fails here.
func TestOneSeverityListAndRank(t *testing.T) {
	list := severity.List()
	want := []string{"critical", "high", "medium", "low", "none", "unknown"}
	if !slices.Equal(list, want) || !slices.Equal(advisory.Severities(), list) || !slices.Equal(query.Severities, list) {
		t.Fatalf("lists differ: severity %v advisory %v query %v", list, advisory.Severities(), query.Severities)
	}
	facets := severityFacets(nil)
	for i, s := range list {
		wantRank := len(list) - 1 - i
		if severity.Rank(s) != wantRank || advisory.SeverityRank(s) != wantRank {
			t.Errorf("rank of %s: severity %d advisory %d, want %d", s, severity.Rank(s), advisory.SeverityRank(s), wantRank)
		}
		if query.SeverityRank(s) != i {
			t.Errorf("query rank of %s is %d, want %d", s, query.SeverityRank(s), i)
		}
		if facets[i].GetValue() != s {
			t.Errorf("facet %d is %q, want %q", i, facets[i].GetValue(), s)
		}
		if severityName(severityEnum(s)) != s {
			t.Errorf("enum round trip of %s gives %s", s, severityName(severityEnum(s)))
		}
	}
	if severity.Rank("CRITICAL") != 5 || severity.Rank("moderate") != 0 || query.SeverityRank("bogus") != len(list)-1 {
		t.Errorf("odd names: %d %d %d", severity.Rank("CRITICAL"), severity.Rank("moderate"), query.SeverityRank("bogus"))
	}

	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, s := range append(list, "moderate", "") {
		var got int
		if err := db.QueryRowContext(t.Context(), `SELECT `+severity.RankSQL("s")+` FROM (SELECT ? AS s)`, s).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != severity.Rank(s) {
			t.Errorf("SQL rank of %q is %d, Go rank %d", s, got, severity.Rank(s))
		}
	}
}
