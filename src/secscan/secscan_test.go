package secscan

import (
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/secscan/secscantest"
)

func TestSecrets(t *testing.T) {
	fake := secscantest.Fake()
	src := "package main\n\n" +
		"const aws = \"" + fake["aws-access-key"] + "\"\n" +
		"const awsSecret = \"" + fake["aws-secret-access-key"] + "\"\n" +
		"var gh = \"" + fake["github-pat"] + "\"\n" +
		"var gho = \"" + fake["github-oauth"] + "\"\n" +
		"var fine = \"" + fake["github-fine-grained-pat"] + "\"\n" +
		"var key = `" + fake["private-key"] + "`\n" +
		"var slack = \"" + fake["slack-bot-token"] + "\"\n" +
		"var maps = \"" + fake["google-api-key"] + "\"\n" +
		"var dbPassword = \"" + fake["generic-secret"] + "\"\n" +
		// Not secrets: AWS' example key, a placeholder, a low-entropy word, an env lookup.
		"const example = \"AK" + "IAIOSFODNN7EXAMPLE\"\n" +
		"var apiKey = \"<your-api-key>\"\n" +
		"var password = \"password\"\n" +
		"var token = os.Getenv(\"TOKEN\")\n"
	hits := Scan("cmd/main.go", []byte(src))
	got := map[string]Hit{}
	for _, h := range hits {
		if h.Kind != KindSecret {
			t.Fatalf("a hit not a secret: %+v", h)
		}
		if _, dup := got[h.RuleID]; dup {
			t.Fatalf("two hits of %s: %+v", h.RuleID, hits)
		}
		got[h.RuleID] = h
	}
	lines := map[string]int{"aws-access-key": 3, "github-pat": 5, "github-oauth": 6, "github-fine-grained-pat": 7,
		"private-key": 8, "slack-bot-token": 12, "google-api-key": 13, "generic-secret": 14}
	for id, line := range lines {
		h, ok := got[id]
		if !ok {
			t.Errorf("no %s hit", id)
			continue
		}
		if h.Line != line || !strings.HasPrefix(h.Fingerprint, "sha256:") || len(h.Fingerprint) != 7+16 || h.CWE == "" || h.Severity == "" {
			t.Errorf("%s = %+v, want line %d", id, h, line)
		}
	}
	if len(got) != len(lines) {
		t.Errorf("hits = %+v", hits)
	}
	// No hit holds a secret, whole or in part.
	for _, h := range hits {
		text := strings.Join([]string{h.RuleID, h.Title, h.CWE, h.Severity, h.Fingerprint}, " ")
		if id := secscantest.Leaks(text); id != "" {
			t.Errorf("hit %s holds the %s secret", h.RuleID, id)
		}
	}
	// The same token in two files is one fingerprint; a password is by its name and file.
	again := Scan("other.py", []byte("TOKEN = '"+fake["github-pat"]+"'\n"))
	if len(again) != 1 || again[0].Fingerprint != got["github-pat"].Fingerprint {
		t.Errorf("the same token elsewhere = %+v", again)
	}
	// An AWS key id alone signs nothing: docs and SDK samples hold them by the thousand.
	if alone := Scan("docs.go", []byte("const id = \""+fake["aws-access-key"]+"\"\n\n\n\n\n\n\n\nconst s = \""+fake["aws-secret-access-key"]+"\"\n")); len(alone) != 0 {
		t.Errorf("a key id with its secret 8 lines away = %+v", alone)
	}
	// A name assigned a name is not a secret.
	if named := Scan("c.go", []byte("var accessToken = \"access_token_header_name\"\n")); len(named) != 0 {
		t.Errorf("a secret's name assigned a name = %+v", named)
	}
	moved := Scan("b.go", []byte("var dbPassword = \""+fake["generic-secret"]+"\"\n"))
	if len(moved) != 1 || moved[0].Fingerprint == got["generic-secret"].Fingerprint {
		t.Errorf("a password in another file = %+v", moved)
	}
}

