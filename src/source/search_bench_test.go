package source

import (
	"fmt"
	"testing"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/lake"
)

// Search for code on the generated repository of agenttools_bench_test.go. Each iteration
// asks for another function name, so no answer comes from the cache, except in Cached.
// Run with go test ./src/source -run '^$' -bench 'Search|CodeIndex' -benchtime 400x.

// benchWord is the name of the i-th of the repository's 800 functions.
func benchWord(i int) string {
	i %= benchPkgs * benchFiles * benchFuncs
	return fmt.Sprintf("F%d_%d_%d", i/(benchFiles*benchFuncs), i/benchFuncs%benchFiles, i%benchFuncs)
}

// benchSearchCode searches the server's one repository for word(i) in the kinds given (the
// code kind when none are), and fails on a code group with no hits or a partial one.
func benchSearchCode(b *testing.B, srv *Server, id string, word func(int) string, kinds ...sourcev1.SearchKind) {
	b.Helper()
	benchSearchIn(b, srv, id, word, func(int) string { return "" }, kinds...)
}

// benchSearchIn is benchSearchCode in path(i).
func benchSearchIn(b *testing.B, srv *Server, id string, word, path func(int) string, kinds ...sourcev1.SearchKind) {
	b.Helper()
	if kinds == nil {
		kinds = []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_CODE}
	}
	b.ResetTimer()
	for i := range b.N {
		out, err := srv.Search(b.Context(), &sourcev1.SearchRequest{Text: word(i), Repo: id, Path: path(i), Kinds: kinds})
		if err != nil {
			b.Fatal(err)
		}
		for _, g := range out.GetGroups() {
			if g.GetKind() == sourcev1.SearchKind_SEARCH_KIND_CODE && (len(g.GetHits()) == 0 || g.GetPartial()) {
				b.Fatalf("%s: %d hits, partial %v", word(i), len(g.GetHits()), g.GetPartial())
			}
		}
	}
}

// BenchmarkSearchCode is one code search: by git grep with the index off, from the index,
// and the same search again, which the answer cache serves.
func BenchmarkSearchCode(b *testing.B) {
	w := benchRepo(b)
	b.Run("GitGrep", func(b *testing.B) {
		srv, id := benchServer(b, w, func(s *lake.Settings) { s.Limits.SearchMemory = "0MiB" })
		benchSearchCode(b, srv, id, benchWord)
	})
	b.Run("Index", func(b *testing.B) {
		srv, id := benchServer(b, w)
		waitCodeIndex(b, srv, id)
		benchSearchCode(b, srv, id, benchWord)
	})
	// The file of the word, and either of two words: what path and a|b cost beside Index.
	b.Run("Path", func(b *testing.B) {
		srv, id := benchServer(b, w)
		waitCodeIndex(b, srv, id)
		benchSearchIn(b, srv, id, benchWord, func(i int) string {
			i %= benchPkgs * benchFiles * benchFuncs
			return fmt.Sprintf("p%d/f%d.go", i/(benchFiles*benchFuncs), i/benchFuncs%benchFiles)
		})
	})
	b.Run("Or", func(b *testing.B) {
		srv, id := benchServer(b, w)
		waitCodeIndex(b, srv, id)
		benchSearchCode(b, srv, id, func(i int) string { return benchWord(i) + "|" + benchWord(i+401) })
	})
	b.Run("Cached", func(b *testing.B) {
		srv, id := benchServer(b, w)
		waitCodeIndex(b, srv, id)
		benchSearchCode(b, srv, id, func(int) string { return benchWord(7) })
	})
}

// BenchmarkSearchAll is one search over every kind, as source_search runs with no kinds,
// by git grep with the index off and with the index built: what a new question costs.
func BenchmarkSearchAll(b *testing.B) {
	w := benchRepo(b)
	b.Run("GitGrep", func(b *testing.B) {
		srv, id := benchServer(b, w, func(s *lake.Settings) { s.Limits.SearchMemory = "0MiB" })
		benchSearchCode(b, srv, id, benchWord, searchKinds...)
	})
	b.Run("Index", func(b *testing.B) {
		srv, id := benchServer(b, w)
		waitCodeIndex(b, srv, id)
		waitSearchIndex(b, srv, id)
		benchSearchCode(b, srv, id, benchWord, searchKinds...)
	})
}

// BenchmarkCodeIndex is the index alone: its build, and one lookup in it.
func BenchmarkCodeIndex(b *testing.B) {
	srv, id := benchServer(b, benchRepo(b))
	x := waitCodeIndex(b, srv, id)
	b.Run("Grep", func(b *testing.B) {
		for i := range b.N {
			if lines, _, ok := x.grep(b.Context(), []string{benchWord(i)}, "", grepLines); !ok || len(lines) == 0 {
				b.Fatalf("%s: %d lines, ok %v", benchWord(i), len(lines), ok)
			}
		}
	})
	b.Run("Build", func(b *testing.B) {
		st, release, err := srv.acquire(b.Context())
		if err != nil {
			b.Fatal(err)
		}
		defer release()
		r := st.repos[id]
		head, err := r.Head(b.Context(), "commit")
		if err != nil {
			b.Fatal(err)
		}
		dir, err := st.engine.MirrorDir(id)
		if err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for range b.N {
			if _, err := buildCodeIndex(b.Context(), srv.runner, dir, head, 0, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// waitSearchIndex builds the file, symbol, commit and person indexes of the server's one
// repository and keeps them, so a search reads them.
func waitSearchIndex(b testing.TB, srv *Server, id string) {
	b.Helper()
	st, release, err := srv.acquire(b.Context())
	if err != nil {
		b.Fatal(err)
	}
	defer release()
	r := st.repos[id]
	head, err := r.Head(b.Context(), "commit")
	if err != nil {
		b.Fatal(err)
	}
	if x, err := srv.searchIndex(b.Context(), st, r, head, true); err != nil || x == nil {
		b.Fatalf("search index: %v %v", x, err)
	}
}
