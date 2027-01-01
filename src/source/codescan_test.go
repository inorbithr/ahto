package source

import (
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/protobuf/encoding/protojson"

	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/secscan/secscantest"
)

// TestCodeFindings plants fake secrets, dangerous calls and sensitive files in a
// repository and reads them back through the REST routes and the SSE stream: each kind
// with its rule, place and severity, the vendored copy skipped, the test file low, the
// grade from the secret and not from the call, and no answer holding a secret.
func TestCodeFindings(t *testing.T) {
	fake := secscantest.Fake()
	w := gittest.Init(t)
	gittest.Commit(t, w, "config/settings.go", "package config\n\n"+
		"const token = \""+fake["github-pat"]+"\"\n"+
		"var dbPassword = \""+fake["generic-secret"]+"\"\n", "settings")
	gittest.Commit(t, w, "cmd/run.go", "package main\n\nimport \"os/exec\"\n\n"+
		"func run(name string) { _ = exec.Command(name, \"-v\").Run() }\n", "run")
	gittest.Commit(t, w, ".env", "DB_HOST=localhost\nDB_PASSWORD="+fake["generic-secret"]+"\n", "env")
	gittest.Commit(t, w, "certs/server.pem", fake["private-key"]+"\n", "cert")
	gittest.Commit(t, w, "auth/auth_test.go", "package auth\n\nconst key = \""+fake["aws-access-key"]+"\"\nconst secret = \""+fake["aws-secret-access-key"]+"\"\n", "test key")
	// Counted, not listed: an unsafe block (one documented), and a dangerous call in a test.
	gittest.Commit(t, w, "src/lib.rs", "fn f(p: *const u8) -> u8 {\n    // SAFETY: p is valid.\n    let a = unsafe { *p };\n    unsafe { *p }\n}\n", "unsafe")
	gittest.Commit(t, w, "cmd/run_test.go", "package main\n\nimport \"os/exec\"\n\nfunc probe(name string) { _ = exec.Command(name).Run() }\n", "test call")
	gittest.Commit(t, w, "vendor/example.com/lib/lib.go", "package lib\n\nconst k = \""+fake["google-api-key"]+"\"\n", "vendored")
	gittest.Git(t, w, "tag", "v1") // the crawl takes every tag
	osvFeed(t, "osv:GIT", map[string]string{"a.json": `{"id":"GIT-2026-0100","modified":"2026-11-01T10:00:00Z",
"affected":[{"ranges":[{"type":"GIT","repo":"https://github.com/example/other","events":[{"introduced":"0"}]}]}]}`})

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	f := serveWith(t, w, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		local, err := src.Security().Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, nil
	})
	if code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`)); code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, body)
	}
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()

	// Every body read is checked for the secrets.
	read := func(route string, q url.Values) []byte {
		t.Helper()
		resp, body := f.get(t, route+"?"+q.Encode())
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s?%s: %d %s", route, q.Encode(), resp.StatusCode, body)
		}
		if id := secscantest.Leaks(string(body)); id != "" {
			t.Fatalf("GET %s holds the %s secret: %s", route, id, body)
		}
		return body
	}

	var fl securityv1.ListFindingsResponse
	if err := protojson.Unmarshal(read("/v1/security/findings", url.Values{"repo": {repo}}), &fl); err != nil {
		t.Fatal(err)
	}
	byID := map[string]*securityv1.Finding{}
	for _, x := range fl.GetFindings() {
		byID[x.GetId()] = x
	}
	want := map[string]securityv1.Severity{
		"secret:github-pat:config/settings.go:3":       securityv1.Severity_SEVERITY_CRITICAL,
		"secret:generic-secret:config/settings.go:4":   securityv1.Severity_SEVERITY_MEDIUM,
		"secret:generic-secret:.env:2":                 securityv1.Severity_SEVERITY_MEDIUM,
		"secret:private-key:certs/server.pem:1":        securityv1.Severity_SEVERITY_CRITICAL,
		"dangerous_call:go-exec-variable:cmd/run.go:5": securityv1.Severity_SEVERITY_MEDIUM,
		"sensitive_file:env-file:.env":                 securityv1.Severity_SEVERITY_HIGH,
		"sensitive_file:pem-file:certs/server.pem":     securityv1.Severity_SEVERITY_MEDIUM,
	}
	for id, sev := range want {
		x := byID[id]
		if x == nil {
			t.Errorf("no finding %s among %v", id, slices.Sorted(maps.Keys(byID)))
			continue
		}
		if x.GetSeverity() != sev || x.GetRuleId() == "" || x.GetCwe() == "" || x.GetTitle() == "" || x.GetDirect() ||
			x.GetAdvisory() != nil || (x.GetKind() == "secret") != strings.HasPrefix(x.GetFingerprint(), "sha256:") {
			t.Errorf("%s = %v, want severity %v", id, x, sev)
		}
	}
	if len(byID) != len(want) || fl.GetTotal() != int64(len(want)) {
		t.Errorf("findings = %d (total %d), want %d", len(byID), fl.GetTotal(), len(want))
	}
	if k := fl.GetKinds(); len(k) != 5 || k[2].GetValue() != "secret" || k[2].GetCount() != 4 ||
		k[3].GetValue() != "dangerous_call" || k[3].GetCount() != 1 || k[4].GetValue() != "sensitive_file" || k[4].GetCount() != 2 {
		t.Errorf("kinds = %v", k)
	}
	folders := func() (s []string) {
		for _, x := range fl.GetFolders() {
			s = append(s, x.GetValue()+"="+strconv.FormatInt(x.GetCount(), 10))
		}
		return s
	}
	if got := strings.Join(folders(), ","); got != ".=2,certs=2,config=2,cmd=1" {
		t.Errorf("folders = %s", got)
	}
	// A secret in a test file is set aside: not listed, not counted, shown with aside=true.
	if fl.GetAside() != 1 {
		t.Errorf("aside = %d, want 1", fl.GetAside())
	}
	var as securityv1.ListFindingsResponse
	if err := protojson.Unmarshal(read("/v1/security/findings", url.Values{"repo": {repo}, "aside": {"true"}}), &as); err != nil {
		t.Fatal(err)
	}
	if as.GetTotal() != 1 || as.GetFindings()[0].GetId() != "secret:aws-access-key:auth/auth_test.go:3" ||
		as.GetFindings()[0].GetAside() != "tests" || as.GetAside() != 1 {
		t.Errorf("aside list = %v", &as)
	}

	// direct_only leaves out only the dependencies that are not direct.
	if err := protojson.Unmarshal(read("/v1/security/findings", url.Values{"repo": {repo}, "direct_only": {"true"}}), &fl); err != nil {
		t.Fatal(err)
	}
	if fl.GetTotal() != int64(len(want)) {
		t.Errorf("direct_only total = %d, want %d", fl.GetTotal(), len(want))
	}

	// A kind filter, and a word in the path.
	if err := protojson.Unmarshal(read("/v1/security/findings", url.Values{"repo": {repo}, "kinds": {"sensitive_file"}}), &fl); err != nil {
		t.Fatal(err)
	}
	if fl.GetTotal() != 2 || fl.GetKinds()[2].GetCount() != 4 || strings.Join(folders(), ",") != ".=1,certs=1" {
		t.Errorf("sensitive files = %v", &fl)
	}
	if err := protojson.Unmarshal(read("/v1/security/findings", url.Values{"repo": {repo}, "query": {"settings.go"}, "severity_min": {"SEVERITY_HIGH"}}), &fl); err != nil {
		t.Fatal(err)
	}
	if fl.GetTotal() != 1 || fl.GetFindings()[0].GetRuleId() != "github-pat" {
		t.Errorf("high in settings = %v", &fl)
	}

	// The posture grades the secrets (critical: E), not the call, and says what was read.
	var p securityv1.GetPostureResponse
	if err := protojson.Unmarshal(read("/v1/security/posture", url.Values{"repo": {repo}}), &p); err != nil {
		t.Fatal(err)
	}
	if p.GetGrade() != securityv1.Grade_GRADE_E || p.GetFindings() != int64(len(want)) || p.GetAdvisories() != 0 ||
		len(p.GetByKind()) != 5 || p.GetCode().GetFiles() < 6 || p.GetCode().GetSkipped() < 1 || p.GetCode().GetTruncated() {
		t.Errorf("posture = %v", &p)
	}
	if p.GetAside() != 1 {
		t.Errorf("posture aside = %d, want 1", p.GetAside())
	}
	counted := map[string]string{}
	for _, c := range p.GetCode().GetCounted() {
		counted[c.GetRuleId()] = fmt.Sprintf("%d/%d/%d", c.GetCount(), c.GetDocumented(), c.GetInTests())
	}
	if want := map[string]string{"rust-unsafe-block": "2/1/0", "go-exec-variable": "1/0/1"}; !maps.Equal(counted, want) {
		t.Errorf("counted = %v, want %v", counted, want)
	}

	// The stream sends the same findings, then the last message.
	var got []string
	var msgs []*securityv1.StreamFindingsResponse
	end := sse(t, read("/v1/security/findings/stream", url.Values{"repo": {repo}}), func(data []byte) {
		m := &securityv1.StreamFindingsResponse{}
		if err := protojson.Unmarshal(data, m); err != nil {
			t.Fatal(err)
		}
		msgs = append(msgs, m)
		if m.GetFinding() != nil {
			got = append(got, m.GetFinding().GetId())
		}
	})
	last := msgs[len(msgs)-1]
	if end != "end" || last.GetPhase() != "done" || last.GetSent() != int64(len(want)) || last.GetCommit() == "" ||
		last.GetCode().GetFiles() != p.GetCode().GetFiles() || len(got) != len(want) {
		t.Errorf("stream: end %q, last %v, findings %v", end, last, got)
	}
	for _, id := range got {
		if byID[id] == nil {
			t.Errorf("streamed %s, not listed", id)
		}
	}
	// A stream of advisory kinds only scans nothing.
	msgs = nil
	sse(t, read("/v1/security/findings/stream", url.Values{"repo": {repo}, "kinds": {"vulnerable_commit"}}), func(data []byte) {
		m := &securityv1.StreamFindingsResponse{}
		if err := protojson.Unmarshal(data, m); err != nil {
			t.Fatal(err)
		}
		msgs = append(msgs, m)
	})
	if len(msgs) != 1 || msgs[0].GetPhase() != "done" || msgs[0].GetCode() != nil {
		t.Errorf("advisory kinds stream = %v", msgs)
	}
	if resp, body := f.get(t, "/v1/security/findings/stream?repo="+url.QueryEscape(repo)+"&kinds=nope"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("an unknown kind: %d %s", resp.StatusCode, body)
	}
}

// TestKeyFixtures: a key file that only a test in its folder reads is set aside (golang/go's
// crypto/x509/platform_root_key.pem); the same key read by production code, or only
// resembling a test's file name, stays graded.
func TestKeyFixtures(t *testing.T) {
	fake := secscantest.Fake()
	key := fake["private-key"] + "\n"
	w := gittest.Init(t)
	gittest.Commit(t, w, "x509/key.pem", key, "fixture")
	gittest.Commit(t, w, "x509/x_test.go", "package x509\n\nfunc TestKey() { _ = read(\"key.pem\") }\n", "its test")
	gittest.Commit(t, w, "app/key.pem", key, "shipped key")
	gittest.Commit(t, w, "app/main.go", "package main\n\nfunc main() { _ = read(\"key.pem\") }\n", "reader")
	gittest.Commit(t, w, "app/other_test.go", "package main\n\nfunc TestOther() {}\n", "unrelated test")
	gittest.Commit(t, w, "both/key.pem", key, "key named by code and a test")
	gittest.Commit(t, w, "both/main.go", "package main\n\nfunc main() { _ = read(\"key.pem\") }\n", "shipped reader")
	gittest.Commit(t, w, "both/key_test.go", "package main\n\nfunc TestKey() { _ = read(\"key.pem\") }\n", "test reader")
	gittest.Commit(t, w, "lib/key.pem", key, "lookalike")
	gittest.Commit(t, w, "lib/lib_test.go", "package lib\n\nfunc TestLib() { _ = read(\"my-key.pem\") }\n", "longer name")
	gittest.Commit(t, w, "web/fixtures/cert.crt", key, "under fixtures")
	gittest.Commit(t, w, "tools/testing/selftests/sgx/sign_key.pem", key, "kernel selftest key")
	gittest.Commit(t, w, "certs/signing_key.pem", key, "product signing key, no tests")
	// A public certificate is never a finding, in a product folder or a test one.
	cert := "-----BEGIN CERTIFICATE-----\nMIIDdzCCAl+gAwIBAgIEAgAAuTANBgkqhkiG9w0BAQUFADBaMQswCQYDVQQGEwJJ\n-----END CERTIFICATE-----\n"
	gittest.Commit(t, w, "certs/ca.pem", cert, "public certificate")
	gittest.Commit(t, w, "tools/testing/selftests/sgx/ca.pem", cert, "public certificate in selftests")
	gittest.Git(t, w, "tag", "v1")
	// The sync must not reach the real feeds (a 222 MB npm zip among them): a hang, #824.
	osvFeed(t, "osv:GIT", map[string]string{"a.json": `{"id":"GIT-2026-0101","modified":"2026-11-01T10:00:00Z",
"affected":[{"ranges":[{"type":"GIT","repo":"https://github.com/example/other","events":[{"introduced":"0"}]}]}]}`})

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	f := serveWith(t, w, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		local, err := src.Security().Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, nil
	})
	if code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`)); code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, body)
	}
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	ids := func(aside bool) string {
		var fl securityv1.ListFindingsResponse
		q := url.Values{"repo": {repo}}
		if aside {
			q.Set("aside", "true")
		}
		resp, body := f.get(t, "/v1/security/findings?"+q.Encode())
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%d %s", resp.StatusCode, body)
		}
		if err := protojson.Unmarshal(body, &fl); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, x := range fl.GetFindings() {
			got = append(got, x.GetPath()+"="+x.GetAside())
		}
		slices.Sort(got)
		return strings.Join(slices.Compact(got), ",")
	}
	if got, want := ids(false), "app/key.pem=,both/key.pem=,certs/signing_key.pem=,lib/key.pem="; got != want {
		t.Errorf("graded = %s, want %s", got, want)
	}
	if got, want := ids(true), "tools/testing/selftests/sgx/sign_key.pem=tests,web/fixtures/cert.crt=tests,x509/key.pem=tests"; got != want {
		t.Errorf("aside = %s, want %s", got, want)
	}
}

