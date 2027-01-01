package source

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// The agent built-ins against the git commands an agent runs for the same answer, on one
// generated repository (RFC 0042). The ahto arm calls the built-in itself, past the
// answer cache, so it measures the query; the warm arm calls it the way an agent does,
// through FunctionService.Call at HEAD, and gets the cached answer. Run with mise run
// bench:agent; add -cpuprofile or -memprofile to see where the time goes.

const (
	benchPkgs    = 20   // packages, each with benchFiles files
	benchFiles   = 5    // files per package
	benchFuncs   = 8    // functions per file
	benchCommits = 1500 // commits after the first, each changing one to three files
)

// benchTarget is the function the explain arms ask about: in the first file, called from
// every package, and changed by about one commit in fifty.
const benchTarget, benchTargetPath = "F0_0_0", "p0/f0.go"

// benchFileFuncs are git grep's patterns for every function in the target's file.
var benchFileFuncs = func() []string {
	var e []string
	for k := range benchFuncs {
		e = append(e, "-e", fmt.Sprintf("F0_0_%d", k))
	}
	return e
}()

// benchRepo writes the generated repository with git fast-import and answers its path.
// Every function calls the target, so callers and references are many; a commit
// changes one function's body or signature in each file it touches, and one in ten
// names a CVE.
func benchRepo(b testing.TB) string {
	b.Helper()
	w := gittest.Init(b)
	rng := rand.New(rand.NewPCG(1, 2))
	ver := make([][]int, benchPkgs*benchFiles) // ver[file][func], bumped on each change
	for i := range ver {
		ver[i] = make([]int, benchFuncs)
	}
	path := func(f int) string { return fmt.Sprintf("p%d/f%d.go", f/benchFiles, f%benchFiles) }
	src := func(f int) []byte {
		var s strings.Builder
		fmt.Fprintf(&s, "package p%d\n\n", f/benchFiles)
		if f/benchFiles != 0 {
			s.WriteString("import \"example.com/m/p0\"\n\n")
		}
		call := "p0." + benchTarget
		if f/benchFiles == 0 {
			call = benchTarget
		}
		for k := range benchFuncs {
			v := ver[f][k]
			args := "x int"
			if v%3 == 2 {
				args = "x, y int"
			}
			fmt.Fprintf(&s, "// F%d_%d_%d does step %d.\nfunc F%d_%d_%d(%s) int {\n\treturn %d + x\n}\n\n",
				f/benchFiles, f%benchFiles, k, v, f/benchFiles, f%benchFiles, k, args, v)
		}
		fmt.Fprintf(&s, "func use%d() int { return %s(1) }\n", f%benchFiles, call)
		return []byte(s.String())
	}
	var in bytes.Buffer
	commit := func(n int, msg string, files []int) {
		fmt.Fprintf(&in, "commit refs/heads/main\nmark :%d\ncommitter dev%d <dev%d@example.com> %d +0000\ndata %d\n%s\n",
			n+1, n%7, n%7, 1767225600+n*600, len(msg), msg)
		if n > 0 {
			fmt.Fprintf(&in, "from :%d\n", n)
		}
		for _, f := range files {
			c := src(f)
			fmt.Fprintf(&in, "M 100644 inline %s\ndata %d\n%s\n", path(f), len(c), c)
		}
	}
	all := make([]int, len(ver))
	for i := range all {
		all[i] = i
	}
	mod := "module example.com/m\n\ngo 1.24\n"
	fmt.Fprintf(&in, "commit refs/heads/main\nmark :1\ncommitter dev0 <dev0@example.com> 1767225600 +0000\ndata 4\nseed\nM 100644 inline go.mod\ndata %d\n%s\n", len(mod), mod)
	for _, f := range all {
		c := src(f)
		fmt.Fprintf(&in, "M 100644 inline %s\ndata %d\n%s\n", path(f), len(c), c)
	}
	tst := "package p0\n\nimport \"testing\"\n\nfunc TestTarget(t *testing.T) { _ = " + benchTarget + "(1) }\n"
	fmt.Fprintf(&in, "M 100644 inline p0/f0_test.go\ndata %d\n%s\n", len(tst), tst) // a test for relevant_tests
	for n := 1; n <= benchCommits; n++ {
		files := []int{rng.IntN(len(ver))}
		for range rng.IntN(3) {
			files = append(files, rng.IntN(len(ver)))
		}
		if n%50 == 0 {
			files[0] = 0 // the target's file
		}
		slices.Sort(files)
		files = slices.Compact(files)
		for _, f := range files {
			k := rng.IntN(benchFuncs)
			if f == 0 && n%50 == 0 {
				k = 0
			}
			ver[f][k]++
		}
		msg := fmt.Sprintf("change %d", n)
		if n%10 == 0 {
			msg = fmt.Sprintf("fix CVE-2026-%04d in step %d", n, n)
		}
		commit(n, msg, files)
	}
	cmd := exec.CommandContext(b.Context(), "git", "fast-import", "--quiet")
	cmd.Dir, cmd.Stdin = w, &in
	if out, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("fast-import: %v: %s", err, out)
	}
	gittest.Git(b, w, "reset", "-q", "--hard", "main")
	gittest.Git(b, w, "tag", "v1.0.0") // the crawl reads tags
	return w
}

