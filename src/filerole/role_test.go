package filerole

import (
	"regexp"
	"slices"
	"testing"

	"github.com/go-enry/go-enry/v2"
)

func TestOf(t *testing.T) {
	for _, c := range []struct {
		path, want string
		generated  bool
	}{
		{path: "devops/Dockerfile", want: Build},
		{path: "Dockerfile.dev", want: Build},
		{path: "docker-compose.yml", want: Build},
		{path: "Makefile", want: Build},
		{path: "scripts/release.mk", want: Build},
		{path: "mise.toml", want: Build},
		{path: ".github/workflows/ci.yml", want: CI},
		{path: ".gitlab-ci.yml", want: CI},
		{path: "Jenkinsfile", want: CI},
		{path: "pkg/chain/sync_test.go", want: Test},
		{path: "testdata/genesis.json", want: Test},
		{path: "ui/app/test/workbench-data.test.ts", want: Test},
		{path: "tests/test_api.py", want: Test},
		{path: "deploy/k8s/service.yaml", want: Deploy},
		{path: "devops/prometheus.yml", want: Deploy},
		{path: "infra/main.tf", want: Deploy},
		{path: "README.md", want: Docs},
		{path: "LICENSE", want: Docs},
		{path: "docs/design.md", want: Docs},
		{path: "atlas/rfc/0001-lake.md", want: Docs},
		{path: "go.mod", want: Config},
		{path: "go.sum", want: Config},
		{path: "package.json", want: Config},
		{path: "config/settings.yaml", want: Config},
		{path: ".gitignore", want: Config},
		{path: ".golangci.yml", want: Config},
		{path: "requirements.txt", want: Config},
		{path: "ui/public/logo.svg", want: Asset},
		{path: "assets/font.woff2", want: Asset},
		{path: "data/blocks.csv", want: Data},
		{path: "cmd/ledgerd/main.go", want: Code},
		{path: "pkg/chain/sync.go", want: Code},
		{path: "ui/app/src/views/city.tsx", want: Code},
		{path: "migrations/0001_init.sql", want: Code},
		{path: "scripts/build.sh", want: Code},
		{path: "sdk/go/ahto/source/v1/source.pb.go", generated: true, want: Generated},
		{path: "vendor/github.com/x/y/z.go", want: Vendor},
		{path: "lib/model.g.dart", want: Generated},
		{path: "test/api_test.mocks.dart", want: Generated},
		{path: "lib/model.freezed.dart", want: Generated},
		{path: "lib/model.dart", want: Code},
		{path: "node_modules/react/index.js", want: Vendor},
		{path: "notes.unknownext", want: Other},
	} {
		lang := enry.GetLanguage(c.path, nil)
		if got := Of(c.path, lang, c.generated); got != c.want {
			t.Errorf("Of(%q, %q) = %s, want %s", c.path, lang, got, c.want)
		}
	}
}

func TestVendorDir(t *testing.T) {
	for p, want := range map[string]bool{"vendor/a/b.go": true, "x/node_modules/y.js": true, "third_party/a.go": true,
		"ios/Pods/a.m": true, "dist/a.js": false, "cache/a.go": false, "deps/go.mod": false, "debian/control": false} {
		if got := VendorDir(p); got != want {
			t.Errorf("VendorDir(%q) = %v, want %v", p, got, want)
		}
	}
}

