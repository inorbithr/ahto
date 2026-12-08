package query

import (
	"strings"
	"testing"
)

const vexHead = "records:\n  - advisory: GHSA-aaaa-bbbb-cccc\n"

func TestParseVEXRefusesInvalid(t *testing.T) {
	ok := "    status: not_affected\n    justification: vulnerable_code_not_present\n    evidence: why\n    author: me\n    date: 2026-12-03\n"
	if v, err := ParseVEX("v.yaml", []byte(vexHead+ok)); err != nil || len(v.Records) != 1 || v.Records[0].Line != 2 || v.Records[0].Date != "2026-12-03" {
		t.Fatalf("valid = %+v, %v", v, err)
	}
	for name, c := range map[string]struct{ body, want string }{
		"no evidence":                   {vexHead + "    status: accepted\n    justification: j\n    author: me\n    date: 2026-12-03\n", "v.yaml:2: evidence is required"},
		"no justification":              {vexHead + "    status: accepted\n    evidence: e\n    author: me\n    date: 2026-12-03\n", "v.yaml:2: justification is required"},
		"not a VEX code":                {vexHead + "    status: not_affected\n    justification: because\n    evidence: e\n    author: me\n    date: 2026-12-03\n", "is not a VEX code"},
		"bad status":                    {vexHead + "    status: fixed\n    justification: j\n    evidence: e\n    author: me\n    date: 2026-12-03\n", "must be not_affected or accepted"},
		"bad date":                      {vexHead + "    status: accepted\n    justification: j\n    evidence: e\n    author: me\n    date: yesterday\n", "must be YYYY-MM-DD"},
		"typo in a key":                 {vexHead + "    status: accepted\n    justfication: j\n    evidence: e\n    author: me\n    date: 2026-12-03\n", "v.yaml:4: unknown field \"justfication\""},
		"a later record is checked too": {vexHead + ok + "  - advisory: CVE-2026-1\n    status: accepted\n", "v.yaml:8: justification is required"},
		"too many records":              {"records:\n" + strings.Repeat("  - advisory: A\n", MaxVEXRecords+1), "records is over the limit"},
		"too big":                       {"records: []\n# " + strings.Repeat("x", MaxVEXBytes), "is over the 1048576 byte limit"},
		"not yaml":                      {"records: [", "v.yaml"},
	} {
		if v, err := ParseVEX("v.yaml", []byte(c.body)); err == nil || v != nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, %v; want %q", name, v, err, c.want)
		}
	}
}

func vexFinding(id, pkg string, fixed string, aliases ...string) Finding {
	return Finding{Kind: KindDependency, Advisory: Advisory{ID: id, Aliases: aliases, Severity: "medium"}, Package: pkg, Fixed: fixed}
}

func TestGradeWithVEX(t *testing.T) {
	rec := func(adv, pkg, status string) VEXRecord {
		j := "vulnerable_code_not_present"
		if status == VEXAccepted {
			j = "no fix upstream"
		}
		return VEXRecord{Advisory: adv, Package: pkg, Status: status, Justification: j, Evidence: "e", Author: "a", Date: "2026-12-03", Line: 3}
	}
	manifests := []ManifestStatus{{Path: "go.mod"}}
	grade := func(fs []Finding, rs ...VEXRecord) (string, string, []string) {
		w := (&VEXFile{Source: "v.yaml", Records: rs}).Apply(fs)
		g, r := (&Analysis{Manifests: manifests, Findings: fs}).Grade()
		return g, r, w
	}
	// Without a record the medium advisory holds the grade at C.
	if g, _, _ := grade([]Finding{vexFinding("GO-1", "p", "", "GHSA-x", "CVE-1")}); g != "C" {
		t.Fatalf("no record: %s", g)
	}
	// With one, named by an alias, it is A, and the finding is still there with its record.
	fs := []Finding{vexFinding("GO-1", "p", "", "GHSA-x", "CVE-1")}
	g, reason, w := grade(fs, rec("ghsa-X", "", VEXNotAffected))
	if g != "A" || len(w) != 0 || fs[0].VEX == nil || fs[0].VEX.Evidence != "e" || fs[0].VEX.Source != "v.yaml:3" ||
		!strings.Contains(reason, "1 not affected (with evidence), listed, not counted") {
		t.Fatalf("alias: %s %q %v %+v", g, reason, w, fs[0].VEX)
	}
	// An id is matched whole: a prefix of another id, or a CVE prefix, is another advisory.
	for _, id := range []string{"GHSA-x", "CVE-9", "GO-"} {
		fs = []Finding{vexFinding("GHSA-xyz", "p", "")}
		fs[0].CVE = "CVE-90"
		if g, _, w := grade(fs, rec(id, "", VEXNotAffected)); g != "C" || fs[0].VEX != nil || len(w) != 1 {
			t.Errorf("%s matched GHSA-xyz / CVE-90: %s %+v", id, g, fs[0].VEX)
		}
	}
	// The CVE field and the ids a finding was folded with match too.
	f := vexFinding("GO-1", "p", "")
	f.CVE, f.Also = "CVE-9", []string{"GO-7"}
	for _, id := range []string{"CVE-9", "GO-7"} {
		fs = []Finding{f}
		if g, _, _ := grade(fs, rec(id, "", VEXNotAffected)); g != "A" {
			t.Errorf("%s did not match", id)
		}
	}
	// A package scope: another package's record does not apply, and warns.
	fs = []Finding{vexFinding("GO-1", "p", "")}
	if g, _, w := grade(fs, rec("GO-1", "other", VEXNotAffected)); g != "C" || len(w) != 1 || !strings.Contains(w[0], "v.yaml:3: GO-1 matches no finding") {
		t.Fatalf("scope: %s %v", g, w)
	}
	// Only the matching finding leaves the roll-up.
	fs = []Finding{vexFinding("GO-1", "p", ""), {Kind: KindDependency, Advisory: Advisory{ID: "GO-2", Severity: "high"}, Package: "q"}}
	if g, _, _ := grade(fs, rec("GO-1", "", VEXNotAffected)); g != "D" {
		t.Fatalf("the other finding stays graded: %s", g)
	}
	// An accepted record stops hiding the finding once a fix is known; not_affected does not.
	fs = []Finding{vexFinding("GO-1", "p", "1.2.0")}
	if g, reason, _ := grade(fs, rec("GO-1", "", VEXAccepted)); g != "C" || !strings.Contains(reason, "accepted but a fix is known, counted again") || !fs[0].VEX.Lapsed {
		t.Fatalf("lapsed: %s %q", g, reason)
	}
	fs = []Finding{vexFinding("GO-1", "p", "1.2.0")}
	if g, _, _ := grade(fs, rec("GO-1", "", VEXNotAffected)); g != "A" || !fs[0].Fixable() {
		t.Fatalf("not affected with a fix known: %s", g)
	}
	// A refused file says so in the reason and grades nothing away.
	a := &Analysis{Manifests: manifests, Findings: []Finding{vexFinding("GO-1", "p", "")}, VEX: VEXReport{Source: "v.yaml", Error: "v.yaml:2: evidence is required"}}
	if g, reason := a.Grade(); g != "C" || !strings.Contains(reason, "v.yaml refused, none of its records apply: v.yaml:2: evidence is required") {
		t.Fatalf("refused: %s %q", g, reason)
	}
}
