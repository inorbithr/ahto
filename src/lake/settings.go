// Package lake is ahto's store of crawled repositories: Parquet tables under one
// directory, a manifest that names the published files, a lock for writers and the Git
// mirrors the crawler fetches into (atlas/rfc/0004, Storage).
package lake

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/adapters/parquet"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/sysmem"
	"github.com/inorbithr/ahto/src/lake/lakedir"
)

// Settings are the lake section of the config.
type Settings struct {
	// Dir is the lake directory. Default $XDG_DATA_HOME/ahto/lake, else
	// $HOME/.local/share/ahto/lake. The global flag --lake sets it.
	Dir string `yaml:"dir"`
	// Locations are other lake directories a crawl writes some repositories and
	// organizations into; every other repository goes to Dir. The global flag --lake,
	// given on the command line, beats them all.
	Locations []Location `yaml:"locations"`
	// Git says how the crawler runs git.
	Git git.Settings `yaml:"git"`
	// Limits bound what one crawl takes in.
	Limits Limits `yaml:"limits"`
	// Parquet says how table files are written.
	Parquet Parquet `yaml:"parquet"`
	// Content says which blobs keep their text in blob_contents.
	Content Content `yaml:"content"`
	// Parse says what ahto parse and the parse stage of a crawl store.
	Parse Parse `yaml:"parse"`
	// Derive says what the read models hold beyond the default.
	Derive Derive `yaml:"derive"`
	// LockTimeout is how long a writer waits for another ahto process to release the
	// lake. Default 0: fail at once with ErrLocked.
	LockTimeout time.Duration `yaml:"lock_timeout"`
	// SyncInterval is how often the server syncs a repository that has no interval of its
	// own (SetSyncSchedule sets one, 0 among them to turn it off). 0 turns the default off;
	// else from MinSyncInterval to MaxSyncInterval. Default 5 minutes.
	SyncInterval time.Duration `yaml:"sync_interval"`
	// Webhook lets a git host tell the server a repository changed, so it syncs at once.
	Webhook Webhook `yaml:"webhook"`
	// Security says how the security posture reads the advisory feeds.
	Security Security `yaml:"security"`
}

// DefaultFeedMaxAge is how old the latest advisory sync may be before a posture with no
// finding is graded unknown. The default feeds change daily; a week is a missed sync run.
const DefaultFeedMaxAge = 7 * 24 * time.Hour

// Security is lake.security.
type Security struct {
	// FeedMaxAge is how old the latest advisory sync may be. Older, the posture says
	// feeds: stale and a repository with no finding has no grade (unknown), not grade A;
	// findings still grade. 0 turns the check off. Default 168h (7 days).
	FeedMaxAge time.Duration `yaml:"feed_max_age"`
	// FirstSync lets `ahto serve` run one sync of the default advisory feeds in the
	// background when no feed has ever synced (#777). It never blocks startup, runs once per
	// start, and skips public mode and --stdio. false leaves the first sync to
	// `ahto security sync`, for an air-gapped host. Env: AHTO_LAKE_SECURITY_FIRST_SYNC.
	// Default true.
	FirstSync bool `yaml:"first_sync"`
}

// Webhook is lake.webhook: the GitHub webhook route of `ahto serve`, /hooks/v1/github.
type Webhook struct {
	// SecretFile is a file that holds the webhook's secret, the same one set on GitHub.
	// Every delivery must be signed with it (X-Hub-Signature-256). Empty turns the route
	// off. The secret lives in a file so the config can be shared or committed.
	SecretFile string `yaml:"secret_file"`
}

// Derive says what query.Derive writes (atlas/rfc/0005).
type Derive struct {
	// TagTrees writes tree_files for every tag whose commit the lake has, also for tags the
	// crawl did not select, so an analysis can be pinned to a release. Each distinct root
	// tree is one git ls-tree and as many rows as the tree has files (about 14,000 for
	// golang/go, 531 tags). Default false: only selected refs and each head get a tree.
	TagTrees bool `yaml:"tag_trees"`
}

// Bounds of a sync interval; 0 means off.
const (
	MinSyncInterval     = time.Minute
	MaxSyncInterval     = 30 * 24 * time.Hour
	DefaultSyncInterval = 5 * time.Minute
)

