package lake

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pq "github.com/parquet-go/parquet-go"
)

// TestTableWriterText: a row group ends once its rows hold mostGroupText, and its file with it, so that a
// few rows of large text do not stay in memory. Rows of little text fill their group. Not parallel: it sets mostGroupText.
func TestTableWriterText(t *testing.T) {
	old := mostGroupText
	t.Cleanup(func() { mostGroupText = old })
	mostGroupText = 1 << 20
	for _, c := range []struct {
		name                string
		rows, bytes         int
		files, groups, most int
	}{
		{"large text", 50, 256 << 10, 13, 13, 1},
		{"little text", 5000, 100, 1, 1, 1},
	} {
		var s Settings
		s.SetDefaults()
		s.Dir = filepath.Join(t.TempDir(), "lake")
		l, err := Open(t.Context(), s, Write)
		if err != nil {
			t.Fatal(err)
		}
		r, err := l.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		w := NewTableWriter[CommentRow](l, r, TableComments)
		for i := range c.rows {
			if err := w.WriteGroup(CommentRow{BlobOID: strings.Repeat("a", 40), Idx: int32(i), Kind: "line", Text: Ptr(strings.Repeat("x", c.bytes))}); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		files, groups, rows := 0, 0, int64(0)
		if err := filepath.WalkDir(s.Dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(p, ".parquet") {
				return err
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()
			info, err := f.Stat()
			if err != nil {
				return err
			}
			pf, err := pq.OpenFile(f, info.Size())
			if err != nil {
				return err
			}
			if n := len(pf.RowGroups()); n > c.most {
				t.Errorf("%s: %d row groups in a file, want at most %d", c.name, n, c.most)
			}
			files, groups, rows = files+1, groups+len(pf.RowGroups()), rows+pf.NumRows()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if files != c.files || groups != c.groups || rows != int64(c.rows) {
			t.Errorf("%s: %d files, %d row groups, %d rows; want %d, %d, %d", c.name, files, groups, rows, c.files, c.groups, c.rows)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// Each column without bounds is one of its table: a name that is none would be ignored.
func TestTextColumns(t *testing.T) {
	for table, columns := range textColumns {
		for _, c := range columns {
			if _, ok := pq.SchemaOf(Rows[table]).Lookup(c); !ok {
				t.Errorf("%s has no column %s", table, c)
			}
		}
	}
}
