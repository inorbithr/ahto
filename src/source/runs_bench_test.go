package source

import (
	"context"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/runs"
)

// BenchmarkRunBuiltins measures the run built-ins on a run table of 2,000 runs started by
// four people: an admin reads every run, a member only the 500 it started, through the
// bound started_by filter (RFC 0042 chunk 5). The two must cost the same.
func BenchmarkRunBuiltins(b *testing.B) {
	if !duckdb.ArrowBuilt {
		b.Skip("the run built-ins answer Arrow; build with -tags=duckdb_arrow")
	}
	w := gittest.Init(b)
	gittest.Commit(b, w, "a.go", "package a\n", "add a")
	gittest.Git(b, w, "tag", "v1")
	srv, _ := benchServer(b, w)
	st, err := runs.Open(b.Context(), runs.Settings{Path: filepath.Join(b.TempDir(), "runs", "runs.duckdb")}, runs.Options{})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	people := []string{"alice", "bob", "carol", "dave"}
	for i := range 2000 {
		if _, err := st.Create(b.Context(), runs.New{Agent: "claude", StartedBy: people[i%len(people)]}); err != nil {
			b.Fatal(err)
		}
	}
	var member atomic.Pointer[string]
	srv.SetRuns(st, func(context.Context) (string, bool, error) {
		if p := member.Load(); p != nil {
			return *p, false, nil
		}
		return "", true, nil
	})
	bs := srv.Builtins()
	alice := "alice"
	for _, c := range []struct {
		name, as string
		args     map[string]string
	}{
		{"run_summary", "admin", nil},
		{"run_summary", "member", nil},
		{"run_changes", "admin", nil},
		{"run_changes", "member", nil},
	} {
		b.Run(fmt.Sprintf("%s/%s", c.name, c.as), func(b *testing.B) {
			member.Store(nil)
			if c.as == "member" {
				member.Store(&alice)
			}
			b.ReportAllocs()
			for b.Loop() {
				if benchBuiltin(b, bs, "", c.name, c.args) == 0 {
					b.Fatal("no rows")
				}
			}
		})
	}
}