func TestConfigFiles(t *testing.T) {
	fake := secscantest.Fake()
	env := "# settings\nDB_HOST=localhost\nDB_PASSWORD=" + fake["generic-secret"] + "\nexport API_TOKEN=" + fake["generic-secret"] + "x\nSECRET_PATH=/var/run/secret\n"
	if hits := Scan("deploy/.env.production", []byte(env)); len(hits) != 2 || hits[0].Line != 3 || hits[1].Line != 4 {
		t.Errorf(".env hits = %+v", hits)
	}
	// A bare value in code is not an assignment of a secret.
	if hits := Scan("main.go", []byte("token := "+fake["generic-secret"]+"\n")); len(hits) != 0 {
		t.Errorf("a bare value in code = %+v", hits)
	}
	npm := "registry=https://registry.npmjs.org/\n//registry.npmjs.org/:_authToken=" + fake["generic-secret"] + "\n"
	hits := Scan("web/.npmrc", []byte(npm))
	if len(hits) != 1 || hits[0].Kind != KindSensitive || hits[0].RuleID != "npmrc-auth-token" || hits[0].Line != 2 {
		t.Errorf(".npmrc = %+v", hits)
	}
	if hits := Scan(".npmrc", []byte("//registry.npmjs.org/:_authToken=${NPM_TOKEN}\n")); len(hits) != 0 {
		t.Errorf(".npmrc from the environment = %+v", hits)
	}
}

