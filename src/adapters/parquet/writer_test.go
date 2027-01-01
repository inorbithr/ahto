package parquet_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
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

// Rows that are maps write with a schema given at run time, and a missing or nil value
// is a null.
func TestWriterSchemaMaps(t *testing.T) {
	store := open(t, "zstd")
	schema := pq.NewSchema("fn", pq.Group{"name": pq.Optional(pq.String()), "n": pq.Optional(pq.Int(64))})
	w, err := parquet.Create[map[string]any](store, "maps.parquet", parquet.Schema(schema))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(map[string]any{"name": "a", "n": int64(1)}, map[string]any{"name": nil, "n": int64(2)}, map[string]any{"name": "c"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	type row struct {
		Name *string `parquet:"name,optional"`
		N    *int64  `parquet:"n,optional"`
	}
	rows, err := parquet.Read[row](store, "maps.parquet")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || *rows[0].Name != "a" || *rows[0].N != 1 || rows[1].Name != nil || *rows[1].N != 2 || *rows[2].Name != "c" || rows[2].N != nil {
		t.Fatalf("rows = %+v", rows)
	}
}

// A large text stands in its compressed page. Beside it only the bounds of the row group hold it, unless the column has none.
func TestWriterBounds(t *testing.T) {
	type row struct {
		ID   int64  `parquet:"id"`
		Name string `parquet:"name"`
		Text string `parquet:"text"`
	}
	store := open(t, "zstd")
	name, text := strings.Repeat("name", 1000), strings.Repeat("text", 1000)
	w, err := parquet.Create[row](store, "t.parquet", parquet.NoBounds("text"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(row{1, name, text}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(store.Dir(), "t.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	if n, m := bytes.Count(b, []byte(name)), bytes.Count(b, []byte(text)); n != 2 || m != 0 {
		t.Errorf("the name stands %d times in the file and the text %d times; want 2 and 0", n, m)
	}
	if got, err := parquet.Read[row](store, "t.parquet"); err != nil || len(got) != 1 || got[0].Text != text {
		t.Errorf("read %d rows, %v", len(got), err)
	}
}
