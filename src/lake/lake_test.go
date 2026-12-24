package lake

import (
	"bytes"
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/adapters/parquet"
)

type row struct {
	ID   string `parquet:"id"`
	Size int64  `parquet:"size"`
}

func settings(t testing.TB) Settings {
	t.Helper()
	var s Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	return s
}

func OpenWrite(t testing.TB, s Settings) *Lake {
	t.Helper()
	l, err := Open(t.Context(), s, Write)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// publishRows runs one crawl that writes n rows to the table "commits".
func publishRows(t testing.TB, l *Lake, n int) error {
	t.Helper()
	r, err := l.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	name, err := r.Table("commits")
	if err != nil {
		t.Fatal(err)
	}
	w, err := parquet.Create[row](l.Store(), name)
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		if _, err := w.Write(row{ID: strings.Repeat("a", i+1), Size: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	err = r.Publish(t.Context(), ManifestChange{Repos: map[string]RepoState{"ab12": {LastSnapshot: r.ID()}}})
	if err != nil {
		_ = r.Abort()
	}
	return err
}

// TestRowGroup checks the row group of each table: small for the tables read a few rows at
// a time by key, and never above the setting.
func TestRowGroup(t *testing.T) {
	var s Settings
	s.SetDefaults()
	want := map[string]int64{TableSymbols: 32_768, TableCalls: 32_768, TablePathChanges: 16_384, TableTreeFiles: 16_384}
	for _, table := range []string{TableSymbols, TableCalls, TablePathChanges, TableTreeFiles, TableTreeEntries, TableCommits} {
		if got := s.Parquet.RowGroup(table); got != cmp.Or(want[table], 122_880) {
			t.Errorf("RowGroup(%s) = %d, want %d", table, got, cmp.Or(want[table], 122_880))
		}
		if got := (Parquet{RowGroupRows: 1000}).RowGroup(table); got != 1000 {
			t.Errorf("RowGroup(%s) with row_group_rows 1000 = %d", table, got)
		}
	}
}

func TestLakeSettings(t *testing.T) {
	var s Settings
	s.SetDefaults()
	if s.Parquet.Compression != "zstd" || s.Parquet.RowGroupRows != 122_880 || s.LockTimeout != 0 || s.SyncInterval != 5*time.Minute || s.Security.FeedMaxAge != 7*24*time.Hour || s.Limits.QueryMemory != "50%" ||
		s.Limits.QueryTime != 10*time.Second || s.Limits.QueryRunning != 4 || s.Limits.QueryWait != 2*time.Second || s.Limits.SlowCall != 250*time.Millisecond || !strings.HasSuffix(s.Dir, filepath.Join("ahto", "lake")) {
		t.Errorf("defaults = %+v", s)
	}
	data := t.TempDir() // absolute on every OS; "/data" is not absolute on Windows
	t.Setenv("XDG_DATA_HOME", data)
	if d := DefaultDir(); d != filepath.Join(data, "ahto", "lake") {
		t.Errorf("DefaultDir with XDG_DATA_HOME = %q", d)
	}
	bad := s
	bad.Dir, bad.Parquet.Compression, bad.Parquet.MaxFileRows, bad.LockTimeout, bad.SyncInterval = "", "brotli", 0, -time.Second, time.Second
	bad.Security.FeedMaxAge = -time.Hour
	bad.Limits.QueryMemory = "lots"
	bad.Limits.QueryTime, bad.Limits.QueryRunning, bad.Limits.QueryWait = 0, -1, -time.Second
	err := bad.Validate()
	for _, want := range []string{"lake.dir", "lake.parquet", "lake.parquet.max_file_rows", "lake.lock_timeout", "lake.sync_interval", "lake.security.feed_max_age", "lake.limits.query_memory",
		"lake.limits.query_time", "lake.limits.query_running", "lake.limits.query_wait"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Validate lacks %q: %v", want, err)
		}
	}
	bad.Limits.AnswerMemory = "lots"
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "lake.limits.answer_memory") {
		t.Errorf("Validate lacks answer_memory: %v", err)
	}
	bad.Limits.SearchMemory = "lots"
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "lake.limits.search_memory") {
		t.Errorf("Validate lacks search_memory: %v", err)
	}
	for _, ok := range []string{"", "0MiB", "5%", "256MiB", "1GB"} {
		s.Limits.AnswerMemory = ok
		s.Limits.SearchMemory = ok
		if err := s.Validate(); err != nil && (strings.Contains(err.Error(), "answer_memory") || strings.Contains(err.Error(), "search_memory")) {
			t.Errorf("answer_memory or search_memory %q: %v", ok, err)
		}
	}
	for _, ok := range []string{"", "50%", "4GB", "512MiB", "1.5 gb"} {
		s.Limits.QueryMemory = ok
		if err := s.Validate(); err != nil && strings.Contains(err.Error(), "query_memory") {
			t.Errorf("query_memory %q: %v", ok, err)
		}
	}
}