// benchServer crawls and parses w into a lake and answers the source server and its one
// repository's id. set changes the settings first.
func benchServer(b testing.TB, w string, set ...func(*lake.Settings)) (*Server, string) {
	b.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(b.TempDir(), "lake")
	for _, f := range set {
		f(&s)
	}
	crawlParsed(b, s, w)
	srv, err := New(s, "bench", zerolog.Nop())
	if err != nil {
		b.Fatal(err)
	}
	srv.Start()
	<-srv.Warmed() // Start gates a cold repository (#1422); the fixture reads the lake
	b.Cleanup(func() { _ = srv.Close() })
	repos, err := srv.ListRepositories(b.Context(), &sourcev1.ListRepositoriesRequest{})
	if err != nil || len(repos.GetRepositories()) != 1 {
		b.Fatalf("repositories: %v %v", repos, err)
	}
	return srv, repos.GetRepositories()[0].GetId()
}

// benchBuiltin calls the built-in name once with the defaults of its params under args
// and answers its row count, reading every batch as the MCP answer does.
func benchBuiltin(b *testing.B, bs []function.Builtin, repository, name string, args map[string]string) int64 {
	i := slices.IndexFunc(bs, func(x function.Builtin) bool { return x.Name == name })
	if i < 0 {
		b.Fatalf("no built-in %s", name)
	}
	call := function.BuiltinCall{Repository: repository, Args: map[string]string{}}
	for _, p := range bs[i].Params {
		call.Args[p.Name] = p.Default
	}
	for k, v := range args {
		call.Args[k] = v
	}
	rr, err := bs[i].Run(b.Context(), call)
	if err != nil {
		b.Fatal(err)
	}
	defer rr.Release()
	var n int64
	for rr.Next() {
		n += rr.RecordBatch().NumRows()
	}
	if err := rr.Err(); err != nil {
		b.Fatal(err)
	}
	return n
}

// benchFunctions is the function server an agent's call goes through, over srv's
// built-ins, resolving HEAD the way the node does.
func benchFunctions(b testing.TB, srv *Server) *function.Server {
	b.Helper()
	fns, err := function.NewServer(function.ServerOptions{Dir: b.TempDir(), Resolve: srv.FunctionResolve(), Builtins: srv.Builtins(), Logger: zerolog.Nop()})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = fns.Close(context.WithoutCancel(b.Context())) })
	return fns
}

// benchCall calls the built-in name at HEAD through fns and fails unless the answer came
// from the cache with rows in it.
func benchCall(b *testing.B, fns *function.Server, repository, name string, args map[string]string) {
	out, err := fns.Call(b.Context(), &functionv1.CallRequest{Name: name, Repository: repository, Args: args})
	if err != nil {
		b.Fatal(err)
	}
	if !out.GetCached() || out.GetRows().GetRows() == 0 {
		b.Fatalf("%s: cached %v, %d rows", name, out.GetCached(), out.GetRows().GetRows())
	}
}

// benchGit runs git in w and answers its output's length.
func benchGit(b *testing.B, w string, args ...string) int {
	cmd := exec.CommandContext(b.Context(), "git", args...) //nolint:gosec // fixed arguments from the benchmark
	cmd.Dir = w
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		b.Fatalf("git %s: %v: %s", args[0], err, stderr.Bytes())
	}
	return len(out)
}

// benchArms runs the built-in name three ways: "ahto" calls it straight (no cache),
// "warm" calls it through the function server's cache, and "git" runs git doing the
// same work. The straight call must answer at least minRows rows.
func benchArms(b *testing.B, name string, args map[string]string, minRows int64, git func(b *testing.B, w string)) {
	benchArmsAt(b, benchRepo(b), name, args, minRows, git)
}

