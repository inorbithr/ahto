package query

import (
	"bytes"
	"cmp"
	"crypto/sha1" //nolint:gosec // fixture object ids, not security
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	pq "github.com/parquet-go/parquet-go"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// pathChangeFixture is a lake whose path_changes holds rows rows in files of fileRows
// rows each, as a crawl and many syncs leave it: small files, keys that repeat across
// files, some paths NULL (not valid UTF-8, kept as path_raw) and ties of the whole sort
// key. Row i has the subject "s<i>", so its place is known. It returns the lake and the
// rows in file order.
func pathChangeFixture(t testing.TB, s lake.Settings, rows, fileRows int, paths int) (*lake.Lake, []lake.PathChangeRow) {
	t.Helper()
	s.Parquet.MaxFileRows = int64(fileRows)
	l := laketest.OpenWrite(t, s)
	r, err := l.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	w := lake.NewTableWriter[lake.PathChangeRow](l, r, lake.TablePathChanges)
	rng := rand.New(rand.NewPCG(7, 11))
	oid := func(n int) string {
		h := sha1.Sum([]byte(strconv.Itoa(n))) //nolint:gosec // fixture
		return hex.EncodeToString(h[:])
	}
	all := make([]lake.PathChangeRow, 0, rows)
	const chunk = 50_000
	for done := 0; done < rows; {
		part := make([]lake.PathChangeRow, 0, min(chunk, rows-done))
		for range cap(part) {
			i := done + len(part)
			p := rng.IntN(paths)
			row := lake.PathChangeRow{
				CommitOID: oid(rng.IntN(rows/3 + 1)), Status: "M",
				NewOID: ptr(oid(i)), NewMode: ptr("100644"),
				AuthorName: ptr("Author " + strconv.Itoa(rng.IntN(500))), AuthorEmail: ptr("a" + strconv.Itoa(rng.IntN(500)) + "@example.org"),
				AuthorTS: ptr(int64(1_500_000_000 + i)), Subject: ptr("s" + strconv.Itoa(i) + " " + subjectText(rng)),
				Size: ptr(int64(rng.IntN(1 << 20))), LineCount: ptr(int64(rng.IntN(5000))),
				Language: ptr("Go"),
			}
			if p%97 == 0 {
				row.PathRaw = []byte(fmt.Sprintf("raw/\xff%d", p))
			} else {
				row.Path = ptr(fmt.Sprintf("src/pkg%d/dir%d/file%d.go", p%301, p%47, p))
			}
			part = append(part, row)
		}
		if _, err := w.Write(part...); err != nil {
			t.Fatal(err)
		}
		if int64(rows) <= 1_000_000 {
			all = append(all, part...)
		}
		done += len(part)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Publish(t.Context(), lake.ManifestChange{}); err != nil {
		t.Fatal(err)
	}
	return l, all
}

// subjectText is about 70 characters of text that does not compress well, as a commit subject
// does.
func subjectText(rng *rand.Rand) string {
	b := make([]byte, 0, 80)
	for len(b) < 70 {
		for range 2 + rng.IntN(7) {
			b = append(b, byte('a'+rng.IntN(26)))
		}
		b = append(b, ' ')
	}
	return string(b)
}

func ptr[T any](v T) *T { return &v }

// pathChangeKey orders rows as the table's sort key does, NULLs last.
func pathChangeCmp(a, b lake.PathChangeRow) int {
	if c := cmpNull(a.Path, b.Path); c != 0 {
		return c
	}
	if c := cmpRaw(a.PathRaw, b.PathRaw); c != 0 {
		return c
	}
	return cmp.Compare(a.CommitOID, b.CommitOID)
}

func cmpNull(a, b *string) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(*a, *b)
}

func cmpRaw(a, b []byte) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return slices.Compare(a, b)
}