func TestMemoryBytes(t *testing.T) {
	const gib = 1 << 30
	for _, c := range []struct {
		in    string
		total uint64
		want  int64
	}{
		{"256MiB", 0, 256 << 20}, {"1GB", 0, 1_000_000_000}, {"1gib", 0, gib}, {"64 KB", 0, 64_000}, {"2kib", 0, 2048},
		{"1TB", 0, 1_000_000_000_000}, {"1.5 GiB", 0, gib * 3 / 2}, {"0MiB", 0, 0},
		{"5%", 16 * gib, 16 * gib / 20}, {"5%", 0, 256 << 20}, {"100%", gib, gib},
	} {
		got, err := MemoryBytes(c.in, c.total)
		if err != nil || got != c.want {
			t.Errorf("MemoryBytes(%q, %d) = %d, %v; want %d", c.in, c.total, got, err, c.want)
		}
	}
	for _, in := range []string{"", "lots", "12", "5 %%x", "-1MB"} {
		if _, err := MemoryBytes(in, gib); err == nil {
			t.Errorf("MemoryBytes(%q) = no error", in)
		}
	}
}

func TestAnswerBudget(t *testing.T) {
	sum := func(b AnswerBudget) int64 { return b.Builtin + b.Wasm + b.State + b.Kept + b.Lapses + b.Arrows }
	for _, in := range []string{"256MiB", "1GB", "1000003KB"} {
		n, _ := MemoryBytes(in, 0)
		b := Limits{AnswerMemory: in}.Answers()
		if sum(b) != n {
			t.Errorf("%s: shares sum to %d, want %d", in, sum(b), n)
		}
		if b.Builtin != n*45/100 || b.Wasm != n*15/100 || b.State != n*30/100 {
			t.Errorf("%s: shares = %+v", in, b)
		}
	}
	if b := (Limits{}).Answers(); sum(b) != 256<<20 {
		t.Errorf("empty answer_memory = %+v, want the default", b)
	}
	if b := (Limits{AnswerMemory: "0MiB"}).Answers(); b != (AnswerBudget{}) {
		t.Errorf("0MiB = %+v, want no byte bound", b)
	}
	var s Settings
	s.SetDefaults()
	if s.Limits.AnswerMemory != "256MiB" {
		t.Errorf("default answer_memory = %q", s.Limits.AnswerMemory)
	}
}

// search_memory is the code indexes' bound in bytes: the default when empty or invalid
// (Validate refuses invalid), 0 when off.
func TestSearchBytes(t *testing.T) {
	for in, want := range map[string]int64{"": 1 << 30, "lots": 1 << 30, "0MiB": 0, "2GiB": 2 << 30, "64MiB": 64 << 20} {
		if got := (Limits{SearchMemory: in}).SearchBytes(); got != want {
			t.Errorf("SearchBytes(%q) = %d, want %d", in, got, want)
		}
	}
	var s Settings
	s.SetDefaults()
	if s.Limits.SearchMemory != DefaultSearchMemory {
		t.Errorf("default search_memory = %q", s.Limits.SearchMemory)
	}
}