func TestDangerousCalls(t *testing.T) {
	cases := []struct {
		path, src string
		want      []string // rule ids by line, in order
	}{
		{"main.go", `package main
import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/tls"
	"math/rand"
	"os/exec"
	"unsafe"
)
// exec.Command(name) in a comment
func run(name string) {
	exec.Command("git", "status")
	exec.Command(name, "-v")
	exec.CommandContext(ctx, "sh", "-c", script)
	exec.CommandContext(ctx, "git", "log")
	_ = unsafe.Pointer(nil)
	_ = &tls.Config{InsecureSkipVerify: true}
	_, _ = websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"mqtt"}, InsecureSkipVerify: true})
	_ = map[string]*tls.Config{"a": {
		MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}}
	token := rand.Int()
}
`, []string{"go-weak-hash-md5", "go-weak-hash-sha1", "go-exec-variable", "go-exec-variable", "go-unsafe", "go-tls-insecure-skip-verify", "go-tls-insecure-skip-verify", "go-math-rand-secret"}},
		{"rand.go", "package x\nimport \"math/rand\"\nfunc roll() int { return rand.Intn(6) }\n", nil},
		{"x_test.go", "package x\nimport \"crypto/md5\"\n", []string{"go-weak-hash-md5"}}, // counted as in tests, not listed
		{"src/a.c", "int main(void) {\n  char b[8];\n  strcpy(b, argv[1]);\n  strcat(b, s);\n  sprintf(b, \"%s\", n);\n  gets(b);\n  fgets(b, 8, f);\n  system(cmd);\n  popen(cmd, \"r\");\n  /* strcpy(a, b) */\n  my_system(x);\n}\n",
			[]string{"c-strcpy", "c-strcat", "c-sprintf", "c-gets", "c-system", "c-popen"}},
		{"src/lib.rs", "fn f() {\n    unsafe { ptr.read() }\n    let x: u32 = std::mem::transmute(y);\n    // unsafe { }\n}\n",
			[]string{"rust-unsafe-block", "rust-transmute"}},
		{"app.py", "import pickle, yaml, subprocess\nx = eval(s)\nexec(code)\nobj = pickle.loads(data)\nsubprocess.run(cmd, shell=True)\nsubprocess.run(['ls'])\nyaml.load(f)\nyaml.load(f, Loader=yaml.SafeLoader)\n# eval(s)\nm.eval(s)\n",
			[]string{"py-eval", "py-exec", "py-pickle-load", "py-subprocess-shell", "py-yaml-load"}},
		{"web/app.ts", "import { exec } from 'child_process'\nconst x = eval(s)\nconst f = new Function('a', body)\nexec(cmd)\nel.innerHTML = html\nif (el.innerHTML == '') {}\nconst m = /a/.exec(s)\nreturn <div dangerouslySetInnerHTML={{__html: h}} />\n",
			[]string{"js-eval", "js-new-function", "js-child-process-exec", "js-inner-html", "js-dangerously-set-inner-html"}},
		{"web/re.js", "const m = re.exec(s)\nconst n = exec(s)\n", nil},
		// A call named in a comment, a string or a doc string is not a call.
		{"app2.py", "\"\"\"\nUse eval(s) with care.\n\"\"\"\nlog('eval(s) refused')\nx = 1  # eval(s)\n", nil},
		{"b.c", "/* system(cmd);\n   strcpy(a, b); */\nputs(\"system(cmd)\");\n// popen(cmd, \"r\")\n", nil},
		// Constant arguments: no outside input reaches the call.
		{"c.c", "strcpy(b, \"hello\");\nstrcat(b, VERSION_STRING);\nsprintf(b, \"%d-%02x\", n, m);\nsystem(\"clear\");\nsprintf(b, fmt, n);\nsnprintf(b, 8, \"%s\", s);\n",
			[]string{"c-sprintf"}},
		{"d.py", "eval('1 + 2')\nexec(r'print(1)')\nsubprocess.run('ls -l', shell=True)\nsubprocess.run(f'ls {d}', shell=True)\nyaml.load(f, yaml.CSafeLoader)\nyaml.load(f, Loader=yaml.Loader)\n",
			[]string{"py-subprocess-shell", "py-yaml-load"}},
		{"e.js", "el.innerHTML = '';\nel.innerHTML = '<b>' + 'x' + '</b>';\nel.innerHTML = `<i>${name}</i>`;\nconst g = eval('1')\n", []string{"js-inner-html"}},
		// A call over several lines is read whole.
		{"f.go", "package f\nfunc g() {\n\texec.Command(\n\t\t\"git\",\n\t\t\"log\",\n\t)\n\texec.Command(\n\t\t\"git\",\n\t\targ,\n\t)\n}\n",
			[]string{"go-exec-variable"}},
		// Importing transmute is not calling it.
		{"g.rs", "use std::mem::transmute;\nuse core::mem;\n", nil},
	}
	for _, c := range cases {
		hits := Scan(c.path, []byte(c.src))
		var got []string
		for _, h := range hits {
			if h.Kind != KindDangerous || h.CWE == "" || h.Line == 0 {
				t.Errorf("%s: %+v", c.path, h)
			}
			got = append(got, h.RuleID)
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestPath(t *testing.T) {
	yes := map[string]string{
		".env": "env-file", "app/.env.local": "env-file", "home/.ssh/id_rsa": "ssh-private-key", "certs/server.pem": "pem-file",
		"a/b.p12": "pkcs12-file", "c.PFX": "pkcs12-file", "android/release.keystore": "java-keystore", "x.jks": "java-keystore",
		".pypirc": "pypirc", "config/credentials.json": "credentials-json", "infra/terraform.tfstate": "terraform-state",
		"prod.tfstate.backup": "terraform-state", "public/.htpasswd": "htpasswd", "wp-config.php": "wp-config",
		"deploy/kubeconfig": "kubeconfig", "home/.kube/config": "kubeconfig",
	}
	for p, id := range yes {
		h, ok := Path(p)
		if !ok || h.RuleID != id || h.Kind != KindSensitive || h.CWE != "CWE-540" {
			t.Errorf("Path(%q) = %+v %v, want %s", p, h, ok, id)
		}
	}
	for _, p := range []string{".env.example", ".env.sample", "id_rsa.pub", "environment.go", "wp-config-sample.php", "config.json", ".npmrc", "src/env.ts"} {
		if h, ok := Path(p); ok {
			t.Errorf("Path(%q) = %+v", p, h)
		}
	}
}

func TestEntropy(t *testing.T) {
	if e := Entropy("aaaa"); e != 0 {
		t.Errorf("aaaa = %v", e)
	}
	if e := Entropy("abcd"); e != 2 {
		t.Errorf("abcd = %v", e)
	}
	if !Binary([]byte("a\x00b")) || Binary([]byte("plain")) {
		t.Error("Binary")
	}
}

func TestCap(t *testing.T) {
	src := strings.Repeat("x = eval(s)\n", 500)
	if n := len(Scan("a.py", []byte(src))); n != MaxHitsPerFile {
		t.Errorf("hits = %d", n)
	}
}

func TestGoTestFile(t *testing.T) {
	hits := Scan("cmd/run_test.go", []byte("package main\nfunc probe(name string) { _ = exec.Command(name).Run() }\n"))
	if len(hits) != 1 || !hits[0].InTest || hits[0].RuleID != "go-exec-variable" {
		t.Errorf("a call in a Go test file = %+v, want one go-exec-variable in a test", hits)
	}
}

func TestNotSecretName(t *testing.T) {
	for name, want := range map[string]bool{"CACHES_AWS_ACCESS_KEY_ID": true, "accessKeyId": true, "token-name": true,
		"API_KEY_HEADER": true, "SECRET_PATH": true, "DB_PASSWORD": false, "apiKey": false, "id": false, "secret": false,
		"github.token": false} {
		if got := notSecretName(name); got != want {
			t.Errorf("notSecretName(%q) = %v, want %v", name, got, want)
		}
	}
	// A key id alone in a config file, without its secret, is no finding of any rule.
	key := secscantest.Fake()["aws-access-key"]
	if hits := Scan("ci/jobs.yml", []byte("env:\n  CACHES_AWS_ACCESS_KEY_ID: "+key+"\n  AWS_REGION: us-west-1\n")); len(hits) != 0 {
		t.Errorf("a lone key id = %+v", hits)
	}
}

func TestRustAudit(t *testing.T) {
	src := `use std::mem;

/// Reads it.
///
/// # Safety
///
/// p must be valid.
pub unsafe fn read(p: *const u8) -> u8 {
    let x: u32 = mem::transmute(*p as u32);
    *p
}

fn f(p: *const u8) {
    // SAFETY: p is checked above.
    let a = unsafe { *p };
    let b = unsafe { *p };
    let c = unsafe {
        mem::transmute::<u8, i8>(*p)
    };
}

#[cfg(test)]
mod tests {
    #[test]
    fn t() {
        unsafe { std::ptr::null::<u8>().read() };
    }
}
`
	type want struct {
		id               string
		line             int
		documented, test bool
	}
	wants := []want{
		{"rust-transmute", 9, true, false},      // in a documented unsafe fn
		{"rust-unsafe-block", 15, true, false},  // SAFETY above
		{"rust-unsafe-block", 16, false, false}, // none
		{"rust-unsafe-block", 17, false, false},
		{"rust-transmute", 18, false, false}, // in an undocumented block
		{"rust-unsafe-block", 26, false, true},
	}
	hits := Scan("src/lib.rs", []byte(src))
	if len(hits) != len(wants) {
		t.Fatalf("hits = %+v", hits)
	}
	for i, w := range wants {
		h := hits[i]
		if h.RuleID != w.id || h.Line != w.line || h.Documented != w.documented || h.InTest != w.test || !h.Audit {
			t.Errorf("hit %d = %+v, want %+v", i, h, w)
		}
	}
	// Audit hits are not capped: they are counted, all of them.
	if n := len(Scan("a.rs", []byte(strings.Repeat("unsafe { f() };\n", 120)))); n != 120 {
		t.Errorf("audit hits = %d, want 120", n)
	}
}

// TestRedact masks each kind of secret the scan finds, both halves of a pair and a bare
// NAME=value line, and leaves the rest of the text as it was.
func TestRedact(t *testing.T) {
	fake := secscantest.Fake()
	text := "the key is " + fake["github-pat"] + " ok\n" +
		"aws " + fake["aws-access-key"] + "\nsecret " + fake["aws-secret-access-key"] + "\n" +
		`password = "` + fake["generic-secret"] + `"` + "\n" +
		"API_TOKEN=" + fake["generic-secret"] + "\n" +
		fake["private-key"] + "\n" +
		"slack " + fake["slack-bot-token"] + " and google " + fake["google-api-key"] + " end\n" +
		"claude " + fake["anthropic-key"] + " and " + strings.Replace(fake["anthropic-key"], "api03", "oat01", 1) + " done"
	got := Redact(text)
	if leak := secscantest.Leaks(got); leak != "" {
		t.Fatalf("Redact left %s in:\n%s", leak, got)
	}
	for _, keep := range []string{"the key is ", " ok\naws ", "\nsecret ", `password = "`, "API_TOKEN=", "slack ", " and google ", " end", "claude ", " done"} {
		if !strings.Contains(got, keep) {
			t.Errorf("Redact dropped %q:\n%s", keep, got)
		}
	}
	if n := strings.Count(got, Mask); n != 10 {
		t.Errorf("%d masks, want 10:\n%s", n, got)
	}
	if plain := "no secret here, token=short"; Redact(plain) != plain {
		t.Errorf("Redact changed %q", plain)
	}
}

// TestCertificateIsNotSecret: a public certificate holds no private key, so the content
// rules never report it as a secret. (A certificate file is flagged by its name only, as a
// sensitive file: see Path.)
func TestCertificateIsNotSecret(t *testing.T) {
	body := strings.Repeat("MIIDdzCCAl+gAwIBAgIEAgAAuTANBgkqhkiG9w0BAQUFADBaMQswCQYDVQQGEwJJRTES\n", 6)
	cert := "-----BEGIN CERTIFICATE-----\n" + body + "-----END CERTIFICATE-----\n"
	for _, p := range []string{"certs/ca.crt", "tools/testing/selftests/x/ca.crt", "app/config.go"} {
		for _, h := range Scan(p, []byte(cert)) {
			if h.Kind == KindSecret {
				t.Errorf("%s: a certificate was reported as secret %s", p, h.RuleID)
			}
		}
	}
}

func TestPublicCertOnly(t *testing.T) {
	cert := "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"
	for name, c := range map[string]struct {
		data string
		want bool
	}{
		"one certificate":    {cert, true},
		"a chain":            {cert + cert, true},
		"trusted":            {"-----BEGIN TRUSTED CERTIFICATE-----\nAAAA\n-----END TRUSTED CERTIFICATE-----\n", true},
		"key":                {"-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n", false},
		"rsa key":            {"-----BEGIN RSA PRIVATE KEY-----\nAAAA\n", false},
		"certificate + key":  {cert + "-----BEGIN EC PRIVATE KEY-----\nAAAA\n", false},
		"encrypted key":      {"-----BEGIN ENCRYPTED PRIVATE KEY-----\nAAAA\n", false},
		"empty":              {"", false},
		"prose about a cert": {"a certificate", false},
	} {
		if got := PublicCertOnly([]byte(c.data)); got != c.want {
			t.Errorf("%s: PublicCertOnly = %v, want %v", name, got, c.want)
		}
	}
}

// BenchmarkPublicCertOnly is what the scan adds to a by-name key-file hit: a look through
// the content it already read, for a 4 KB certificate chain and for a 4 KB private key.
func BenchmarkPublicCertOnly(b *testing.B) {
	cert := []byte("-----BEGIN CERTIFICATE-----\n" + strings.Repeat("MIIDdzCCAl+gAwIBAgIEAgAAuTANBgkqhkiG9w0BAQUFADBaMQswCQYDVQQGEwJJ\n", 64) + "-----END CERTIFICATE-----\n")
	key := []byte("-----BEGIN " + "PRIVATE KEY-----\n" + strings.Repeat("MIIDdzCCAl+gAwIBAgIEAgAAuTANBgkqhkiG9w0BAQUFADBaMQswCQYDVQQGEwJJ\n", 64) + "-----END " + "PRIVATE KEY-----\n")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = PublicCertOnly(cert)
		_ = PublicCertOnly(key)
	}
}

func ruleIDs(hits []Hit) []string {
	var ids []string
	for _, h := range hits {
		ids = append(ids, h.RuleID)
	}
	return ids
}

// The scanner does not flag its own rule table, a message or a comment: only an import.
func TestImportRulesNeedAnImport(t *testing.T) {
	src := "package x\n\nimport (\n\t\"fmt\"\n\tmd \"crypto/md5\" // the S3 ETag\n)\n\n" +
		"var table = rule{keyword: \"crypto/md5\", re: regexp.MustCompile(`\"crypto/md5\"`)}\n" +
		"var msg = \"crypto/md5\"\n// \"crypto/md5\"\n"
	hits := Scan("x.go", []byte(src))
	if len(hits) != 1 || hits[0].RuleID != "go-weak-hash-md5" || hits[0].Line != 5 {
		t.Errorf("hits = %+v, want the import on line 5 only", hits)
	}
	if hits := Scan("y.go", []byte("package y\nimport \"crypto/sha1\"\n")); len(ruleIDs(hits)) != 1 {
		t.Errorf("a one-line import = %+v", hits)
	}
}

func TestMathRandNeedsASecret(t *testing.T) {
	const imp = "package x\nimport \"math/rand/v2\"\n"
	for _, c := range []struct {
		body string
		want bool
	}{
		{"var _ = rand.N(6)\n", false},                     // the import and a jitter
		{"rng := rand.New(rand.NewPCG(seed, 1))\n", false}, // a seeded pick
		{"token := rand.Int()\n", true},
		{"rand.Read(sessionID)\n", true},
		{"x := \"token\"; y := rand.IntN(3) // a nonce? no\n", false}, // a name in a string or a comment
	} {
		hits := Scan("x.go", []byte(imp+c.body))
		if got := len(hits) == 1 && hits[0].RuleID == "go-math-rand-secret" && hits[0].Line == 3; got != c.want {
			t.Errorf("%q: hits = %+v, want a hit %v", c.body, hits, c.want)
		}
	}
	// crypto/rand is not math/rand.
	if hits := Scan("x.go", []byte("package x\nimport \"crypto/rand\"\nfunc f() { token := rand.Int(r, m) }\n")); len(hits) != 0 {
		t.Errorf("crypto/rand = %+v", hits)
	}
}

// A reasoned //nolint:gosec marks the hit Suppressed; a bare one, another linter's, or one
// on another line does not.
func TestReasonedNolint(t *testing.T) {
	for _, c := range []struct {
		line string
		want bool
	}{
		{"exec.Command(name) //nolint:gosec // git with arguments the bench builds", true},
		{"exec.Command(name) //nolint:gosec,errcheck // a fixed tool", true},
		{"exec.Command(name) //nolint:gosec -- a fixed tool", true},
		{"exec.Command(name) //nolint:gosec", false},
		{"exec.Command(name) //nolint:gosec //", false},
		{"exec.Command(name) //nolint:errcheck // not gosec", false},
		{"exec.Command(name)", false},
	} {
		hits := Scan("x.go", []byte("package x\nfunc f() {\n\t"+c.line+"\n}\n"))
		if len(hits) != 1 || hits[0].Suppressed != c.want || hits[0].Reviewed || (hits[0].Reason != "") != c.want {
			t.Errorf("%q: hits = %+v, want Suppressed %v and not Reviewed", c.line, hits, c.want)
		}
	}
}

// A dotted code name in backticks in Markdown prose is not a secret (atlas/rfc/0014, line
// 4023, found 2026-12-09); a made value is, in prose, in a code block, or in a code file.
func TestMarkdownProseIsNotASecret(t *testing.T) {
	const prose = "has one write token:" + " `protocol.Settings.WriteToken`, checked in `Gateway.allowWrite` on every surface\n"
	if hits := Scan("atlas/rfc/0014.md", []byte(prose)); len(hits) != 0 {
		t.Errorf("prose = %+v", hits)
	}
	tok := secscantest.Fake()["generic-secret"]
	for _, c := range []struct{ path, src string }{
		{"a.md", "```go\nvar apiToken = \"" + tok + "\"\n```\n"},
		{"a.md", "```yaml\ntoken: \"" + tok + "\"\n```\n"},
		{"a.md", "the write token:" + " `" + tok + "`\n"},
		{"a.go", "var apiToken = `protocol.Settings.WriteToken`\n"}, // only Markdown prose
	} {
		if hits := Scan(c.path, []byte(c.src)); len(hits) != 1 || hits[0].RuleID != "generic-secret" {
			t.Errorf("%s %q = %+v, want a generic-secret hit", c.path, c.src, hits)
		}
	}
}

// "ahto-scan: reviewed <reason>" in a comment sets a finding aside in any language, on the
// line or the line above; a bare one, one in a string, or one on a code line above does not.
func TestReviewedNote(t *testing.T) {
	const jsx = "return <div\n"
	for _, c := range []struct {
		name, path, src string
		want            bool
	}{
		{"tsx same line", "ui/markdown.tsx", jsx + "  dangerouslySetInnerHTML={{ __html: r.html }} // ahto-scan: reviewed own renderer with allowlists (atlas/studies/0062)\n/>\n", true},
		{"tsx line above", "ui/markdown.tsx", jsx + "  {/* ahto-scan: reviewed own renderer (atlas/studies/0062) */}\n  dangerouslySetInnerHTML={{ __html: r.html }}\n/>\n", true},
		{"tsx as markdown.tsx:185", "ui/app/src/markdown.tsx", "  return (\n    <article>\n      {/* ahto-scan: reviewed own renderer with allowlists (atlas/studies/0062) */}\n      <div ref={box} className=\"md-prose\" dangerouslySetInnerHTML={{ __html: r.html }} />\n    </article>\n  );\n", true},
		{"ts block above", "a.ts", "// ahto-scan: reviewed the value is built from constants (atlas/studies/0062)\nel.innerHTML = html\n", true},
		{"python", "a.py", "x = eval(s)  # ahto-scan: reviewed s is a literal from our table\n", true},
		{"no reason", "a.ts", "// ahto-scan: reviewed\nel.innerHTML = html\n", false},
		{"in a string", "a.ts", "const m = \"ahto-scan: reviewed fine\"; el.innerHTML = html\n", false},
		{"code line above", "a.ts", "const n = 1 // ahto-scan: reviewed an unrelated line\nel.innerHTML = html\n", false},
		{"no note", "a.ts", "el.innerHTML = html\n", false},
	} {
		hits := Scan(c.path, []byte(c.src))
		if len(hits) != 1 || hits[0].Reviewed != c.want || hits[0].Suppressed || (hits[0].Reason != "") != c.want {
			t.Errorf("%s: hits = %+v, want one with Reviewed %v and not Suppressed", c.name, hits, c.want)
		}
	}
}

// The reason text is kept on the hit, without a block comment's closing; a line with both
// marks is Reviewed.
func TestReasonText(t *testing.T) {
	for _, c := range []struct{ name, path, src, reason string }{
		{"nolint", "x.go", "package x\nfunc f() {\n\texec.Command(n) //nolint:gosec // a fixed tool\n}\n", "a fixed tool"},
		{"jsx", "a.tsx", "return <div\n  {/* ahto-scan: reviewed own renderer (study 62) */}\n  dangerouslySetInnerHTML={{ __html: h }}\n/>\n", "own renderer (study 62)"},
		{"both", "x.go", "package x\nfunc f() {\n\texec.Command(n) //nolint:gosec // lint // ahto-scan: reviewed triaged\n}\n", "triaged"},
	} {
		hits := Scan(c.path, []byte(c.src))
		if len(hits) != 1 || hits[0].Reason != c.reason || hits[0].Suppressed == hits[0].Reviewed {
			t.Errorf("%s: hits = %+v, want reason %q", c.name, hits, c.reason)
		}
	}
}

// A very long reason is cut to maxReasonRunes runes plus an ellipsis, on a rune boundary.
func TestReasonTextCapped(t *testing.T) {
	long := strings.Repeat("é", 500)
	for _, src := range []string{
		"package x\nfunc f() {\n\texec.Command(n) //nolint:gosec // " + long + "\n}\n",
		"package x\nfunc f() {\n\texec.Command(n) // ahto-scan: reviewed " + long + "\n}\n",
	} {
		hits := Scan("x.go", []byte(src))
		want := strings.Repeat("é", maxReasonRunes) + "…"
		if len(hits) != 1 || hits[0].Reason != want {
			t.Errorf("hits = %+v, want a reason of %d runes and an ellipsis", hits, maxReasonRunes)
		}
	}
}