// TestAsideReason reads back, through REST, a call set aside by a reasoned nolint
// ("suppressed_in_code") and one by an "ahto-scan: reviewed" note ("reviewed"): each answers
// with its reason in aside_reason, both only with aside set, and a bare nolint stays graded.
func TestAsideReason(t *testing.T) {
	w := gittest.Init(t)
	gittest.Commit(t, w, "a/lint.go", "package a\n\nfunc f(n string) {\n\texec.Command(n) //nolint:gosec // a fixed tool\n}\n", "nolint")
	gittest.Commit(t, w, "a/tls.go", "package a\n\nvar c = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // a lab broker\n", "tls")
	gittest.Commit(t, w, "a/bare.go", "package a\n\nfunc f(n string) {\n\texec.Command(n) //nolint:gosec\n}\n", "bare")
	gittest.Commit(t, w, "web/m.tsx", "return <div\n  {/* ahto-scan: reviewed own renderer (study 62) */}\n  dangerouslySetInnerHTML={{ __html: h }}\n/>\n", "reviewed")
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	osvFeed(t, "osv:GIT", map[string]string{"a.json": `{"id":"GIT-2026-0101","modified":"2026-11-01T10:00:00Z",
"affected":[{"ranges":[{"type":"GIT","repo":"https://github.com/example/other","events":[{"introduced":"0"}]}]}]}`})
	f := serveWith(t, w, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		local, err := src.Security().Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, nil
	})
	if code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`)); code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, body)
	}
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	list := func(aside bool) string {
		var fl securityv1.ListFindingsResponse
		q := url.Values{"repo": {repo}}
		if aside {
			q.Set("aside", "true")
		}
		resp, body := f.get(t, "/v1/security/findings?"+q.Encode())
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%d %s", resp.StatusCode, body)
		}
		if err := protojson.Unmarshal(body, &fl); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, x := range fl.GetFindings() {
			got = append(got, x.GetPath()+"="+x.GetAside()+":"+x.GetAsideReason())
		}
		slices.Sort(got)
		return strings.Join(got, ",")
	}
	if got, want := list(true), "a/lint.go=suppressed_in_code:a fixed tool,a/tls.go=suppressed_in_code:a lab broker,web/m.tsx=reviewed:own renderer (study 62)"; got != want {
		t.Errorf("aside = %s, want %s", got, want)
	}
	// The default list adds the high one with its kind and reason (ADR 0072), not the medium ones.
	if got, want := list(false), "a/bare.go=:,a/tls.go=suppressed_in_code:a lab broker"; got != want {
		t.Errorf("default = %s, want %s", got, want)
	}
	// Counts and grade stay as without the comment: the shown call is not graded.
	var p securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}}, &p)
	if p.GetAside() != 3 {
		t.Errorf("posture aside = %d, want 3", p.GetAside())
	}
	assertAsideAgrees(t, f, repo, map[string]int64{"suppressed_in_code": 2, "reviewed": 1})
	if p.GetFindings() != 1 {
		t.Errorf("posture counts the shown call: findings %d, want 1 (the bare nolint)", p.GetFindings())
	}
	if p.GetGrade() == securityv1.Grade_GRADE_D { // a high finding would grade D
		t.Errorf("grade %v: the shown call was graded", p.GetGrade())
	}
}

// TestRustAuditCounted crawls a tiny Rust repository with an unsafe block and a transmute
// and reads it back the way the MCP tools do (REST): the audit rules are counted in the
// posture (security_get_posture, code.counted), never listed by security_list_findings,
// with or without aside (issue #955: an empty list is the design, the counts are the answer).
func TestRustAuditCounted(t *testing.T) {
	w := gittest.Init(t)
	gittest.Commit(t, w, "src/lib.rs", "pub fn f(p: *const u32) -> f32 {\n"+
		"    let a = unsafe { *p };\n"+
		"    unsafe { std::mem::transmute::<u32, f32>(a) }\n}\n", "unsafe")
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	f := serveWith(t, w, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		local, err := src.Security().Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, nil
	})
	if code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`)); code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, body)
	}
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	for _, aside := range []string{"false", "true"} {
		var fl securityv1.ListFindingsResponse
		f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "kinds": {"dangerous_call"}, "aside": {aside}}, &fl)
		if fl.GetTotal() != 0 {
			t.Errorf("aside=%s: audit hits listed: %v", aside, &fl)
		}
	}
	var p securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}}, &p)
	counted := map[string]int64{}
	for _, c := range p.GetCode().GetCounted() {
		counted[c.GetRuleId()] = c.GetCount()
	}
	if want := map[string]int64{"rust-unsafe-block": 2, "rust-transmute": 1}; !maps.Equal(counted, want) {
		t.Errorf("counted = %v, want %v", counted, want)
	}
}