// The Go heap's soft limit is 75% of the host's memory less query_memory, at least a
// quarter of it; 0 when the host's memory is unknown. Go plus query_memory leaves at least
// 20% of the host free for DuckDB's overshoot, cgo and stacks (the 10 GiB unit with
// query_memory 4GB that the kernel killed four times on 2026-12-07).
func TestGoMemoryLimit(t *testing.T) {
	const gib = 1 << 30
	three4 := func(total int64) int64 { return total / 4 * 3 }
	for _, c := range []struct {
		query string
		total uint64
		want  int64
	}{
		// query_memory for the gateway's engine, and half of it more for the stage engine.
		{"4GB", 10 * gib, 10 * gib / 4}, // 6 GB for DuckDB is over half of the host: cut, so Go keeps a quarter
		{"3GB", 10 * gib, three4(10*gib) - 4_500_000_000},
		{"20%", 20 * gib, three4(20*gib) - 6*gib},
		{"95%", 10 * gib, 10 * gib / 4},
		{"", 8 * gib, 8 * gib / 4}, // the default 50% and its share are 6 GiB of 8
		{"4GB", 0, 0},
		{"64GB", 10 * gib, 10 * gib / 4}, // query_memory above the host: the floor
	} {
		if got := (Limits{QueryMemory: c.query}).GoMemoryLimit(c.total); got < c.want || got > c.want+1 { // a cut share rounds to a byte
			t.Errorf("GoMemoryLimit(query %q, total %d) = %d, want %d", c.query, c.total, got, c.want)
		}
	}
	// The demo case: Go plus DuckDB's budget leaves at least a fifth of the unit free.
	const total = 10 * gib
	go3 := (Limits{QueryMemory: "3GB"}).GoMemoryLimit(total)
	if used := go3 + (Limits{QueryMemory: "3GB"}).DuckDBBytes(total); used > int64(total)/5*4 {
		t.Errorf("Go %d plus DuckDB 3GB and its stage share = %d leaves under 20%% of %d", go3, used, total)
	}
}

// The parse worker count follows the memory settings: fewer workers when the memory that
// Go's limit and query_memory leave free holds fewer at ParseWorkerBytes each, the CPUs
// when it holds enough, and lake.parse.workers over both.
func TestParseWorkers(t *testing.T) {
	const gib = 1 << 30
	with := func(query string, workers int) Settings {
		return Settings{Limits: Limits{QueryMemory: query}, Parse: Parse{Workers: workers}}
	}
	for _, c := range []struct {
		name    string
		s       Settings
		procs   int
		total   uint64
		goLimit int64
		want    int
		rule    string
	}{
		{"unknown memory", with("3GB", 0), 8, 0, 0, 8, "unknown memory"},
		{"big host", with("50%", 0), 48, 247 * gib, 0, 48, "cpus"},
		// 10 GiB: Go 7.5 GiB less 4.5 GB (the gateway's engine and the stage share) is 3.3 GiB, the
		// gateway's engine 3 GB, so 3.9 GiB stay free for workers (a stage engine does not run
		// while they parse): 15 workers.
		{"demo unit, 8 CPUs", with("3GB", 0), 8, 10 * gib, 0, 8, "cpus"},
		{"demo unit, 64 CPUs", with("3GB", 0), 64, 10 * gib, 0, 15, "memory"},
		{"4 GiB host", with("50%", 0), 64, 4 * gib, 0, 6, "memory"},
		{"query takes most", with("95%", 0), 64, 10 * gib, 0, 16, "memory"},
		{"tiny host", with("50%", 0), 8, 1 * gib, 0, 1, "memory"},
		// GOMEMLIMIT=4GiB on a 100 GiB host: 96 GiB less 3 GB is 93 GiB free, 372 workers, so
		// the CPUs; with 40 GiB of host and GOMEMLIMIT 30GiB, 7 GiB are free: 28 workers.
		{"GOMEMLIMIT on a big host", with("3GB", 0), 64, 100 * gib, 4 * gib, 64, "cpus"},
		{"GOMEMLIMIT near the host", with("3GB", 0), 64, 40 * gib, 30 * gib, 28, "memory"},
		{"setting wins", with("3GB", 2), 8, 10 * gib, 0, 2, "setting"},
		{"setting above memory", with("3GB", 32), 8, 10 * gib, 0, 32, "setting"},
	} {
		got, rule := c.s.ParseWorkers(c.procs, c.total, c.goLimit)
		if got != c.want || rule != c.rule {
			t.Errorf("%s: ParseWorkers = %d by %q, want %d by %q", c.name, got, rule, c.want, c.rule)
		}
	}
}

