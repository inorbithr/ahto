// Package filerole tags a file with the part it plays in its repository: code, test,
// docs, config, build, ci, deploy, data, asset, generated, vendor or other. The crawl
// writes the tag into file_versions.role; the query engine computes it with the same rule
// for rows an older crawl wrote, as the SQL function file_role(path, language, generated).
package filerole

import (
	"path"
	"regexp"
	"strings"

	"github.com/go-enry/go-enry/v2"
)

// The roles, from the first rule that holds to the last.
const (
	Vendor    = "vendor"    // a vendored or third-party copy (go-enry's vendor rules)
	Generated = "generated" // generated code (go-enry reads the path and content)
	CI        = "ci"        // a CI pipeline: .github/workflows, .gitlab-ci.yml, Jenkinsfile
	Test      = "test"      // a test, its data or fixtures
	Build     = "build"     // how the code is built and packaged: Dockerfile, Makefile, compose
	Deploy    = "deploy"    // where it runs: Terraform, Helm, Kubernetes, deploy and devops folders
	Docs      = "docs"      // prose: README, LICENSE, Markdown, docs folders
	Config    = "config"    // settings and manifests: go.mod, package.json, YAML, TOML, dotfiles
	Asset     = "asset"     // images, fonts, audio, video, PDFs
	Data      = "data"      // data files: CSV, JSON lines, Parquet
	Code      = "code"      // source in a programming or markup language
	Other     = "other"     // anything else
)

// Roles lists every role in the order of the rules.
var Roles = []string{Vendor, Generated, CI, Test, Build, Deploy, Docs, Config, Asset, Data, Code, Other}

var (
	vendorDir = regexp.MustCompile(`(?i)(^|/)(vendor|third[_-]?party|node_modules|bower_components|jspm_packages|\.yarn|Pods|Carthage)/`)
	ciPath    = regexp.MustCompile(`(?i)(^|/)(\.github/(workflows|actions)/|\.gitlab-ci\.ya?ml$|\.gitlab/ci/|\.circleci/|` +
		`\.buildkite/|\.travis\.ya?ml$|jenkinsfile$|azure-pipelines\.ya?ml$|bitbucket-pipelines\.ya?ml$|\.drone\.ya?ml$|` +
		`\.woodpecker(/|\.ya?ml$)|cloudbuild\.ya?ml$|appveyor\.ya?ml$|\.github/dependabot\.ya?ml$|renovate\.json5?$)`)
	testPath  = regexp.MustCompile(testPathExpr("tests?|testdata|__tests__|__mocks__|specs?|e2e|fixtures"))
	buildName = regexp.MustCompile(`(?i)^(dockerfile([._-].*)?|.*\.dockerfile|containerfile([._-].*)?|\.dockerignore|` +
		`(docker-)?compose([._-].*)?\.ya?ml|g?nu?makefile|makefile|.*\.mk|justfile|taskfile\.ya?ml|\.?mise\.toml|` +
		`\.goreleaser\.ya?ml|build(\.bazel)?|workspace(\.bazel)?|module\.bazel|.*\.bzl|cmakelists\.txt|.*\.cmake|` +
		`meson\.build|(build|settings)\.gradle(\.kts)?|pom\.xml|earthfile|vagrantfile|procfile|build\.rs|package\.swift|` +
		`buf(\.gen|\.work)?\.ya?ml)$`)
	buildLanguage = map[string]bool{"Dockerfile": true, "Makefile": true, "CMake": true, "Meson": true, "Starlark": true, "Earthly": true, "Just": true}
	deployPath    = regexp.MustCompile(`(?i)(^|/)(deploy|deployments?|k8s|kubernetes|kustomize|helm|charts|terraform|ansible|` +
		`infra|infrastructure|devops|ops|pulumi)/|(^|/)(chart\.ya?ml|kustomization\.ya?ml|.*\.tf|.*\.tfvars)$`)
	deployLanguage = map[string]bool{"HCL": true, "Terraform Template": true}
	docsName       = regexp.MustCompile(`(?i)^(readme|license|licence|copying|notice|authors|contributors|changelog|changes|` +
		`history|security|code_of_conduct|contributing|patents|maintainers|codeowners)([._-].*)?$`)
	configName = regexp.MustCompile(`(?i)^(go\.(mod|sum|work|work\.sum)|package(-lock)?\.json|yarn\.lock|pnpm-(lock|workspace)\.yaml|` +
		`bun\.lockb?|cargo\.(toml|lock)|pyproject\.toml|setup\.(cfg|py)|requirements([._-].*)?\.txt|pipfile(\.lock)?|` +
		`poetry\.lock|uv\.lock|package\.resolved|gemfile(\.lock)?|composer\.(json|lock)|tsconfig([._-].*)?\.json|.*\.lock|` +
		`\.env(\..*)?|.*\.(conf|cfg|ini|properties|editorconfig))$`)
	configLanguage = map[string]bool{"JSON": true, "JSON with Comments": true, "JSON5": true, "TOML": true, "YAML": true,
		"MiniYAML": true, "INI": true, "XML": true, "EditorConfig": true, "Ignore List": true, "Git Config": true,
		"Git Attributes": true, "Dotenv": true, "Java Properties": true, "Nix": true}
	assetExt = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".avif": true,
		".ico": true, ".icns": true, ".bmp": true, ".tif": true, ".tiff": true, ".svg": true, ".psd": true, ".woff": true,
		".woff2": true, ".ttf": true, ".otf": true, ".eot": true, ".mp3": true, ".wav": true, ".ogg": true, ".flac": true,
		".mp4": true, ".webm": true, ".mov": true, ".pdf": true}
	dataExt = map[string]bool{".csv": true, ".tsv": true, ".jsonl": true, ".ndjson": true, ".parquet": true,
		".arrow": true, ".avro": true, ".sqlite": true, ".db": true, ".geojson": true, ".xlsx": true}
	// dartGenerated names the files Dart's usual code generators write (RFC 0070), whether or
	// not they keep the header go-enry knows.
	dartGenerated = regexp.MustCompile(`\.(g|freezed|mocks|pb)\.dart$`)
	sqlLanguage   = map[string]bool{"SQL": true, "PLpgSQL": true, "PLSQL": true, "TSQL": true, "SQLPL": true}
)

