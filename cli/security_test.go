package cli

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/secscan/secscantest"
)

// TestSecurityCommand syncs an OSV and a KEV feed into an empty lake, then searches it and shows one
// advisory, as text and as JSON.
func TestSecurityCommand(t *testing.T) {
	kev := `{"catalogVersion":"2026.11.24","vulnerabilities":[{"cveID":"CVE-2026-0002","vendorProject":"Example",
"product":"Router","vulnerabilityName":"Router command injection","dateAdded":"2026-11-20","shortDescription":"Command injection in the web UI",
"requiredAction":"Patch","dueDate":"2026-12-11","knownRansomwareCampaignUse":"Known"}]}`
	var zb bytes.Buffer
	z := zip.NewWriter(&zb)
	w, _ := z.Create("CVE-2026-0002.json")
	_, _ = w.Write([]byte(`{"id":"CVE-2026-0002","summary":"Router command injection","modified":"2026-11-21T10:00:00Z",
"affected":[{"package":{"ecosystem":"Linux","name":"Kernel"},"ranges":[{"type":"GIT","repo":"https://example.com/linux","events":[{"introduced":"0"}]}]}]}`))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	var gb bytes.Buffer
	z = zip.NewWriter(&gb)
	w, _ = z.Create("GO-2026-0001.json")
	_, _ = w.Write([]byte(`{"id":"GO-2026-0001","aliases":["CVE-2026-0002"],"summary":"Path traversal in fetcher","modified":"2026-11-01T10:00:00Z",
"affected":[{"package":{"ecosystem":"Go","name":"example.com/fetch"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.4.2"}]}]}]}`))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	bodies := map[string][]byte{"/linux.zip": zb.Bytes(), "/go.zip": gb.Bytes(), "/kev.json": []byte(kev)}
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(bodies[r.URL.Path]) }))
	t.Cleanup(feeds.Close)
	saved := advisory.Feeds
	advisory.Feeds = []advisory.Feed{
		{Name: "osv:Linux", URL: feeds.URL + "/linux.zip", Kind: advisory.OSV, Default: true},
		{Name: "osv:Go", URL: feeds.URL + "/go.zip", Kind: advisory.OSV, Default: true},
		{Name: "kev", URL: feeds.URL + "/kev.json", Kind: advisory.KEV, Default: true},
	}
	t.Cleanup(func() { advisory.Feeds = saved })

	ahto := ahtoOn(t, filepath.Join(t.TempDir(), "lake"))
	if out := ahto("security", "sync"); !strings.Contains(out, "manifest") {
		t.Fatalf("sync: %s", out)
	}
	if out := ahto("security", "sources"); !strings.Contains(out, "kev") || !strings.Contains(out, "ok") {
		t.Fatalf("sources: %s", out)
	}
	out := ahto("security", "search", "--kev", "-o", "json", "injection")
	var page struct {
		Total      int64
		Advisories []struct {
			ID  string
			KEV bool
		}
	}
	if err := json.Unmarshal([]byte(out), &page); err != nil || page.Total != 1 || page.Advisories[0].ID != "CVE-2026-0002" || !page.Advisories[0].KEV {
		t.Fatalf("search (%v): %s", err, out)
	}
	if out := ahto("security", "show", "CVE-2026-0002"); !strings.Contains(out, "due 2026-12-11") {
		t.Fatalf("show: %s", out)
	}

	// A crawled repository whose go.mod pins the affected version.
	work := gittest.Init(t)
	gittest.Commit(t, work, "go.mod", "module x\n\ngo 1.25\n\nrequire (\n\texample.com/fetch v1.4.0\n\texample.com/safe v0.2.0 // indirect\n)\n", "deps")
	ahto("crawl", work)
	if out := ahto("security", "posture"); !strings.Contains(out, "Needs attention: Findings: 1 finding, 1 exploited; 1 of 1 finding counted is known exploited") {
		t.Fatalf("posture: %s", out)
	}
	var posture struct {
		Grade      string
		BySeverity map[string]int `json:"by_severity"`
		Packages   int
		Direct     int
	}
	out = ahto("security", "posture", "-o", "json")
	if err := json.Unmarshal([]byte(out), &posture); err != nil || posture.Grade != "F" || len(posture.BySeverity) != 6 ||
		posture.Packages != 2 || posture.Direct != 1 {
		t.Fatalf("posture json (%v): %s", err, out)
	}
	if out := ahto("security", "deps", "--vulnerable"); !strings.Contains(out, "example.com/fetch") || strings.Contains(out, "example.com/safe") {
		t.Fatalf("deps: %s", out)
	}
	if out := ahto("security", "findings", "--fixable", "fetch"); !strings.Contains(out, "GO-2026-0001") || !strings.Contains(out, "1.4.2") {
		t.Fatalf("findings: %s", out)
	}
	if out := ahto("security", "findings", "--kev", "nothing-like-this"); strings.Contains(out, "GO-2026-0001") {
		t.Fatalf("findings with words that match nothing: %s", out)
	}
	// Code findings: a planted fake secret and a dangerous call, listed, streamed and
	// counted, and no output holds the secret.
	fake := secscantest.Fake()
	gittest.Commit(t, work, "config/settings.go", "package config\n\nconst token = \""+fake["github-pat"]+"\"\n", "settings")
	gittest.Commit(t, work, "cmd/run.go", "package main\n\nimport \"os/exec\"\n\nfunc run(name string) { _ = exec.Command(name).Run() }\n", "run")
	ahto("crawl", work)
	read := func(args ...string) string {
		t.Helper()
		out := ahto(args...)
		if id := secscantest.Leaks(out); id != "" {
			t.Fatalf("%v prints the %s secret: %s", args, id, out)
		}
		return out
	}
	if out := read("security", "findings", "--kind", "secret"); !strings.Contains(out, "github-pat") || !strings.Contains(out, "config/settings.go:3") ||
		!strings.Contains(out, "CWE-798") || strings.Contains(out, "GO-2026-0001") {
		t.Fatalf("secret findings: %s", out)
	}
	if out := read("security", "findings", "--stream"); !strings.Contains(out, "GO-2026-0001") || !strings.Contains(out, "go-exec-variable") ||
		!strings.Contains(out, "cmd/run.go:5") || !strings.Contains(out, "3 findings; code: ") {
		t.Fatalf("streamed findings: %s", out)
	}
	if out := read("security", "findings", "--stream", "-o", "jsonl", "--kind", "dangerous_call"); strings.Count(out, "\n") != 1 ||
		!strings.Contains(out, `"rule_id":"go-exec-variable"`) {
		t.Fatalf("streamed jsonl: %s", out)
	}
	var withCode struct {
		Grade string
		Code  struct{ Files, Skipped int }
	}
	out = read("security", "posture", "-o", "json")
	if err := json.Unmarshal([]byte(out), &withCode); err != nil || withCode.Grade != "F" || withCode.Code.Files != 3 {
		t.Fatalf("posture with code (%v): %s", err, out)
	}
	if _, err := runCLI(t, "", "--lake", filepath.Join(t.TempDir(), "x"), "security", "findings", "--severity", "bad"); err == nil {
		t.Fatal("a bad severity was taken")
	}
	if _, err := runCLI(t, "", "--lake", filepath.Join(t.TempDir(), "x"), "security", "sync", "nope"); err == nil {
		t.Fatal("an unknown feed synced")
	}
}