// The DuckDB thread count follows the engine's memory: fewer threads when the limit holds
// fewer at EngineThreadBytes each, the CPUs when it holds enough, and
// lake.limits.query_threads over both.
func TestEngineThreads(t *testing.T) {
	const gib = 1 << 30
	for _, c := range []struct {
		name    string
		threads int
		memory  string
		procs   int
		total   uint64
		want    int
		rule    string
	}{
		{"no limit", 0, "", 48, 247 * gib, 48, "unknown memory"},
		{"bad limit", 0, "lots", 48, 247 * gib, 48, "unknown memory"},
		{"demo engine, 48 CPUs", 0, "3GB", 48, 247 * gib, 11, "memory"},
		{"demo stage engine, 48 CPUs", 0, "1464844KiB", 48, 247 * gib, 5, "memory"},
		{"demo engine, 8 CPUs", 0, "3GB", 8, 10 * gib, 8, "cpus"},
		{"share of the host", 0, "50%", 64, 8 * gib, 16, "memory"},
		{"tiny limit", 0, "64MiB", 8, 10 * gib, 1, "memory"},
		{"setting wins", 2, "3GB", 48, 247 * gib, 2, "setting"},
		{"setting above memory", 32, "256MiB", 8, 10 * gib, 32, "setting"},
	} {
		got, rule := (Limits{QueryThreads: c.threads}).EngineThreads(c.procs, c.memory, c.total)
		if got != c.want || rule != c.rule {
			t.Errorf("%s: EngineThreads = %d by %q, want %d by %q", c.name, got, rule, c.want, c.rule)
		}
	}
	if err := (Settings{Limits: Limits{QueryThreads: -1}}).Validate(); err == nil || !strings.Contains(err.Error(), "query_threads") {
		t.Errorf("a negative query_threads: %v", err)
	}
}

// A stage engine gets lake.limits.stage_memory, else half of query_memory, as a size; the
// gateway's engine and the stage share together are held to half of the host, so the Go limit
// keeps a quarter and a quarter stays free.
func TestStageMemory(t *testing.T) {
	const gib = 1 << 30
	for _, c := range []struct {
		query, stage string
		total        uint64
		wantStage    string
		wantQuery    string
	}{
		{"3GB", "", 10 * gib, "1464843KiB", "3GB"},
		{"4GiB", "", 40 * gib, "2097152KiB", "4GiB"},
		// The default 50% and its half share are 75%: cut to 33% and 17%.
		{"50%", "", 40 * gib, "6990506KiB", "13981013KiB"},
		{"3GB", "2GB", 10 * gib, "1953125KiB", "3GB"},
		{"", "", 8 * gib, "", ""},
		// Over half of the host: both are cut by the same factor. 4 GiB and 2 GiB of 8 GiB: 2.67 and 1.33.
		{"50%", "", 8 * gib, "1398101KiB", "2796202KiB"},
		{"3GB", "6GB", 10 * gib, "3495253KiB", "1747626KiB"},
	} {
		l := Limits{QueryMemory: c.query, StageMemory: c.stage}
		if got := l.StageLimit(c.total); got != c.wantStage {
			t.Errorf("StageLimit(query %q stage %q, %d) = %q, want %q", c.query, c.stage, c.total, got, c.wantStage)
		}
		if got := l.QueryLimit(c.total); got != c.wantQuery {
			t.Errorf("QueryLimit(query %q stage %q, %d) = %q, want %q", c.query, c.stage, c.total, got, c.wantQuery)
		}
	}
	// Whatever the settings, Go's limit and DuckDB's two budgets leave a quarter of the host.
	for _, c := range []Limits{{QueryMemory: "3GB"}, {QueryMemory: "4GB"}, {QueryMemory: "95%"}, {}, {QueryMemory: "3GB", StageMemory: "9GB"}, {QueryMemory: "64GB"}} {
		for _, total := range []uint64{4 * gib, 10 * gib, 64 * gib} {
			if used := c.GoMemoryLimit(total) + c.DuckDBBytes(total); used > int64(total)/4*3 {
				t.Errorf("%+v on %d: Go %d plus DuckDB %d = %d, over 75%%", c, total, c.GoMemoryLimit(total), c.DuckDBBytes(total), used)
			}
		}
	}
	if err := (Settings{Limits: Limits{StageMemory: "lots"}}).Validate(); err == nil || !strings.Contains(err.Error(), "stage_memory") {
		t.Errorf("a bad stage_memory: %v", err)
	}
}

