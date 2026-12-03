package history

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// lookupLake builds a small Go repository, mirrors it into a lake and returns the lake and
// the pin.
func lookupLake(t *testing.T) (lake, pin string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx := context.Background()
	work := t.TempDir()
	repo := filepath.Join(work, "repo")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=ada@example", "GIT_COMMITTER_NAME=c", "GIT_COMMITTER_EMAIL=c@x")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	files := map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.22\n\nrequire example.com/one v1.2.3\n\nrequire (\n" +
			"\texample.com/two v0.4.0\n\texample.com/three v0.1.0 // indirect\n)\n",
		"pkg/store/store.go": "package store\n\ntype Store struct{}\n\n// NewStore makes a Store.\nfunc NewStore() *Store { return &Store{} }\n\n" +
			"func (s *Store) Get(k string) string { return k }\nfunc (s Store) Put(k string)    {}\nfunc (s *Store) drop()          {}\n",
		"pkg/store/store_test.go": "package store\n\nfunc (s *Store) TestOnly() {}\n\nvar _ = NewStore()\n",
		"pkg/store/sub/sub.go":    "package sub\n\nimport \"example.com/m/pkg/store\"\n\nvar a, b = store.NewStore(), store.NewStore() // NewStore() twice\n\nfunc last() {}", // no final newline
		"main.go":                 "package main\n\n// call NewStore() here\nfunc main() {}\n",
		"cmd/run/run.go": "package run\n\nfunc run() {\n\tprintln(\"NewStore() in a string\", `NewStore()`, '(')\n" +
			"\t_ = \"https://example\"; _ = store.NewStore()\n}\n",
		// A Rust crate in rs/: the same questions asked of .rs files and a Cargo.toml.
		"rs/Cargo.toml": "[package]\nname = \"m\"\n\n[dependencies]\nbytes = \"1.5.0\"\n" +
			"tokio = { version = \"~1.47\", features = [\"full\"] }\n# a comment = \"no\"\npin-project-lite = \"0.2\"\n\n" +
			"[dependencies.slab]\nversion = \"0.4\"\n\n[dev-dependencies]\nloom = \"0.7\"\n\n" +
			"[target.'cfg(unix)'.dependencies]\nlibc = \"0.2\"\n",
		"rs/src/store.rs": "pub struct Store<T> {\n    v: T,\n}\n\nimpl<T> Store<T> {\n    pub fn new(v: T) -> Self {\n        Store { v }\n    }\n" +
			"    pub async fn get(&self) -> &T {\n        &self.v\n    }\n    pub(crate) fn hidden(&self) {}\n    fn private(&self) {}\n" +
			"    pub fn make_store() {}\n}\n\nimpl<T> From<T> for Store<T> {\n    fn from(v: T) -> Self {\n        Store::new(v)\n    }\n}\n\n" +
			"impl<T> Store<T>\nwhere\n    T: Default,\n{\n    pub fn reset(&mut self) {}\n}\n\n/// Makes a store.\n" +
			"pub fn make_store() -> Store<u8> {\n    Store::new(0)\n}\n\npub trait Named {\n    fn name(&self) -> String;\n}\n",
		"rs/src/lib.rs": "pub mod store;\n\npub fn run() {\n    let _a = store::make_store();\n" +
			"    let _b = crate::store::make_store(); // not make_store() again\n}\n\n" +
			"pub fn label<'a>(_x: &'a str) -> &'a str {\n    \"make_store() in a string\"\n}\n",
		"rs/tests/it.rs": "#[test]\nfn it() {\n    m::store::make_store();\n}", // no final newline
	}
	for p, body := range files {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "start")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("commit", "-q", "-am", "main")
	pin = git("rev-parse", "HEAD")
	lake = filepath.Join(work, "lake")
	if out, err := exec.CommandContext(ctx, "git", "clone", "-q", "--bare", repo, filepath.Join(lake, "git", "id.git")).CombinedOutput(); err != nil {
		t.Fatalf("mirror: %v: %s", err, out)
	}
	return lake, pin
}