// Parquet says how the lake writes its table files.
type Parquet struct {
	// Compression is none, snappy, gzip, zstd or lz4. Default zstd.
	Compression string `yaml:"compression"`
	// RowGroupRows is the most rows in one row group. Default 122,880, DuckDB's own. The
	// tables read a few rows at a time by key use smaller groups (RowGroup).
	RowGroupRows int64 `yaml:"row_group_rows"`
	// MaxFileRows rolls a run to a new file of a table after this many rows. Default
	// 10,000,000.
	MaxFileRows int64 `yaml:"max_file_rows"`
}

// Row groups of the tables whose queries read a short run of rows by key. A Parquet reader
// decodes whole row groups, so the group is the least such a query reads, and every query
// also weighs every group, so a group must not be too small either.
const (
	// readModelRowGroup is for the read models: at DuckDB's default of 122,880 rows, the run
	// of path_changes under src/runtime of golang/go (38,607 of 400,876 rows) took 17 ms to
	// read, and 8 ms at 16,384 (atlas/rfc/0005, Built in chunk 2).
	readModelRowGroup = 16_384
	// blobRowGroup is for symbols and calls, which a page reads for a few hundred files at
	// once, each in a group of its own as blob ids are hashes. On 23 M calls, 40 files took
	// 17 ms at 122,880, 8 ms at 32,768 and 9 ms at 16,384 (atlas/studies/0026).
	blobRowGroup = 32_768
)

// RowGroup is the most rows in one row group of a file of table: RowGroupRows, or less for
// a table read a few rows at a time by key. The large base tables keep RowGroupRows:
// tree_entries of golang/go in groups of 16,384 (1,299 groups) made a lookup of one tree
// slower, 11 ms against 4 ms, as each query weighs every group.
func (p Parquet) RowGroup(table string) int64 {
	n := p.RowGroupRows
	switch table {
	case TablePathChanges, TableTreeFiles:
		n = readModelRowGroup
	case TableSymbols, TableCalls:
		n = blobRowGroup
	}
	return min(n, p.RowGroupRows)
}

// Content scopes, for lake.content.scope.
const (
	ContentBaseline = "baseline"
	ContentAll      = "all"
	ContentNone     = "none"
)

// Content says which new blobs a crawl copies into blob_contents (atlas/rfc/0004,
// blob_contents). Only text is copied: valid UTF-8, no NUL byte in the first 8,000 bytes
// and at most MaxBytes. A blob is copied once, by the crawl that first reads it; a later
// change of scope does not fill in blobs already in the lake.
type Content struct {
	// Scope is baseline (the blobs of the baseline commit's tree), all (every new blob)
	// or none. Default baseline.
	Scope string `yaml:"scope"`
	// MaxBytes is the largest blob copied. Default 1 MiB.
	MaxBytes int64 `yaml:"max_bytes"`
}

// Parse says what the parse stage stores (atlas/rfc/0004), for Go and the tree-sitter languages.
type Parse struct {
	// Enabled runs the parse stage after each crawl. Default true; false, or --no-parse for
	// one crawl, leaves the new source files unparsed until ahto parse, which runs either way.
	Enabled bool `yaml:"enabled"`
	// SyntaxNodes stores every syntax node of every parsed blob in syntax_nodes. It is the
	// largest table: 1.04 billion rows and 3.1 GB for the 191,272 distinct Go blobs of
	// golang/go. Default true; --no-syntax-nodes turns it off for one run.
	SyntaxNodes bool `yaml:"syntax_nodes"`
	// MaxBytes is the largest blob parsed; a larger one gets parse_status skipped_size.
	// Default 4 MiB, at most 1 GiB.
	MaxBytes int64 `yaml:"max_bytes"`
	// Workers is how many blobs the parse stage parses at once. 0 derives it from the
	// machine's memory and the CPUs (ParseWorkers): a parse worker keeps tree-sitter's C
	// memory outside the Go heap and outside DuckDB's limit. Default 0.
	Workers int `yaml:"workers"`
	// SkipGenerated leaves out blobs go-enry marks generated (parse_status
	// skipped_generated). Default true.
	SkipGenerated bool `yaml:"skip_generated"`
	// MinFree is the free space the data folder's disk must keep beyond what a parse slice is
	// estimated to write (the slice's source bytes times the ratio the lake's own parse runs
	// measured, else a default). A slice that would leave less stops the run with an error
	// before it writes anything, and the slices already published stay. Default 1 GiB; 0 keeps
	// no reserve and refuses a slice only when the estimate itself does not fit; a negative
	// value turns the check off.
	MinFree int64 `yaml:"min_free_bytes"`
}