// A second writer gets ErrLocked at once, or after lock_timeout; a reader is not
// blocked.
func TestLockExclusive(t *testing.T) {
	s := settings(t)
	l := OpenWrite(t, s)
	if _, err := Open(t.Context(), s, Write); !errors.Is(err, ErrLocked) {
		t.Fatalf("second writer: %v", err)
	}
	s.LockTimeout = 300 * time.Millisecond
	start := time.Now()
	_, err := Open(t.Context(), s, Write)
	if !errors.Is(err, ErrLocked) || time.Since(start) < 250*time.Millisecond {
		t.Fatalf("second writer with a timeout: %v after %s", err, time.Since(start))
	}
	if pid := strconv.Itoa(os.Getpid()); !strings.Contains(err.Error(), "pid "+pid) {
		t.Errorf("second writer with a timeout: %q does not name the holder, pid %s", err, pid)
	}
	r, err := Open(t.Context(), s, Read)
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	_ = r.Close()

	s.LockTimeout = 5 * time.Second
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = l.Close()
	}()
	var logs bytes.Buffer
	ctx := zerolog.New(&logs).WithContext(t.Context())
	l2, err := Open(ctx, s, Write)
	if err != nil {
		t.Fatalf("waiting writer: %v", err)
	}
	_ = l2.Close()
	for _, want := range []string{"waiting for another ahto process", `"holder_pid":"` + strconv.Itoa(os.Getpid()), "took the write lock"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("waiting writer's log lacks %q:\n%s", want, logs.String())
		}
	}

	if _, err := Open(t.Context(), Settings{Dir: filepath.Join(t.TempDir(), "none")}, Read); err == nil {
		t.Error("reading a missing lake did not fail")
	}
}

// A failure before each publish step leaves the old manifest after reopening; after the
// commit point, the new one.
func TestPublishCrash(t *testing.T) {
	for step := stepData; step <= stepCleanup; step++ {
		s := settings(t)
		l := OpenWrite(t, s)
		if err := publishRows(t, l, 3); err != nil {
			t.Fatal(err)
		}
		crash := errors.New("crash")
		publishHook = func(n int) error {
			if n == step {
				return crash
			}
			return nil
		}
		err := publishRows(t, l, 5)
		publishHook = nil
		if !errors.Is(err, crash) {
			t.Fatalf("step %d: %v", step, err)
		}
		_ = l.Close()

		l = OpenWrite(t, s)
		m := l.Current()
		want := int64(3)
		if step == stepCleanup {
			want = 8
		}
		if m.Rows("commits") != want {
			t.Errorf("step %d: %d rows after reopening, want %d (seq %d)", step, m.Rows("commits"), want, m.Seq)
		}
		for _, f := range m.Tables["commits"] {
			if _, err := l.root.Stat(f.Path); err != nil {
				t.Errorf("step %d: published file %s: %v", step, f.Path, err)
			}
		}
		if entries, _ := os.ReadDir(filepath.Join(s.Dir, runsDir)); len(entries) != 0 {
			t.Errorf("step %d: runs/ not emptied: %v", step, entries)
		}
		if err := publishRows(t, l, 1); err != nil {
			t.Errorf("step %d: publishing after recovery: %v", step, err)
		}
		_ = l.Close()
	}
}