// TestCompactPathChangesRowForRow compacts path_changes into several ranges and checks
// that the table holds the same rows as before, in the sort key's order with equal keys
// in their old order, and that the old files are replaced (#1165).
func TestCompactPathChangesRowForRow(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	const rows = 9000
	l, in := pathChangeFixture(t, s, rows, 100, 400)
	before := l.Current()
	if n := len(before.Files(lake.TablePathChanges)); n != 90 {
		t.Fatalf("fixture has %d files, want 90", n)
	}
	// A few rows in a range's worth of keys: many ranges, though the table is small.
	old := compactRangeRows
	compactRangeRows = 1000
	t.Cleanup(func() { compactRangeRows = old })
	mt, err := begin(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	var bytes int64
	for _, f := range before.Tables[lake.TablePathChanges] {
		bytes += f.Bytes
	}
	cuts, err := mt.sortCuts(t.Context(), "path", sortedSource{from: readParquet(mt.e.dir, before.Files(lake.TablePathChanges), true), rows: rows, bytes: bytes})
	if err != nil || len(cuts) < 4 || !slices.IsSorted(cuts) {
		t.Fatalf("cuts %q: %v", cuts, err)
	}
	if err := mt.finish(t.Context(), lake.ManifestChange{}, errors.New("done")); err == nil {
		t.Fatal("abort did not report")
	}
	ws, err := Compact(t.Context(), l, []string{lake.TablePathChanges}, CompactMinFiles, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 1 || ws[0].RowsBefore != rows || ws[0].RowsAfter != rows || ws[0].FilesAfter >= ws[0].FilesBefore {
		t.Fatalf("compacted: %+v", ws)
	}
	want := slices.Clone(in)
	slices.SortStableFunc(want, pathChangeCmp)
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(t.Context(), `SELECT path, hex(path_raw), commit_oid, status, new_mode, new_oid, author_name, author_email,
author_ts, subject, size, line_count, is_binary, language FROM path_changes`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != rows {
		t.Fatalf("%d rows after, want %d", len(res.Rows), rows)
	}
	str := func(v any) string {
		if v == nil {
			return "<nil>"
		}
		return fmt.Sprint(v)
	}
	sp := func(p *string) any {
		if p == nil {
			return nil
		}
		return *p
	}
	for i, w := range want {
		raw := any(nil)
		if w.PathRaw != nil {
			raw = fmt.Sprintf("%X", w.PathRaw)
		}
		exp := []any{sp(w.Path), raw, w.CommitOID, w.Status, sp(w.NewMode), sp(w.NewOID), sp(w.AuthorName), sp(w.AuthorEmail),
			*w.AuthorTS, sp(w.Subject), *w.Size, *w.LineCount, nil, sp(w.Language)}
		for c, v := range exp {
			if str(res.Rows[i][c]) != str(v) {
				t.Fatalf("row %d column %s: got %v, want %v", i, res.Columns[c], res.Rows[i][c], v)
			}
		}
	}
}

// TestCompactPathChangesMemory compacts a large path_changes table, to measure the memory
// of the compaction (#1165). It runs only with AHTO_COMPACT_ROWS set: the rows, in files
// of AHTO_COMPACT_FILE_ROWS (default 10,000), under the lake's query_memory
// (AHTO_COMPACT_MEMORY, default the setting). With AHTO_COMPACT_DIR the lake is kept
// there and reused; AHTO_COMPACT_BUILD only builds it, AHTO_COMPACT_RANGE_ROWS sets the rows of a
// range (default: from the memory). The cgroup's memory.peak after the run is the number to read.
func TestCompactPathChangesMemory(t *testing.T) {
	v := os.Getenv("AHTO_COMPACT_ROWS")
	if v == "" {
		t.Skip("set AHTO_COMPACT_ROWS to run")
	}
	rows, err := strconv.Atoi(v)
	if err != nil {
		t.Fatal(err)
	}
	fileRows := 10_000
	if f := os.Getenv("AHTO_COMPACT_FILE_ROWS"); f != "" {
		if fileRows, err = strconv.Atoi(f); err != nil {
			t.Fatal(err)
		}
	}
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(cmp.Or(os.Getenv("AHTO_COMPACT_DIR"), t.TempDir()), "lake")
	if m := os.Getenv("AHTO_COMPACT_MEMORY"); m != "" {
		s.Limits.QueryMemory = m
	}
	var l *lake.Lake
	if _, err := os.Stat(s.Dir); err == nil {
		l = laketest.OpenWrite(t, s)
	} else {
		l, _ = pathChangeFixture(t, s, rows, fileRows, rows/20+1)
	}
	m := l.Current()
	if os.Getenv("AHTO_COMPACT_BUILD") != "" {
		t.Logf("built: %d files, %d rows", len(m.Files(lake.TablePathChanges)), m.Rows(lake.TablePathChanges))
		return
	}
	t.Logf("path_changes: %d files, %d rows", len(m.Files(lake.TablePathChanges)), m.Rows(lake.TablePathChanges))
	if r := os.Getenv("AHTO_COMPACT_RANGE_ROWS"); r != "" {
		n, err := strconv.ParseInt(r, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		old := compactRangeRows
		compactRangeRows = n
		t.Cleanup(func() { compactRangeRows = old })
	}
	ws, err := Compact(t.Context(), l, []string{lake.TablePathChanges}, CompactMinFiles, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("compacted: %+v; go heap sys %d MiB", ws, ms.Sys>>20)
}

// TestCompactPathChangesLowDistinct compacts tables with two, three and five distinct
// paths (some NULL: raw) in ranges of 500 rows: a range must not be empty and lossy,
// duplicated or overlapping, and the rows and their order must be exact. The table is
// read in file order, with no ORDER BY, on purpose: compaction's contract is that the
// files, read in order, are sorted by the key with equal keys in their old order, and
// readers of path_changes rely on it. new_oid is unique per row, so it shows the order of
// rows with equal keys.
func TestCompactPathChangesLowDistinct(t *testing.T) {
	old := compactRangeRows
	t.Cleanup(func() { compactRangeRows = old })
	for _, paths := range []int{2, 3, 5} {
		var s lake.Settings
		s.SetDefaults()
		s.Dir = filepath.Join(t.TempDir(), "lake")
		const rows = 6000
		l, in := pathChangeFixture(t, s, rows, 100, paths)
		compactRangeRows = 500
		ws, err := Compact(t.Context(), l, []string{lake.TablePathChanges}, CompactMinFiles, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("paths=%d: %+v files %v", paths, ws, len(l.Current().Files(lake.TablePathChanges)))
		if len(ws) != 1 || ws[0].RowsAfter != rows {
			t.Fatalf("paths=%d compacted: %+v", paths, ws)
		}
		want := slices.Clone(in)
		slices.SortStableFunc(want, pathChangeCmp)
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		res, err := e.SQL(t.Context(), `SELECT path, hex(path_raw), commit_oid, new_oid FROM path_changes`)
		_ = e.Close()
		if err != nil || len(res.Rows) != rows {
			t.Fatalf("rows %v %v", len(res.Rows), err)
		}
		for i, w := range want {
			var path, raw any
			if w.Path != nil {
				path = *w.Path
			}
			if w.PathRaw != nil {
				raw = fmt.Sprintf("%X", w.PathRaw)
			}
			got := res.Rows[i]
			if got[0] != path || got[1] != raw || got[2] != w.CommitOID || got[3] != *w.NewOID {
				t.Fatalf("paths=%d row %d: got %v, want %v %v %s %s", paths, i, got, path, raw, w.CommitOID, *w.NewOID)
			}
		}
	}
}

// symbolFixture is a lake whose symbols holds rows rows in files of fileRows rows each,
// with a long doc text per row, so the table is big to sort as rows though small as files.
func symbolFixture(t testing.TB, s lake.Settings, rows, fileRows int) *lake.Lake {
	t.Helper()
	s.Parquet.MaxFileRows = int64(fileRows)
	l := laketest.OpenWrite(t, s)
	r, err := l.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	w := lake.NewTableWriter[lake.SymbolRow](l, r, lake.TableSymbols)
	rng := rand.New(rand.NewPCG(3, 5))
	oid := func(n int) string {
		h := sha1.Sum([]byte(strconv.Itoa(n))) //nolint:gosec // fixture
		return hex.EncodeToString(h[:])
	}
	for done := 0; done < rows; {
		part := make([]lake.SymbolRow, 0, min(10_000, rows-done))
		for range cap(part) {
			i := done + len(part)
			part = append(part, lake.SymbolRow{
				BlobOID: oid(rng.IntN(rows / 8)), Idx: int32(i % 8), Kind: "function", Name: "F" + strconv.Itoa(i),
				StartByte: int32(i), EndByte: int32(i + 10), Exported: true,
				Signature: ptr("(a int) " + subjectText(rng)), Doc: ptr(subjectText(rng) + subjectText(rng)),
			})
		}
		if _, err := w.Write(part...); err != nil {
			t.Fatal(err)
		}
		done += len(part)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Publish(t.Context(), lake.ManifestChange{}); err != nil {
		t.Fatal(err)
	}
	return l
}

// biggestRowGroup returns the most rows in one row group of the files of table.
func biggestRowGroup(t *testing.T, l *lake.Lake, table string) int64 {
	t.Helper()
	var most int64
	for _, name := range l.Current().Files(table) {
		f, err := l.Store().Root().Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		st, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		pf, err := pq.OpenFile(f, st.Size())
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range pf.RowGroups() {
			most = max(most, g.NumRows())
		}
	}
	return most
}

// TestSymbolsRowGroups checks that the files of symbols have the small row groups of
// lake.Parquet.RowGroup both as a crawl writes them and after a compaction, as a read of a
// few files' symbols decodes a whole group for each.
func TestSymbolsRowGroups(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := symbolFixture(t, s, 100_000, 50_000)
	if got := biggestRowGroup(t, l, lake.TableSymbols); got != 32_768 {
		t.Errorf("biggest row group as written = %d, want 32768", got)
	}
	if _, err := Compact(t.Context(), l, []string{lake.TableSymbols}, CompactMinFiles, 0); err != nil {
		t.Fatal(err)
	}
	if got := biggestRowGroup(t, l, lake.TableSymbols); got > 32_768 || got < 16_384 {
		t.Errorf("biggest row group after a compaction = %d, want about 32768", got)
	}
}

// TestCompactSymbolsBiggerThanShare compacts a symbols table whose sort does not fit the
// stage engine's memory, with the estimate of the ranges off (as when the rows compress
// better than SortBytesPerRow assumes): the range that runs out of memory is cut in two
// until it fits, and the table holds the same rows in key order (#1330).
func TestCompactSymbolsBiggerThanShare(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	s.Limits.QueryMemory = "80MB"
	const rows = 300_000
	l := symbolFixture(t, s, rows, 5_000)
	old := compactRangeRows
	compactRangeRows = 1 << 40
	t.Cleanup(func() { compactRangeRows = old })
	var logOut bytes.Buffer
	oldLog := log.Logger
	log.Logger = zerolog.New(&logOut)
	t.Cleanup(func() { log.Logger = oldLog })
	oldFiles := l.Current().Files(lake.TableSymbols)
	ws, err := Compact(t.Context(), l, []string{lake.TableSymbols}, CompactMinFiles, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 1 || ws[0].RowsBefore != rows || ws[0].RowsAfter != rows || ws[0].FilesAfter >= ws[0].FilesBefore {
		t.Fatalf("compacted: %+v", ws)
	}
	// Each cut logs one info line with the table, the depth and a short hash, no values.
	cut := regexp.MustCompile(`"level":"info","table":"symbols","depth":\d+,"cut":"[0-9a-f]{8}","message":"query: a range ran out of memory and is cut in two"`)
	if !cut.MatchString(logOut.String()) {
		t.Errorf("no range-cut line in the log: %s", logOut.String())
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	src := readParquet(e.dir, l.Current().Files(lake.TableSymbols), true)
	var n, bad int64
	err = e.db.QueryRowContext(t.Context(), `SELECT count(*), count(*) FILTER (WHERE blob_oid < prev OR (blob_oid = prev AND idx < pidx)) FROM (
SELECT blob_oid, idx, lag(blob_oid) OVER w AS prev, lag(idx) OVER w AS pidx FROM `+src+` WINDOW w AS (ORDER BY filename, file_row_number))`).Scan(&n, &bad)
	if err != nil {
		t.Fatal(err)
	}
	if n != rows || bad != 0 {
		t.Fatalf("after: %d rows, %d out of order; want %d, 0", n, bad, rows)
	}
	// Every column of every row equals the old files' (their order is checked above): the
	// count, the sum and the xor of the hash of whole rows, filename and file_row_number apart.
	digest := func(from string) string {
		var sum string
		q := `SELECT CAST(count(*) AS VARCHAR) || ':' || CAST(sum(CAST(hash(d) AS HUGEINT)) AS VARCHAR) || ':' || CAST(bit_xor(hash(d)) AS VARCHAR)
FROM (SELECT * EXCLUDE (filename, file_row_number) FROM ` + from + `) AS d`
		if err := e.db.QueryRowContext(t.Context(), q).Scan(&sum); err != nil {
			t.Fatal(err)
		}
		return sum
	}
	if got, want := digest(src), digest(readParquet(e.dir, oldFiles, true)); got != want {
		t.Fatalf("the compacted rows differ from the old files: %s, want %s", got, want)
	}
}

// TestCompactSpillCapCutsRange compacts the symbols table with a spill cap so small that a
// range that spills fails with Out of Memory: the failure is the one the range cut answers
// (atlas/adr/0067), so the table still ends with the same rows, and the engine reports the
// cap (#1335).
func TestCompactSpillCapCutsRange(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	s.Limits.QueryMemory = "80MB"
	s.Limits.SpillMax = "30MB"
	const rows = 300_000
	l := symbolFixture(t, s, rows, 5_000)
	old := compactRangeRows
	compactRangeRows = 1 << 40
	t.Cleanup(func() { compactRangeRows = old })
	ws, err := Compact(t.Context(), l, []string{lake.TableSymbols}, CompactMinFiles, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 1 || ws[0].RowsBefore != rows || ws[0].RowsAfter != rows {
		t.Fatalf("compacted: %+v", ws)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	var got string
	if err := e.db.QueryRowContext(t.Context(), `SELECT current_setting('max_temp_directory_size')`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "28.6 MiB" {
		t.Errorf("max_temp_directory_size = %q, want 28.6 MiB (30MB)", got)
	}
}

// CompactSmall puts the files a table got since together and leaves its big one alone, whatever the
// average of all files is, and does nothing while they are few. A table every question opens is due
// earlier, and takes the others with it.
func TestCompactSmallLeavesBigFiles(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, rows := pathChangeFixture(t, s, 30_000, 1_000_000, 300)
	if fs := l.Current().Files(lake.TablePathChanges); len(fs) != 1 {
		t.Fatalf("%d files to start with, want 1", len(fs))
	}
	big := l.Current().Tables[lake.TablePathChanges][0]
	grow := func(files int) {
		t.Helper()
		for range files {
			r, err := l.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			w := lake.NewTableWriter[lake.PathChangeRow](l, r, lake.TablePathChanges)
			more := rows[:50:50]
			if _, err := w.Write(more...); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if err := r.Publish(t.Context(), lake.ManifestChange{}); err != nil {
				t.Fatal(err)
			}
			rows = append(rows, more...)
		}
	}
	merge := func(name string, want ...int) {
		t.Helper()
		ws, err := CompactSmall(t.Context(), l, big.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		for _, w := range ws {
			got = append(got, w.FilesBefore, w.FilesAfter)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: files before and after %v, want %v", name, got, want)
		}
	}
	grow(CompactMinFiles)
	merge("as many as the limit")
	grow(1)
	merge("one more", CompactMinFiles+2, 2)
	grow(CompactReadFiles + 1)
	calls := func(files int) {
		t.Helper()
		for range files {
			r, err := l.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			w := lake.NewTableWriter[lake.CallRow](l, r, lake.TableCalls)
			if _, err := w.Write(lake.CallRow{BlobOID: strings.Repeat("a", 40), Callee: "F"}); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if err := r.Publish(t.Context(), lake.ManifestChange{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	calls(CompactReadFiles)
	merge("few files of a table questions read")
	calls(1)
	// path_changes: the big one, the one put together above, and the new ones.
	merge("one more of them", CompactReadFiles+3, 2, CompactReadFiles+1, 1)
	if now := l.Current().Tables[lake.TablePathChanges]; now[0] != big {
		t.Fatalf("the big file was rewritten: %+v, was %+v", now[0], big)
	}
	got, err := lake.ReadTable[lake.PathChangeRow](l, lake.TablePathChanges)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, r := range rows {
		count[*r.Subject+r.CommitOID+*r.NewOID]++
	}
	for _, r := range got {
		count[*r.Subject+r.CommitOID+*r.NewOID]--
	}
	for k, n := range count {
		if n != 0 {
			t.Fatalf("row %s: %d too few after it", k, n)
		}
	}
}