// store is the parquet adapter's settings for a lake at dir.
func (p Parquet) store(dir string, create bool) parquet.Settings {
	return parquet.Settings{Dir: dir, Create: create, Compression: p.Compression, MaxRowsPerGroup: p.RowGroupRows}
}

// memorySize is a DuckDB memory_limit: a size in bytes with a unit, or a share in percent.
var memorySize = regexp.MustCompile(`^(?i)[0-9]+(\.[0-9]+)?\s*(%|[KMGT]i?B)$`)

// Limits bound one crawl (atlas/rfc/0004, Limits).
type Limits struct {
	// BlobScanBytes is the largest blob that is scanned; a larger one is recorded with
	// scanned=false. Default 16 MiB.
	BlobScanBytes int64 `yaml:"blob_scan_bytes"`
	// MaxRefs fails a crawl of a remote advertising more refs. Default 100,000.
	MaxRefs int `yaml:"max_refs"`
	// MaxPathBytes flags a tree entry with a longer path. Default 4,096.
	MaxPathBytes int `yaml:"max_path_bytes"`
	// MaxTreeEntries fails a crawl with a larger tree. Default 1,000,000.
	MaxTreeEntries int `yaml:"max_tree_entries"`
	// QueryMemory is the most memory DuckDB takes for one query engine (queries, derive,
	// compaction), as a size such as "4GB" or a share of the machine's memory such as
	// "50%"; empty leaves it to DuckDB. What does not fit spills to disk where the step allows it. Default 50%: the
	// crawl process and the gateway each open an engine, and DuckDB's own default of 80%
	// let a big derive run the machine out of memory (atlas/studies/0007).
	QueryMemory string `yaml:"query_memory"`
	// QueryThreads is how many threads each DuckDB engine uses. 0 derives it (EngineThreads):
	// one per CPU, fewer when the engine's memory holds fewer at EngineThreadBytes each. Every
	// engine uses all cores otherwise, and DuckDB's memory in a heavy step grows with its threads
	// (atlas/studies/0007). Default 0.
	QueryThreads int `yaml:"query_threads"`
	// StageMemory is the most memory the DuckDB engine of a stage takes (a parse run's
	// candidates, measure and Supersede, a derive, a compaction), as a size or a share of the
	// machine's memory. A stage opens one engine at a time next to the one that answers queries.
	// Empty is half of query_memory. query_memory and stage_memory together are held to half of
	// the machine's memory, so the Go limit keeps a quarter and a quarter stays free.
	StageMemory string `yaml:"stage_memory"`
	// SpillMax is the most disk one DuckDB engine may spill to its temp directory
	// (max_temp_directory_size), as a size such as "4GB". Empty is the lesser of 32GB and a
	// quarter of the disk's free space when the engine opens (SpillLimit). A spill past it
	// fails the step with Out of Memory, which cuts a compaction range in two and tries again
	// (atlas/adr/0067). "0" leaves DuckDB's own default, 90% of the free space.
	SpillMax string `yaml:"spill_max"`
	// QuerySpill is the most disk one SQL query of a client may spill, as a size such as "2GB":
	// a query runs in a process of its own (src/source/isolate.go), so it does not draw on the
	// budget index builds and compaction share. It only ever lowers what SpillMax allows. "0"
	// leaves SpillMax alone. Default DefaultQuerySpill (atlas/studies/0153).
	QuerySpill string `yaml:"query_spill"`
	// SpillCeiling is QuerySpill in a client query's process: SpillLimit goes no higher.
	SpillCeiling string `yaml:"-"`
	// QueryTime is the longest one SQL query a client sends may run in public mode
	// (gateway.public); a longer timeout the query asks for is cut to it. Off public mode a
	// query keeps its own timeout, at most query.MaxSelectTime. Default 10 seconds.
	QueryTime time.Duration `yaml:"query_time"`
	// QueryRunning is how many SQL queries clients send may run at once in public mode.
	// DuckDB has no memory limit per query, only QueryMemory for the engine, so this is what
	// keeps a few heavy queries from taking it all. Default 4.
	QueryRunning int `yaml:"query_running"`
	// QueryWait is how long a query waits for a free place before it is refused with
	// "too many queries are running" (HTTP 429). Default 2 seconds; 0 refuses at once.
	QueryWait time.Duration `yaml:"query_wait"`
	// SlowCall is how long a source call (GetFile and the others the state caches) takes
	// before the gateway logs one "slow source call" line with its repository, snapshot and
	// phase times. Negative turns the line off; 0 logs every call. Default 250 ms (#348).
	SlowCall time.Duration `yaml:"slow_call"`
	// AnswerMemory is the most memory all the in-memory answer caches take together (the
	// built-in answers, wasm results, the source state cache, kept scans, lapses and Arrow
	// answers), as a size such as "256MiB" or "1GB", or a share of the machine's memory
	// such as "5%". "0MiB" (zero bytes) sets no byte bound, so only the entry counts bound
	// the caches. Default 256MiB (atlas/rfc/0043).
	AnswerMemory string `yaml:"answer_memory"`
	// SearchMemory is the most memory the code indexes of Search take together: the text
	// of each repository's head, read once so a code search is answered from memory
	// instead of a git grep per call (ADR 0045). A size or a share of the machine's memory
	// as for AnswerMemory; "0MiB" turns the indexes off. The code indexes and the search
	// indexes of every repository share it. Default 1GiB: nine repositories, one of them
	// golang/go, take about 578 MiB together (#482).
	SearchMemory string `yaml:"search_memory"`
}