// Test runners: the language family a test file name belongs to, which is what picks the
// command that runs it (relevant_tests, `ahto check affected`).
const (
	RunnerGo     = "go"
	RunnerPython = "python"
	RunnerRust   = "rust"
	RunnerJS     = "js" // JavaScript and TypeScript
	RunnerJava   = "java"
	RunnerKotlin = "kotlin"
	RunnerCSharp = "csharp"
	RunnerC      = "c"
	RunnerCPP    = "cpp"
	RunnerSwift  = "swift"
	RunnerDart   = "dart"
)

// bareTestJS is a JS or TS test file named only test or tests (test.js, src/tests.ts): the
// folder-less convention of node:test and small packages. testPath and nonProductTest take
// it too, so there is one copy.
var bareTestJS = `(^|/)tests?` + JSExtRegexp

// testNames is the one table of test file names: per runner, the conventions that name a
// test file by its own name (not its folder), as a regexp without its trailing $.
var testNames = []struct {
	runner, pattern string
	re              *regexp.Regexp
}{
	{runner: RunnerGo, pattern: `_test\.go`},
	{runner: RunnerPython, pattern: `_test\.py|(^|/)test_[^/]*\.py`},
	{runner: RunnerJS, pattern: `\.(test|spec)` + JSExtRegexp + `|` + bareTestJS},
	{runner: RunnerJava, pattern: `Tests?` + ExtRegexp(JavaExts)},
	{runner: RunnerKotlin, pattern: `Tests?` + ExtRegexp(KotlinExts)},
	{runner: RunnerCSharp, pattern: `Tests?` + ExtRegexp(CSharpExts)},
	{runner: RunnerRust, pattern: `_test` + ExtRegexp(RustExts)},
	{runner: RunnerC, pattern: `_test\.c`},
	{runner: RunnerCPP, pattern: `_test\.(cc|cpp)`},
	{runner: RunnerSwift, pattern: `Tests?` + ExtRegexp(SwiftExts)},
	{runner: RunnerDart, pattern: `_test` + ExtRegexp(DartExts)},
}

