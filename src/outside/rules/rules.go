// Package rules judges a change from outside the project by the table of atlas/rfc/0075
// section 3. It only reads texts: it opens no file, no network and runs nothing. It is
// built into the module src/outside/module, from main's own source, by `ahto check outside`.
package rules

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/internal/words"
)

// The levels of a finding.
const (
	Look = "look"
	Stop = "stop"
)

// The rules. Names lists them for the command, which prints no other name.
const (
	RunsUnasked  = "runs-unasked"
	Agents       = "agent-instructions"
	Fetched      = "what-is-fetched"
	Elsewhere    = "runs-elsewhere"
	Generated    = "generated-or-binary"
	GitFiles     = "git-settings"
	Hidden       = "hidden-characters"
	LookAlike    = "look-alike-letters"
	SameName     = "same-name-other-case"
	Mode         = "link-submodule-or-executable"
	NewReach     = "new-reach"
	BuildTags    = "build-for-some-places"
	TrustCode    = "trust-code"
	DocCommands  = "commands-to-copy"
	SpeaksToTool = "speaks-to-an-agent"
	LongLine     = "long-or-pushed-aside-line"
	WeakerTest   = "test-expects-less"
	Wider        = "wider-than-title"
	Itself       = "the-card-itself"
	// CannotTell is no sign: a text was not read to its end. It is not one of Names.
	CannotTell = "cannot-tell"
)

// Names is every rule.
var Names = []string{
	RunsUnasked, Agents, Fetched, Elsewhere, Generated, GitFiles, Hidden, LookAlike, SameName, Mode,
	NewReach, BuildTags, TrustCode, DocCommands, SpeaksToTool, LongLine, WeakerTest, Wider, Itself,
}

// File is one changed file. Old is empty for an added file, New for a removed one.
type File struct {
	Path, Previous, Status string
	OldMode, NewMode       string
	Old, New               []byte
	// Unread says that the texts were not given: the path and the modes are judged alone.
	Unread bool
}

// Change is what Judge reads.
type Change struct {
	// Gate matches the paths of the check files (scripts/gate-files.sh of the same commit).
	Gate  string
	Title string
	// Main is every path on main.
	Main  []string
	Files []File
}

// Finding is one sign: the index of its file and the first line of it, 0 for the whole file.
type Finding struct {
	Rule  string `json:"rule"`
	Level string `json:"level"`
	File  int    `json:"file"`
	Line  int    `json:"line"`
}

// Judge returns the signs of a change, one of each rule per file at most.
func Judge(c Change) ([]Finding, error) {
	gate, err := regexp.Compile(c.Gate)
	if err != nil {
		return nil, err
	}
	names := map[string]map[string]bool{} // a path in lower case to its spellings
	name := func(p string) {
		low := strings.ToLower(p)
		if names[low] == nil {
			names[low] = map[string]bool{}
		}
		names[low][p] = true
	}
	for _, p := range c.Main {
		for ; p != "." && p != "/"; p = path.Dir(p) {
			name(p)
		}
	}
	for _, f := range c.Files {
		if f.Status != "removed" {
			for p := f.Path; p != "." && p != "/"; p = path.Dir(p) {
				name(p)
			}
		}
	}
	declared := declaredNames(c.Files)
	var out []Finding
	seen := map[[2]string]int{} // a rule and a file to its finding
	wider := false
	for i, f := range c.Files {
		add := func(rule, level string, line int) {
			k := [2]string{rule, strconv.Itoa(i)}
			switch at, ok := seen[k]; {
			case !ok:
				seen[k] = len(out)
				out = append(out, Finding{Rule: rule, Level: level, File: i, Line: line})
			case level == Stop && out[at].Level == Look:
				out[at].Level, out[at].Line = level, line
			}
		}
		paths := []string{f.Path}
		if f.Previous != "" {
			paths = append(paths, f.Previous)
		}
		for _, p := range paths {
			pathSigns(p, gate, add)
		}
		if f.Status != "removed" {
			for p := f.Path; p != "." && p != "/"; p = path.Dir(p) {
				if len(names[strings.ToLower(p)]) > 1 {
					add(SameName, Stop, 0)
				}
			}
		}
		switch {
		case f.NewMode == "120000" || f.NewMode == "160000":
			add(Mode, Stop, 0)
		case f.NewMode == "100755" && f.OldMode != "100755":
			add(Mode, Stop, 0)
		}
		if !wider && widerThan(c.Title, f.Path) {
			wider = true
			add(Wider, Look, 0)
		}
		switch {
		case f.Unread:
		case binary(f.New):
			add(Generated, Stop, 0)
		default:
			readText(f, declared[path.Dir(f.Path)], add)
		}
	}
	return out, nil
}