// DefaultSearchMemory is the search_memory a lake starts with.
const DefaultSearchMemory = "1GiB"

// SearchBytes is SearchMemory in bytes: 0 when the code indexes are off. An empty or
// invalid setting is the default.
func (l Limits) SearchBytes() int64 {
	s := cmp.Or(l.SearchMemory, DefaultSearchMemory)
	n, err := MemoryBytes(s, sysmem.Total())
	if err != nil {
		n, _ = MemoryBytes(DefaultSearchMemory, 0)
	}
	return max(n, 0)
}

// HostMemory is the memory this process may use: the machine's, or its cgroup's memory.max
// when that is lower (sysmem.Total), 0 when unknown.
func HostMemory() uint64 { return sysmem.Total() }

// GoMemoryLimit is the soft limit for the Go heap on a host with total bytes of memory
// (sysmem.Total: the machine's, or its cgroup's memory.max): 75% of it, less the memory
// DuckDB may take (DuckDBBytes: the engine that answers queries and the stage engine next to
// it), which lives outside the Go heap. 0 when total is unknown. DuckDBBytes is held to half
// of total, so the Go limit is never under a quarter of total, and the quarter that stays
// free is for what no budget counts: DuckDB past its memory_limit, cgo (tree-sitter, index
// builds) and stacks. search_memory is not taken off: the code and search indexes are Go heap,
// so they sit under this limit. The indexes, the caches and the garbage between collections
// all sit under it; without it the heap grows to twice its live size, whatever the host holds.
func (l Limits) GoMemoryLimit(total uint64) int64 {
	if total == 0 {
		return 0
	}
	return max(int64(total)/4*3-l.DuckDBBytes(total), int64(total)/4)
}

// StageDivisor makes the default stage_memory: query_memory divided by it.
const StageDivisor = 2

// budgets are the bytes of the engine that answers queries (query_memory, default 50%) and of
// a stage engine (stage_memory, default query_memory divided by StageDivisor), together at
// most half of total when total is known: both are cut by the same factor when they are
// over, so Go's limit keeps its quarter. ok is false when query_memory is not a size.
func (l Limits) budgets(total uint64) (query, stage int64, ok bool) {
	q, err := MemoryBytes(cmp.Or(l.QueryMemory, "50%"), total)
	if err != nil || q <= 0 {
		return 0, 0, false
	}
	st := q / StageDivisor
	if l.StageMemory != "" {
		if n, err := MemoryBytes(l.StageMemory, total); err == nil && n > 0 {
			st = n
		}
	}
	if half := int64(total) / 2; total > 0 && q+st > half {
		cutQ, cutSt := int64(float64(q)*float64(half)/float64(q+st)), int64(float64(st)*float64(half)/float64(q+st))
		warnCut(q, cutQ, st, cutSt, total)
		q, st = cutQ, cutSt
	}
	return q, st, true
}

// warned is the cuts already logged, so a process that asks for its budgets many times says it once.
var warned sync.Map