// Recovery deletes files no recent manifest names once they are an hour old, a missing
// manifest/current is rebuilt and a manifest above current is dropped.
func TestRecoverDeletesOrphans(t *testing.T) {
	s := settings(t)
	l := OpenWrite(t, s)
	for range 3 {
		if err := publishRows(t, l, 2); err != nil {
			t.Fatal(err)
		}
	}
	m := l.Current()
	first := m.Tables["commits"][0].Path
	_ = l.Close()

	orphan := filepath.Join(s.Dir, dataDir, "commits", "00000099-x-1.parquet")
	fresh := filepath.Join(s.Dir, dataDir, "commits", "00000098-x-1.parquet")
	for _, p := range []string{orphan, fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{orphan, filepath.Join(s.Dir, first), filepath.Join(s.Dir, manifestDir, manifestName(1))} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	uncommitted := filepath.Join(s.Dir, manifestDir, manifestName(m.Seq+1))
	if err := os.WriteFile(uncommitted, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(s.Dir, runsDir, "dead"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.Dir, currentFile)); err != nil {
		t.Fatal(err)
	}

	l = OpenWrite(t, s)
	defer func() { _ = l.Close() }()
	if got := l.Current(); got.Seq != m.Seq || got.Rows("commits") != 6 {
		t.Errorf("after recovery: seq %d, %d rows; want seq %d, 6 rows", got.Seq, got.Rows("commits"), m.Seq)
	}
	for p, gone := range map[string]bool{
		orphan: true, fresh: false, uncommitted: true,
		filepath.Join(s.Dir, first):                            false, // current still names it
		filepath.Join(s.Dir, manifestDir, manifestName(1)):     true,
		filepath.Join(s.Dir, runsDir, "dead"):                  true,
		filepath.Join(s.Dir, manifestDir, manifestName(m.Seq)): false,
	} {
		_, err := os.Stat(p)
		if gone != errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: gone = %v, want %v", filepath.Base(p), !gone, gone)
		}
	}

	// A manifest above a valid current was never committed and goes.
	if err := os.WriteFile(uncommitted, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	l = OpenWrite(t, s)
	if _, err := os.Stat(uncommitted); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("uncommitted manifest kept: %v", err)
	}
}

// A manifest whose checksum, format or lake id is wrong is refused.
func TestManifestChecksum(t *testing.T) {
	s := settings(t)
	l := OpenWrite(t, s)
	if err := publishRows(t, l, 1); err != nil {
		t.Fatal(err)
	}
	id := l.ID()
	_ = l.Close()
	p := filepath.Join(s.Dir, manifestDir, manifestName(1))
	b, err := os.ReadFile(p) //nolint:gosec // a path in the test lake
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeManifest(strings.NewReader(string(b)), id); err != nil {
		t.Fatalf("a good manifest: %v", err)
	}
	for name, doc := range map[string]string{
		"checksum": strings.Replace(string(b), `"rows": 1`, `"rows": 2`, 1),
		"lake id":  string(b),
		"unknown":  strings.Replace(string(b), `"format"`, `"extra": 1, "format"`, 1),
	} {
		lake := id
		if name == "lake id" {
			lake = "other"
		}
		if _, err := decodeManifest(strings.NewReader(doc), lake); err == nil {
			t.Errorf("%s: a bad manifest was accepted", name)
		}
	}
	// Reopening with a corrupt current manifest and no other falls back to an error,
	// not an empty lake.
	corrupt := strings.Replace(string(b), `"rows": 1`, `"rows": 2`, 1)
	if err := os.WriteFile(p, []byte(corrupt), 0o600); err != nil { //nolint:gosec // a path in the test lake
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), s, Write); err == nil {
		t.Error("a lake with only a corrupt manifest opened")
	}
}