// TestSecurityPostureNeverSynced: with no advisory feed in the lake the posture is unknown and
// names `ahto security sync`, not grade A (#777, #756).
func TestSecurityPostureNeverSynced(t *testing.T) {
	ahto := ahtoOn(t, filepath.Join(t.TempDir(), "lake"))
	work := gittest.Init(t)
	gittest.Commit(t, work, "go.mod", "module x\n\ngo 1.25\n", "deps")
	ahto("crawl", work)
	var posture struct {
		Grade  string
		Reason string `json:"grade_reason"`
	}
	out := ahto("security", "posture", "-o", "json")
	if err := json.Unmarshal([]byte(out), &posture); err != nil || posture.Grade != "unknown" || !strings.Contains(posture.Reason, "ahto security sync") {
		t.Fatalf("posture json (%v): %s", err, out)
	}
	if out := ahto("security", "posture"); strings.Contains(out, "Looks safe") || !strings.Contains(out, "ahto security sync") {
		t.Fatalf("posture: %s", out)
	}
}

// TestSecurityPostureAsideSplit (#1425): the posture's set-aside split is query.AsideByReason, the
// helper the gateway uses; on the same commits as src/source's TestAsideReason it prints the
// same split (suppressed_in_code 2, reviewed 1), in json and in the table.
func TestSecurityPostureAsideSplit(t *testing.T) {
	ahto := ahtoOn(t, filepath.Join(t.TempDir(), "lake"))
	work := gittest.Init(t)
	gittest.Commit(t, work, "a/lint.go", "package a\n\nfunc f(n string) {\n\texec.Command(n) //nolint:gosec // a fixed tool\n}\n", "nolint")
	gittest.Commit(t, work, "a/tls.go", "package a\n\nvar c = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // a lab broker\n", "tls")
	gittest.Commit(t, work, "a/bare.go", "package a\n\nfunc f(n string) {\n\texec.Command(n) //nolint:gosec\n}\n", "bare")
	gittest.Commit(t, work, "web/m.tsx", "return <div\n  {/* ahto-scan: reviewed own renderer (study 62) */}\n  dangerouslySetInnerHTML={{ __html: h }}\n/>\n", "reviewed")
	ahto("crawl", work)
	var p struct {
		Aside    int            `json:"aside"`
		AsideBy  map[string]int `json:"aside_by_reason"`
		Findings int            `json:"findings"`
	}
	out := ahto("security", "posture", "-o", "json")
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatalf("posture json (%v): %s", err, out)
	}
	if p.Aside != 3 || p.AsideBy["suppressed_in_code"] != 2 || p.AsideBy["reviewed"] != 1 || len(p.AsideBy) != 2 || p.Findings != 1 {
		t.Fatalf("posture aside %d by %v, findings %d", p.Aside, p.AsideBy, p.Findings)
	}
	if out := ahto("security", "posture"); !strings.Contains(out, "3 not counted (reviewed 1, suppressed_in_code 2;") {
		t.Fatalf("posture table: %s", out)
	}
}