// warnCut logs, once per distinct cut, that query_memory and stage_memory were cut to fit half
// of the host.
func warnCut(q, cutQ, st, cutSt int64, total uint64) {
	key := [5]int64{q, cutQ, st, cutSt, int64(total)}
	if _, dup := warned.LoadOrStore(key, true); dup {
		return
	}
	log.Warn().Int64("query_memory", q).Int64("query_memory_now", cutQ).Int64("stage_memory", st).Int64("stage_memory_now", cutSt).
		Uint64("host_memory", total).Msg("lake: query_memory and stage_memory are cut so both fit half of the host's memory")
}

// DuckDBBytes is the memory the DuckDB engines of one process may take together: the engine
// that answers queries and the one stage engine that runs next to it (a parse run's
// candidates, measure and Supersede, a derive, a compaction). The stage engines of one run
// open one after another, never two at once. 0 when query_memory is not a size or a share.
func (l Limits) DuckDBBytes(total uint64) int64 {
	q, st, _ := l.budgets(total)
	return q + st
}

// QueryLimit is the memory_limit of the engine that answers queries: query_memory, cut when
// it and the stage share are over half of total; "" when query_memory is empty (DuckDB's own).
func (l Limits) QueryLimit(total uint64) string {
	q, _, ok := l.budgets(total)
	if l.QueryMemory == "" || !ok {
		return l.QueryMemory
	}
	if want, err := MemoryBytes(l.QueryMemory, total); err == nil && want == q {
		return l.QueryMemory
	}
	return fmt.Sprintf("%dKiB", max(q/1024, 1))
}

// QueryBytes is QueryLimit in bytes; 0 when there is none.
func (l Limits) QueryBytes(total uint64) int64 {
	if l.QueryMemory == "" {
		return 0
	}
	q, _, _ := l.budgets(total)
	return q
}

// StageLimit is the memory_limit of an engine a stage (parse, derive, compaction, gc) opens
// next to the one that answers queries: stage_memory, else half of query_memory, as a size.
// "" when query_memory is empty (DuckDB's own); the setting as it is when it is not a size.
func (l Limits) StageLimit(total uint64) string {
	_, st, ok := l.budgets(total)
	if l.QueryMemory == "" || !ok {
		return l.QueryMemory
	}
	return fmt.Sprintf("%dKiB", max(st/1024, 1))
}

// DefaultSpillMax is the most a spill may take when spill_max is empty, and SpillFreeShare
// the share of the disk's free space it may take: a quarter, because a gateway engine and a
// stage engine can spill at once and the lake and its logs need room too. The cap is one
// budget for the whole engine (DuckDB's max_temp_directory_size is per database instance), so
// every statement that runs on it at once draws on it: a search index build, a warm-up and
// visitors' queries on a large repository. 4GB was too small for them (#1410); the free-disk
// share is what keeps a runaway spill from filling the disk, so the ceiling above it is
// high. DefaultSpillUnknown is the cap when the system does not say how much disk is free.
const (
	DefaultSpillMax     = 32_000_000_000
	DefaultSpillUnknown = 4_000_000_000
	SpillFreeShare      = 4
)

// DefaultQuerySpill is lake.limits.query_spill when the config names none. With query_running
// queries at once a gateway writes at most that many times it.
const DefaultQuerySpill = "2GB"

// ForClientQuery is l for the process of one client query: its spill goes no higher than
// query_spill.
func (l Limits) ForClientQuery() Limits {
	if l.QuerySpill != "0" {
		l.SpillCeiling = cmp.Or(l.QuerySpill, DefaultQuerySpill)
	}
	return l
}

// SpillLimit is the max_temp_directory_size of an engine that spills to a disk with free
// bytes free (known is false when the system does not say): spill_max, else the lesser of
// DefaultSpillMax and free divided by SpillFreeShare (DefaultSpillUnknown when free is not
// known), and never more than the ceiling ForClientQuery sets. "" leaves DuckDB's default
// (spill_max "0" and no ceiling).
func (l Limits) SpillLimit(free uint64, known bool) string {
	size := func(v string) int64 {
		n, err := MemoryBytes(v, 0)
		if err != nil {
			return 0
		}
		return n
	}
	ceiling := size(l.SpillCeiling)
	var n int64 // 0: no limit of its own
	switch {
	case l.SpillMax != "":
		n = size(l.SpillMax)
	case known:
		n = max(1, min(DefaultSpillMax, int64(free/SpillFreeShare))) //nolint:gosec // a quarter of a disk fits int64
	default:
		n = DefaultSpillUnknown
	}
	if ceiling > 0 && (n <= 0 || n > ceiling) {
		n = ceiling
	}
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("%dKiB", max(n/1024, 1))
}

