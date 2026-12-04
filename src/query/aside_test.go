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