func TestLookupTruth(t *testing.T) {
	lake, pin := lookupLake(t)
	first, err := exec.CommandContext(context.Background(), "git", "-C", filepath.Join(lake, "git", "id.git"), "rev-list", "--max-parents=0", pin).Output()
	if err != nil {
		t.Fatal(err)
	}
	task := func(kind, path, text string, last int) Task {
		return Task{Family: Lookup, Kind: kind, RepoID: "id", Commit: pin, Path: path, Text: text, Last: last}
	}
	rust := func(kind, path, text string) Task {
		t := task(kind, path, text, 0)
		t.Lang = Rust
		return t
	}
	cases := []struct {
		name string
		task Task
		want string // acceptLine
	}{
		{"definition", task(Definition, "", "NewStore", 0), "file=pkg/store/store.go line=6"},
		{"recent hot", task(RecentHot, "", "", 2), "main.go"},
		{"dir author", task(DirAuthor, "pkg", "", 0), "ada | ada@example"},
		// Get and Put; not drop (unexported), not TestOnly (a test file).
		{"methods", task(Methods, "pkg/store", "Store", 0), "2"},
		{"first added", task(FirstAdded, "go.mod", "", 0), strings.TrimSpace(string(first))},
		// 3 files; 10 + 5 + 7 lines, sub.go has 7 lines, its last with no newline (21 by wc -l).
		{"package size", task(PackageSize, "pkg/store", "", 0), "files=3 lines=21|22"},
		// Twice in sub.go, once in store_test.go, once in run.go after a string holding //;
		// not the func line, not comments, not inside a string or a raw string.
		{"call sites", task(CallSites, "", "NewStore", 0), "4"},
		{"requires", task(Requires, "go.mod", "example.com/two", 0), "count=2 version=0.4.0"},
		// The free fn at column 0, not the method of the same name in the impl block.
		{"rust definition", rust(Definition, "", "make_store"), "file=rs/src/store.rs line=31"},
		// new, get (async), make_store and reset (an impl with a where clause); not hidden
		// (pub(crate)), private, nor from (impl From<T> for Store<T>).
		{"rust methods", rust(Methods, "rs/src", "Store"), "4"},
		// 37 + 10 + 4 lines, it.rs's last with no newline.
		{"rust package size", rust(PackageSize, "rs", ""), "files=3 lines=50|51"},
		// store::make_store, crate::store::make_store and m::store::make_store; not the two fn
		// lines, not the comment.
		{"rust call sites", rust(CallSites, "", "make_store"), "3"},
		// bytes, tokio, pin-project-lite and slab; not loom (dev) nor libc (target-specific).
		{"rust requires", rust(Requires, "rs/Cargo.toml", "tokio"), "count=4 version=1.47|~1.47"},
	}
	for _, c := range cases {
		tr, err := TruthOf(context.Background(), lake, c.task)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := acceptLine(c.task, tr); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestLookupGrade(t *testing.T) {
	def := Task{Family: Lookup, Kind: Definition, Text: "NewStore"}
	tr := Truth{Accept: []string{"pkg/store/store.go"}, Also: map[string][]string{"line": {"6"}}}
	if p := def.Prompt(); !strings.Contains(p, `ANSWER: {"file": "...", "line": "..."}`) {
		t.Errorf("prompt asks for both fields: %q", p)
	}
	for reply, want := range map[string]bool{
		`ANSWER: {"file": "./pkg/store/store.go", "line": 6}`:      true,
		`ANSWER: {"file": "pkg/store/store.go", "line": "line 6"}`: true,
		`ANSWER: {"file": "pkg/store/store.go", "line": "7"}`:      false,
		`ANSWER: {"file": "pkg/store/store.go"}`:                   false,
	} {
		if g := GradeReply(def, tr, reply); g.Pass != want {
			t.Errorf("%s: pass %t, want %t (%+v)", reply, g.Pass, want, g)
		}
	}
	size := Task{Family: Lookup, Kind: PackageSize}
	tr = Truth{Accept: []string{"25"}, Also: map[string][]string{"lines": {"4968"}}}
	if g := GradeReply(size, tr, `ANSWER: {"files": "25", "lines": "4,968"}`); !g.Pass {
		t.Errorf("a number with a comma: %+v", g)
	}
	req := Task{Family: Lookup, Kind: Requires}
	tr = Truth{Accept: []string{"21"}, Also: map[string][]string{"version": {"1.13.15"}}}
	if g := GradeReply(req, tr, `ANSWER: {"count": 21, "version": "v1.13.15"}`); !g.Pass {
		t.Errorf("a version with v: %+v", g)
	}
}