// EngineThreadBytes is the memory one DuckDB thread gets in EngineThreads.
const EngineThreadBytes = 256 << 20

// EngineThreads is how many threads a DuckDB engine with the memory limit memory (a size or
// a share of total, "" for none) uses on procs CPUs, and which rule chose it: "setting"
// (lake.limits.query_threads), "unknown memory" (no usable limit: procs), "memory" (the
// limit holds fewer threads than procs at EngineThreadBytes each) or "cpus". At least 1.
func (l Limits) EngineThreads(procs int, memory string, total uint64) (int, string) {
	if l.QueryThreads > 0 {
		return l.QueryThreads, "setting"
	}
	n, err := MemoryBytes(memory, total)
	if memory == "" || err != nil || n <= 0 {
		return max(procs, 1), "unknown memory"
	}
	if t := int(n / EngineThreadBytes); t < procs {
		return max(1, t), "memory"
	}
	return max(procs, 1), "cpus"
}

// StoreDivisor makes the memory of a metadata store (tasks, runs, debug): query_memory divided by it.
const StoreDivisor = 8

// StoreMaxThreads is the most threads a metadata store's DuckDB uses.
const StoreMaxThreads = 4

// StoreMinBytes is the least memory a metadata store gets.
const StoreMinBytes = 128 << 20

// StoreEngine is the threads and memory_limit of a small DuckDB store (the task store, the
// run table, the debug store) on procs CPUs and total bytes of host memory: a share of the
// query budget (query_memory divided by StoreDivisor, at least StoreMinBytes), and the threads
// EngineThreads gives for that memory, at most StoreMaxThreads. A store has no stage and holds
// metadata, so it takes no more. When query_memory is not a size it is 0 threads and "": DuckDB's own.
func (l Limits) StoreEngine(procs int, total uint64) (threads int, memory string) {
	q, _, ok := l.budgets(total)
	if !ok {
		return 0, ""
	}
	memory = fmt.Sprintf("%dKiB", max(q/StoreDivisor, StoreMinBytes)/1024)
	threads, _ = l.EngineThreads(procs, memory, total)
	return min(threads, StoreMaxThreads), memory
}

// ParseWorkerBytes is the memory one parse worker keeps outside the Go heap and outside
// DuckDB's limit: tree-sitter's C allocations and the allocator's arenas (atlas/studies/0007).
const ParseWorkerBytes = 256 << 20

// ParseWorkers is how many blobs the parse stage parses at once on a host with total bytes
// of memory (sysmem.Total) and procs CPUs, and which rule chose it: "setting"
// (lake.parse.workers), "unknown memory" (total 0: procs), "memory" (the memory that the
// Go limit and query_memory leave free holds fewer workers than procs at ParseWorkerBytes
// each) or "cpus". goLimit is the Go heap's limit in force (a GOMEMLIMIT the operator set,
// else what GoMemoryLimit gave); 0 or less means GoMemoryLimit(total). At least 1.
//
// The free memory it divides is the host less Go's limit less the gateway's engine
// (QueryBytes), and not less the stage share that GoMemoryLimit also leaves out. That is
// consistent because a stage engine (candidates, measure, Supersede) runs before the workers
// start or after they end, never while they parse, so the workers may use the room kept for it;
// the gateway's engine is open all the time, so it counts.
func (s Settings) ParseWorkers(procs int, total uint64, goLimit int64) (int, string) {
	if s.Parse.Workers > 0 {
		return s.Parse.Workers, "setting"
	}
	if total == 0 {
		return max(procs, 1), "unknown memory"
	}
	if goLimit <= 0 {
		goLimit = s.Limits.GoMemoryLimit(total)
	}
	free := int64(total) - goLimit
	// The memory of the gateway's engine counts, the stage share does not: a stage engine
	// (Supersede, candidates, measure) runs before the workers start or after they end, never
	// while they parse, so the workers may use the room GoMemoryLimit keeps for it.
	free -= s.Limits.QueryBytes(total)
	if n := int(free / ParseWorkerBytes); n < procs {
		return max(1, n), "memory"
	}
	return max(procs, 1), "cpus"
}

// DefaultAnswerMemory is the answer_memory a lake starts with, and what a percentage
// falls back to when the machine's memory is unknown.
const DefaultAnswerMemory = "256MiB"

