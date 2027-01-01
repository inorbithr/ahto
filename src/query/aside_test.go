package query

import (
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/filerole"
)

// The false positives are real ones: golang/go lists the advisories of a code generator's
// module (src/.../_asm/go.mod), and both it and captain-claw list keys in test vectors.
func TestSetAside(t *testing.T) {
	for _, c := range []struct {
		paths []string
		want  string
	}{
		{[]string{"src/crypto/internal/fips140/sha3/_asm/go.mod"}, "tooling"},
		{[]string{"src/simd/archsimd/_gen/go.mod", "src/crypto/sha3/_asm/go.mod"}, "tooling"},
		{[]string{"tests/fixtures/package-lock.json"}, "tests"},
		{[]string{"go.mod", "src/crypto/sha3/_asm/go.mod"}, ""}, // one manifest is the product's
		{[]string{"uv.lock"}, ""},
		{nil, ""}, // a commit finding has no manifest
	} {
		if got := setAside(c.paths); got != c.want {
			t.Errorf("setAside(%v) = %q; want %q", c.paths, got, c.want)
		}
	}
}

func TestAsideIsNotAnIssue(t *testing.T) {
	product := Finding{Kind: KindDependency, Advisory: Advisory{ID: "GO-1", Severity: "high"}, Package: "p", Paths: []string{"go.mod"}}
	gen := Finding{Kind: KindDependency, Advisory: Advisory{ID: "GO-2", Severity: "critical"}, Package: "x/mod", Paths: []string{"src/_gen/go.mod"}, Aside: "tooling"}
	key := Finding{Kind: KindSecret, Severity: "low", Path: "src/crypto/hpke/testdata/hpke-pq.json", RuleID: "generic-secret", Aside: "tests"}

	// By default the findings set aside are not kept; with Aside they are the only ones.
	var def, aside []string
	for _, f := range []Finding{product, gen, key} {
		if (FindingFilter{}).Keep(&f) {
			def = append(def, f.Key())
		}
		if (FindingFilter{Aside: true}).Keep(&f) {
			aside = append(aside, f.Key())
		}
	}
	if len(def) != 1 || def[0] != product.Key() || len(aside) != 2 {
		t.Fatalf("default %v, aside %v", def, aside)
	}
	if gen.Graded() || key.Graded() || !product.Graded() {
		t.Fatalf("graded: %v %v %v", gen.Graded(), key.Graded(), product.Graded())
	}
	// A critical advisory in a generator module does not hold the grade down.
	g, _ := (&Analysis{Manifests: []ManifestStatus{{Path: "go.mod"}}, Findings: []Finding{gen, key}}).Grade()
	if g != "A" {
		t.Fatalf("grade with only findings set aside: %s", g)
	}
	if g, _ := (&Analysis{Manifests: []ManifestStatus{{Path: "go.mod"}}, Findings: []Finding{gen, product}}).Grade(); g != "D" {
		t.Fatalf("grade with a product finding: %s", g)
	}
}

// A call set aside with a reason, of high severity, is in the default list with its kind and
// reason (ADR 0072), and so is a flaw of that severity the project's own list accepts; a medium
// one, a path-based aside and the aside list itself are as before. What is shown is not graded,
// and the reason says how many of each severity were accepted.
func TestHighAsideShownByDefault(t *testing.T) {
	high := Finding{Kind: KindDangerous, Severity: "high", Path: "a/tls.go", Line: 3, RuleID: "go-tls-insecure-skip-verify", Aside: AsideSuppressedInCode, AsideReason: "a lab broker"}
	crit := Finding{Kind: KindDangerous, Severity: "critical", Path: "a/x.go", Line: 1, RuleID: "r", Aside: AsideReviewed, AsideReason: "triaged"}
	medium := Finding{Kind: KindDangerous, Severity: "medium", Path: "a/e.go", Line: 2, RuleID: "go-exec-variable", Aside: AsideSuppressedInCode, AsideReason: "fixed tool"}
	tests := Finding{Kind: KindSecret, Severity: "high", Path: "t/k.json", RuleID: "github-pat", Aside: "tests"}
	ownHigh := Finding{Kind: KindDependency, Severity: "high", ID: "A", Aside: AsideAcceptedByProject}
	ownCrit := Finding{Kind: KindDependency, Severity: "critical", ID: "B", Aside: AsideAcceptedByProject}
	ownMedium := Finding{Kind: KindDependency, Severity: "medium", ID: "C", Aside: AsideAcceptedByProject}
	ownNone := Finding{Kind: KindDependency, ID: "D", Aside: AsideAcceptedByProject}
	ownOdd := Finding{Kind: KindDependency, Severity: "severe", ID: "E", Aside: AsideAcceptedByProject} // no word of ours: counted all the same
	for _, c := range []struct {
		f           Finding
		def, listed bool
	}{{high, true, true}, {crit, true, true}, {medium, false, true}, {tests, false, true},
		{ownHigh, true, true}, {ownCrit, true, true}, {ownMedium, false, true}} {
		if got := (FindingFilter{}).Keep(&c.f); got != c.def {
			t.Errorf("%s in the default list = %v, want %v", c.f.Key(), got, c.def)
		}
		if got := (FindingFilter{Aside: true}).Keep(&c.f); got != c.listed {
			t.Errorf("%s in the aside list = %v, want %v", c.f.Key(), got, c.listed)
		}
	}
	if high.Graded() || crit.Graded() {
		t.Fatal("a call set aside is graded")
	}
	if g, _ := (&Analysis{Manifests: []ManifestStatus{{Path: "go.mod"}}, Findings: []Finding{high, crit}}).Grade(); g != "A" {
		t.Fatalf("grade with only high calls set aside: %s", g)
	}
	for want, fs := range map[string][]Finding{
		"2 accepted by the project's own list (1 medium, 1 not rated), listed, not counted":        {ownNone, ownMedium},
		"3 accepted by the project's own list (1 critical, 1 high, 1 medium), listed, not counted": {ownMedium, ownCrit, ownHigh},
		"2 accepted by the project's own list (2 not rated), listed, not counted":                  {ownNone, ownOdd},
	} {
		a := &Analysis{Manifests: []ManifestStatus{{Path: "Cargo.lock"}}, Findings: fs}
		g, why := a.Grade() // nothing else is left to count
		if g != "A" || !strings.Contains(why, want) {
			t.Errorf("grade %s, reason %q, want %q", g, why, want)
		}
		if c := findingsCheck(a, g, why, PostureFacts{}); !strings.Contains(c.Why, want) {
			t.Errorf("posture check %q lacks %q", c.Why, want)
		}
	}
}