// TestNonProduct holds the paths of real false positives found on public repositories:
// keys in test vectors and fixtures, and a code generator's module.
func TestNonProduct(t *testing.T) {
	for p, want := range map[string]string{
		"src/crypto/hpke/testdata/hpke-pq.json":                AsideTests,
		"src/crypto/tls/testdata/example-key.pem":              AsideTests,
		"src/crypto/ecdh/ecdh_test.go":                         AsideTests,
		"tests/test_flight_deck/test_auth.py":                  AsideTests,
		"tests/fixtures/config.json":                           AsideTests,
		"examples/chat/server.py":                              AsideExamples,
		"docs/Samples/app.js":                                  AsideExamples,
		"src/crypto/internal/fips140/sha3/_asm/go.mod":         AsideTooling,
		"src/simd/archsimd/_gen/go.mod":                        AsideTooling,
		"web/node_modules/x/package-lock.json":                 AsideVendored,
		"src/crypto/x509/platform_root_key.pem":                "", // a fixture only its content gives away
		"desktop/package-lock.json":                            "",
		"uv.lock":                                              "",
		"src/app/__init__.py":                                  "",
		"src/pkg/__tests__/a.test.ts":                          AsideTests,
		"src/main.go":                                          "",
		"config/prod.env":                                      "",
		"cmd/server/_internal_not_a_dir.go":                    "",
		"internal/sampler/sampler.go":                          "",
		"demos.go":                                             "",
		"src/crypto/x509/testdata/policy_intermediate_any.pem": AsideTests,
		"spec/models/user_spec.rb":                             AsideTests,
		"tests/spec/openapi.go":                                AsideTests,
		"_tools/gen.go":                                        AsideTooling,
		"samples/app.py":                                       AsideExamples,
		// Shipped code a wide rule once set aside.
		"src/pip/_internal/cli/main.py": "",
		"src/_pytest/a.py":              "",
		"web/_next/static/a.js":         "",
		"pkg/example/client.go":         "",
		"cmd/demo/main.go":              "",
		"src/Demo/main.rs":              "",
		"app/spec/openapi.go":           "",
		"internal/fixtures/db.go":       "",
	} {
		if got := NonProduct(p); got != want {
			t.Errorf("NonProduct(%q) = %q; want %q", p, got, want)
		}
	}
}

// BenchmarkNonProduct is the cost of the verdict ScanCode asks for once per secret or
// sensitive file; BenchmarkOf is the classification it already paid for every file.
func BenchmarkNonProduct(b *testing.B) {
	paths := []string{"src/crypto/hpke/testdata/hpke-pq.json", "src/_gen/go.mod", "examples/chat/server.py", "cmd/real.go", "vendor/x/y.go"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = NonProduct(paths[i%len(paths)])
	}
}

func BenchmarkOf(b *testing.B) {
	paths := []string{"src/crypto/hpke/testdata/hpke-pq.json", "src/_gen/go.mod", "examples/chat/server.py", "cmd/real.go", "vendor/x/y.go"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = Of(paths[i%len(paths)], "", false)
	}
}

func TestKeyFixture(t *testing.T) {
	for p, want := range map[string]string{
		"web/fixtures/cert.crt":                    AsideTests,
		"src/crypto/x509/testdata/a.pem":           AsideTests,
		"tests/server.key":                         AsideTests,
		"src/crypto/x509/platform_root_key.pem":    "", // only a test in its folder gives it away
		"certs/server.pem":                         "",
		"app/id_rsa":                               "",
		"fixtures/id_ed25519":                      AsideTests,
		"internal/fixtures/db.go":                  "",         // not a key file
		"tools/testing/selftests/sgx/sign_key.pem": AsideTests, // the kernel's selftest key
		"tools/testing/kselftest/a.key":            AsideTests,
		"tests/unittests/ca.crt":                   AsideTests,
		"certs/signing_key.pem":                    "", // a product folder stays graded
		"testing/sign_key.go":                      "", // golang/go's src/testing is code, not a key file
	} {
		if got := KeyFixture(p); got != want {
			t.Errorf("KeyFixture(%q) = %q; want %q", p, got, want)
		}
	}
}

// BenchmarkKeyFile is the cost the scan adds per file to find key files (BenchmarkOf is
// what it already pays per file).
func BenchmarkKeyFile(b *testing.B) {
	paths := []string{"src/crypto/hpke/testdata/hpke-pq.json", "src/_gen/go.mod", "examples/chat/server.py", "cmd/real.go", "src/crypto/x509/platform_root_key.pem"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = KeyFile(paths[i%len(paths)])
	}
}