// benchArmsAt is benchArms on the generated repository w.
func benchArmsAt(b *testing.B, w, name string, args map[string]string, minRows int64, git func(b *testing.B, w string)) {
	srv, repo := benchServer(b, w)
	bs := srv.Builtins()
	b.Run("ahto", func(b *testing.B) {
		// A not_found answer is one row, so minRows above 1 proves the target was found.
		if n := benchBuiltin(b, bs, repo, name, args); n < minRows {
			b.Fatalf("%s answered %d rows, want at least %d", name, n, minRows)
		}
		b.ReportAllocs()
		for b.Loop() {
			benchBuiltin(b, bs, repo, name, args)
		}
	})
	b.Run("warm", func(b *testing.B) {
		fns := benchFunctions(b, srv)
		if _, err := fns.Call(b.Context(), &functionv1.CallRequest{Name: name, Repository: repo, Args: args}); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			benchCall(b, fns, repo, name, args)
		}
	})
	b.Run("git", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			git(b, w)
		}
	})
}

// BenchmarkAgentExplain is explain_symbol on the target against git doing the same:
// the function's history (log -L), its references (grep -w), the files changed in the
// commits that changed it (show --name-only) and the CVEs among them (log --grep).
func BenchmarkAgentExplain(b *testing.B) {
	benchArms(b, "explain_symbol", map[string]string{"name": benchTarget}, 3, func(b *testing.B, w string) {
		oids := strings.Fields(gittest.Git(b, w, "log", "--no-merges", "-s", "--format=%H", "-L", ":"+benchTarget+":"+benchTargetPath))
		benchGit(b, w, "grep", "-n", "-w", benchTarget)
		benchGit(b, w, append([]string{"show", "--name-only", "--format=%H"}, oids...)...)
		benchGit(b, w, append([]string{"log", "--no-walk", "--format=%H %s", "--grep=CVE-", "--grep=GHSA-"}, oids...)...)
	})
}

// BenchmarkAgentExplainNames is explain_symbol on three names in one call against three
// calls of one, with their code and without, and with every section.
func BenchmarkAgentExplainNames(b *testing.B) {
	srv, repo := benchServer(b, benchRepo(b))
	bs := srv.Builtins()
	names := []string{benchTarget, "F0_0_1", "F0_0_2"}
	run := func(arm, section string, names ...string) {
		b.Run(arm, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for _, n := range names {
					benchBuiltin(b, bs, repo, "explain_symbol", map[string]string{"name": n, "section": section})
				}
			}
		})
	}
	three := strings.Join(names, ",")
	run("one", "", benchTarget)
	run("one-all", "all", benchTarget)
	run("three", "", three)
	run("three-singles", "", names...)
	run("three-code", "definition,caller,code", three)
	run("three-code-singles", "definition,caller,code", names...)
}

// BenchmarkAgentImpact is impact on the target's file against git: the references to
// the file's functions (one grep for all of them) and the files changed in the commits
// that changed it (log --name-only).
func BenchmarkAgentImpact(b *testing.B) {
	benchArms(b, "impact", map[string]string{"paths": benchTargetPath}, 1, func(b *testing.B, w string) {
		benchGit(b, w, append([]string{"grep", "-n", "-w"}, benchFileFuncs...)...)
		benchGit(b, w, "log", "--no-merges", "--full-diff", "--name-only", "--format=%H", "--", benchTargetPath)
	})
}

// BenchmarkAgentChange is explain_change on the target against git: the commits that
// changed the function with their subjects and authors (log -L) and who wrote its
// lines now (blame -L).
func BenchmarkAgentChange(b *testing.B) {
	benchArms(b, "explain_change", map[string]string{"name": benchTarget}, 2, func(b *testing.B, w string) {
		benchGit(b, w, "log", "--no-merges", "-s", "--format=%H %an %at %s", "-L", ":"+benchTarget+":"+benchTargetPath)
		benchGit(b, w, "blame", "--porcelain", "-L", ":"+benchTarget, benchTargetPath)
	})
}

