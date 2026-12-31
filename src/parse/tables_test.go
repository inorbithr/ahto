package parse

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// The files of all tables together hold a limited amount of text. A file in use is left alone, and one with little text too.
func TestTablesTrim(t *testing.T) {
	old := mostRunText
	t.Cleanup(func() { mostRunText = old })
	mostRunText = 5 << 20
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	r, err := l.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := newTables(l, r, 1)
	text := func(n int) *string { return lake.Ptr(strings.Repeat("x", n)) }
	write := func(symbols, comments, imports int) {
		t.Helper()
		_, err1 := out.symbols.write([]lake.SymbolRow{{BlobOID: "a", Name: "a", Doc: text(symbols)}})
		_, err2 := out.comments.write([]lake.CommentRow{{BlobOID: "a", Kind: "line", Text: text(comments)}})
		_, err3 := out.imports.write([]lake.ImportRow{{BlobOID: "a", Path: *text(imports)}})
		if err1 != nil || err2 != nil || err3 != nil {
			t.Fatal(err1, err2, err3)
		}
		if err := out.trim(); err != nil {
			t.Fatal(err)
		}
	}
	held := func() [3]int64 {
		return [3]int64{out.symbols.shards[0].text() >> 20, out.comments.shards[0].text() >> 20, out.imports.shards[0].text() >> 10}
	}
	write(2<<20, 2<<20, 10<<10)
	if got := held(); got != [3]int64{2, 2, 10} {
		t.Errorf("under the limit: %v", got)
	}
	out.comments.shards[0].mu.Lock() // a worker writes to it
	if _, err := out.symbols.write([]lake.SymbolRow{{BlobOID: "b", Name: "b", Doc: text(2 << 20)}}); err != nil {
		t.Fatal(err)
	}
	if err := out.trim(); err != nil {
		t.Fatal(err)
	}
	out.comments.shards[0].mu.Unlock()
	if got := held(); got != [3]int64{0, 2, 10} {
		t.Errorf("with a file in use: %v", got)
	}
	write(2<<20, 2<<20, 10<<10)
	if got := held(); got != [3]int64{0, 0, 20} {
		t.Errorf("over the limit: %v", got)
	}
	if err := out.close(); err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int{lake.TableSymbols: 2, lake.TableComments: 1, lake.TableImports: 1} {
		files, err := filepath.Glob(filepath.Join(s.Dir, r.Dir(), table, "*.parquet"))
		if err != nil || len(files) != want {
			t.Errorf("%s: %d files, %v; want %d", table, len(files), err, want)
		}
	}
	if err := r.Abort(); err != nil {
		t.Fatal(err)
	}
}
