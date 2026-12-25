package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/config"
)

// The root .env.example names every AHTO_ variable the code reads, so a person can find one
// without reading the source. This test keeps it equal to the code, in both directions:
//   - every AHTO_ name Go code reads (a setting of Settings, which is a variable through
//     config.Env, a literal such as "AHTO_WRITE_TOKEN", or EnvPrefix + "NAME") is in the
//     file, unless envExampleInternal says why not;
//   - every AHTO_ name in the file is read by something: a setting, Go code, or a script,
//     compose file, chart, workflow, mise task or the UI build.

// envExampleInternal are names Go code holds that a person never sets: ahto sets them for
// a child process or reads its own. A name here that no code holds fails the test.
var envExampleInternal = map[string]string{
	"AHTO_AGENT_RUN":      "ahto sets it in a coding agent's environment, so the agent does not start agents",
	"AHTO_RESTARTED_AT":   "ahto sets it for the process that replaces it after a restart",
	"AHTO_PROBE_CACHE":    "set by the debugger's go build toolexec wrapper (src/debug/rewrite/toolexec)",
	"AHTO_PROBE_MODULE":   "set by the debugger's go build toolexec wrapper",
	"AHTO_PROBE_PACKAGES": "set by the debugger's go build toolexec wrapper",
	"AHTO_SANDBOX_HOLD":   "ahto hands it from the gate of one sandboxed run to that run's launcher",
	"AHTO_AGENTS_":        "prefix of AHTO_AGENTS_<NAME>_API_KEY, which the example names once",
	"AHTO_MCP_":           "prefix of the header variables ahto hands the Codex agent",
}

var (
	envNameRe    = regexp.MustCompile(`^AHTO_[A-Z0-9]+(?:_[A-Z0-9]+)*$`)
	envSuffixRe  = regexp.MustCompile(`^[A-Z0-9]+(?:_[A-Z0-9]+)*$`)
	envExampleRe = regexp.MustCompile(`(?m)^#?[ \t]*(AHTO_[A-Z0-9]+(?:_[A-Z0-9]+)*)=`)
	envTextRe    = regexp.MustCompile(`\bAHTO_[A-Z0-9]+(?:_[A-Z0-9]+)*`)
	// builtinAgent is a built-in agent other than claude: its keys are the same as claude's,
	// and the example lists the claude block once.
	builtinAgent = regexp.MustCompile(`^AHTO_AGENTS_(CODEX|GROK|MISTRAL|OLLAMA|DEEPSEEK)_`)
)

// envNames are the AHTO_ names the Go code of cli, src and entrypoint holds, outside tests
// and test fixtures: whole string literals, and a prefix variable plus a literal.
func envNames(t *testing.T, root string) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	fset := token.NewFileSet()
	for _, dir := range []string{"cli", "src", "entrypoint"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			lit := func(e ast.Expr) (string, bool) {
				b, ok := e.(*ast.BasicLit)
				if !ok || b.Kind != token.STRING {
					return "", false
				}
				s, err := strconv.Unquote(b.Value)
				return s, err == nil
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if s, ok := lit(n); ok && strings.HasPrefix(s, "AHTO_") && (envNameRe.MatchString(s) || (strings.HasSuffix(s, "_") && s != "AHTO_")) {
						names[s] = true
					}
				case *ast.BinaryExpr:
					// EnvPrefix + "NAME", p + "NAME" and o.EnvPrefix + "NAME": a prefix variable.
					s, ok := lit(n.Y)
					if !ok || n.Op != token.ADD || !envSuffixRe.MatchString(s) {
						return true
					}
					switch x := n.X.(type) {
					case *ast.Ident:
						if x.Name == "EnvPrefix" || x.Name == "p" || x.Name == "prefix" {
							names["AHTO_"+s] = true
						}
					case *ast.SelectorExpr:
						if x.Sel.Name == "EnvPrefix" {
							names["AHTO_"+s] = true
						}
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// Every setting is a variable too: config.Env reads AHTO_ plus the key in capitals.
	for _, f := range config.Fields[Settings]() {
		names["AHTO_"+strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(f.Key()))] = true
	}
	return names
}

// textNames are the AHTO_ names the files outside Go name: scripts, compose, charts,
// workflows, mise tasks and the UI build. The example may name one of these.
func textNames(t *testing.T, root string) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	for _, p := range []string{"scripts", "deploy", "compose.yaml", "mise.toml", ".github/workflows", filepath.Join("ui", "app", "vite.config.ts")} {
		err := filepath.WalkDir(filepath.Join(root, p), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, n := range envTextRe.FindAllString(string(b), -1) {
				names[n] = true
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return names
}

func TestEnvExampleMatchesCode(t *testing.T) {
	root := ".."
	raw, err := os.ReadFile(filepath.Join(root, ".env.example"))
	if err != nil {
		t.Fatal(err)
	}
	example := map[string]bool{}
	for _, m := range envExampleRe.FindAllStringSubmatch(string(raw), -1) {
		if example[m[1]] {
			t.Errorf(".env.example names %s twice", m[1])
		}
		example[m[1]] = true
	}
	code, text := envNames(t, root), textNames(t, root)

	// The code holds the six built-in agents' keys; the example lists the claude block once.
	norm := func(n string) string { return builtinAgent.ReplaceAllString(n, "AHTO_AGENTS_CLAUDE_") }
	var missing []string
	for n := range code {
		if _, internal := envExampleInternal[n]; internal || example[norm(n)] {
			continue
		}
		missing = append(missing, n)
	}
	for n := range envExampleInternal {
		if !code[n] {
			t.Errorf("envExampleInternal lists %s, which no Go code holds: remove it", n)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("Go code reads these names and .env.example lacks them: add each with one comment line, or list it in envExampleInternal with the reason:\n  %s", strings.Join(missing, "\n  "))
	}

	normCode := map[string]bool{}
	for n := range code {
		normCode[norm(n)] = true
	}
	var dead []string
	for n := range example {
		if !normCode[n] && !text[n] {
			dead = append(dead, n)
		}
	}
	sort.Strings(dead)
	if len(dead) > 0 {
		t.Errorf(".env.example names these, and no Go code, script, chart, workflow or doc reads them: remove them:\n  %s", strings.Join(dead, "\n  "))
	}
}