// TestSecurityPostureStaleFeed: a feed that synced but is older than lake.security.feed_max_age
// makes a would-be grade A unknown, as the gateway does (#939); fresh it stays A.
func TestSecurityPostureStaleFeed(t *testing.T) {
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"catalogVersion":"1","vulnerabilities":[{"cveID":"CVE-2026-0009","vendorProject":"X","product":"Y","dateAdded":"2026-11-20"}]}`))
	}))
	t.Cleanup(feeds.Close)
	saved := advisory.Feeds
	advisory.Feeds = []advisory.Feed{{Name: "kev", URL: feeds.URL + "/kev.json", Kind: advisory.KEV, Default: true}}
	t.Cleanup(func() { advisory.Feeds = saved })

	ahto := ahtoOn(t, filepath.Join(t.TempDir(), "lake"))
	work := gittest.Init(t)
	gittest.Commit(t, work, "go.mod", "module x\n\ngo 1.25\n", "deps")
	ahto("crawl", work)
	ahto("security", "sync")
	grade := func() (string, string) {
		var p struct {
			Grade  string
			Reason string `json:"grade_reason"`
		}
		out := ahto("security", "posture", "-o", "json")
		if err := json.Unmarshal([]byte(out), &p); err != nil {
			t.Fatalf("posture json (%v): %s", err, out)
		}
		return p.Grade, p.Reason
	}
	if g, r := grade(); g != "A" {
		t.Fatalf("fresh feed: grade %s: %s", g, r)
	}
	t.Setenv("AHTO_LAKE_SECURITY_FEED_MAX_AGE", "1ns")
	if g, r := grade(); g != "unknown" || !strings.Contains(r, "feed_max_age") || !strings.Contains(r, "ahto security sync") {
		t.Fatalf("stale feed: grade %s: %s", g, r)
	}
	t.Setenv("AHTO_LAKE_SECURITY_FEED_MAX_AGE", "0")
	if g, r := grade(); g != "A" {
		t.Fatalf("check off: grade %s: %s", g, r)
	}
}

// TestSecurityPostureStatus: the CLI prints the status of query.PostureOf, the rule GetPosture
// answers with. A repository with one author has bus factor 1: Ownership is "watch", so the
// status is "needs attention" and names Ownership, though no finding exists (#1417).
func TestSecurityPostureStatus(t *testing.T) {
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"catalogVersion":"1","vulnerabilities":[{"cveID":"CVE-2026-0009","vendorProject":"X","product":"Y","dateAdded":"2026-11-20"}]}`))
	}))
	t.Cleanup(feeds.Close)
	saved := advisory.Feeds
	advisory.Feeds = []advisory.Feed{{Name: "kev", URL: feeds.URL + "/kev.json", Kind: advisory.KEV, Default: true}}
	t.Cleanup(func() { advisory.Feeds = saved })

	ahto := ahtoOn(t, filepath.Join(t.TempDir(), "lake"))
	work := gittest.Init(t)
	// Committed now (the fixture's fixed 2026 dates would make it "slowing" as the months pass).
	if err := os.WriteFile(filepath.Join(work, "go.mod"), []byte("module x\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, work, "add", "go.mod")
	gittest.Git(t, work, "commit", "-m", "deps", "--date", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)) // before the minute the upkeep is measured at
	ahto("crawl", work)
	ahto("security", "sync")
	var p struct {
		Grade       string
		Status      string
		StatusCheck string `json:"status_check"`
		Checks      []struct{ Key, Level string }
	}
	if err := json.Unmarshal([]byte(ahto("security", "posture", "-o", "json")), &p); err != nil {
		t.Fatal(err)
	}
	levels := map[string]string{}
	for _, c := range p.Checks {
		levels[c.Key] = c.Level
	}
	if p.Grade != "A" || p.Status != "needs_attention" || p.StatusCheck != "ownership" || len(p.Checks) != 5 || levels["ownership"] != "watch" || levels["vulns"] != "good" {
		t.Fatalf("posture json: %+v", p)
	}
	out := ahto("security", "posture")
	if strings.Contains(out, "Looks safe") || !strings.Contains(out, "Needs attention: Ownership") {
		t.Fatalf("posture: %s", out)
	}
}