// MemoryBytes is the bytes in a memory setting s: a size with a unit (KB is 1000, KiB is
// 1024, likewise M, G and T, in any case) or a percentage of total. With total 0 a
// percentage is DefaultAnswerMemory. A fraction is rounded down.
func MemoryBytes(s string, total uint64) (int64, error) {
	s = strings.TrimSpace(s)
	if !memorySize.MatchString(s) {
		return 0, fmt.Errorf("%q is not a size such as 256MiB or a share such as 5%%", s)
	}
	i := strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	n, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, fmt.Errorf("%q: %w", s, err)
	}
	unit := strings.ToUpper(strings.TrimSpace(s[i:]))
	if unit == "%" {
		if total == 0 {
			return MemoryBytes(DefaultAnswerMemory, 0)
		}
		return int64(n / 100 * float64(total)), nil
	}
	k := strings.IndexByte("KMGT", unit[0]) + 1 // the regexp leaves only K, M, G or T here
	base := 1000.0
	if strings.HasSuffix(unit, "IB") {
		base = 1024
	}
	return int64(n * math.Pow(base, float64(k))), nil
}

// AnswerBudget is AnswerMemory split between the answer caches, in bytes; a field of 0
// is no byte bound.
type AnswerBudget struct {
	Builtin, Wasm, State, Kept, Lapses, Arrows int64
}

// Answers splits AnswerMemory over the caches: built-in answers 45%, wasm results 15%,
// the source state cache 30%, kept scans 5%, lapses 2.5% and Arrow answers 2.5%. An empty
// or invalid setting is the default.
func (l Limits) Answers() AnswerBudget {
	s := l.AnswerMemory
	if s == "" {
		s = DefaultAnswerMemory
	}
	n, err := MemoryBytes(s, sysmem.Total())
	if err != nil {
		n, _ = MemoryBytes(DefaultAnswerMemory, 0)
	}
	if n <= 0 {
		return AnswerBudget{}
	}
	b := AnswerBudget{Builtin: n * 45 / 100, Wasm: n * 15 / 100, State: n * 30 / 100, Kept: n * 5 / 100, Lapses: n * 25 / 1000}
	b.Arrows = n - b.Builtin - b.Wasm - b.State - b.Kept - b.Lapses // the rounding remainder
	return b
}

// Defaults of the public-mode query bounds (Limits).
const (
	DefaultQueryTime    = 10 * time.Second
	DefaultQueryRunning = 4
	DefaultQueryWait    = 2 * time.Second
	DefaultSlowCall     = 250 * time.Millisecond
)

// SchemaVersion is the version of the lake's tables. It is in every Parquet file's
// metadata and in the manifest; a change that breaks readers raises it.
const SchemaVersion = 1

// DefaultDir is the lake directory when the config names none: $XDG_DATA_HOME/ahto/lake,
// else $HOME/.local/share/ahto/lake; "" when neither is set.
func DefaultDir() string { return lakedir.Default() }

// SetDefaults fills the settings ahto starts from.
func (s *Settings) SetDefaults() {
	s.Dir = DefaultDir()
	s.Git.SetDefaults()
	s.Limits = Limits{BlobScanBytes: 16 << 20, MaxRefs: 100_000, MaxPathBytes: 4096, MaxTreeEntries: 1_000_000, QueryMemory: "50%", QuerySpill: DefaultQuerySpill, AnswerMemory: DefaultAnswerMemory, SearchMemory: DefaultSearchMemory,
		QueryTime: DefaultQueryTime, QueryRunning: DefaultQueryRunning, QueryWait: DefaultQueryWait, SlowCall: DefaultSlowCall}
	s.Parquet = Parquet{Compression: "zstd", RowGroupRows: 122_880, MaxFileRows: 10_000_000}
	s.Content = Content{Scope: ContentBaseline, MaxBytes: 1 << 20}
	s.Parse = Parse{Enabled: true, SyntaxNodes: true, MaxBytes: 4 << 20, SkipGenerated: true, MinFree: 1 << 30}
	s.SyncInterval = DefaultSyncInterval
	s.Security = Security{FeedMaxAge: DefaultFeedMaxAge, FirstSync: true}
}

