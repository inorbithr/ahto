package advisory

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// cvss3 is the base score of a CVSS v3.0 or v3.1 vector, such as
// CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H (9.8), from the v3.1 specification
// (first.org/cvss/v3.1/specification-document, section 7). ok is false for anything else,
// including a v4 vector, whose scoring ahto does not compute yet.
func cvss3(vector string) (score float64, ok bool) {
	parts := strings.Split(vector, "/")
	if len(parts) < 9 || (parts[0] != "CVSS:3.1" && parts[0] != "CVSS:3.0") {
		return 0, false
	}
	m := map[string]string{}
	for _, p := range parts[1:] {
		k, v, found := strings.Cut(p, ":")
		if !found {
			return 0, false
		}
		m[k] = v
	}
	changed := m["S"] == "C"
	if !changed && m["S"] != "U" {
		return 0, false
	}
	av, ok1 := map[string]float64{"N": 0.85, "A": 0.62, "L": 0.55, "P": 0.2}[m["AV"]]
	ac, ok2 := map[string]float64{"L": 0.77, "H": 0.44}[m["AC"]]
	pr, ok3 := map[string]float64{"N": 0.85, "L": 0.62, "H": 0.27}[m["PR"]]
	if changed {
		pr, ok3 = map[string]float64{"N": 0.85, "L": 0.68, "H": 0.5}[m["PR"]]
	}
	ui, ok4 := map[string]float64{"N": 0.85, "R": 0.62}[m["UI"]]
	cia := map[string]float64{"H": 0.56, "L": 0.22, "N": 0}
	c, ok5 := cia[m["C"]]
	i, ok6 := cia[m["I"]]
	a, ok7 := cia[m["A"]]
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 {
		return 0, false
	}
	iss := 1 - (1-c)*(1-i)*(1-a)
	impact := 6.42 * iss
	if changed {
		impact = 7.52*(iss-0.029) - 3.25*math.Pow(iss-0.02, 15)
	}
	if impact <= 0 {
		return 0, true
	}
	exploit := 8.22 * av * ac * pr * ui
	if changed {
		return roundup(min(1.08*(impact+exploit), 10)), true
	}
	return roundup(min(impact+exploit, 10)), true
}

// roundup is the specification's Roundup: the smallest number with one decimal that is
// equal to or higher than x, free of floating point error (Appendix A).
func roundup(x float64) float64 {
	n := int64(math.Round(x * 100000))
	if n%10000 == 0 {
		return float64(n) / 100000
	}
	return float64(n/10000+1) / 10
}

// rating is the CVSS qualitative rating of a score.
func rating(score float64) string {
	switch {
	case score >= 9:
		return "critical"
	case score >= 7:
		return "high"
	case score >= 4:
		return "medium"
	case score > 0:
		return "low"
	}
	return "none"
}

// severityOrder is the one list of severities, from the highest down. Every other
// package takes the names, their order and their rank from here.
var severityOrder = []string{"critical", "high", "medium", "low", "none", "unknown"}

// rankOf is the rank of an exactly spelled (lowercase) severity name, from the bottom:
// unknown 0 up to critical 5; ok is false for any other string. It is a switch so the
// stored case costs no allocation and no map lookup; TestSeverityOrder pins it to
// severityOrder.
func rankOf(s string) (rank int, ok bool) {
	switch s {
	case "critical":
		return 5, true
	case "high":
		return 4, true
	case "medium":
		return 3, true
	case "low":
		return 2, true
	case "none":
		return 1, true
	case "unknown":
		return 0, true
	}
	return 0, false
}

// SeverityRank is a severity's place for "at least" filters, 0 for unknown or anything
// else. Stored severities are already lowercase, so only a miss pays for ToLower.
func SeverityRank(s string) int {
	if r, ok := rankOf(s); ok {
		return r
	}
	r, _ := rankOf(strings.ToLower(s))
	return r
}

// Severities lists the severities from the highest down: critical, high, medium, low,
// none, unknown. Each call returns its own copy.
func Severities() []string { return slices.Clone(severityOrder) }

// GradedRank is the rank of a severity that grades a flaw: low 1 up to critical 4, and 0
// for none, unknown or anything else. It is what the SQL of RankSQL computes.
func GradedRank(s string) int { return max(SeverityRank(s)-noneRank, 0) }

// noneRank is the rank of "none", the line under which a severity does not grade a flaw.
var noneRank, _ = rankOf("none")

// RankSQL is a SQL CASE that ranks the severity column col as GradedRank does, so a
// filter or an order in SQL and one in Go agree.
func RankSQL(col string) string {
	var b strings.Builder
	b.WriteString("CASE " + col)
	for _, s := range severityOrder {
		if r := GradedRank(s); r > 0 {
			fmt.Fprintf(&b, " WHEN '%s' THEN %d", s, r)
		}
	}
	b.WriteString(" ELSE 0 END")
	return b.String()
}