// RustIntegrationTest is the name of a Rust integration test, tests/<file>.rs. It is a test by
// its folder, so TestFilePattern leaves it out; relevant_tests adds it for Rust trees.
var RustIntegrationTest = `(^|/)tests/[^/]+` + ExtRegexp(RustExts) + `$`

// TestFilePattern is every runner's file-name convention in one regexp (_test.go, test_x.py,
// x.test.ts, FooTests.java, _test.rs). The lake's isTest SQL and the self-review use it, so
// there is one list. IsTest(p, true) is wider (folders).
var TestFilePattern string

var testFile *regexp.Regexp

func init() {
	var all []string
	for i := range testNames {
		t := &testNames[i]
		t.re = regexp.MustCompile(`(` + t.pattern + `)$`)
		all = append(all, t.pattern)
	}
	TestFilePattern = `(` + strings.Join(all, "|") + `)$`
	testFile = regexp.MustCompile(TestFilePattern)
}

// RunnerPattern is the file-name regexp of one runner's test files, for SQL; "" for an
// unknown runner.
func RunnerPattern(runner string) string {
	for _, t := range testNames {
		if t.runner == runner {
			return t.re.String()
		}
	}
	return ""
}

// RunnerPatterns is the file-name regexp of the test files of any of the runners, for SQL.
func RunnerPatterns(runners ...string) string {
	var all []string
	for _, r := range runners {
		if p := RunnerPattern(r); p != "" {
			all = append(all, p)
		}
	}
	return strings.Join(all, "|")
}

// TestRunner says which runner the test file p belongs to, by its name, or "" when p is not
// a test file by its name.
func TestRunner(p string) string {
	for _, t := range testNames {
		if t.re.MatchString(p) {
			return t.runner
		}
	}
	return ""
}

// IsTest is the one answer to whether p is a test file. By name only (folders false) it is
// the file-name conventions of TestFilePattern; with folders it also takes go-enry's rules
// and the test folders (tests/, testdata/, fixtures/, e2e/ and the like), which is the role
// Test of Of.
func IsTest(p string, folders bool) bool {
	if testFile.MatchString(p) {
		return true
	}
	return folders && (enry.IsTest(p) || testPath.MatchString(p))
}

// VendorDir says whether p is inside a folder that holds someone else's copy of code:
// vendor, third_party, node_modules, Pods and the like. It is the narrow directory rule
// only; go-enry's wider linguist patterns (dist/, cache/, deps/, external/, debian/,
// minified files) are part of Of but not of this, for callers that must not drop a real
// project's own dist/ or deps/ folder.
func VendorDir(p string) bool { return vendorDir.MatchString(p) }

// Non-product reasons NonProduct returns: code that ships nothing of the project's own.
const (
	AsideTests    = "tests"    // test code, test data and fixtures
	AsideExamples = "examples" // examples, samples and demos
	AsideTooling  = "tooling"  // a code generator's or helper's own module (a "_gen" or "_asm" folder)
	AsideVendored = "vendored" // another project's copy
)

var (
	// nonProductTest is the narrow notion of a test file NonProduct needs: a test folder
	// or a test file name. Unlike the role's testPath it leaves out spec/ and fixtures/
	// folders on their own (app/spec/openapi.go and internal/fixtures/db.go ship); those
	// count only with a test file name or under a test folder.
	nonProductTest = regexp.MustCompile(testPathExpr("tests?|testdata|__tests__|__mocks__|e2e"))
	// examplePath: plural examples/ and samples/ folders anywhere, and a top-level
	// example, sample or demo folder. pkg/example/ and cmd/demo/ are real packages.
	examplePath = regexp.MustCompile(`(?i)((^|/)(examples|samples)/|^(example|sample|demos?)/)`)
	// toolingDir is a folder at the repository root whose name starts with an underscore
	// and a letter (the Go tool skips it), or Go's _asm and _gen generator modules at any
	// depth. src/_pytest/, pip's _internal/ and web/_next/ are shipped code.
	toolingDir = regexp.MustCompile(`(^|/)_(asm|gen)/|^_[A-Za-z][^/]*/`)
)

