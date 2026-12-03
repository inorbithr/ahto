package source

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
)

// TestSecurityVEX grades a repository with a medium advisory that has no fix at three
// commits: with no record (C), with a valid record that names the advisory by an alias (A,
// the finding still listed, with its evidence), with an invalid record (refused whole, C,
// the fault named by line), and with an accepted record once the advisory has a fix.
func TestSecurityVEX(t *testing.T) {
	const vexFile = ".ahto/security.vex.yaml"
	w0 := gittest.Init(t)
	gomod := "module x\n\ngo 1.25\n\nrequire example.com/fetch v1.4.0\n"
	c1 := gittest.Commit(t, w0, "go.mod", gomod, "deps")
	c2 := gittest.Commit(t, w0, vexFile, `records:
  - advisory: GHSA-aaaa-bbbb-cccc
    package: example.com/fetch
    status: not_affected
    justification: vulnerable_code_not_present
    evidence: the fetcher is only built in a tool that is not shipped
    author: maintainers
    date: 2026-12-03
  - advisory: GHSA-zzzz-zzzz-zzzz
    status: accepted
    justification: no fix upstream
    evidence: a dependency we do not use
    author: maintainers
    date: 2026-12-03
`, "vex")
	c3 := gittest.Commit(t, w0, vexFile, `records:
  - advisory: GHSA-aaaa-bbbb-cccc
    status: not_affected
    justification: vulnerable_code_not_present
    author: maintainers
    date: 2026-12-03
`, "invalid vex")
	c4 := gittest.Commit(t, w0, ".ahto/security.vex.yml", "records: []\n", "second vex file")
	gittest.Git(t, w0, "tag", "v1")
	osvFeed(t, "osv:Go", map[string]string{"a.json": `{"id":"GO-2026-0001","aliases":["GHSA-aaaa-bbbb-cccc","CVE-2026-0001"],
"summary":"flaw","modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z",
"severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:H/PR:N/UI:N/S:U/C:L/I:L/A:N"}],
"affected":[{"package":{"ecosystem":"Go","name":"example.com/fetch"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}]}]}`})

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w0, false)
	f := serveWith(t, w0, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		local, err := src.Security().Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, nil
	})
	if code, body := f.sendAs(t, "POST", "/v1/security/sync", "application/json", []byte(`{}`)); code != 200 {
		t.Fatalf("sync: %d %s", code, body)
	}
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	posture := func(commit string) *securityv1.GetPostureResponse {
		var p securityv1.GetPostureResponse
		f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}, "commit": {commit}}, &p)
		return &p
	}

	if p := posture(c1); p.GetGrade() != securityv1.Grade_GRADE_C || p.GetVex() != nil {
		t.Fatalf("no record: %v", p)
	}

	p := posture(c2)
	if p.GetGrade() != securityv1.Grade_GRADE_A || p.GetFindings() != 1 || p.GetVex().GetNotAffected() != 1 ||
		p.GetVex().GetSource() != vexFile || !strings.Contains(p.GetGradeReason(), "1 not affected (with evidence)") ||
		len(p.GetVex().GetWarnings()) != 1 || !strings.Contains(p.GetVex().GetWarnings()[0], vexFile+":9: GHSA-zzzz-zzzz-zzzz") {
		t.Fatalf("valid record, matched by an alias: %v", p)
	}
	var fl securityv1.ListFindingsResponse
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "commit": {c2}}, &fl)
	if v := fl.GetFindings()[0].GetVex(); fl.GetTotal() != 1 || v.GetStatus() != "not_affected" ||
		v.GetJustification() != "vulnerable_code_not_present" || v.GetEvidence() == "" || v.GetSource() != vexFile+":2" || v.GetLapsed() {
		t.Fatalf("the finding is still listed, with its record: %v", &fl)
	}

	p = posture(c3)
	if p.GetGrade() != securityv1.Grade_GRADE_C || p.GetVex().GetError() == "" ||
		!strings.Contains(p.GetVex().GetError(), vexFile+":2: evidence is required") || p.GetVex().GetNotAffected() != 0 {
		t.Fatalf("invalid record: %v", p)
	}
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "commit": {c3}}, &fl)
	if fl.GetTotal() != 1 || fl.GetFindings()[0].GetVex() != nil {
		t.Fatalf("an invalid file marks nothing: %v", &fl)
	}

	p = posture(c4)
	if p.GetGrade() != securityv1.Grade_GRADE_C || !strings.Contains(p.GetVex().GetError(), ".ahto/security.vex.yaml and .ahto/security.vex.yml both exist") {
		t.Fatalf("both a .yaml and a .yml file: %v", p)
	}
}