// TestCodeScanKeepsTheHeadsFiles checks that the scan of a new head starts from the files of the last one, that the
// scan of an older commit does not take their place, and that the answers are those of a scan of every file.
func TestCodeScanKeepsTheHeadsFiles(t *testing.T) {
	fake := secscantest.Fake()
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.go", "package a\n\nconst token = \""+fake["github-pat"]+"\"\n", "a")
	first := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD"))
	gittest.Git(t, w, "tag", "v1") // the crawl takes every tag
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, true)
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	scan := func(commit string) (string, *query.CodeFiles) {
		t.Helper()
		if err := srv.refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		row := srv.peek().live[0]
		got, err := srv.Security().codeScan(t.Context(), row.RepoID, git.OID(commit), false, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		want, err := srv.peek().repos[row.RepoID].ScanCode(t.Context(), git.OID(commit),
			func(oid git.OID) ([]byte, error) { return srv.blob(t.Context(), row.RepoID, oid) }, nil)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v (%v)", commit[:8], got, want, err)
		}
		files, _ := keptCode.Get(row.RepoID)
		return row.RepoID, files
	}
	repo, one := scan(first)
	if one == nil {
		t.Fatal("the files of the head were not kept")
	}
	t.Cleanup(func() { keptCode.Del(repo) })
	head := strings.TrimSpace(gittest.Commit(t, w, "b.go", "package a\n\nvar dbPassword = \""+fake["generic-secret"]+"\"\n", "b"))
	crawlInto(t, s, w, true)
	_, two := scan(head)
	if two == nil || two == one || two.Size() <= one.Size() {
		t.Errorf("the files of the new head were not kept: %d bytes, before %d", two.Size(), one.Size())
	}
	srv.kept.del("security.code\x00" + repo + "\x00" + first)
	if _, still := scan(first); still != two {
		t.Error("the scan of an older commit took the place of the head's files")
	}
}

// TestCodeScanTooHeavyForKept checks that a scan the cache of answers refuses is still made once.
func TestCodeScanTooHeavyForKept(t *testing.T) {
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.py", strings.Repeat("eval(a)\n", 50), "a")
	gittest.Git(t, w, "tag", "v1")
	f := coldServer(t, w) // no warm-up reads the cache beside the test
	f.srv.kept = newLRU(keptEntries, 100_000)
	row := f.srv.peek().live[0]
	head, err := f.srv.peek().repos[row.RepoID].Head(t.Context(), "commit")
	if err != nil {
		t.Fatal(err)
	}
	scan := func() *query.CodeScan {
		cs, err := f.srv.Security().codeScan(t.Context(), row.RepoID, head, false, false, nil)
		if err != nil || len(cs.Findings) != 50 {
			t.Fatalf("%+v, %v", cs, err)
		}
		return cs
	}
	if one := scan(); one != scan() {
		t.Error("the second question scanned again")
	}
	if full := sizeOf(&query.CodeScan{Findings: make([]query.Finding, query.MaxCodeFindings*5/4)}); full > bigScanBytes {
		t.Errorf("the largest scan weighs %d bytes, more than its cache", full)
	}
}