// A high call set aside with a reason is in the default list; its row says the kind and reason.
func TestFindingRowShowsHighAside(t *testing.T) {
	f := query.Finding{Kind: query.KindDangerous, Severity: "high", RuleID: "go-tls-insecure-skip-verify", Path: "a/tls.go", Line: 3, Title: "TLS checks off",
		Aside: query.AsideSuppressedInCode, AsideReason: "a lab broker"}
	if !(query.FindingFilter{}).Keep(&f) {
		t.Fatal("a high call set aside is not in the default list")
	}
	row := findingRow(&f)
	if got := row[len(row)-1]; !strings.Contains(got, "suppressed_in_code: a lab broker") {
		t.Errorf("summary = %q", got)
	}
}

// A high flaw the project's own list accepts is listed, and its row says so.
func TestFindingRowShowsAccepted(t *testing.T) {
	f := query.Finding{Kind: query.KindDependency, Severity: "high", ID: "RUSTSEC-2026-0008", Package: "zed",
		Aside: query.AsideAcceptedByProject, AsideReason: "deny.toml:3"}
	if !(query.FindingFilter{}).Keep(&f) {
		t.Fatal("an accepted high finding is not in the default list")
	}
	row := findingRow(&f)
	if got := row[len(row)-1]; !strings.Contains(got, "accepted_by_project: deny.toml:3, not counted") {
		t.Errorf("summary = %q", got)
	}
}

// A package whose findings are all set aside says so where its number stands.
func TestPackageFindings(t *testing.T) {
	for want, p := range map[string]query.Package{
		"":                         {},
		"2":                        {Findings: 2},
		"3 (unsound, not counted)": {Findings: 3, Aside: "unsound"},
	} {
		if got := packageFindings(&p); got != want {
			t.Errorf("%+v = %q, want %q", p, got, want)
		}
	}
}

// A package the lockfile marks as development-only: posture, deps and findings name its
// findings apart from the counted ones.
func TestSecurityDevelopmentText(t *testing.T) {
	var zb bytes.Buffer
	z := zip.NewWriter(&zb)
	for id, pkg := range map[string]string{"GHSA-devo-devo-devo": "tool", "GHSA-ship-ship-ship": "lib"} {
		w, _ := z.Create(id + ".json")
		_, _ = w.Write([]byte(`{"id":"` + id + `","summary":"flaw","database_specific":{"severity":"HIGH"},"modified":"2026-11-01T10:00:00Z",
"affected":[{"package":{"ecosystem":"npm","name":"` + pkg + `"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"9.0.0"}]}]}]}`))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(zb.Bytes()) }))
	t.Cleanup(feeds.Close)
	saved := advisory.Feeds
	advisory.Feeds = []advisory.Feed{{Name: "osv:npm", URL: feeds.URL + "/npm.zip", Kind: advisory.OSV, Default: true}}
	t.Cleanup(func() { advisory.Feeds = saved })

	ahto := ahtoOn(t, filepath.Join(t.TempDir(), "lake"))
	ahto("security", "sync")
	work := gittest.Init(t)
	gittest.Commit(t, work, "package-lock.json", `{"lockfileVersion":3,"packages":{
"node_modules/tool":{"version":"1.0.0","dev":true},"node_modules/lib":{"version":"1.0.0"}}}`, "deps")
	ahto("crawl", work)
	for _, c := range []struct {
		args, want []string
	}{
		{[]string{"posture"}, []string{"1 (critical 0, high 1,", "development tools", "1 more, counted apart (critical 0, high 1,", "1 more in development tools (1 high)"}},
		{[]string{"posture", "-o", "json"}, []string{`"findings": 1,`, `"development": 1,`, `"development_by_severity": {`}},
		{[]string{"deps"}, []string{"(development tools)"}},
		{[]string{"findings"}, []string{"[development tools] "}},
	} {
		out := ahto(append([]string{"security"}, c.args...)...)
		for _, want := range c.want {
			if !strings.Contains(out, want) {
				t.Errorf("%v lacks %q:\n%s", c.args, want, out)
			}
		}
	}
}
