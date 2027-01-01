package source

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/syncer"
)

// TestUnreadHead asks while a crawl published a commit whose files are not parsed yet: a question
// without a commit is answered whole from the head before, and never that a function is not there.
func TestUnreadHead(t *testing.T) {
	w := fixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	gittest.Commit(t, w, "held.go", "package a\n\nfunc Held() {}\n\nfunc useHeld() { Held() }\n", "held")
	old := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD"))
	crawlParsed(t, s, w)
	open := func() *Server {
		t.Helper()
		srv, err := New(s, "test", zerolog.Nop())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = srv.Close() })
		return srv
	}
	srv := open()
	ask := func(tool, commit, name string) (string, map[string]int, string) {
		t.Helper()
		if err := srv.refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		repo, full, err := srv.FunctionResolve()(t.Context(), "", commit)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := callBuiltinAt(t, srv.Builtins(), repo, full, tool, map[string]string{"name": name})
		if err != nil {
			t.Fatal(err)
		}
		sections, text := map[string]int{}, ""
		for _, r := range rows {
			sections[r["section"]]++
			text += fmt.Sprintln(r["section"], r["path"], r["line"], r["name"], r["detail"])
		}
		return full, sections, text
	}
	if at, got, text := ask("explain_symbol", "HEAD", "Held"); at != old || got["definition"] != 1 || got["not_read"] != 0 {
		t.Fatalf("before: at %s, %v\n%s", at, got, text)
	}
	const next = git.OID("00000000000000000000000000000000000000aa")
	for _, r := range srv.peek().repos {
		r.Coming = func() git.OID { return next }
	}
	for _, name := range []string{"Held", "Fresh"} {
		if at, got, text := ask("explain_symbol", "HEAD", name); at != old || got["not_read"] != 1 || got["not_found"] != 0 || !strings.Contains(text, "is being fetched") {
			t.Errorf("%s while a newer commit is fetched: at %s, %v\n%s", name, at, got, text)
		}
	}
	first := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD~1"))
	if _, _, text := ask("explain_symbol", first, "Held"); strings.Contains(text, "is being fetched") {
		t.Errorf("a question about an older commit speaks of the fetch:\n%s", text)
	}
	for _, r := range srv.peek().repos {
		r.Coming = func() git.OID { return git.OID(old) }
	}
	if _, got, text := ask("explain_symbol", "HEAD", "Held"); got["not_read"] != 0 {
		t.Errorf("the commit that comes is the one here: %v\n%s", got, text)
	}
	before := srv.peek()
	for _, build := range []func(context.Context, []*query.Repo) error{before.engine.ResolveHeads, before.engine.IndexHeads, before.engine.IndexHeadUses} {
		if err := build(t.Context(), before.reposOf()); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Commit(t, w, "held.go", "package a\n\n// moved\n\nfunc Held() {}\n\nfunc useHeld() { Held() }\n\nfunc Fresh() {}\n", "fresh")
	fresh := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD"))
	// The index of the head before is there from the first question on, before the new head's files are
	// listed and after: no question reads whole tables.
	for _, derived := range []bool{false, true} {
		crawlInto(t, s, w, derived)
		if err := srv.refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		for _, r := range srv.peek().repos {
			if files, ok := r.HeadUses(git.OID(old), query.UseCalls, "Held"); !ok || len(files) != 1 {
				t.Errorf("the head held has no index (new head listed: %v): %v, %v", derived, files, ok)
			}
		}
	}
	if at, got, text := ask("explain_symbol", "HEAD", "Held"); at != old || got["definition"] != 1 || got["caller"] != 1 || got["not_read"] != 1 || got["not_found"] != 0 {
		t.Errorf("while the new head is read: at %s (want %s), %v\n%s", at, old, got, text)
	}
	if at, got, text := ask("impact", "HEAD", "Held"); at != old || got["symbol"] != 1 || got["caller"] != 1 || got["not_found"] != 0 {
		t.Errorf("impact while the new head is read: at %s, %v\n%s", at, got, text)
	}
	if at, _, text := ask("relevant_tests", "HEAD", "Held"); at != old || strings.Contains(text, "not_found") {
		t.Errorf("relevant_tests while the new head is read: at %s\n%s", at, text)
	}
	symbols := func(name string) int64 {
		t.Helper()
		res, err := srv.Search(t.Context(), &sourcev1.SearchRequest{Text: name, Kinds: []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_SYMBOL}})
		if err != nil {
			t.Fatal(err)
		}
		var n int64
		for _, g := range res.GetGroups() {
			n += g.GetTotal()
		}
		return n
	}
	if n := symbols("useHeld"); n != 1 {
		t.Errorf("a search finds %d symbols of a file that is being read, want 1", n)
	}
	if n := symbols("Fresh"); n != 0 {
		t.Errorf("a search finds %d symbols at the head from before, want 0", n)
	}
	for _, tool := range []string{"explain_symbol", "impact"} {
		for _, commit := range []string{"HEAD", fresh} {
			if _, got, text := ask(tool, commit, "Fresh"); got["not_read"] != 1 || got["not_found"] != 0 || !strings.Contains(text, "1 file(s)") {
				t.Errorf("%s of a new name at %s: %v\n%s", tool, commit, got, text)
			}
		}
	}
	// A server that starts now has no earlier head: it says what is missing.
	running := srv
	srv = open()
	if at, got, text := ask("explain_symbol", "HEAD", "Held"); at != fresh || got["not_read"] != 1 || got["not_found"] != 0 {
		t.Errorf("a server that starts now: at %s, %v\n%s", at, got, text)
	}
	srv = running
	l := laketest.OpenWrite(t, s)
	if _, err := parse.Run(t.Context(), l, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Held", "Fresh"} {
		if at, got, text := ask("explain_symbol", "HEAD", name); at != fresh || got["definition"] != 1 || got["not_read"] != 0 {
			t.Errorf("read: %s at %s, %v\n%s", name, at, got, text)
		}
	}
	// The kept answers outlive a state: the one from before must not answer now.
	if n := symbols("Fresh"); n != 1 {
		t.Errorf("read: a search finds %d symbols, want 1", n)
	}
}

