package query

import (
	"slices"
	"strconv"
	"testing"
)

// riskFixture is n findings with stored (lowercase) severities, spread over every name.
func riskFixture(n int) []Finding {
	sev := []string{"critical", "high", "medium", "low", "none", "unknown"}
	out := make([]Finding, n)
	for i := range out {
		score := float64(i%100) / 10
		out[i] = Finding{Kind: KindDependency, Package: "p" + strconv.Itoa(i%997), Version: "1.0.0", Ecosystem: "go"}
		out[i].ID = "GHSA-" + strconv.Itoa(i)
		out[i].Severity = sev[i%len(sev)]
		out[i].Score = &score
	}
	return out
}

// BenchmarkKeepSeverity times Keep over 50k findings with a severity floor of high.
func BenchmarkKeepSeverity(b *testing.B) {
	fs := riskFixture(50000)
	ff := FindingFilter{SeverityMin: "high"}
	b.ResetTimer()
	for b.Loop() {
		n := 0
		for i := range fs {
			if ff.Keep(&fs[i]) {
				n++
			}
		}
		if n == 0 {
			b.Fatal("nothing kept")
		}
	}
}

// BenchmarkCompareRisk times the risk sort over 50k findings.
func BenchmarkCompareRisk(b *testing.B) {
	fs := riskFixture(50000)
	buf := make([]Finding, len(fs))
	b.ResetTimer()
	for b.Loop() {
		copy(buf, fs)
		slices.SortStableFunc(buf, CompareRisk)
	}
}