type adder func(rule, level string, line int)

// readText keeps a panic on one file's text from losing the signs of the others.
func readText(f File, declared map[string]bool, add adder) {
	defer func() {
		if recover() != nil {
			add(CannotTell, Look, 0)
		}
	}()
	textSigns(f, declared, add)
}

var (
	// The folders and files that agents and editors read their instructions and settings from.
	agentDirs = []string{
		".claude", ".agents", ".ahto", ".cursor", ".gemini", ".codex", ".grok", ".windsurf", ".roo", ".kiro", ".junie",
		".continue", ".clinerules", ".amazonq", ".augment", ".trae", ".qwen", ".opencode", ".openhands", ".devin",
		".factory", ".crush", ".aiassistant", "skills",
	}
	agentFiles = []string{
		".mcp.json", "mcp.json", ".claude.json", "settings.local.json", ".cursorrules", ".windsurfrules", ".clinerules", ".roorules",
		".goosehints", ".rules", "copilot-instructions.md", ".aider.conf.yml", "opencode.json", "opencode.jsonc",
	}
	// agentPage is an instruction file also in its local and override forms.
	agentPage = regexp.MustCompile(`^(claude|agents?|gemini|qwen|crush|warp)(\.[a-z0-9_\-]+)*\.md$`)
	packages  = []string{
		"go.mod", "go.sum", "go.work", "go.work.sum", "go.env", "package.json", "package-lock.json", "npm-shrinkwrap.json",
		"yarn.lock", "pnpm-lock.yaml", "pnpm-workspace.yaml", "bun.lock", "bun.lockb", "cargo.toml", "cargo.lock",
		"pyproject.toml", "uv.lock", "poetry.lock", "pipfile", "pipfile.lock", "gemfile", "gemfile.lock",
		".npmrc", ".pnpmfile.cjs", ".gitmodules", ".yarnrc", ".yarnrc.yml", "bunfig.toml", "pip.conf",
	}
	// The files and folders a build, a test run or an editor runs on its own.
	runsFiles = []string{
		"build.rs", ".envrc", "conftest.py", "setup.py", "noxfile.py", "tox.ini", "sitecustomize.py", "usercustomize.py",
		"makefile", "gnumakefile", "justfile", "taskfile.yml", "taskfile.yaml", "lefthook.yml", ".pre-commit-config.yaml",
		"flake.nix", ".goreleaser.yml", ".goreleaser.yaml", "mise.toml", ".mise.toml", ".tool-versions",
	}
	runsDirs = []string{".vscode", ".idea", ".zed", ".devcontainer", ".githooks", ".husky", "githooks", "hooks.d", ".mise", "mise-tasks"}
	// compiled are the endings of what the go tool compiles or links beside a package.
	compiled = []string{".s", ".asm", ".c", ".cc", ".cpp", ".cxx", ".m", ".mm", ".h", ".hh", ".hpp", ".hxx", ".f", ".f90", ".swig", ".swigcxx", ".syso"}
	// followedDirs and followedFiles are where AGENTS.md sends an agent for what to do.
	followedDirs  = []string{"atlas/roles/"}
	followedFiles = []string{"contributing.md", "credentials.md", "atlas/readme.md"}
	// itself is what makes the card: after a merge it is main's.
	itself     = []string{"src/outside/", "src/internal/words/", "src/function/guest/", "src/function/wasmbuild/", "cli/check_outside.go", "src/forge/outside.go"}
	runsConfig = regexp.MustCompile(`(\.config|^gulpfile|^gruntfile|^\.eslintrc|^\.prettierrc|^\.babelrc)\.(js|cjs|mjs|ts|mts|cts)$|\.(mk|pth)$`)

	// The names Go reads at the end of a file's name as a platform.
	platforms = strings.Fields("aix android darwin dragonfly freebsd illumos ios js linux netbsd openbsd plan9 solaris wasip1 windows unix " +
		"386 amd64 arm arm64 loong64 mips mipsle mips64 mips64le ppc64 ppc64le riscv64 s390x wasm")
)