// A manifest's checksum proves integrity, not authorship: a hostile lake can recompute it.
// So every file name a manifest lists must stay inside the lake — the query engine reads
// those names directly (absPaths + read_parquet), outside the os.Root the manifest is read
// through. A name that is absolute or climbs out with ".." is refused (atlas/rfc/0004).
func TestManifestRejectsNonLocalPaths(t *testing.T) {
	for _, bad := range []Manifest{
		{Format: Format, LakeID: "lake1", Tables: map[string][]File{"commits": {{Path: "../../etc/passwd.parquet", Rows: 1}}}},
		{Format: Format, LakeID: "lake1", Tables: map[string][]File{"commits": {{Path: "/etc/passwd.parquet", Rows: 1}}}},
		{Format: Format, LakeID: "lake1", Seen: map[string]string{"commit-sha1": "../../../x.parquet"}},
	} {
		b, err := bad.encode() // fills a correct checksum, so the gate under test is reached
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeManifest(strings.NewReader(string(b)), "lake1"); err == nil {
			t.Errorf("a manifest naming %v was accepted", bad.names())
		}
	}
	// A manifest that names only local paths still decodes.
	good := Manifest{Format: Format, LakeID: "lake1",
		Tables: map[string][]File{"commits": {{Path: "data/commits/part-0.parquet", Rows: 1}}},
		Seen:   map[string]string{"commit-sha1": "seen/commit-sha1.parquet"}}
	b, err := good.encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeManifest(strings.NewReader(string(b)), "lake1"); err != nil {
		t.Errorf("a local-path manifest was rejected: %v", err)
	}
}

// When query_memory and stage_memory are cut to fit half of the host, one warning says so, once
// per process; budgets that fit say nothing.
func TestBudgetCutWarns(t *testing.T) {
	const gib = 1 << 30
	var out bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&out)
	defer func() { log.Logger = old }()
	warned.Clear()

	(Limits{QueryMemory: "3GB"}).DuckDBBytes(10 * gib) // 4.5 GB of 5.4 GB: fits
	if out.Len() != 0 {
		t.Fatalf("a warning for budgets that fit: %s", out.String())
	}
	l := Limits{QueryMemory: "4GB"} // 4 GB and 2 GB are over half of 10 GiB
	l.DuckDBBytes(10 * gib)
	l.StageLimit(10 * gib)
	l.QueryLimit(10 * gib)
	if n := strings.Count(out.String(), "\n"); n != 1 {
		t.Fatalf("%d warning lines, want 1: %q", n, out.String())
	}
	for _, want := range []string{`"level":"warn"`, `"query_memory":4000000000`, `"query_memory_now":3579139413`, `"stage_memory":2000000000`, `"stage_memory_now":1789569706`, "cut so both fit half"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("warning %q misses %s", out.String(), want)
		}
	}
}

