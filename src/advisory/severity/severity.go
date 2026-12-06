// Package severity holds the one list of advisory severities and the one rank of them.
// It is a leaf package so that query, source and advisory can all use it: advisory's own
// tests open a query engine, so query cannot import advisory itself. advisory re-exports
// both (advisory.Severities, advisory.SeverityRank).
package severity

import (
	"strconv"
	"strings"
)

// names lists the severities from the highest down; unknown ranks below none.
var names = [...]string{"critical", "high", "medium", "low", "none", "unknown"}

// List is the severities from the highest down. Each call returns a fresh slice.
func List() []string { return append([]string(nil), names[:]...) }

// Rank is a severity's place for "at least" filters: critical is 5, unknown 0, and 0 for
// anything else. The case of s does not matter.
func Rank(s string) int {
	s = strings.ToLower(s)
	for i, n := range names {
		if n == s {
			return len(names) - 1 - i
		}
	}
	return 0
}

// RankSQL is a SQL CASE expression that gives column col the same value Rank gives its
// text, so a SQL filter on rank and a Go filter on Rank cannot disagree.
func RankSQL(col string) string {
	var b strings.Builder
	b.WriteString("CASE " + col)
	for i, n := range names {
		if n != "unknown" {
			b.WriteString(" WHEN '" + n + "' THEN " + strconv.Itoa(len(names)-1-i))
		}
	}
	b.WriteString(" ELSE 0 END")
	return b.String()
}