// BenchmarkAgentChangePaths is explain_change on the target's file, the change sections
// (symbols, callers, tests, co-change, history, owner) that impact shares, against git:
// the commits that changed the file with their subjects and authors, and who wrote its
// lines now.
func BenchmarkAgentChangePaths(b *testing.B) {
	benchArms(b, "explain_change", map[string]string{"paths": benchTargetPath}, 6, func(b *testing.B, w string) {
		benchGit(b, w, "log", "--no-merges", "-s", "--format=%H %an %at %s", "--", benchTargetPath)
		benchGit(b, w, "blame", "--porcelain", benchTargetPath)
	})
}

// BenchmarkAgentSince is changes_since from the commit 300 before HEAD against git: the
// commits since it with author, time, subject and body, and the files each changed.
func BenchmarkAgentSince(b *testing.B) {
	w := benchRepo(b)
	rev := gittest.Git(b, w, "rev-parse", "HEAD~300")
	benchArmsAt(b, w, "changes_since", map[string]string{"rev": rev, "limit": "1000"}, 100, func(b *testing.B, w string) {
		benchGit(b, w, "log", "--no-merges", "--name-only", "--format=%H%x00%an%x00%at%x00%B", rev+"..HEAD")
	})
}

// BenchmarkAgentTests is relevant_tests on the target against git: the references to
// the function (grep -w) and the test files among the files of its commits.
func BenchmarkAgentTests(b *testing.B) {
	benchArms(b, "relevant_tests", map[string]string{"name": benchTarget}, 1, func(b *testing.B, w string) {
		benchGit(b, w, "grep", "-n", "-w", benchTarget)
		benchGit(b, w, "ls-files", "--", "*_test.go")
	})
}

// BenchmarkAgentTestsPolyglot is BenchmarkAgentTests on the same repository with a Rust
// test and a JS test (a jest package in the target's directory), so relevant_tests builds
// its manifest stages and a JS row is in the answer.
func BenchmarkAgentTestsPolyglot(b *testing.B) {
	w := benchRepo(b)
	gittest.Commit(b, w, "p0/package.json", "{\"name\":\"p0\",\"jest\":{}}\n", "package")
	gittest.Commit(b, w, "p0/x.test.ts", "export function checkX() { return 1 }\n", "js test")
	gittest.Commit(b, w, "Cargo.toml", "[package]\nname = \"m\"\nversion = \"0.1.0\"\n", "crate")
	gittest.Commit(b, w, "tests/api.rs", "#[test]\nfn it_adds() {}\n", "rust test")
	gittest.Git(b, w, "tag", "v2")
	benchArmsAt(b, w, "relevant_tests", map[string]string{"name": benchTarget}, 1, func(b *testing.B, w string) {
		benchGit(b, w, "grep", "-n", "-w", benchTarget)
	})
}

// BenchmarkAgentTestsMacros is BenchmarkAgentTestsPolyglot with Rust macros that write tests
// (one in a repetition, one in paste! form, one nothing names) beside a Kotlin file with no
// package line, so the crawl has test_macro rows and the macro stages (rmu, mt) run.
func BenchmarkAgentTestsMacros(b *testing.B) {
	w := benchRepo(b)
	gittest.Commit(b, w, "Cargo.toml", "[package]\nname = \"m\"\nversion = \"0.1.0\"\n", "crate")
	gittest.Commit(b, w, "src/m.rs", "pub fn "+benchTarget+"(a: i32) -> i32 { a }\n"+
		"macro_rules! rep {\n    ($($name:ident: $x:expr),*) => {\n        $( #[test] fn $name() { assert_eq!("+benchTarget+"($x), $x); } )*\n    };\n}\n"+
		"macro_rules! pst {\n    ($n:ident) => {\n        paste::paste! { #[test] fn [<test_ $n _ok>]() { "+benchTarget+"(1); } }\n    };\n}\n"+
		"macro_rules! lonely {\n    ($n:ident) => {\n        #[test]\n        fn $n() { "+benchTarget+"(2); }\n    };\n}\n"+
		"rep!(a: 1, b: 2);\npst!(c);\n", "macro tests")
	gittest.Commit(b, w, "app/src/main/kotlin/Plain.kt", "class Plain {\n    fun go() = 1\n}\n", "kotlin class")
	gittest.Commit(b, w, "app/src/test/kotlin/PlainTest.kt", "class PlainTest {\n    fun t() { Plain().go() }\n}\n", "its test")
	gittest.Git(b, w, "tag", "v3")
	benchArmsAt(b, w, "relevant_tests", map[string]string{"name": benchTarget}, 1, func(b *testing.B, w string) {
		benchGit(b, w, "grep", "-n", "-w", benchTarget)
	})
}