// A metadata store takes a small fixed share of the query budget: query_memory divided by
// StoreDivisor, the threads EngineThreads gives for that, at most StoreMaxThreads.
func TestStoreEngine(t *testing.T) {
	const gib = 1 << 30
	for _, c := range []struct {
		name    string
		l       Limits
		procs   int
		total   uint64
		threads int
		memory  string
	}{
		{"10 GB container, 48 CPUs", Limits{}, 48, 10 * gib, 1, "436906KiB"},
		{"big host", Limits{}, 48, 247 * gib, 4, "10791594KiB"},
		{"two CPUs", Limits{}, 2, 247 * gib, 2, "10791594KiB"},
		{"explicit query_memory", Limits{QueryMemory: "4GB"}, 48, 247 * gib, 1, "488281KiB"},
		{"tiny host keeps the floor", Limits{}, 8, 512 << 20, 1, "131072KiB"},
		{"setting is capped", Limits{QueryThreads: 32}, 48, 10 * gib, 4, "436906KiB"},
		{"query_memory not a size", Limits{QueryMemory: "lots"}, 48, 10 * gib, 0, ""},
	} {
		threads, memory := c.l.StoreEngine(c.procs, c.total)
		if threads != c.threads || memory != c.memory {
			t.Errorf("%s: StoreEngine = %d, %q, want %d, %q", c.name, threads, memory, c.threads, c.memory)
		}
	}
}
func TestSpillLimit(t *testing.T) {
	const gb = 1_000_000_000
	for _, c := range []struct {
		max   string
		free  uint64
		known bool
		want  string
	}{
		{"", 1000 * gb, true, "31250000KiB"}, // 32GB ceiling: a quarter of the disk is more
		{"", 165 * gb, true, "31250000KiB"},  // the demo's disk: the ceiling, not 4GB (#1410)
		{"", 100 * gb, true, "24414062KiB"},  // a quarter of 100GB
		{"", 8 * gb, true, "1953125KiB"},     // a quarter of 8GB
		{"", 8 * gb, false, "3906250KiB"},    // free space unknown: 4GB
		{"10GB", 8 * gb, true, "9765625KiB"}, // the setting wins
		{"0", 8 * gb, true, ""},              // DuckDB's own default
	} {
		if got := (Limits{SpillMax: c.max}).SpillLimit(c.free, c.known); got != c.want {
			t.Errorf("SpillLimit(%q, %d, %v) = %q, want %q", c.max, c.free, c.known, got, c.want)
		}
	}
}

// In a client query's process the spill goes no higher than query_spill, and never above what
// spill_max or the free disk allows; the engines of index builds do not see query_spill.
func TestQuerySpill(t *testing.T) {
	const gb = 1_000_000_000
	for _, c := range []struct {
		max, query string
		free       uint64
		want       string
	}{
		{"", "", 1000 * gb, "1953125KiB"},       // the default, 2GB
		{"", "1GB", 1000 * gb, "976562KiB"},     // the setting
		{"", "2GB", 4 * gb, "976562KiB"},        // a quarter of what is free is less
		{"500MB", "2GB", 100 * gb, "488281KiB"}, // spill_max is less
		{"0", "2GB", 100 * gb, "1953125KiB"},    // DuckDB's own cap is no way around it
		{"", "0", 1000 * gb, "31250000KiB"},     // no cap of its own: spill_max's
		{"0", "0", 1000 * gb, ""},
	} {
		l := Limits{SpillMax: c.max, QuerySpill: c.query}
		if got := l.ForClientQuery().SpillLimit(c.free, true); got != c.want {
			t.Errorf("client query, spill_max %q, query_spill %q, %d free: %q, want %q", c.max, c.query, c.free, got, c.want)
		}
		if got, want := l.SpillLimit(c.free, true), (Limits{SpillMax: c.max}).SpillLimit(c.free, true); got != want {
			t.Errorf("another engine, query_spill %q: %q, want %q", c.query, got, want)
		}
	}
	for v, ok := range map[string]bool{"": true, "0": true, "2GB": true, "-1GB": false, "4": false, "5%": false} {
		var s Settings
		s.SetDefaults()
		s.Dir, s.Limits.QuerySpill = t.TempDir(), v
		err := s.Validate()
		if bad := err != nil && strings.Contains(err.Error(), "query_spill"); bad == ok {
			t.Errorf("query_spill %q: error %v, want ok=%v", v, err, ok)
		}
	}
}

func TestValidateSpillMax(t *testing.T) {
	for v, ok := range map[string]bool{"": true, "0": true, "0GB": true, "4GB": true, "-1GB": false, "4": false, "5%": false} {
		var s Settings
		s.SetDefaults()
		s.Dir = t.TempDir()
		s.Limits.SpillMax = v
		err := s.Validate()
		if bad := err != nil && strings.Contains(err.Error(), "spill_max"); bad == ok {
			t.Errorf("spill_max %q: error %v, want ok=%v", v, err, ok)
		}
	}
}