// NonProduct says why the file at p is not the project's product, or "" when it is: a
// test, a fixture, an example, a code generator's folder or a vendored copy. A finding
// there is real in the file but not a fault of what the project ships, so it is set aside
// rather than counted (RFC 0009). The rules are narrower than Of's: a path that could be
// shipped code stays graded.
func NonProduct(p string) string {
	switch {
	case VendorDir(p):
		return AsideVendored
	case nonProductTest.MatchString(p):
		return AsideTests
	case examplePath.MatchString(p):
		return AsideExamples
	case toolingDir.MatchString(p):
		return AsideTooling
	}
	return ""
}

// keyExt and keyName name key and certificate files: PEM, DER, PKCS#12 and Java stores by
// extension, OpenSSH private keys by name. No regexp: the scan asks this of every file.
var (
	keyExt  = map[string]bool{".pem": true, ".key": true, ".crt": true, ".cer": true, ".der": true, ".p12": true, ".pfx": true, ".jks": true}
	keyName = map[string]bool{"id_rsa": true, "id_dsa": true, "id_ecdsa": true, "id_ed25519": true}
)

// KeyFile says whether p is a key or certificate file.
func KeyFile(p string) bool {
	base := path.Base(p)
	if keyName[strings.ToLower(base)] {
		return true
	}
	i := strings.LastIndexByte(base, '.')
	return i >= 0 && len(base)-i <= 4 && keyExt[strings.ToLower(base[i:])]
}

// KeyFixture says whether the key or certificate at p is a test fixture by its path alone:
// it sits under testdata/, fixtures/ or another test path the role knows. A key the path does
// not give away may still be one a test in the same folder reads: the scan checks that (see
// query.ScanCode). It returns AsideTests or "". It asks IsTest with folders, wider than the test rules
// of NonProduct, on purpose: a key file has no code to be shipped, so any test path makes it
// a fixture, where a source file on the same path would stay graded.
func KeyFixture(p string) string {
	if KeyFile(p) && (IsTest(p, true) || keyFixtureDir.MatchString(p)) {
		return AsideTests
	}
	return ""
}

// keyFixtureDir is the one list of folders that make a key or certificate a fixture and
// nothing else: the kernel's selftests/ and kselftest/ (tools/testing/selftests/sgx/sign_key.pem),
// testing/ (tools/testing/...), and the testsuite/, unittests/ and testcases/ folders of big C
// trees. It is not part of testPath or nonProductTest: golang/go's src/testing/ is shipped code
// and a source file there stays graded.
var keyFixtureDir = regexp.MustCompile(`(?i)(^|/)(selftests?|kselftests?|testing|testsuites?|unit-?tests?|testcases?)/`)

// Of is the role of the file at p (a path from the repository root, slash separated)
// whose go-enry language is language ("" when none) and whose content go-enry called
// generated. The first rule that holds wins, in the order of Roles.
func Of(p, language string, generated bool) string {
	base := path.Base(p)
	ext := strings.ToLower(path.Ext(base))
	typ := enry.GetLanguageType(language)
	switch {
	case VendorDir(p):
		return Vendor
	case generated || dartGenerated.MatchString(p):
		return Generated
	case ciPath.MatchString(p):
		return CI
	case IsTest(p, true):
		return Test
	case enry.IsVendor(p) && !enry.IsDotFile(p) && !strings.HasPrefix(p, ".github/"):
		// go-enry's vendor rules also match .github/, testdata/ and dotfiles; those
		// are placed by the rules above and below, the rest (minified copies,
		// well-known libraries) are vendored.
		return Vendor
	case buildName.MatchString(base) || buildLanguage[language]:
		return Build
	case deployLanguage[language] || deployPath.MatchString(p) && !assetExt[ext]:
		return Deploy
	case configName.MatchString(base):
		return Config
	case docsName.MatchString(base) || enry.IsDocumentation(p) || typ == enry.Prose:
		return Docs
	case assetExt[ext]:
		return Asset
	case configLanguage[language] || enry.IsDotFile(p):
		return Config
	case dataExt[ext] || typ == enry.Data && !sqlLanguage[language]:
		return Data
	case typ == enry.Programming || typ == enry.Markup || sqlLanguage[language]:
		return Code
	}
	return Other
}