func TestIsTestAndRunner(t *testing.T) {
	cases := []struct {
		p       string
		name    bool // test by name
		folders bool // test with folders
		runner  string
	}{
		{"a/b_test.go", true, true, RunnerGo},
		{"a/test_x.py", true, true, RunnerPython},
		{"web/a.spec.tsx", true, true, RunnerJS},
		{"src/FooTests.java", true, true, RunnerJava},
		{"Sources/FooTests.swift", true, true, RunnerSwift},
		{"Tests/AppTests/helper.swift", false, true, ""},
		{"Sources/Contest.swift", false, false, ""},
		{"test/a_test.dart", true, true, RunnerDart},
		{"test/helpers.dart", false, true, ""},
		{"lib/latest.dart", false, false, ""},
		{"src/Foo.kt", false, false, ""},
		{"web/test.js", true, true, RunnerJS},
		{"tests.ts", true, true, RunnerJS},
		{"pkg/lib/test.mjs", true, true, RunnerJS},
		{"web/attest.js", false, false, ""},
		{"web/contest.ts", false, false, ""},
		{"a/x_test.cc", true, true, RunnerCPP},
		{"a/tests/helper.go", false, true, ""},
		{"a/fixtures/data.json", false, true, ""},
		{"a/main.go", false, false, ""},
	}
	for _, c := range cases {
		if got := IsTest(c.p, false); got != c.name {
			t.Errorf("IsTest(%q, false) = %v, want %v", c.p, got, c.name)
		}
		if got := IsTest(c.p, true); got != c.folders {
			t.Errorf("IsTest(%q, true) = %v, want %v", c.p, got, c.folders)
		}
		if got := TestRunner(c.p); got != c.runner {
			t.Errorf("TestRunner(%q) = %q, want %q", c.p, got, c.runner)
		}
	}
	if RunnerPattern(RunnerGo) != `(_test\.go)$` || RunnerPattern("nope") != "" {
		t.Errorf("RunnerPattern = %q", RunnerPattern(RunnerGo))
	}
}

// TestTestPathPatterns pins what the two test-path patterns (one expression, two folder lists) match:
// spec/ and fixtures/ folders alone are tests for the role (testPath) but not for NonProduct.
func TestTestPathPatterns(t *testing.T) {
	for p, want := range map[string][2]bool{
		"a/test/x.go":             {true, true},
		"tests/x.go":              {true, true},
		"a/testdata/x.go":         {true, true},
		"a/__tests__/x.js":        {true, true},
		"a/__mocks__/x.js":        {true, true},
		"e2e/x.go":                {true, true},
		"a/spec/openapi.go":       {true, false},
		"internal/fixtures/db.go": {true, false},
		"a/b_test.go":             {true, true},
		"a/b.spec.ts":             {true, true},
		"a/test_b.py":             {true, true},
		"a/conftest.py":           {true, true},
		"src/tests.rs":            {true, true},
		"a/b.go":                  {false, false},
		"a/contest/b.go":          {false, false},
		"a/specs/b.go":            {true, false},
	} {
		if got := testPath.MatchString(p); got != want[0] {
			t.Errorf("testPath(%q) = %v, want %v", p, got, want[0])
		}
		if got := nonProductTest.MatchString(p); got != want[1] {
			t.Errorf("nonProductTest(%q) = %v, want %v", p, got, want[1])
		}
	}
}

// TestExtHelpers (issue 928): the extension helper builds the SQL list and the regexp every
// hand-written pattern uses, and the folded test-path patterns still match what they did.
func TestExtHelpers(t *testing.T) {
	if got, want := ExtsSQL(JVMExts), "'.java', '.kt'"; got != want {
		t.Errorf("ExtsSQL(JVMExts) = %s, want %s", got, want)
	}
	if got, want := ExtRegexp(KotlinExts), `\.(kt)`; got != want {
		t.Errorf("ExtRegexp(KotlinExts) = %s, want %s", got, want)
	}
	if got, want := JSExtRegexp, `\.(js|jsx|mjs|cjs|ts|tsx|mts|cts)`; got != want {
		t.Errorf("JSExtRegexp = %s, want %s", got, want)
	}
	re := regexp.MustCompile("^(" + JSExtRegexp[2:] + ")$")
	for _, e := range JSExts {
		if !re.MatchString(e[1:]) {
			t.Errorf("JSExtRegexp does not match %s", e)
		}
	}
}