// TestAsideByReasonSumsToTheTotal (#1425): for every value Finding.aside takes, and for none,
// the per-reason counts sum to the number of findings set aside, and each reason counts its own.
func TestAsideByReasonSumsToTheTotal(t *testing.T) {
	reasons := []string{filerole.AsideTests, filerole.AsideExamples, filerole.AsideTooling, filerole.AsideVendored,
		AsideSuppressedInCode, AsideReviewed}
	mixed := []Finding{{}}
	want := map[string]int{}
	for i, r := range reasons {
		for j := 0; j <= i; j++ {
			mixed = append(mixed, Finding{Aside: r}, Finding{})
			want[r]++
		}
	}
	cases := []struct {
		name  string
		fs    []Finding
		want  map[string]int
		total int
	}{{"none", []Finding{{}, {}}, map[string]int{}, 0}, {"empty", nil, map[string]int{}, 0}, {"every reason", mixed, want, 21}}
	for _, r := range reasons {
		cases = append(cases, struct {
			name  string
			fs    []Finding
			want  map[string]int
			total int
		}{r, []Finding{{Aside: r}, {Aside: r}, {}}, map[string]int{r: 2}, 2})
	}
	for _, c := range cases {
		got := AsideByReason(c.fs)
		sum, total := 0, 0
		for r, n := range got {
			if n != c.want[r] {
				t.Errorf("%s: %s = %d, want %d", c.name, r, n, c.want[r])
			}
			sum += n
		}
		for _, f := range c.fs {
			if f.Aside != "" {
				total++
			}
		}
		if len(got) != len(c.want) || sum != total || total != c.total {
			t.Errorf("%s: by reason %v sums to %d, aside total %d (want %d)", c.name, got, sum, total, c.total)
		}
	}
}

// TestAsideReasonFilter (#1425): with Aside set, AsideReason keeps only the findings set aside for that
// reason, so each count of GetPosture.aside_by_reason opens exactly its own list; empty keeps every reason.
func TestAsideReasonFilter(t *testing.T) {
	fs := []Finding{{}, {Aside: filerole.AsideTests}, {Aside: filerole.AsideTests}, {Aside: AsideReviewed}, {Aside: AsideSuppressedInCode}}
	for reason, want := range map[string]int{"": 4, filerole.AsideTests: 2, AsideReviewed: 1, AsideSuppressedInCode: 1, filerole.AsideExamples: 0} {
		ff := FindingFilter{Aside: true, AsideReason: reason}
		n := 0
		for i := range fs {
			if ff.Keep(&fs[i]) {
				n++
			}
		}
		if n != want {
			t.Errorf("reason %q lists %d, want %d", reason, n, want)
		}
	}
}

// TestGradedKindsOneRule (#1470): the graded kinds are every kind but the dangerous calls,
// and Graded, ShownAside and Grade read that one list. Of the graded kinds only what the
// project's own list accepts is shown by default while set aside (TestHighAsideShownByDefault),
// and ListFindings counts it nowhere.
func TestGradedKindsOneRule(t *testing.T) {
	for _, k := range Kinds {
		if IsGradedKind(k) != (k != KindDangerous) || slices.Contains(GradedKinds, k) != IsGradedKind(k) {
			t.Errorf("kind %s: graded %v", k, IsGradedKind(k))
		}
		for _, aside := range []string{AsideSuppressedInCode, AsideReviewed, "tests", "tooling"} {
			f := Finding{Kind: k, Severity: "critical", Aside: aside}
			if f.Graded() {
				t.Errorf("%s set aside as %s is graded", k, aside)
			}
			if shown := (FindingFilter{}).Keep(&f); shown != (k == KindDangerous && (aside == AsideSuppressedInCode || aside == AsideReviewed)) {
				t.Errorf("%s set aside as %s in the default list = %v", k, aside, shown)
			}
		}
		if f := (Finding{Kind: k, Severity: "high"}); f.Graded() != IsGradedKind(k) {
			t.Errorf("kind %s: Graded %v, IsGradedKind %v", k, f.Graded(), IsGradedKind(k))
		}
	}
}
