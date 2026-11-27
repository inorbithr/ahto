package parquet_test

import (
	"os"
	"path/filepath"
	"testing"

	pq "github.com/parquet-go/parquet-go"

	"github.com/inorbithr/ahto/src/adapters/parquet"
)

// One million rows written in batches of 10,000 read back in order, and the file
// carries the key/value metadata.
func TestWriterStreams(t *testing.T) {
	store := open(t, "zstd")
	w, err := parquet.Create[order](store, "big/rows.parquet", parquet.KeyValue("schema_version", "1"), parquet.RowsPerGroup(122_880))
	if err != nil {
		t.Fatal(err)
	}
	const total, batch = 1_000_000, 10_000
	buf := make([]order, batch)
	for i := 0; i < total; i += batch {
		for j := range buf {
			buf[j] = order{ID: int64(i + j), Total: float64(j)}
		}
		if n, err := w.Write(buf...); err != nil || n != batch {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if _, err := os.Stat(filepath.Join(store.Dir(), "big/rows.parquet")); !os.IsNotExist(err) {
		t.Fatalf("the file appeared before Close: %v", err)
	}
	if w.Rows() != total {
		t.Fatalf("Rows = %d", w.Rows())
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err == nil {
		t.Error("a second Close did not fail")
	}
	got, err := parquet.Read[order](store, "big/rows.parquet")
	if err != nil || len(got) != total || got[0].ID != 0 || got[total-1].ID != total-1 {
		t.Fatalf("Read = %d rows, %v", len(got), err)
	}

	f, err := os.Open(filepath.Join(store.Dir(), "big/rows.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	info, _ := f.Stat()
	pf, err := pq.OpenFile(f, info.Size())
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := pf.Lookup("schema_version"); !ok || v != "1" {
		t.Errorf("schema_version metadata = %q, %v", v, ok)
	}
	if n := len(pf.RowGroups()); n != 9 {
		t.Errorf("row groups = %d; want 9 of at most 122,880 rows", n)
	}
}

// Abort leaves no file, neither the temporary one nor the name.
func TestWriterAbort(t *testing.T) {
	store := open(t, "snappy")
	w, err := parquet.Create[order](store, "x/a.parquet")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(order{ID: 1}); err != nil {
		t.Fatal(err)
	}
	if err := w.Abort(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(order{ID: 2}); err == nil {
		t.Error("Write after Abort did not fail")
	}
	entries, err := os.ReadDir(filepath.Join(store.Dir(), "x"))
	if err != nil || len(entries) != 0 {
		t.Errorf("after Abort the directory holds %v, %v", entries, err)
	}
	if _, err := parquet.Create[order](store, "../out.parquet"); err == nil {
		t.Error("Create outside the directory did not fail")
	}
}