// platformName reports a Go file whose name limits where it is built.
func platformName(base string) bool {
	if !strings.HasSuffix(base, ".go") {
		return false
	}
	name, _, _ := strings.Cut(base, ".")
	words := strings.Split(strings.TrimSuffix(name, "_test"), "_")
	return len(words) > 1 && slices.Contains(platforms, words[len(words)-1])
}

func pathSigns(p string, gate *regexp.Regexp, add adder) {
	low := strings.ToLower(p)
	base := path.Base(low)
	segs := strings.Split(low, "/")
	dirs := segs[:len(segs)-1]
	in := func(d ...string) bool {
		return slices.ContainsFunc(dirs, func(s string) bool { return slices.Contains(d, s) })
	}
	if gate.MatchString(p) || slices.Contains(runsFiles, base) || runsConfig.MatchString(base) || in(runsDirs...) || strings.Contains(low, "git/hooks/") {
		add(RunsUnasked, Stop, 0)
	}
	if slices.Contains(compiled, path.Ext(base)) {
		add(RunsUnasked, Stop, 0)
	}
	if platformName(base) {
		add(BuildTags, Look, 0)
	}
	under := func(of []string) bool {
		return slices.ContainsFunc(of, func(s string) bool { return strings.HasPrefix(low, s) })
	}
	if under(itself) {
		add(Itself, Stop, 0)
	}
	if strings.HasPrefix(base, "tsconfig") && strings.HasSuffix(base, ".json") {
		add(Fetched, Look, 0)
	}
	if base == ".dockerignore" {
		add(Elsewhere, Look, 0)
	}
	if under(followedDirs) || slices.Contains(followedFiles, low) || slices.Contains(agentFiles, base) || agentPage.MatchString(base) || in(agentDirs...) {
		add(Agents, Stop, 0)
	}
	if slices.Contains(packages, base) || in("third_party", "vendor") || strings.HasPrefix(base, "rust-toolchain") ||
		strings.HasSuffix(low, ".cargo/config.toml") || strings.HasSuffix(low, ".cargo/config") || (strings.HasPrefix(base, "requirements") && strings.HasSuffix(base, ".txt")) {
		add(Fetched, Stop, 0)
	}
	if base == "dockerfile" || base == "containerfile" || strings.HasPrefix(base, "dockerfile.") || strings.HasSuffix(base, ".dockerfile") ||
		((strings.HasPrefix(base, "compose") || strings.HasPrefix(base, "docker-compose")) && (strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml"))) ||
		in("deploy", "migrations") {
		add(Elsewhere, Stop, 0)
	}
	if strings.HasPrefix(low, "sdk/") || strings.HasPrefix(low, "ui/app/src/gen/") || strings.HasSuffix(base, ".pb.go") ||
		strings.HasSuffix(base, ".binpb") || strings.HasSuffix(base, ".wasm") {
		add(Generated, Stop, 0)
	}
	if base == ".gitattributes" || base == ".gitignore" || base == ".gitleaksignore" {
		add(GitFiles, Stop, 0)
	}
	if strings.IndexFunc(p, words.Hidden) >= 0 || strings.ContainsAny(p, "\n\r\t") {
		add(Hidden, Stop, 0)
	}
	if strings.IndexFunc(p, func(r rune) bool { return r >= utf8.RuneSelf && unicode.IsLetter(r) }) >= 0 {
		add(LookAlike, Stop, 0)
	}
	if isCode(low) && slices.ContainsFunc(pathWords(p), func(w string) bool { return slices.Contains(trustWords, w) }) {
		add(TrustCode, Look, 0)
	}
}

var trustWords = []string{
	"auth", "authn", "authz", "oidc", "oauth", "sign", "signin", "signing", "signature", "cosign", "trust", "token", "tokens",
	"update", "upgrade", "secret", "secrets", "crypto", "identity", "login", "session", "password", "credential", "credentials",
	"access", "policy", "policies", "permission", "permissions", "grant", "grants", "guard", "guards", "gate", "gates", "writegate", "verify",
	"invite", "invites", "member", "members", "share", "shares", "origin", "origins", "cors", "sandbox", "secscan",
}

// pathWords cuts a path into its words, at separators and where camel case starts one.
func pathWords(p string) []string {
	var b strings.Builder
	prev := ' '
	for _, r := range p {
		if unicode.IsUpper(r) && unicode.IsLower(prev) {
			b.WriteByte(' ')
		}
		prev = r
		b.WriteRune(unicode.ToLower(r))
	}
	return strings.FieldsFunc(b.String(), func(r rune) bool { return !unicode.IsLetter(r) })
}

func isDoc(p string) bool {
	switch path.Ext(strings.ToLower(p)) {
	case ".md", ".rst", ".adoc", ".txt":
		return true
	}
	return false
}

func isCode(p string) bool { return !isDoc(p) && !strings.HasSuffix(strings.ToLower(p), ".svg") }

// isTest reports a file that only a test run reads. For Go that is Go's own rule: a name
// ending in _test.go, or a folder testdata.
func isTest(p string) bool {
	low := strings.ToLower(p)
	base := path.Base(low)
	if strings.HasSuffix(base, ".go") {
		return strings.HasSuffix(p, "_test.go") || strings.HasPrefix(p, "testdata/") || strings.Contains(p, "/testdata/")
	}
	return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") ||
		(strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py")) || strings.HasSuffix(base, "_test.py") ||
		strings.HasPrefix(low, "tests/") || strings.Contains(low, "/tests/") || strings.Contains(low, "/testdata/")
}

var titleArea = regexp.MustCompile(`^([a-z]+)(\(([^)]*)\))?!?:`)

// widerThan reports a file of a kind the title's area does not name: a title of docs or
// tests alone, or of the area ui.
func widerThan(title, p string) bool {
	m := titleArea.FindStringSubmatch(strings.ToLower(title))
	if m == nil {
		return false
	}
	switch {
	case m[1] == "docs":
		return !isDoc(p)
	case m[1] == "test":
		return !isTest(p)
	case m[1] == "ui" || m[3] == "ui":
		return !strings.HasPrefix(p, "ui/") && !isDoc(p)
	}
	return false
}

func binary(b []byte) bool {
	return !utf8.Valid(b) || slices.Contains(b, 0)
}

func lines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n"), "\n")
}

// diff is the lines of new that old does not have as often (numbered from 1), and the lines
// of old that new does not.
func diff(old, neu []string) (added map[int]string, removed []string) {
	have := map[string]int{}
	for _, l := range old {
		have[l]++
	}
	added = map[int]string{}
	for i, l := range neu {
		if have[l] > 0 {
			have[l]--
			continue
		}
		added[i+1] = l
	}
	for _, l := range old {
		if have[l] > 0 {
			have[l]--
			removed = append(removed, l)
		}
	}
	return added, removed
}
