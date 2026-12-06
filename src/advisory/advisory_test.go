package advisory

import (
	"slices"
	"strings"
	"testing"
)

func TestCVSS3(t *testing.T) {
	for vector, want := range map[string]float64{
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:H": 7.5,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H": 9.8,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:H/A:H": 10.0,
		"CVSS:3.1/AV:L/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:H": 7.8,
		"CVSS:3.0/AV:N/AC:L/PR:N/UI:R/S:C/C:L/I:L/A:N": 6.1,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:N": 0,
	} {
		got, ok := cvss3(vector)
		if !ok || got != want {
			t.Errorf("cvss3(%s) = %v, %v; want %v", vector, got, ok, want)
		}
	}
	for _, bad := range []string{"", "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:N/SI:N/SA:N", "CVSS:3.1/AV:X/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", "AV:N/AC:L/Au:N/C:P/I:P/A:P"} {
		if _, ok := cvss3(bad); ok {
			t.Errorf("cvss3(%q) scored a vector it should refuse", bad)
		}
	}
	if rating(9.8) != "critical" || rating(7) != "high" || rating(4) != "medium" || rating(0.1) != "low" || rating(0) != "none" {
		t.Error("rating boundaries are wrong")
	}
}

func TestCommitRef(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/golang/go/commit/0123456789abcdef0123456789abcdef01234567":         "0123456789abcdef0123456789abcdef01234567",
		"https://git.kernel.org/stable/c/abcdef1234567":                                        "abcdef1234567",
		"https://git.kernel.org/cgit/linux/kernel/git/torvalds/linux.git/commit/?id=deadbeef1": "deadbeef1",
		"https://gitlab.com/x/y/-/commit/1234567abc?view=parallel":                             "1234567abc",
		"https://github.com/rust-lang/rust/pull/1234":                                          "",
	} {
		m := commitRef.FindStringSubmatch(url)
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("commit in %s = %q, want %q", url, got, want)
		}
	}
}

// TestSeverityOrder pins the one list and its ranks: the order, the rank of each name
// counting up from unknown, the graded rank that the SQL computes, and that the SQL CASE
// names each graded severity with that rank.
func TestSeverityOrder(t *testing.T) {
	want := []string{"critical", "high", "medium", "low", "none", "unknown"}
	got := Severities()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Severities %v, want %v", got, want)
	}
	got[0] = "changed"
	if Severities()[0] != "critical" {
		t.Error("Severities hands out its own list")
	}
	for i, s := range want {
		if r := SeverityRank(s); r != len(want)-1-i {
			t.Errorf("SeverityRank(%q) = %d, want %d", s, r, len(want)-1-i)
		}
	}
	for _, s := range want {
		for _, name := range []string{s, strings.ToUpper(s), strings.ToUpper(s[:1]) + s[1:]} {
			if r := SeverityRank(name); r != len(want)-1-slices.Index(severityOrder, s) {
				t.Errorf("SeverityRank(%q) = %d disagrees with severityOrder", name, r)
			}
		}
	}
	if SeverityRank("HIGH") != 4 || SeverityRank("bogus") != 0 || SeverityRank("") != 0 {
		t.Error("SeverityRank ignores case and ranks an unknown name 0")
	}
	graded := map[string]int{"critical": 4, "high": 3, "medium": 2, "low": 1, "none": 0, "unknown": 0, "bogus": 0, "any": 0}
	for s, r := range graded {
		if GradedRank(s) != r {
			t.Errorf("GradedRank(%q) = %d, want %d", s, GradedRank(s), r)
		}
	}
	const sql = "CASE a.severity WHEN 'critical' THEN 4 WHEN 'high' THEN 3 WHEN 'medium' THEN 2 WHEN 'low' THEN 1 ELSE 0 END"
	if got := RankSQL("a.severity"); got != sql {
		t.Errorf("RankSQL = %s, want %s", got, sql)
	}
}
