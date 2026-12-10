package query

import "testing"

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
// reason (ADR 0072); a medium one, a path-based aside and the aside list itself are as before.
// The shown call is not graded.
func TestHighAsideShownByDefault(t *testing.T) {
	high := Finding{Kind: KindDangerous, Severity: "high", Path: "a/tls.go", Line: 3, RuleID: "go-tls-insecure-skip-verify", Aside: AsideSuppressedInCode, AsideReason: "a lab broker"}
	crit := Finding{Kind: KindDangerous, Severity: "critical", Path: "a/x.go", Line: 1, RuleID: "r", Aside: AsideReviewed, AsideReason: "triaged"}
	medium := Finding{Kind: KindDangerous, Severity: "medium", Path: "a/e.go", Line: 2, RuleID: "go-exec-variable", Aside: AsideSuppressedInCode, AsideReason: "fixed tool"}
	tests := Finding{Kind: KindSecret, Severity: "high", Path: "t/k.json", RuleID: "github-pat", Aside: "tests"}
	for _, c := range []struct {
		f           Finding
		def, listed bool
	}{{high, true, true}, {crit, true, true}, {medium, false, true}, {tests, false, true}} {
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
}
