package query

import (
	"path/filepath"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// BenchmarkSymbolsRowGroups measures what the row group size of symbols costs and gains on
// 1,000,000 rows of 125,000 files: write is the crawl's side, compact the sort into one file
// and lookup the symbols of one file, which decodes every row group that holds it.
func BenchmarkSymbolsRowGroups(b *testing.B) {
	const rows, fileRows = 1_000_000, 250_000
	var s lake.Settings
	s.SetDefaults()
	open := func(b *testing.B) *lake.Lake {
		s.Dir = filepath.Join(b.TempDir(), "lake")
		return symbolFixture(b, s, rows, fileRows)
	}
	compact := func(b *testing.B, l *lake.Lake) {
		if _, err := Compact(b.Context(), l, []string{lake.TableSymbols}, CompactMinFiles, 0); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("write", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			open(b)
		}
	})
	b.Run("compact", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			b.StopTimer()
			l := open(b)
			b.StartTimer()
			compact(b, l)
		}
	})
	b.Run("lookup", func(b *testing.B) {
		l := open(b)
		compact(b, l)
		var size int64
		for _, name := range l.Current().Files(lake.TableSymbols) {
			st, err := l.Store().Root().Stat(name)
			if err != nil {
				b.Fatal(err)
			}
			size += st.Size()
		}
		e, err := Open(b.Context(), l)
		if err != nil {
			b.Fatal(err)
		}
		defer func() { _ = e.Close() }()
		res, err := e.SQL(b.Context(), `SELECT DISTINCT blob_oid FROM symbols ORDER BY hash(blob_oid) LIMIT 64`)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			got, err := e.SQL(b.Context(), `SELECT name, start_byte, end_byte FROM symbols WHERE blob_oid = '`+
				res.Rows[i%len(res.Rows)][0].(string)+`'`)
			if err != nil || len(got.Rows) == 0 {
				b.Fatal(len(got.Rows), err)
			}
		}
		b.ReportMetric(float64(size)/(1<<20), "file-MiB")
	})
}
