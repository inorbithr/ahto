package secscan

import (
	"strings"
	"testing"

	"github.com/0x19/ahto/src/secscan/secscantest"
)

func TestSecrets(t *testing.T) {
	fake := secscantest.Fake()
	src := "package main\n\n" +
		"const aws = \"" + fake["aws-access-key-id"] + "\"\n" +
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
	lines := map[string]int{"aws-access-key-id": 3, "github-pat": 4, "github-oauth": 5, "github-fine-grained-pat": 6,
		"private-key": 7, "slack-bot-token": 11, "google-api-key": 12, "generic-secret": 13}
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
	token := rand.Int()
}
`, []string{"go-weak-hash-md5", "go-weak-hash-sha1", "go-math-rand-secret", "go-exec-variable", "go-exec-variable", "go-unsafe", "go-tls-insecure-skip-verify"}},
		{"rand.go", "package x\nimport \"math/rand\"\nfunc roll() int { return rand.Intn(6) }\n", nil},
		{"x_test.go", "package x\nimport \"crypto/md5\"\n", nil},
		{"src/a.c", "int main(void) {\n  char b[8];\n  strcpy(b, argv[1]);\n  strcat(b, s);\n  sprintf(b, \"%d\", n);\n  gets(b);\n  fgets(b, 8, f);\n  system(cmd);\n  popen(cmd, \"r\");\n  /* strcpy(a, b) */\n  my_system(x);\n}\n",
			[]string{"c-strcpy", "c-strcat", "c-sprintf", "c-gets", "c-system", "c-popen"}},
		{"src/lib.rs", "fn f() {\n    unsafe { ptr.read() }\n    let x: u32 = std::mem::transmute(y);\n    // unsafe { }\n}\n",
			[]string{"rust-unsafe-block", "rust-transmute"}},
		{"app.py", "import pickle, yaml, subprocess\nx = eval(s)\nexec(code)\nobj = pickle.loads(data)\nsubprocess.run(cmd, shell=True)\nsubprocess.run(['ls'])\nyaml.load(f)\nyaml.load(f, Loader=yaml.SafeLoader)\n# eval(s)\nm.eval(s)\n",
			[]string{"py-eval", "py-exec", "py-pickle-load", "py-subprocess-shell", "py-yaml-load"}},
		{"web/app.ts", "import { exec } from 'child_process'\nconst x = eval(s)\nconst f = new Function('a', body)\nexec(cmd)\nel.innerHTML = html\nif (el.innerHTML == '') {}\nconst m = /a/.exec(s)\nreturn <div dangerouslySetInnerHTML={{__html: h}} />\n",
			[]string{"js-eval", "js-new-function", "js-child-process-exec", "js-inner-html", "js-dangerously-set-inner-html"}},
		{"web/re.js", "const m = re.exec(s)\nconst n = exec(s)\n", nil},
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
