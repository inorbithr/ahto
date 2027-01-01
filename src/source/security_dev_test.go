package source

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	"github.com/inorbithr/ahto/src/advisory"
)

// Findings in packages the project's lockfile marks as development-only are counted apart and
// listed, marked; a package also used as shipped, a known exploited one and a malicious one
// count in full (RFC 0009).
func TestDevelopmentFindings(t *testing.T) {
	rec := func(id, pkg, severity, alias string) string {
		if alias != "" {
			alias = `"aliases":["` + alias + `"],`
		}
		return `{"id":"` + id + `",` + alias + `"summary":"flaw ` + id + `","database_specific":{"severity":"` + severity + `"},
"modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z",
"affected":[{"package":{"ecosystem":"npm","name":"` + pkg + `"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0.0.0-0"},{"fixed":"9.0.0"}]}]}]}`
	}
	feed := map[string]string{
		"1.json": rec("GHSA-dev1-dev1-dev1", "devcrit", "CRITICAL", ""),
		"2.json": rec("GHSA-dev2-dev2-dev2", "devhigh", "HIGH", ""),
		"3.json": rec("GHSA-both-both-both", "both", "HIGH", ""),
		"4.json": rec("GHSA-cros-cros-cros", "crossed", "MODERATE", ""),
		"5.json": rec("GHSA-devk-devk-devk", "devkev", "LOW", "CVE-2026-0007"),
		"6.json": rec("MAL-2026-0001", "devmal", "LOW", ""),
		"7.json": rec("GHSA-ship-ship-ship", "shipped", "LOW", ""),
	}
	kev := `{"catalogVersion":"2026.11.24","vulnerabilities":[{"cveID":"CVE-2026-0007","vendorProject":"x",
"product":"x","vulnerabilityName":"x","dateAdded":"2026-11-20","shortDescription":"x",
"requiredAction":"x","dueDate":"2026-12-11","knownRansomwareCampaignUse":"Unknown"}]}`
	serveFeeds(t, fakeFeed{"osv:npm", advisory.OSV, osvZip(t, feed)}, fakeFeed{"kev", advisory.KEV, []byte(kev)})
	f, repo := postureGradedFixture(t, map[string]string{
		"package-lock.json": `{"lockfileVersion":3,"packages":{
"node_modules/devcrit":{"version":"1.0.0","dev":true},
"node_modules/devhigh":{"version":"1.0.0","dev":true},
"node_modules/both":{"version":"1.0.0","dev":true},
"node_modules/shipped/node_modules/both":{"version":"1.0.0"},
"node_modules/crossed":{"version":"1.0.0","dev":true},
"node_modules/devkev":{"version":"1.0.0","dev":true},
"node_modules/devmal":{"version":"1.0.0","dev":true},
"node_modules/shipped":{"version":"1.0.0"}}}`,
		"web/package-lock.json": `{"lockfileVersion":3,"packages":{"node_modules/crossed":{"version":"1.0.0"}}}`,
	})
	if code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`)); code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, body)
	}
	facets := func(fs []*securityv1.Facet) string {
		var out []string
		for _, x := range fs {
			if x.GetCount() != 0 {
				out = append(out, x.GetValue()+"="+strconv.FormatInt(x.GetCount(), 10))
			}
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	sum := func(fs []*securityv1.Facet) (n int64) {
		for _, x := range fs {
			n += x.GetCount()
		}
		return n
	}
	const shippedBy, devBy = "high=1 low=3 medium=1", "critical=1 high=1"

	var p securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}}, &p)
	if p.GetFindings() != 5 || p.GetDevelopment() != 2 || facets(p.GetBySeverity()) != shippedBy ||
		facets(p.GetDevelopmentBySeverity()) != devBy || p.GetGradedFindings() != 5 || facets(p.GetGradedBySeverity()) != shippedBy {
		t.Errorf("posture: findings %d %s, development %d %s, graded %d", p.GetFindings(), facets(p.GetBySeverity()),
			p.GetDevelopment(), facets(p.GetDevelopmentBySeverity()), p.GetGradedFindings())
	}
	if want := "; 2 more in development tools (1 critical, 1 high), listed, counted apart"; !strings.Contains(p.GetGradeReason(), want) {
		t.Errorf("reason %q lacks %q", p.GetGradeReason(), want)
	}

	var fl securityv1.ListFindingsResponse
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}}, &fl)
	var marked []string
	for _, x := range fl.GetFindings() {
		if x.GetDevelopment() {
			marked = append(marked, x.GetPackage())
		}
	}
	slices.Sort(marked)
	if len(fl.GetFindings()) != 7 || !slices.Equal(marked, []string{"devcrit", "devhigh"}) {
		t.Errorf("list: %d rows, marked %v", len(fl.GetFindings()), marked)
	}
	if fl.GetTotal() != 5 || fl.GetDevelopment() != 2 || facets(fl.GetDevelopmentBySeverity()) != devBy ||
		!slices.EqualFunc(fl.GetSeverities(), p.GetGradedBySeverity(), func(x, y *securityv1.Facet) bool { return proto.Equal(x, y) }) ||
		fl.GetKev() != 1 || fl.GetFixable() != p.GetGradedFixable() ||
		sum(fl.GetEcosystems()) != 5 || sum(fl.GetKinds()) != 5 || sum(fl.GetFolders()) != 5 {
		t.Errorf("list: total %d, development %d %s, severities %s, kev %d, fixable %d, facets %v %v %v", fl.GetTotal(),
			fl.GetDevelopment(), facets(fl.GetDevelopmentBySeverity()), facets(fl.GetSeverities()), fl.GetKev(), fl.GetFixable(),
			fl.GetEcosystems(), fl.GetKinds(), fl.GetFolders())
	}

	var deps securityv1.ListDependenciesResponse
	f.rest(t, "/v1/security/dependencies", url.Values{"repo": {repo}}, &deps)
	var boxes []string
	var counted int64
	for _, d := range deps.GetDependencies() {
		counted += d.GetFindings() - d.GetDevelopmentFindings()
		if d.GetDevelopment() || d.GetDevelopmentFindings() > 0 {
			boxes = append(boxes, d.GetName()+":"+strconv.FormatBool(d.GetDevelopment())+":"+strconv.FormatInt(d.GetDevelopmentFindings(), 10))
		}
	}
	slices.Sort(boxes)
	if deps.GetDevelopment() != 2 || counted != 5 || !slices.Equal(boxes, []string{"devcrit:true:1", "devhigh:true:1", "devkev:true:0", "devmal:true:0"}) {
		t.Errorf("dependencies: development %d, counted %d, boxes %v", deps.GetDevelopment(), counted, boxes)
	}

	streamed := 0
	_, body := f.get(t, "/v1/security/findings/stream?repo="+url.QueryEscape(repo))
	sse(t, body, func(data []byte) {
		m := &securityv1.StreamFindingsResponse{}
		if err := protojson.Unmarshal(data, m); err != nil {
			t.Fatal(err)
		}
		if m.GetFinding().GetDevelopment() {
			streamed++
		}
	})
	if streamed != 2 {
		t.Errorf("the stream marks %d findings, want 2", streamed)
	}
}