// A head is held for a time only. When that ends with no new state, a search answers from the
// newest head again and not with what it kept.
func TestSearchAfterAHeldHeadRanOut(t *testing.T) {
	w := fixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	gittest.Commit(t, w, "held.txt", "olive\n", "held")
	crawlParsed(t, s, w)
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.holdLimit = 5 * time.Second
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	gittest.Commit(t, w, "held.txt", "olive walnut\n", "text")
	gittest.Commit(t, w, "held.go", "package a\n\nfunc Fresh() {}\n", "fresh")
	crawlInto(t, s, w, true)
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	st := srv.peek()
	held := func() bool {
		for _, r := range st.repos {
			if _, ok := r.Held(); ok {
				return true
			}
		}
		return false
	}
	walnut := func() (n int64) {
		t.Helper()
		res, err := srv.Search(t.Context(), &sourcev1.SearchRequest{Text: "walnut", Kinds: []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_CODE}})
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range res.GetGroups() {
			n += g.GetTotal()
		}
		return n
	}
	if n := walnut(); held() && n != 0 {
		t.Errorf("while the head is held a search finds %d lines of the newest one, want 0", n)
	}
	for held() {
		time.Sleep(50 * time.Millisecond)
	}
	if srv.peek() != st {
		t.Fatal("a new state came: the test shows nothing")
	}
	if n := walnut(); n != 1 {
		t.Errorf("once it is not held any more a search finds %d lines, want 1", n)
	}
}

// In a lake with a cut history a file that was replaced since the cut is read by no run: nobody is
// told to ask again for it, and a name that was only there is not found.
func TestUnreadCutHistory(t *testing.T) {
	w := fixture(t)
	gittest.Commit(t, w, "gone.go", "package a\n\nfunc Gone() {}\n", "gone")
	gittest.Commit(t, w, "kept.go", "package a\n\nfunc Kept() {}\n", "kept")
	old := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD"))
	gittest.Commit(t, w, "gone.go", "package a\n\nfunc Now() {}\n", "now")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	in, err := crawl.ResolveInputs(s, []string{w})
	if err != nil {
		t.Fatal(err)
	}
	l := laketest.OpenWrite(t, s)
	if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Depth: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := query.Derive(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	f := serveSettings(t, w, s)
	ask := func(tool, commit, name string) map[string]int {
		t.Helper()
		rows, err := runToolAt(t, f, commit, tool, map[string]string{"name": name})
		if err != nil {
			t.Fatal(err)
		}
		sections := map[string]int{}
		for _, r := range rows {
			sections[r["section"]]++
		}
		return sections
	}
	if got := ask("explain_symbol", "", "Now"); got["not_read"] != 1 {
		t.Errorf("before the parse: %v, want a not_read row", got)
	}
	l = laketest.OpenWrite(t, s)
	if _, err := parse.Run(t.Context(), l, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, commit := range []string{"", old} {
		if got := ask("explain_symbol", commit, "Kept"); got["definition"] != 1 || got["not_read"] != 0 {
			t.Errorf("a file that is there at %q: %v", commit, got)
		}
		for _, tool := range []string{"explain_symbol", "impact"} {
			if got := ask(tool, commit, "Gone"); got["not_found"] != 1 || got["not_read"] != 0 {
				t.Errorf("%s of a name whose file no run reads at %q: %v, want not_found", tool, commit, got)
			}
		}
	}
}

// TestComingVersion syncs a new commit: the answers kept from before it are not given while it comes in, as
// they do not say that they are old.
func TestComingVersion(t *testing.T) {
	w := fixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	id := srv.peek().reposOf()[0].Row.RepoID
	before := srv.explainVersion(id)
	if v := srv.comingVersion(id); v != "" {
		t.Fatalf("before the sync: %q", v)
	}
	gittest.Commit(t, w, "coming.go", "package a\n\nfunc Coming() {}\n", "coming")
	head := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD"))
	srv.sync.AllowLocal(true)
	srv.sync.Start()
	srv.load.Lock() // the new state is not taken in yet
	j, err := srv.sync.Sync(t.Context(), id)
	for end := time.Now().Add(time.Minute); err == nil && srv.comingVersion(id) == "" && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	coming, during := srv.comingVersion(id), srv.explainVersion(id)
	srv.load.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if coming != head || during == before {
		t.Errorf("while the commit comes in: %q, want %s and another version of explain_symbol", coming, head)
	}
	if j = srv.waitJob(t.Context(), j, time.Minute); j.State != syncer.StateDone {
		t.Fatalf("the sync: %s %s", j.State, j.Error)
	}
	// Done says that the new state is in.
	if at, err := srv.peek().repos[id].Head(t.Context(), "commit"); err != nil || string(at) != head {
		t.Fatalf("the state after the sync is at %s, %v", at, err)
	}
	if v := srv.comingVersion(id); v != "" {
		t.Errorf("with the new commit here: %q, want none", v)
	}
}