// Validate reports every invalid setting at once.
func (s Settings) Validate() error {
	var errs []error
	if s.Dir == "" {
		errs = append(errs, errors.New("lake.dir: empty, and neither XDG_DATA_HOME nor HOME is set"))
	}
	errs = append(errs, s.validateLocations()...)
	if err := s.Git.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("lake.git: %w", err))
	}
	for _, l := range []struct {
		name string
		v    int64
	}{
		{"limits.blob_scan_bytes", s.Limits.BlobScanBytes},
		{"limits.max_refs", int64(s.Limits.MaxRefs)},
		{"limits.max_path_bytes", int64(s.Limits.MaxPathBytes)},
		{"limits.max_tree_entries", int64(s.Limits.MaxTreeEntries)},
		{"limits.query_time", int64(s.Limits.QueryTime)},
		{"limits.query_running", int64(s.Limits.QueryRunning)},
		{"parquet.max_file_rows", s.Parquet.MaxFileRows},
		{"content.max_bytes", s.Content.MaxBytes},
		{"parse.max_bytes", s.Parse.MaxBytes},
	} {
		if l.v <= 0 {
			errs = append(errs, fmt.Errorf("lake.%s: %d is not positive", l.name, l.v))
		}
	}
	if s.Limits.QueryMemory != "" && !memorySize.MatchString(s.Limits.QueryMemory) {
		errs = append(errs, fmt.Errorf("lake.limits.query_memory: %q is not a size such as 4GB or a share such as 50%%", s.Limits.QueryMemory))
	}
	if s.Limits.AnswerMemory != "" && !memorySize.MatchString(s.Limits.AnswerMemory) {
		errs = append(errs, fmt.Errorf("lake.limits.answer_memory: %q is not a size such as 256MiB or a share such as 5%%", s.Limits.AnswerMemory))
	}
	if s.Limits.SearchMemory != "" && !memorySize.MatchString(s.Limits.SearchMemory) {
		errs = append(errs, fmt.Errorf("lake.limits.search_memory: %q is not a size such as 512MiB or a share such as 5%%", s.Limits.SearchMemory))
	}
	if s.Limits.QueryWait < 0 {
		errs = append(errs, fmt.Errorf("lake.limits.query_wait: %s is negative", s.Limits.QueryWait))
	}
	if s.Parse.MaxBytes > 1<<30 {
		errs = append(errs, fmt.Errorf("lake.parse.max_bytes: %d is over 1 GiB", s.Parse.MaxBytes))
	}
	if s.Limits.StageMemory != "" && !memorySize.MatchString(s.Limits.StageMemory) {
		errs = append(errs, fmt.Errorf("lake.limits.stage_memory: %q is not a size such as 2GB or a share such as 25%%", s.Limits.StageMemory))
	}
	if v := s.Limits.SpillMax; v != "" && v != "0" && (!memorySize.MatchString(v) || strings.HasSuffix(v, "%")) {
		errs = append(errs, fmt.Errorf("lake.limits.spill_max: %q is not a size such as 4GB, or 0 for DuckDB's own cap", v))
	}
	if v := s.Limits.QuerySpill; v != "" && v != "0" && (!memorySize.MatchString(v) || strings.HasSuffix(v, "%")) {
		errs = append(errs, fmt.Errorf("lake.limits.query_spill: %q is not a size such as 2GB, or 0 for no cap of its own", v))
	}
	if s.Limits.QueryThreads < 0 {
		errs = append(errs, fmt.Errorf("lake.limits.query_threads: %d is negative", s.Limits.QueryThreads))
	}
	if s.Parse.Workers < 0 {
		errs = append(errs, fmt.Errorf("lake.parse.workers: %d is negative", s.Parse.Workers))
	}
	if !slices.Contains([]string{ContentBaseline, ContentAll, ContentNone}, s.Content.Scope) {
		errs = append(errs, fmt.Errorf("lake.content.scope: %q is not baseline, all or none", s.Content.Scope))
	}
	if err := s.Parquet.store("lake", false).Validate(); err != nil {
		errs = append(errs, fmt.Errorf("lake.parquet: %w", err))
	}
	if s.LockTimeout < 0 {
		errs = append(errs, fmt.Errorf("lake.lock_timeout: %s is negative", s.LockTimeout))
	}
	if d := s.SyncInterval; d != 0 && (d < MinSyncInterval || d > MaxSyncInterval) {
		errs = append(errs, fmt.Errorf("lake.sync_interval: %s is not 0 (off) or between %s and %s", d, MinSyncInterval, MaxSyncInterval))
	}
	if s.Security.FeedMaxAge < 0 {
		errs = append(errs, fmt.Errorf("lake.security.feed_max_age: %s is negative", s.Security.FeedMaxAge))
	}
	return errors.Join(errs...)
}