// JSExts are the extensions of JavaScript and TypeScript source, the one list the SQL rules
// (relevant_tests imports and tests), the security scan and the parser's language table are
// held to (a test in src/parse fails when they differ).
var JSExts = []string{".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts"}

// The other test-bearing languages the relevant_tests SQL names by extension. C# and Kotlin
// are not parsed, so only the others are checked against the parser's table. PythonExts is
// .py alone: the SQL runs pytest on a source file, not on a .pyi stub.
var (
	CSharpExts = []string{".cs"}
	JavaExts   = []string{".java"}
	KotlinExts = []string{".kt"}
	JVMExts    = append(append([]string{}, JavaExts...), KotlinExts...)
	GoExts     = []string{".go"}
	PythonExts = []string{".py"}
	RustExts   = []string{".rs"}
	SwiftExts  = []string{".swift"}
	DartExts   = []string{".dart"}
)

// ExtsSQL is a language's extensions as the body of an SQL IN list: '.js', '.jsx', ...
func ExtsSQL(exts []string) string { return "'" + strings.Join(exts, "', '") + "'" }

// EndsWith is the SQL test that a path column ends in one of a language's extensions
// (RustExts and the others). For one extension it is a plain ends_with.
func EndsWith(col string, exts []string) string {
	a := make([]string, len(exts))
	for i, e := range exts {
		a[i] = "ends_with(" + col + ", '" + e + "')"
	}
	if len(a) == 1 {
		return a[0]
	}
	return "(" + strings.Join(a, " OR ") + ")"
}

// ExtRegexp is a language's extensions as a regexp alternation with no anchor: \.(js|jsx|...).
// Every hand-written pattern that names a language by extension is built from it.
func ExtRegexp(exts []string) string {
	a := make([]string, len(exts))
	for i, e := range exts {
		a[i] = regexp.QuoteMeta(strings.TrimPrefix(e, "."))
	}
	return `\.(` + strings.Join(a, "|") + `)`
}

// JSExtsSQL is JSExts as the body of an SQL IN list.
var JSExtsSQL = ExtsSQL(JSExts)

// JSExtRegexp is JSExts as a regexp, \.(js|jsx|...), without an anchor.
var JSExtRegexp = ExtRegexp(JSExts)

// JSConfigExts are the extensions a JavaScript or TypeScript tool config file takes
// (vitest.config.ts, jest.config.cjs): the script extensions without JSX, which a config
// never uses. JSONConfigExts adds .json for jest.config.json.
var (
	JSConfigExts     = []string{".js", ".ts", ".mjs", ".cjs", ".mts", ".cts"}
	JSONConfigExts   = append(append([]string{}, JSConfigExts...), ".json")
	JSConfigRegexp   = ExtRegexp(JSConfigExts)
	JSONConfigRegexp = ExtRegexp(JSONConfigExts)
)

// testPathExpr is the one test-path pattern: the folders alternation dirs, then the test file names.
// testPath and nonProductTest differ only in dirs.
func testPathExpr(dirs string) string {
	return `(?i)((^|/)(` + dirs + `)/|` +
		`(^|/)[^/]+[._-](test|spec)s?\.[a-z0-9]+$|(^|/)test_[^/]+\.py$|(^|/)conftest\.py$|(^|/)tests\.(rs|py)$|` + bareTestJS + `$)`
}
