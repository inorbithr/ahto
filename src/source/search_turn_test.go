package source

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/protobuf/types/known/durationpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// countGreps serves the lake of s with a git whose grep takes 0.2 s longer; seen is how often it ran, and how many at once.
func countGreps(t *testing.T, s lake.Settings) (srv *Server, seen func() (n, most int)) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip(err)
	}
	d := t.TempDir()
	s.Git.Binary = gittest.FakeGit(t, `case " $* " in *" grep "*) ;; *) exec '`+real+`' "$@";; esac
mkdir "`+d+`/run.$$"; ls "`+d+`" | grep -c '^run\.' >> "`+d+`/seen"
sleep 0.2; '`+real+`' "$@"; e=$?; rmdir "`+d+`/run.$$"; exit $e`)
	if srv, err = New(s, "test", zerolog.Nop()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	return srv, func() (n, most int) {
		b, _ := os.ReadFile(filepath.Join(d, "seen"))
		for l := range strings.FieldsSeq(string(b)) {
			v, _ := strconv.Atoi(l)
			n, most = n+1, max(most, v)
		}
		return n, most
	}
}

// TestSearchTakesTurnsForGitGrep: searches of code that no index answers run git grep two at a time, and each gets its whole
// answer. One that waits holds no state, uses the index once that is there, and ends with its caller's own timeout.
func TestSearchTakesTurnsForGitGrep(t *testing.T) {
	w := gittest.Init(t)
	var text strings.Builder
	for i := range 6 {
		fmt.Fprintf(&text, "näher w%d plain%d\n", i, i) // no index answers a word that is not ASCII
	}
	gittest.Commit(t, w, "a.txt", text.String(), "a")
	gittest.Git(t, w, "tag", "v1")
	f := serve(t, w)
	srv, seen := countGreps(t, f.s)
	code := []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_CODE}
	whole := func(text string) error {
		out, err := srv.Search(t.Context(), &sourcev1.SearchRequest{Text: text, Kinds: code})
		if err == nil && (out.GetGroups()[0].GetTotal() != 1 || out.GetGroups()[0].GetPartial()) {
			err = fmt.Errorf("%s: %v", text, out)
		}
		return err
	}

	errs := make([]error, 6)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { errs[i] = whole(fmt.Sprintf("näher w%d", i)) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Error(err)
	}
	if n, most := seen(); n != 6 || most > 2 {
		t.Errorf("%d git greps, %d at once; want 6, at most 2 at once", n, most)
	}

	take := func() {
		for range cap(srv.greps) {
			srv.greps <- struct{}{}
		}
	}
	free := func() {
		for range cap(srv.greps) {
			<-srv.greps
		}
	}
	take()
	out, err := srv.Search(t.Context(), &sourcev1.SearchRequest{Text: "näher", Timeout: durationpb.New(20 * time.Millisecond),
		Kinds: []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_FILE, code[0]}})
	if err != nil || len(out.GetGroups()) != 2 || out.GetGroups()[0].GetPartial() || !out.GetGroups()[1].GetPartial() {
		t.Errorf("a caller with a timeout while others have the places: %v, %v", out, err)
	}
	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := srv.Search(short, &sourcev1.SearchRequest{Text: "näher w1 plain1", Kinds: code}); err == nil || errors.Is(err, errGrepTurn) {
		t.Errorf("a caller that went away: %v", err)
	}
	srv.placeWait = 20 * time.Millisecond
	out, err = srv.Search(t.Context(), &sourcev1.SearchRequest{Text: "näher w3"})
	if err != nil || len(out.GetGroups()) != len(searchKinds) {
		t.Fatalf("every kind without a place: %v, %v", out, err)
	}
	for _, g := range out.GetGroups() {
		if isCode := g.GetKind() == code[0]; g.GetPartial() != isCode || len(g.GetPartialRepos()) > 0 != isCode {
			t.Errorf("every kind without a place: %v", g)
		}
	}
	if _, err := srv.Search(t.Context(), &sourcev1.SearchRequest{Text: "näher w2 plain2", Kinds: code}); !errors.Is(err, errGrepBusy) {
		t.Errorf("without a place: %v, want %v", err, errGrepBusy)
	}
	srv.placeWait = time.Minute

	before, _ := seen()
	if before != 6 {
		t.Errorf("%d git greps, want no more than the first 6: the others had no place", before)
	}
	old := srv.peek()
	r, err := old.repo("")
	if err != nil {
		t.Fatal(err)
	}
	head, err := r.Head(t.Context(), "commit")
	if err != nil {
		t.Fatal(err)
	}
	key := codeIndexKey(r.Row.RepoID, head)
	indexed := func() {
		for i := 0; ; i++ {
			if _, ok := srv.codeIndexes.get(key); ok {
				return
			}
			if i == 600 {
				t.Fatal("no search started the index")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	indexed() // the first searches started it
	srv.codeIndexes.del(key)
	done := make(chan error, 1)
	go func() { done <- whole("plain3") }() // ASCII: it waits only as long as there is no index
	indexed()
	old.at = "" // so the next open sees a changed manifest
	st, err := srv.open(t.Context())
	if err != nil || st == nil {
		t.Fatalf("open: %v %v", st, err)
	}
	srv.swap(st)
	select {
	case <-old.retired:
	case <-time.After(30 * time.Second):
		t.Error("a search that waits for a place holds the old state")
	}
	free()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if n, _ := seen(); n != before {
		t.Errorf("%d git greps after the index was there", n-before)
	}

	st, release, err := srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if r, err = st.repo(""); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"plain3", "näher"} { // the index answers the first, and is there for both
		turn, err := srv.waitGrep(t.Context(), false, grepBudget)
		if err != nil {
			t.Fatal(err)
		}
		tm := &searchTimings{Kind: map[sourcev1.SearchKind]time.Duration{}}
		parts, err := srv.searchParts(t.Context(), st, []*query.Repo{r}, "", []string{word}, "", code, 8, grepBudget, turn, tm)
		if err != nil || len(parts) != 1 || parts[0].total == 0 {
			t.Fatalf("%s: %+v, %v", word, parts, err)
		}
		if parts[0].code != nil {
			t.Errorf("%s: the search still holds the index", word)
		}
	}
}

// TestSearchTimeoutOverRepositories: a caller's timeout is for each repository, but the one turn does not make the search of
// all of them last longer than searchWorkers at once would. What is left is named.
func TestSearchTimeoutOverRepositories(t *testing.T) {
	const each = 150 * time.Millisecond
	for _, tc := range []struct {
		each time.Duration
		n    int
		want time.Duration
	}{{each, 1, each}, {each, 8, each}, {each, 9, 2 * each}, {each, 20, 3 * each}, {each, 5000, grepMaxBudget}, {0, 1, grepMaxBudget}, {0, 20, grepMaxBudget}} {
		before := time.Now()
		turn := &grepTurn{each: tc.each, until: before.Add(grepMaxBudget)}
		turn.start(tc.n)
		if most := time.Since(before) + tc.want; turn.until.Sub(before) < tc.want || turn.until.Sub(before) > most {
			t.Errorf("%v over %d repositories: %v, want %v", tc.each, tc.n, turn.until.Sub(before), tc.want)
		}
	}

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	for i := range 3 {
		w := gittest.Init(t)
		gittest.Commit(t, w, "a.txt", fmt.Sprintf("näher %d\n", i), "a")
		gittest.Git(t, w, "tag", "v1")
		crawlInto(t, s, w, true)
	}
	srv, seen := countGreps(t, s)
	req := &sourcev1.SearchRequest{Text: "näher", Kinds: []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_CODE}}
	out, err := srv.Search(t.Context(), req)
	if g := out.GetGroups(); err != nil || g[0].GetTotal() != 3 || g[0].GetPartial() {
		t.Fatalf("with no timeout: %v, %v", out, err)
	}
	req.Timeout = durationpb.New(50 * time.Millisecond) // less than one git grep takes here
	out, err = srv.Search(t.Context(), req)
	if g := out.GetGroups(); err != nil || !g[0].GetPartial() || len(g[0].GetPartialRepos()) != 3 {
		t.Errorf("with a short timeout: %v, %v; want the three repositories named", out, err)
	}
	if n, _ := seen(); n > 4 { // one that is ended early may not have counted itself
		t.Errorf("%d git greps, want 3 and then at most 1: the time of one was over", n)
	}
}
