package query_test

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
)

// An index carried from state to state is the one a state builds from nothing, whatever happened
// to the lake between: the head moved, another branch did, a file left the tree, another
// repository was read, the lake's files were put together, or a state never finished its index.
func TestCarriedUsesMatchBuilt(t *testing.T) {
	w := laketest.TempLake(t)
	settings := w.Settings()
	var srcs [2]string
	rows := make([]lake.RepositoryRow, 2)
	sync := func(i int) {
		t.Helper()
		in, err := crawl.ResolveInputs(w.Settings(), []string{srcs[i]})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		rows[i] = lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository}
		if _, err := query.Derive(t.Context(), w); err != nil {
			t.Fatal(err)
		}
		if _, err := parse.Run(t.Context(), w, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range srcs {
		srcs[i] = gittest.Init(t)
		for f := range 6 {
			gittest.Commit(t, srcs[i], fmt.Sprintf("f%d.go", f), fmt.Sprintf("package a\n\nfunc F%d() { Shared(); R%d() } // %d\n", f, i, i), "more")
		}
		sync(i)
	}
	type st struct {
		e     *query.Engine
		repos []*query.Repo
	}
	open := func(from *st) *st {
		t.Helper()
		e, err := query.Open(t.Context(), w)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		s := &st{e: e}
		for i, row := range rows {
			r, err := e.Repo(row)
			if err != nil {
				t.Fatal(err)
			}
			if from != nil {
				r.KeepUses(from.repos[i], false)
			}
			if from == nil {
				if _, err := r.Head(t.Context(), "commit"); err != nil {
					t.Fatal(err)
				}
			}
			s.repos = append(s.repos, r)
		}
		if from == nil { // else CarryHeadUses reads them
			if err := e.IndexHeads(t.Context(), s.repos); err != nil {
				t.Fatal(err)
			}
		}
		return s
	}
	w = laketest.ReopenRead(t, w)
	last := open(nil)
	if left, err := last.e.CarryHeadUses(t.Context(), last.repos); err != nil || left != 2 {
		t.Fatalf("with nothing to start from: %d left, %v", left, err)
	}
	if err := last.e.IndexHeadUses(t.Context(), last.repos); err != nil {
		t.Fatal(err)
	}
	var near []git.OID // commits that were a head
	for _, step := range []struct {
		name string
		do   func()
	}{
		{"nothing", func() {}},
		{"another branch", func() {
			gittest.Git(t, srcs[0], "checkout", "-q", "-b", "side")
			gittest.Commit(t, srcs[0], "side.go", "package a\n\nfunc Side() { Shared() }\n", "side")
			gittest.Git(t, srcs[0], "checkout", "-q", "-")
			sync(0)
		}},
		{"the head", func() {
			gittest.Commit(t, srcs[0], "f1.go", "package a\n\nfunc F1() { Other(); g := Shared; _ = g }\n", "head")
			sync(0)
		}},
		{"a file that another branch had", func() {
			gittest.Git(t, srcs[0], "merge", "-q", "--no-edit", "side")
			sync(0)
		}},
		{"long names", func() {
			gittest.Commit(t, srcs[0], "long.go", "package a\n\nfunc "+strings.Repeat("Long", 400)+"() { Shared() }\n", "declared")
			gittest.Commit(t, srcs[0], "calls.go", "package a\n\nfunc Calls() { "+strings.Repeat("Long", 400)+"() }\n", "called")
			sync(0)
		}},
		{"a file less, in both", func() {
			for i := range srcs {
				gittest.Git(t, srcs[i], "rm", "-q", "f2.go")
				if err := os.WriteFile(filepath.Join(srcs[i], "note.txt"), []byte("no code\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				gittest.Git(t, srcs[i], "add", "note.txt")
				gittest.Git(t, srcs[i], "commit", "-q", "-m", "less")
				sync(i)
			}
		}},
		{"put together", func() {
			if _, err := query.Compact(t.Context(), w, nil, 2, 1<<30); err != nil {
				t.Fatal(err)
			}
		}},
		{"parsed again", func() {
			if _, err := parse.Run(t.Context(), w, parse.RunOptions{NoSyntaxNodes: true, Rebuild: true}); err != nil {
				t.Fatal(err)
			}
		}},
		{"the head again", func() {
			gittest.Commit(t, srcs[1], "f0.go", "package a\n\nfunc F0() { Again() }\n", "head")
			sync(1)
		}},
	} {
		before := query.UsesForTest(last.repos[0])
		w = laketest.OpenWrite(t, settings)
		step.do()
		w = laketest.ReopenRead(t, w)
		skipped := open(last) // a state that never finishes its index hands on the one it was given
		next, fresh := open(skipped), open(nil)
		if left, err := next.e.CarryHeadUses(t.Context(), next.repos); err != nil || left != 0 {
			t.Fatalf("%s: %d left, %v", step.name, left, err)
		}
		if err := fresh.e.IndexHeadUses(t.Context(), fresh.repos); err != nil {
			t.Fatal(err)
		}
		for i := range rows {
			got, want := query.UsesForTest(next.repos[i]), query.UsesForTest(fresh.repos[i])
			if len(want) < 10 || !maps.EqualFunc(got, want, equalSet) {
				for k := range want {
					if !equalSet(got[k], want[k]) {
						t.Errorf("%s, repository %d, %s: carried %v, built %v", step.name, i, k, got[k], want[k])
					}
				}
				t.Fatalf("%s, repository %d: %d entries carried, %d built", step.name, i, len(got), len(want))
			}
		}
		// The index of a commit that is not the head: the same from the head's as from nothing.
		r := next.repos[0]
		head, err := r.Head(t.Context(), "commit")
		if err != nil {
			t.Fatal(err)
		}
		if step.name == "a file that another branch had" { // merged: its commits are in the lake now
			c := git.OID(strings.TrimSpace(gittest.Git(t, srcs[0], "rev-parse", "side")))
			if err := r.IndexNear(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]int{"Side": 1, "Shared": 7, "Other": 0} {
				use := query.UseCalls
				if name == "Side" {
					use = query.UseSymbols
				}
				if oids, ok := r.HeadUses(c, use, name); !ok || len(oids) != want {
					t.Fatalf("%s at the other branch: %v %v, want %d", name, oids, ok, want)
				}
			}
		}
		for _, c := range near {
			if err := r.IndexNear(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			got, want, err := query.NearUsesForTest(t.Context(), r, c)
			if err != nil || len(want) < 10 || !maps.EqualFunc(got, want, equalSet) {
				t.Fatalf("%s, commit %s: from the head's index\n%v\nfrom nothing\n%v\n%v", step.name, c, got, want, err)
			}
			if tables := r.HeadTables(c); len(tables) == 0 {
				t.Fatalf("%s, commit %s: the tables are read whole", step.name, c)
			}
		}
		if after := query.UsesForTest(r); !maps.EqualFunc(query.UsesForTest(fresh.repos[0]), after, equalSet) {
			t.Fatalf("%s: the head's index was written to", step.name)
		}
		if !slices.Contains(near, head) {
			near = append(near, head)
		}
		if after := query.UsesForTest(last.repos[0]); !maps.EqualFunc(before, after, equalSet) {
			t.Fatalf("%s: the index before was written to", step.name)
		}
		// Every engine has threads for each core: the ones that are done go now, not at the end.
		done := []*st{skipped, fresh, last}
		last = next
		for _, s := range done {
			if err := s.e.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func equalSet(a, b []string) bool { return fmt.Sprint(a) == fmt.Sprint(b) }