// TestJSConfigExts pins the vitest and jest config patterns the relevant_tests npm stage builds
// from JSConfigExts and JSONConfigExts to what its hand-written forms matched,
// [cm]?[jt]s and [cm]?[jt]s(on)?, except .tson, .cjson and .mjson, which no tool reads.
func TestJSConfigExts(t *testing.T) {
	vitest := regexp.MustCompile(`(^|/)vitest\.config` + JSConfigRegexp + `$`)
	jest := regexp.MustCompile(`(^|/)jest\.config` + JSONConfigRegexp + `$`)
	oldVitest := regexp.MustCompile(`(^|/)vitest\.config\.[cm]?[jt]s$`)
	oldJest := regexp.MustCompile(`(^|/)jest\.config\.[cm]?[jt]s(on)?$`)
	for _, c := range []struct {
		path         string
		vitest, jest bool
	}{
		{"vitest.config.ts", true, false},
		{"vitest.config.js", true, false},
		{"web/vitest.config.mts", true, false},
		{"vitest.config.cjs", true, false},
		{"vitest.config.mjs", true, false},
		{"vitest.config.cts", true, false},
		{"vitest.config.json", false, false},
		{"vitest.config.tsx", false, false},
		{"vitest.config.jsx", false, false},
		{"vitest.config.ts.bak", false, false},
		{"myvitest.config.ts", false, false},
		{"jest.config.js", false, true},
		{"jest.config.ts", false, true},
		{"app/jest.config.cjs", false, true},
		{"jest.config.mjs", false, true},
		{"jest.config.mts", false, true},
		{"jest.config.cts", false, true},
		{"jest.config.json", false, true},
		{"jest.config.tsx", false, false},
		{"jest.config.json5", false, false},
		{"jest.config", false, false},
		{"vite.config.ts", false, false},
	} {
		if got := vitest.MatchString(c.path); got != c.vitest {
			t.Errorf("vitest %s = %v", c.path, got)
		}
		if got := jest.MatchString(c.path); got != c.jest {
			t.Errorf("jest %s = %v", c.path, got)
		}
		if oldVitest.MatchString(c.path) != c.vitest || oldJest.MatchString(c.path) != c.jest {
			t.Errorf("%s drifted from the hand-written pattern", c.path)
		}
	}
	for _, p := range []string{"jest.config.tson", "jest.config.cjson", "jest.config.mjson"} {
		if jest.MatchString(p) || !oldJest.MatchString(p) {
			t.Errorf("%s: the old pattern matched it by accident and the new one must not", p)
		}
	}
	if JSConfigRegexp != `\.(js|ts|mjs|cjs|mts|cts)` || JSONConfigRegexp != `\.(js|ts|mjs|cjs|mts|cts|json)` {
		t.Errorf("config regexps drifted: %s %s", JSConfigRegexp, JSONConfigRegexp)
	}
	for _, e := range JSConfigExts {
		if !slices.Contains(JSExts, e) {
			t.Errorf("%s is not a JS extension", e)
		}
	}
}

// TestRustExtHelpers (issue 943): one extension gives the plain ends_with the hand-written
// checks were, several give an OR, and the regexps built from RustExts match what the literal
// ones did.
func TestRustExtHelpers(t *testing.T) {
	if got, want := EndsWith("path", RustExts), "ends_with(path, '.rs')"; got != want {
		t.Errorf("EndsWith(RustExts) = %q, want %q", got, want)
	}
	if got, want := EndsWith("p", JVMExts), "(ends_with(p, '.java') OR ends_with(p, '.kt'))"; got != want {
		t.Errorf("EndsWith(JVMExts) = %q, want %q", got, want)
	}
	if got, want := RustIntegrationTest, `(^|/)tests/[^/]+\.(rs)$`; got != want {
		t.Errorf("RustIntegrationTest = %q, want %q", got, want)
	}
	for p, want := range map[string]string{"src/a_test.rs": RunnerRust, "src/a.rs": "", "src/a_test.rss": ""} {
		if got := TestRunner(p); got != want {
			t.Errorf("TestRunner(%q) = %q, want %q", p, got, want)
		}
	}
}

// TestKeyFixtureDirNotForSource: the key-only folders do not widen the test rules, so a
// source file under testing/ or selftests/ (golang/go's src/testing) stays product code.
func TestKeyFixtureDirNotForSource(t *testing.T) {
	for _, p := range []string{"src/testing/testing.go", "tools/testing/selftests/x/main.c"} {
		if NonProduct(p) != "" || testPath.MatchString(p) {
			t.Errorf("%s is graded code, got NonProduct %q", p, NonProduct(p))
		}
	}
}
