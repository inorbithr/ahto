package parquet_test

import (
	"reflect"
	"testing"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/parquet"
)

type order struct {
	ID    int64   `parquet:"id"`
	Email string  `parquet:"email"`
	Total float64 `parquet:"total"`
}

func open(t *testing.T, compression string) *parquet.Store {
	t.Helper()
	var s parquet.Settings
	s.SetDefaults()
	s.Dir, s.Compression, s.MaxRowsPerGroup = t.TempDir(), compression, 2
	store, err := parquet.Open(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestWriteReadEveryCodec(t *testing.T) {
	rows := []order{{1, "a@example.com", 9.5}, {2, "b@example.com", 20}, {3, "c@example.com", 0.25}}
	for _, codec := range adapters.ParquetCodecs {
		t.Run(codec, func(t *testing.T) {
			store := open(t, codec)
			if err := parquet.Write(store, "orders/2026-11.parquet", rows); err != nil {
				t.Fatal(err)
			}
			// Written again: the file is replaced, not appended to.
			if err := parquet.Write(store, "orders/2026-11.parquet", rows); err != nil {
				t.Fatal(err)
			}
			got, err := parquet.Read[order](store, "orders/2026-11.parquet")
			if err != nil || !reflect.DeepEqual(got, rows) {
				t.Fatalf("Read = %+v, %v", got, err)
			}
			// A part of the columns.
			ids, err := parquet.Read[struct {
				ID int64 `parquet:"id"`
			}](store, "orders/2026-11.parquet")
			if err != nil || len(ids) != 3 || ids[2].ID != 3 {
				t.Fatalf("Read of one column = %+v, %v", ids, err)
			}
			names, err := store.List()
			if err != nil || len(names) != 1 || names[0] != "orders/2026-11.parquet" {
				t.Fatalf("List = %v, %v (a temporary file must not stay)", names, err)
			}
			if err := store.Ping(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := store.Remove("orders/2026-11.parquet"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNamesStayInsideTheDirectory(t *testing.T) {
	store := open(t, "zstd")
	if err := parquet.Write(store, "../escape.parquet", []order{{ID: 1}}); err == nil {
		t.Fatal("a name outside the directory was written")
	}
	if _, err := parquet.Read[order](store, "/etc/hosts"); err == nil {
		t.Fatal("an absolute name was read")
	}
}

func TestValidate(t *testing.T) {
	var s parquet.Settings
	s.SetDefaults()
	if err := s.Validate(); err == nil {
		t.Fatal("settings with no dir passed")
	}
	s.Dir, s.Compression = "x", "brotli9"
	if err := s.Validate(); err == nil {
		t.Fatal("an unknown compression passed")
	}
}
