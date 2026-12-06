---
kind: study
number: 42
title: Compressing the lake without losing speed
status: done
date: 2026-12-01
public: false
summary: "The golang/go parse run is 5.66 GB, two thirds of it syntax_nodes; measured on samples, three small changes save space and keep or improve speed: give DuckDB's COPY a Parquet version and a zstd level (compaction now writes calls 66% and symbols 16% larger than the crawl did), sort symbols by name (19% smaller, definition lookups 8x faster), and slim or stop storing syntax_nodes (47% smaller, or 3.7 GB less when trees are parsed on demand, which is already faster than a stored lookup over the whole lake)."
---

## The question

The owner asked on 2026-12-01: "compression of the lake, for example go is 5.5GB, can we compress it even more and be even better without losing the speed or even improving the speed where we can?"

This study answers in three parts:

- where the bytes of the golang/go lake go;
- which options shrink them, each measured for size, query time and write cost;
- which changes would make reads faster.

No product code changed.

**Method.** Every measurement read the owner's Parquet files with a standalone DuckDB 2.0.1 CLI and wrote only to scratch copies. No lake DuckDB file was opened.

After a disk alert from the first wide rewrite, every run was capped at 4 threads, 8 GB of memory and 4 GB of spill. Each option was then measured on a sample, not on a whole table:

- syntax_nodes: 2 of the 126 golang/go files (62.82 MB, about 1% of the table). Sizes are extrapolated from the sample by ratio.
- symbols and calls: the whole golang/go tables (408 and 462 MB).

Each time is the median of 3 runs:

- **Cold** means a fresh DuckDB process. The OS page cache was not purged, because there was no root on the Mac.
- **Warm** means a repeat in the same process.

## What exists

There are two Parquet writers, configured differently.

**parquet-go writes every crawl and parse run.**
- `src/adapters/parquet/writer.go:58-61`: the only options are Compression and MaxRowsPerRowGroup.
- `src/adapters/parquet/zstd.go:13,37-49`: klauspost zstd at SpeedDefault with a 1 MiB window.
- It writes a dictionary on every column and DELTA_BINARY_PACKED for the int columns that ask for it. It writes no bloom filters.
- `src/adapters/parquet/parquet.go:36-38,52-55`: the adapter's default row group is 1,000,000 rows.

**DuckDB COPY writes compaction, gc, supersede, derive and export.**
- `src/adapters/duckdb/bulk.go:112-178` (ParquetOptions): COMPRESSION, ROW_GROUP_SIZE and ROW_GROUPS_PER_FILE are set. No COMPRESSION_LEVEL and no PARQUET_VERSION are set.
- So it writes Parquet V1 at zstd level 3. In V1, DuckDB writes integer columns without a dictionary as PLAIN.
- It does write bloom filters on dictionary columns.

**The lake's own settings.**
- `src/lake/settings.go:74-83,180-183`: codec zstd, row group 122,880 rows.
- `src/query/storage.go:30-52,131-221`: compaction. Line 61 sets a 16,384-row group for the read model.
- `src/query/parse.go:14-29`: the sort keys. Compaction sorts syntax_nodes by blob_oid and the other parse tables by (blob_oid, idx). Nothing sorts by name or callee.

**syntax_nodes.**
- `src/lake/parse.go:123-136` and `src/parse/nodes.go:20-59`: the table is stored as deltas (parent_delta, start_delta, len) plus depth, kind, name and name_raw.
- `src/query/parse.go:31-60`: the syntax_tree view rebuilds node_idx and start_byte with window functions over (filename, file_row_number).
- `src/parse/syntax.go:21-68`: the view's only reader is `parse.Load`. It reads the stored tree when there is one and otherwise parses the bytes.
- `src/source/syntax.go:18-40`: GetSyntax caches trees by blob.
- `src/lake/settings.go:108-111` turns syntax_nodes on by default.

**The agent tools' queries.**
- `src/source/agenttools.go:189`: definitions, `symbols s ON s.blob_oid = f.oid WHERE s.name = ?`.
- `src/source/agenttools.go:221-222`: callers, `calls c ON c.callee = d.name`.
- hot_files: `src/query/workbench.go:34` (StatsQuery) reads path_changes, or changes and commits, joined to fp_chain.

**Earlier studies this one extends:**
- atlas/studies/0005 (DuckLake spike);
- atlas/studies/0008 (parse profile: zstd churn, the syntax_nodes writer mutex waited 68 s);
- atlas/studies/0016 (slow lenses);
- atlas/studies/0027 (large files);
- atlas/rfc/0003 (storage adapters);
- atlas/rfc/0004 (parse tables).

## Where the bytes go

**golang/go parse run.** The run is 5.66 GB. The whole lake (every repository) is 8.98 GB, and its syntax_nodes is 5,346 MB.

| Table | Compressed MB | Share | Notes |
|---|---|---|---|
| syntax_nodes | 3,735 | 66% | 126 files, 9,688 row groups, ratio only 2.35x |
| comments | 657 | 12% | text is 459.6 MB of it |
| calls | 462 | 8% | |
| symbols | 408 | 7% | |
| symbol_refs | 401 | 7% | |

**syntax_nodes by column, golang/go:**

| Column | Compressed MB | Uncompressed MB | Derivable? |
|---|---|---|---|
| name | 1,292 | 2,384 | 96.03% of its bytes, see below |
| len | 752 | 1,559 | no |
| parent_delta | 550 | 1,753 | no |
| start_delta | 519 | 1,353 | no |
| kind | 315 | 952 | no |
| depth | 280 | 734 | yes, from parent_idx |

**Why syntax_nodes is so large.** It holds one row per node, about a billion rows for golang/go, and the deltas are high-entropy small ints. A third of the table is the name column, and most of that column repeats bytes the lake already holds.

The name column was checked against the raw mirror bytes for 273 blobs (12.78M named rows):
- Ident and BasicLit names equal the source span [start, start+len) in 99.98% of rows.
- The tree-sitter identifier kinds match in 100% of rows.
- Operator kinds never match their span, but they hold only 13 to 19 distinct values.
- In total, 96.03% of name bytes can be read back from the source.

depth can be rebuilt in Go from parent_idx, which Load already reads.

**The row groups are small.** In the parse run, a syntax_nodes row group averages about 120k rows. The table is not partitioned, so a lookup of one blob over the whole lake still leaves 235 to 284 candidate row groups after the zone maps.

**hot_files** reads path_changes (23 MB, 573,612 rows) and tree_files (37 MB). A simplified hot_files query over golang/go ran in 27 ms cold and 24 ms warm, so compression does not change it.

## Options measured

**Read this table first.** The syntax_nodes rows are measured on the 2-file sample (62.82 MB original). Their savings are extrapolated to the 3,735 MB table by ratio. The symbols and calls rows are measured on the whole golang/go tables.

The queries:
- **Q_tree** is Load's query: one blob from syntax_tree, ordered by node_idx. It was run on a 1,976-node blob (small) and an 88,190-node blob (large).
- **Q_def** is the explain_symbol definition join.
- **Q_callers** is the impact callers join.

Times are milliseconds, cold/warm.

| Option | Size | Change | Query times, cold/warm ms | Write cost |
|---|---|---|---|---|
| syntax_nodes, original (parquet-go) | 62.82 MB | | Q_tree small 6/4, large 28/23 | crawl |
| DuckDB native .duckdb | 187 MB | +198% | 3/1, 18/14 | 1.4 s |
| DuckDB COPY zstd 3 (today's compaction) | 61.17 MB | -3% | | 0.76 s |
| zstd 9 | 56.77 MB | -10% | 6/5, 22/18 | 1.05 s |
| zstd 19 | 53.58 MB | -15% | | 7.39 s (7x) |
| Parquet V2 pages | | same as V1 | | |
| row group 1M rows | 53.06 MB | -16% | 11/9, 27/22 | |
| row group 16k rows | 63.71 MB | +1% | 20/25, 35/34 | |
| sorted by blob_oid, node order | 61.2 MB | -3% | | |
| without name for Ident, BasicLit and identifier kinds | 44.58 MB | -29% | 7/5, 21/18 | |
| same, V2, zstd 9 | 40.91 MB | -35% | | |
| c1: same, V2, zstd 9, row group 1M | 36 MB | -43% | 8/7, 23/20 | 1.3 s |
| c2: c1 without depth | 33 MB | -47% (about 1.76 GB of 3.7 GB) | 8/7, 22/20 | 1.1 s |
| syntax_nodes over golang/go's 126 files, as stored | 3,735 MB | | Q_tree 185/147, 202/85 | |
| syntax_nodes over the whole lake's 422 files, as stored | 5,346 MB | | Q_tree 1,057/510, 546/209 | |
| no stored tree, parse on demand (Go) | 0 | -3.7 GB golang/go | p50 0.42, p90 3.0, p99 23.6 ms per blob | none |
| bloom filters, 13-file DuckDB rewrite vs original | | | Q_tree cold 16 to 8 (small), 28 to 24 (large) | |
| symbols, original | 407.9 MB | | Q_def 109/105, Q_callers 337/331 | crawl |
| symbols, DuckDB zstd 3 | | +16% | Q_def 112/109 | 3 to 8.5 s |
| symbols, V2 zstd 9 | 389.4 MB | -5% | Q_def 99/100 | 3 to 8.5 s |
| symbols sorted by name | 352.5 MB | -14% | Q_def 13/12, Q_callers 246/271 | 3 to 8.5 s |
| symbols sorted by name, V2 zstd 9 | 331.3 MB | -19% | Q_def 14/12 | 3 to 8.5 s |
| calls, original | 461.0 MB | | | crawl |
| calls, DuckDB zstd 3 (today's compaction) | 766 MiB (803 MB) | +66% | Q_callers 397/387 | 3 to 8.5 s |
| calls, DuckDB zstd 9 | 739 MiB | +60% | Q_callers 380/370 | 3 to 8.5 s |
| calls, V2 zstd 9 | 534.6 MB | +16% | Q_callers 372/349 | 3 to 8.5 s |
| calls sorted by callee (V1) | 898.5 MB | +95% | Q_callers with symbols by name: 138/130 | 3 to 8.5 s |
| comments without text (derive from offsets) | about 197 MB | -70% | not measured | |

**Notes on the table:**
- The native .duckdb row used the same 2-file sample. It is 3x larger than Parquet and is rejected.
- comments text stays. fn_todo_count and search read the text, and blob_contents only covers the baseline tree, so the offsets alone could not rebuild it for every blob.

## Recommendation

Ranked, smallest change first.

**1. Give DuckDB's COPY a Parquet version and a zstd level.**
- The change: add `PARQUET_VERSION V2` and `COMPRESSION_LEVEL 9` (or a `lake.parquet.level` setting) in `src/adapters/duckdb/bulk.go` ParquetOptions.
- Why: today every compaction rewrites calls 66% larger and symbols 16% larger than the crawl wrote them, because V1 writes the non-dictionary ints PLAIN.
- Expected effect after compaction:
  - calls 803 to 535 MB;
  - symbols back below the crawl size;
  - syntax_nodes 10% smaller.
- Speed: Q_def and Q_callers are 2 to 10% faster than at today's level 3.
- Write cost: about 1.4x the time of level 3. Level 19 is not worth it (7x the time for another 5%).

**2. Sort symbols by name at compaction.**
- The change: set `sortKeys[symbols] = "name, blob_oid, idx"` in `src/query/parse.go:19-23`.
- Effect: 19% smaller with V2 and zstd 9 (408 to 331 MB). Q_def, the explain_symbol definition lookup, is 8x faster (105 to 12 ms warm), because the zone maps on name prune almost every row group.
- Calls sorted by callee doubles calls in V1 but takes Q_callers from 331 to 130 ms. Measure it at V2 before choosing.

**3. Slim syntax_nodes, or stop storing it.** Either:
- (a) **Keep the table, drop what can be derived.** Drop name for the Ident, BasicLit and identifier kinds, and depth. Load rebuilds them from the source bytes and parent_idx. With V2, zstd 9 and 1M-row groups, the table is 47% smaller (about 1.76 GB less for golang/go, extrapolated from the sample). One blob's lookup within a file is 1 to 4 ms slower. Load would need the blob bytes, which it already reads on the fallback path.
- (b) **Default `parse.syntax_nodes` to false.** Store trees only for the baseline tree, or for none, and parse on demand.
  - It saves 3.7 GB for golang/go and 5.3 GB over the lake.
  - It is faster: a stored lookup over the whole lake takes 0.2 to 1 s, against a 0.42 ms p50 parse (3.0 ms p90, 23.6 ms p99). GetSyntax already caches parsed trees.
  - Of every option measured, this is the largest saving and the largest speed gain.

**4. When syntax_nodes is kept, compact it into large files sorted by blob_oid, with bloom filters.**
- DuckDB writes the bloom filters already. A blob lookup would then read about 1 row group instead of 235 to 284.
- Measured gain: cold Q_tree from 16 to 8 ms (small blob) and from 28 to 24 ms (large blob).
- parquet-go writes no bloom filters. The crawl's own files stay unfiltered until compaction.

**Partitioning** by repository or blob prefix was not built. Options 2 and 4 get the pruning without it.

**Rejected:**
- DuckDB native format (3x larger);
- 16k-row groups (larger and slower);
- zstd 19 (7x the write time);
- dropping comments text.

## explain_symbol's first call

Date: 2026-12-04. Asked: why `explain_symbol` takes 1.1 to 1.4 s the first time a name is
asked and 40 to 70 ms after, and does recommendation 2 (sort by name) fix it. Status:
finding and measurement, no code change.

### Where the first call goes

Measured read-only against the gateway on 127.0.0.1:9090 (main f31e78d7), one call at a
time, through `source_run_query` and `function_call`.

- The warm call is the answer cache (`callBuiltin`, `builtinCache`, key name, repo, commit,
  args, version): 0.5 ms in the server. The cost is per name, not per repo or commit.
- Fresh names in a warm repo (golang/go): HandleFunc 1280 ms, ReadAll 1100 ms; two names
  that do not exist (`interval_at`, `sleep_until`) 917 and 962 ms. A miss costs as much as
  a hit, so the time is the scans.
- The parse tables hold every repository and are sorted by (blob_oid, idx) (`sortKeys`,
  `src/query/parse.go:20`): 21.5 M symbols, 100.1 M calls (129,870 callees, 259,307 blobs).
  A name lookup cannot use row-group statistics, so each is a full column scan.
- Parts, each alone: `calls WHERE callee` 690 to 870 ms (981 MB, 295 files), symbols by
  name 350 to 500 ms, symbol_refs by name 500 to 700 ms, `tree_files WHERE tree_oid` 120 ms.
  They run in parallel, so the whole is about the calls scan.
- Narrowing by blob does not prune (a head's blobs are random hashes over every row group):
  `calls IN (head files)` 570 to 1040 ms against 914 ms plain. All heads together hold
  32,891 blobs with 3,091,894 call rows (90,301 callees); selecting that set takes 3.6 s.
- `agenttools.go` (`callSitesSQL`, `refSitesSQL`) cannot be narrowed to reach 150 ms.

### Recommendation 2, measured

Copies of the real files (read-only on the lake) in scratch, rewritten with DuckDB COPY,
PARQUET_VERSION V2, zstd 9, sorted three ways: symbols by (name, blob_oid, idx), calls by
(callee, blob_oid, idx), symbol_refs by (name, blob_oid, idx). `bulk.go` still sets neither
V2 nor a level on main, so recommendation 1 is not applied. "enc" is the same blob order
re-encoded V2 zstd 9, to separate the encoding from the sort. In-process DuckDB, cold = first
run in a fresh database, warm = median of 5. The gateway shows the calls scan at 0.9 s and
standalone DuckDB over the copies at 115 to 340 ms, so read the ratios, not the absolutes.

Size (MB): symbols 566 orig, 581 enc, 408 by name (-28%); calls 981, 912, 1100 (+12%);
symbol_refs 767, 528, 672 (-12%). Sort time: symbols 4 s, symbol_refs 17 s, calls 29 s.

Name lookups, warm ms, orig to by-name: calls `callee = X` 207 to 332 becomes 24 to 36;
symbols `name = X` 114 to 267 becomes 10 to 11; symbol_refs `name = X` 31 to 39 becomes 15 to
16. The enc copies are no faster than orig, so the gain is the sort. Cold is within a few ms
of warm after the sort.

Per-blob lookups the other tools rely on, warm ms, orig to by-name:

| Lookup | orig | by name | by name + forced blooms |
|---|---|---|---|
| symbols, 5 blobs (outline) | 36 | 169 | 128 |
| symbols, 1 blob | 22 | 115 | 63 |
| calls, 5 blobs | 32 | 329 | 205 |
| calls, 1 blob | 22 | 151 | 90 |
| symbol_refs, 5 blobs | 36 | 118 | 89 |
| symbol_refs, 1 blob | 32 | 54 | 49 |
| symbols join one head's tree_files | 351 | 302 | 276 |
| calls join one head's tree_files | 539 | 908 | 694 |
| symbol_refs join one head's tree_files | 508 | 446 | 457 |

Blooms: DuckDB writes them only for dictionary-encoded columns, and by default only 56 of
176 symbols and 672 of 815 calls row groups had one on blob_oid. Raising
`STRING_DICTIONARY_PAGE_SIZE_LIMIT` and `DICTIONARY_SIZE_LIMIT` gives all of them. It cost size
(symbols 408 to 512 MB, calls 1.1 to 1.6 GB, symbol_refs 672 MB to 1.1 GB) and recovers only a
third of the loss: a blob's rows are spread over nearly every row group once the table is
sorted by name (173 of 176 groups hold the probe blob in their min/max), so a bloom filter
has little to skip.

### Verdict

Not a free win. The by-name sort makes the explain_symbol lookups 10 to 30 times faster
(calls 207 to 332 becomes 24 to 36 ms) but makes per-blob lookups 3 to 10 times slower
(outline, impact by path, a diff's symbols) and the calls join 1.7 times slower. The calls
table is also 12% larger.

Compromises:
- Symbols only: the symbols table shrinks 28%, its name lookup is 10 times faster and its
  head join is no slower, but a file's outline goes from 22 to 115 ms. The dominant cost of
  explain_symbol is calls (690 to 870 ms of 1.1 to 1.4 s), so this alone leaves the first
  call near 1 s.
- Bloom filters on name and callee do not help: the blob sort has no name locality, so the
  name filters would have to be probed in every group.
- Bloom filters on blob_oid in by-name tables: measured above, a partial fix at a large size
  cost.

Recommendation: do not change `sortKeys` in `parse.go` for calls and symbol_refs. Fix the
first call with an in-memory index of the heads' calls (callee, blob_oid), 3.1 M rows built
beside `warmHeads` and `buildHeadIndex`, or with `query.SearchIndex` (ADR 0045), falling back
to today's scan for a non-head commit. Sorting symbols by name stays recommendation 2 for
size and Q_def, but weigh the outline slowdown first. A second copy of the tables sorted by
name is the alternative if the per-blob tools must stay as they are, at the cost of the
lake's size.

Sources: gateway 9090 profile, 2026-12-04, main f31e78d7; copies sorted and timed in scratch
with a throwaway Go bench, not committed.

### The doc-comment scan and the imports of non-methods

Date: 2026-12-04. Asked: with the sort rejected, what can come off the first call without a
new index. Status: built on `perf/explain-doc-end`.

DuckDB's profile of the whole statement (`EXPLAIN ANALYZE` through `query.Engine.Explain`,
read-only on the lake) showed two scans that do no work for most answers:

- `<name>_dc` (`query.DocEndSQL`) read the doc comments of every blob that holds a matching
  symbol. Its only reader, `DeclLineFromSQL`, uses that line only for a row with no
  `name_line`, which only an older parse writes. `DocEndSQL` now takes the symbols to look up
  and `addSymbols` passes only the rows of `_s` with `name_line IS NULL`, so on a lake parsed
  by the current parser the join is empty and DuckDB never reads `comments`. For a row of an
  older parse the answer is unchanged (`TestDeclLineDocEnd`, `src/query/declline_test.go`,
  checks the join form against the correlated `DeclLineSQL`).
- `callSitesSQL`'s `di` read the imports of every definition's directory, but `near0` is 0
  unless the definition has a container, so it now reads the directories of methods only.

Answers were compared row for row on golang/go (Println, NewReader, Reader.Read, HandleFunc,
ReadAll) and tokio (spawn, JoinHandle, Runtime.block_on): identical, apart from ties the base
already orders differently from run to run (which of two same-named definitions a caller's
detail names, and one history row). Making tie order deterministic is a follow-up.

Timing, old and new SQL alternated in one process, 10 runs each, median ms (the machine was
under load, so separate runs were not comparable):

| Name | before | after | change |
|---|---|---|---|
| Println | 1590 | 1051 | -34% |
| NewReader | 985 | 773 | -22% |
| Reader.Read | 1156 | 932 | -19% |
| HandleFunc | 873 | 777 | -11% |
| ReadAll | 887 | 767 | -14% |
| spawn (tokio) | 881 | 603 | -32% |
| JoinHandle (tokio) | 739 | 481 | -35% |
| Runtime.block_on (tokio) | 912 | 638 | -30% |

What is left is the calls scan by callee, the symbol_refs scan by name and the symbols scan
by name; those need the head index recommended above.

Sources: `explain_symbol` SQL profiled and timed on a laptop against the real lake, read
only, 2026-12-04, branch from main 9f3825a7; throwaway Go bench, not committed.

### One scan of the symbols of a name

Date: 2026-12-04. Asked: what else comes off the first call without a new index. Status:
built on `perf/explain-name-once`.

The same profile showed `symbols` read by name four times in one `explain_symbol` statement:
the rule's `EXISTS`, the definitions (`addDefinitions`), the function bodies of
`similarCode` and the versions of `addHistory`. `symbols` is sorted by blob, not by name,
so each read scans the whole table. `addRule` now adds one CTE, `nsym`, with the columns
those parts read (`nsymCols`), and the four parts join it instead of `symbols`. `parts.with`
already materializes a CTE that more than one part names, so DuckDB scans `symbols` once.
`similarCode`'s other side (every function of the same kind and language) and `impact`
still read `symbols`, since they do not filter by the name.

`TestExplainSymbolScansTheNameOnce` (`src/source/agenttools_test.go`) checks the built SQL
has one `FROM symbols WHERE name = ?` and no name part joining `symbols`.

Answers were compared row for row, old SQL against new, on golang/go (Sprintf, Mutex.Lock,
Reader.Read, Println, Error, NewReader) and tokio (spawn, JoinHandle, Runtime.block_on):
identical or reordered, apart from Error and Println, which differ only in which line a
history row names when two rows tie; the base orders those ties differently from run to run
(the tie-order follow-up above).

Timing, old and new SQL alternated in one process, 10 runs each, median ms (laptop, load
average 6 to 18 during the run):

| Name | before | after | change |
|---|---|---|---|
| Println | 820 | 764 | -7% |
| NewReader | 945 | 801 | -15% |
| Reader.Read | 910 | 701 | -23% |
| Mutex.Lock | 866 | 690 | -20% |
| Error | 1175 | 1104 | -6% |
| Sprintf | 812 | 709 | -13% |
| spawn (tokio) | 622 | 667 | +7% (min 537 to 490) |
| JoinHandle (tokio) | 543 | 489 | -10% |
| Runtime.block_on (tokio) | 574 | 394 | -31% |

spawn's median rose while its minimum fell; with the load rising during the run, that one
is within noise. The calls scan by callee and the symbol_refs scan by name are left
for the head index (the next section).

Sources: `explain_symbol` SQL timed on a laptop against the real lake, read only,
2026-12-04, on `perf/explain-doc-end` (ae844e02) with the `nsym` form substituted into the
built SQL; throwaway Go bench, not committed.

### The head index of callers and references

Date: 2026-12-06. Asked: take the calls scan by callee and the symbol_refs scan by name off
the answer at the head, as this study recommended. Status: built on
`perf/explain-head-uses`.

`calls` is sorted by blob, not by callee, and `symbol_refs` by blob, not by name, so the
caller and reference parts of `explain_symbol` and `impact` scanned both tables in full for
every name. At the head commit only the head tree's blobs can match, since both parts join
to the tree at the commit.

- `Engine.IndexHeadUses` (`src/query/browse.go`) runs once per head after `IndexHeads`
  (`src/source/source.go`): one query per table gives, for each callee or name, the head
  blobs that use it. The index is kept on the `Repo` as `headUses`, with the head tree it
  was built for. `KeepFrom` does not carry it: a parse rewrites `calls` and `symbol_refs`
  without a new snapshot, so the warm-up builds it again and a read until then scans.
- `Repo.HeadUses` answers only at the commit whose tree the index was built for. At another
  commit, or before the index is built, it says it cannot, and the part scans as before.
- `callSitesSQL` and `refSitesSQL` (`src/source/agenttools.go`) add the blobs as an
  `IN` list of constants (`headBlobs.in`), so DuckDB reads only their row groups. An empty
  list gives `AND false`. A name used by more than `HeadUsesCap` (2,048) head files scans,
  since a long list costs more than the scan.
- The filter only narrows to rows the join already keeps, so the answer is the same.
  `TestHeadUsesMatchesScan` (`src/query/head_uses_test.go`) checks every name of a fixture
  repository against the scan of each table, a dropped file's calls not counting at the
  head, and no answer for an older commit or before the index is built.

Size on the laptop lake, both heads: 175,582 callee-to-blob pairs over 38,486 names
(2.7 s to build) and 154,287 name-to-blob pairs over 66,154 names (1.8 s), built in the
background after the heads.

The two parts alone, `ServeMux.Handle` on golang/go through the gateway: callers 338 to
375 ms scanning, 65 to 77 ms with the list; references 252 to 310 ms, 67 to 80 ms.

The tools, one uncached call each, the base (`perf/explain-history-cochange`) and the branch
run one after the other on the same laptop gateway, 150 s after start; the rows are the same
in all 12:

| Call | before (ms) | after (ms) | change |
|---|---|---|---|
| `explain_symbol` ServeMux.Handle | 836 | 860 | +3% |
| `impact` ServeMux.Handle | 537 | 428 | -20% |
| `explain_symbol` Server.Close | 933 | 781 | -16% |
| `impact` Server.Close | 624 | 598 | -4% |
| `explain_symbol` Client.Do | 663 | 587 | -11% |
| `impact` Client.Do | 566 | 441 | -22% |
| `explain_symbol` Reader.Read | 917 | 776 | -15% |
| `impact` Reader.Read | 668 | 608 | -9% |
| `explain_symbol` Runtime.block_on (tokio) | 535 | 666 | +24% |
| `impact` Runtime.block_on (tokio) | 415 | 408 | -2% |
| `explain_symbol` spawn (tokio) | 858 | 730 | -15% |
| `impact` spawn (tokio) | 727 | 586 | -19% |

Geometric mean -10%. These are single runs; the two that rose are within the spread a
single run shows on this laptop.

Why `explain_symbol` on ServeMux.Handle did not move: each section asked alone, uncached, on
the branch:

| Section | ServeMux.Handle (ms) | Server.Close (ms) | Runtime.block_on (ms) |
|---|---|---|---|
| doc | 174 | 168 | 117 |
| callee | 166 | 188 | 142 |
| owner | 195 | 197 | 139 |
| co_change | 203 | 205 | 142 |
| reference | 244 | 200 | 121 |
| definition | 585 (first call, with the definitions probe) | 246 | 193 |
| history | 290 | 281 | 181 |
| caller | 299 | 416 | 256 |
| test | 303 | 438 | 246 |
| security | 312 | 319 | 230 |
| all sections | 860 | 668 | 376 |

No one section dominates now. Every section pays about 120 to 170 ms that is common to all
(the rule and the one scan of the name's symbols), and caller, test, history and security
each add about 120 to 150 ms on top. One statement runs those parts one after another, so
the whole answer is close to their sum. The next step for the whole answer is to run the
parts side by side, which costs more CPU per answer, or to make the common part cheaper.

Sources: laptop gateway against the real lake, read only, 2026-12-06; base binary from
`perf/explain-history-cochange` (46d98153), branch from `perf/explain-head-uses`; the part
timings are the built SQL with and without the list through `source_run_query`.

### The head symbols of a name

Date: 2026-12-06. Asked: what is left of the common part every section of `explain_symbol`
pays, after the head index of callers and references. Status: built on
`perf/explain-head-symbols`.

The common part was the rule and `nsym`, the one read of `symbols` by name. `symbols` is
sorted by blob, not by name, so that read scanned the whole table (21.66 million rows on
golang/go): 119 to 144 ms for the name alone, against 31 to 83 ms for the same rows read
through a list of blobs.

- The head uses index keeps a third map per head tree: from a name to the head blobs that
  declare it (`query.UseSymbols`, built from `symbols` next to `UseCalls` and `UseRefs`).
- At the head, `addRule` adds `nsb`, the symbols of those blobs (`blob_oid IN (...)`), and
  `nsym` filters `nsb` by the name. Over `HeadUsesCap`, at another commit or before the
  index is built, `nsym` scans by name as before.
- Every part that reads `nsym` joins the commit's own files, so the rows are the same. The
  versions of `addHistory` read older blobs, so with `nsb` they read `symbols` for the
  history's changed blobs (`s.blob_oid IN (SELECT new_oid FROM h)`) instead.
- `TestHeadUsesMatchesScan` (`src/query/head_uses_test.go`) now also checks `symbols`
  against the scan: a name declared only in a file the head dropped has no head files, and
  a state taken over with `KeepFrom` does not answer from the old index.
  `TestExplainSymbolScansTheNameOnce` (`src/source/agenttools_test.go`) checks the head
  shape of the statement with the index built.

The tools, one uncached call each, the base (`perf/explain-head-uses`, 77359236) and the
branch on the same laptop gateway, 150 s after start, run in both orders; the rows are the
same in all 12 each time. Base first, then the branch:

| Call | before (ms) | after (ms) | change |
|---|---|---|---|
| `explain_symbol` ServeMux.Handle | 1415 | 979 | -31% |
| `impact` ServeMux.Handle | 793 | 395 | -50% |
| `explain_symbol` Server.Close | 1286 | 1106 | -14% |
| `impact` Server.Close | 1021 | 764 | -25% |
| `explain_symbol` Client.Do | 1056 | 1075 | +2% |
| `impact` Client.Do | 734 | 421 | -43% |
| `explain_symbol` Reader.Read | 1297 | 884 | -32% |
| `impact` Reader.Read | 1168 | 599 | -49% |
| `explain_symbol` Runtime.block_on (tokio) | 782 | 477 | -39% |
| `impact` Runtime.block_on (tokio) | 612 | 309 | -50% |
| `explain_symbol` spawn (tokio) | 1305 | 872 | -33% |
| `impact` spawn (tokio) | 1268 | 753 | -41% |

Geometric mean -35%. The branch first, then the base:

| Call | before (ms) | after (ms) | change |
|---|---|---|---|
| `explain_symbol` ServeMux.Handle | 1084 | 922 | -15% |
| `impact` ServeMux.Handle | 475 | 460 | -3% |
| `explain_symbol` Server.Close | 934 | 1018 | +9% |
| `impact` Server.Close | 745 | 734 | -1% |
| `explain_symbol` Client.Do | 759 | 759 | 0% |
| `impact` Client.Do | 621 | 378 | -39% |
| `explain_symbol` Reader.Read | 1214 | 834 | -31% |
| `impact` Reader.Read | 892 | 580 | -35% |
| `explain_symbol` Runtime.block_on (tokio) | 693 | 407 | -41% |
| `impact` Runtime.block_on (tokio) | 529 | 287 | -46% |
| `explain_symbol` spawn (tokio) | 1352 | 719 | -47% |
| `impact` spawn (tokio) | 1024 | 645 | -37% |

Geometric mean -26%. The arm that runs second is faster on the laptop (its page cache is
warmer), so the second table is the fair one for the branch. These laptop timings run
higher than the head-index section's, because the laptop was busier; compare within a table
only. A second call of each hits the answer cache at 1 to 6 ms in both arms.

Memory: both arms peak at about 10.3 GB in the first 22 to 38 s after start (the head
indexes and the warm-up), and two minutes after start the branch held 2.45 GB resident
against the base's 5.49 GB. The third map adds no measurable memory.

Sources: laptop gateway against the real lake, read only, 2026-12-06; base binary from
`perf/explain-head-uses` (77359236), branch from `perf/explain-head-symbols`; the name scan
and the list timings are the built SQL through `source_run_query`; resident size from `ps`.

### The sections of explain_symbol side by side

Date: 2026-12-06. Asked: after the head symbols of a name, `explain_symbol` still runs its
sections one after another in one statement. Does running them side by side make the first
call faster? Status: measured, not shipped.

The change that was tried:

- The union of sections was cut into four statements, one per run of sections that
  `cut()` already groups (definition and doc; caller, callee, reference and test; history,
  owner, co_change and security; member). Each statement kept only the CTEs it reads.
- `Repo.Arrow` ran the statements together on the connection pool, checked that their
  schemas match, and answered them in section order.
- The rows were the same as main's in all 12 calls below, in both orders, and the
  `src/query` and `src/source` suites passed (`-shuffle=on -count=1`).

The tools, one uncached call each, main (f8621961) against the branch on the same laptop
gateway, 150 s after start, run in both orders. Main first, then the branch:

| Call | before (ms) | after (ms) | change |
|---|---|---|---|
| `explain_symbol` ServeMux.Handle | 981 | 757 | -23% |
| `impact` ServeMux.Handle | 391 | 357 | -9% |
| `explain_symbol` Server.Close | 973 | 1018 | +5% |
| `impact` Server.Close | 683 | 674 | -1% |
| `explain_symbol` Client.Do | 602 | 543 | -10% |
| `impact` Client.Do | 444 | 408 | -8% |
| `explain_symbol` Reader.Read | 986 | 935 | -5% |
| `impact` Reader.Read | 624 | 989 | +58% |
| `explain_symbol` Runtime.block_on (tokio) | 427 | 504 | +18% |
| `impact` Runtime.block_on (tokio) | 297 | 320 | +8% |
| `explain_symbol` spawn (tokio) | 893 | 746 | -16% |
| `impact` spawn (tokio) | 646 | 628 | -3% |

Geometric mean -1%. The branch first, then main:

| Call | before (ms) | after (ms) | change |
|---|---|---|---|
| `explain_symbol` ServeMux.Handle | 904 | 952 | +5% |
| `impact` ServeMux.Handle | 390 | 360 | -8% |
| `explain_symbol` Server.Close | 883 | 921 | +4% |
| `impact` Server.Close | 672 | 626 | -7% |
| `explain_symbol` Client.Do | 617 | 611 | -1% |
| `impact` Client.Do | 389 | 417 | +7% |
| `explain_symbol` Reader.Read | 837 | 940 | +12% |
| `impact` Reader.Read | 578 | 643 | +11% |
| `explain_symbol` Runtime.block_on (tokio) | 411 | 480 | +17% |
| `impact` Runtime.block_on (tokio) | 290 | 291 | +0% |
| `explain_symbol` spawn (tokio) | 751 | 845 | +13% |
| `impact` spawn (tokio) | 585 | 559 | -4% |

Geometric mean +4%. `impact` does not take this path, so its rows show the noise (about
±15% on the laptop, one row +58%). In the fair order (the branch first, main on the warmer
page cache), `explain_symbol` was slower in five of six rows.

Why it does not pay:

- DuckDB already runs one statement on every core (`threads` is left at its default; see
  `src/adapters/duckdb/duckdb.go`), and concurrent statements share one thread pool. Side
  by side, the statements only overlap their serial phases.
- Each statement pays the common part again (the rule and `nsym`), so an answer costs more
  CPU, not less. Under several callers at once that is a loss.

Verdict: not shipped. The next gain on `explain_symbol`'s first call has to come from less
work, not more parallel work: the probes before the statement (`defsOf`, `commitLangs`)
and the sections that add the most on top of the common part (caller, test, history,
security).

Sources: laptop gateway against the real lake, read only, 2026-12-06; base binary from main
(f8621961), branch built from the change above; one serve at a time.

### exported_api's container filter

Date: 2026-12-06. Asked: `exported_api` with a container (the methods of one type) took
250 to 300 ms on golang/go even inside one package, where the same call without a
container took about 100 ms. Why, and what makes it cheaper? Status: shipped in the
change that adds this section.

Cause: the filter was `(? = '' AND s.kind <> 'field' OR ltrim(coalesce(s.container, ''), '*')
= ltrim(?, '*'))`. DuckDB plans a prepared statement before it sees the bound values, so it
cannot drop the branch that does not apply. It computed `ltrim` for every symbol of the
files in scope, about 2 CPU-seconds a call on golang/go.

The change (`src/source/builtins.go`, `exportedAPISQL`):

- A named container `T` (with or without leading `*`) is matched as
  `s.container IN (T, *T)`. This is the same set: no container in the lake starts with two
  `*`, so stripping the `*` on both sides only ever matched `T` and `*T`.
- With no container, or a container of only `*`, the filter is as on main. Written as a
  literal (`s.kind <> 'field'`, and the `documented` filter as a literal too) it measured
  slower, not faster: `src/strings` with no container went from 107 to 667 and 1,059 ms,
  `src/net/http` with `documented=no` from about 200 to 321 and 336 ms. That version was
  not kept. Writing the path filter for the path asked gave no measurable gain either, and
  was not kept.

`exported_api`, one uncached call each, main (f8621961) against the change on the same
laptop gateway, 150 s after start. The rows are the same in every call, in both orders.

| Call | main first: main (ms) | branch (ms) | branch first: branch (ms) | main (ms) |
|---|---|---|---|---|
| go `Builder` in src/strings, at c58fec1c | 515 | 226 | 190 | 1138 |
| go `Builder` in src/strings | 248 | 91 | 89 | 254 |
| go `Reader` in src/strings | 272 | 96 | 90 | 271 |
| go `Writer` in src/bufio | 277 | 79 | 86 | 390 |
| go `*Server` in src/net/http | 285 | 268 | 179 | 379 |
| go `Builder`, no path | 251 | 160 | 168 | 355 |
| go src/strings, no container | 100 | 113 | 99 | 114 |
| go src/net/http, `documented=no` | 174 | 204 | 171 | 228 |
| tokio `Runtime` in tokio/src/runtime | 85 | 110 | 98 | 92 |
| tokio `Handle` in tokio/src/runtime | 84 | 104 | 92 | 116 |
| tokio tokio/src/sync, no container | 107 | 104 | 108 | 124 |
| tokio tokio/src/sync, `documented=yes` | 106 | 106 | 105 | 114 |

Geomean of the 12 calls: -28% with main first, -48% with the branch first. The six golang/go
calls with a container: -54% and -69%. The calls with no container run the same statement
as main, so their differences are laptop noise. The two tokio calls with a container are
within 10 to 25 ms either way; tokio/src/runtime is small, so the `ltrim` cost was small
there to begin with.

`explain_symbol` and `impact` (six calls each order) do not use this filter, and moved only
within noise: for example `explain_symbol` ServeMux.Handle 611 and 653 ms main first, 671
and 718 ms branch first.

Sources: laptop gateway against the real lake, read only, 2026-12-06; base binary from main
(f8621961), branch built from the change above (4225a9a6); one serve at a time.

## What formal methods add

Each recommendation adds compaction rewrites, which change the lake's file set while readers and crawls run. ahto already has the tools for checking this:
- RFC 0036 sets up TLA+ specs in `atlas/specs/` (only MembershipLog.tla so far).
- `mise run spec:check` runs TLC. It is opt-in, and there is no TLA+ workflow in `.github/workflows/`.
- `TestPublishCrash` and `TestRecoverDeletesOrphans` in `src/lake/lake_test.go` test publishing and recovery.

So the lake protocol belongs in RFC 0036's folder as a second spec, not in a separate one. I wrote that spec as a 48-line model of one table: appends, a Replace compaction, recovery's orphan delete and one reader (Appendix). TLC (tla2tools 1.7.4, the jar `spec:check` already caches) checked it in under a second per cfg.

| Property | Check | Result |
|---|---|---|
| A reader sees the old file set or the new one, never a mix | none needed | Holds by construction: `manifest/current` is replaced atomically (`src/lake/run.go:138-240`). |
| A reader never finds a file of its manifest gone | TLA+ (`LakePublish`), then a Go test of the trace | **Violated in 8 steps:** a reader holds manifest N; compaction drops file F; one more publish; recovery deletes F. |
| A crawl appending while compaction rewrites loses no rows | TLA+ shows the window; the fix is a Go test | **Violated in 5 steps when two runs overlap:** compaction reads, a crawl appends, and Replace drops the new file. Holds when runs are serialized. |
| Two runs never overlap | Go test | Holds today only by the write flock and by callers. |
| No row appears twice after a compaction | TLA+ (same spec) | Holds. |
| A tree parsed on demand equals the stored tree | Go property test | Not a concurrency question, so no TLA+. Extend `src/parse/run_test.go:135` (today one file) over a corpus of blobs before option 3. With option 3a it also proves the rebuilt names and depth. |

**Why the reader loses a file.** The reader's gap comes from how recovery judges age.
- Recovery keeps the files of the current manifest and its parent. It deletes any other file older than `orphanAge`.
- That age is the file's mtime (`src/lake/recover.go:149-157`), and a file keeps its mtime when compaction drops it. So a file written a day ago is deleted at the second publish after its drop.
- The comment at `src/lake/recover.go:16-17` promises one hour to a reader that opened an older manifest. That promise does not hold.

**The fix TLC passed.** Age a file from its drop rather than its write: for example, touch the file in Publish when it drops it, or record the drop time in the manifest. With that, all three invariants hold over all 300 states.

**Why the row loss cannot happen today.** The write flock serializes processes (`src/lake/layout.go:99-110`), and callers run one run at a time. But Publish itself does not check that the manifest a Replace was computed from is still current.

## Duplicates found

- **Two Parquet writers.** parquet-go (`src/adapters/parquet/`) and DuckDB COPY (`src/adapters/duckdb/bulk.go`) use different zstd implementations and have no shared setting for level or Parquet version. The same table changes size by up to 66% depending on which one wrote it last.
- **Two row-group defaults.** The adapter defaults to 1,000,000 rows (`src/adapters/parquet/parquet.go:36-38`), the lake to 122,880 (`src/lake/settings.go`). A third value, 16,384, is used for the read model (`src/query/storage.go:61`).
- **The same stale size figure in two places.** `src/lake/settings.go:110-111` ("1.04 billion rows and 3.1 GB") and `docs/configuration.md:80` ("about 3.1 GB for golang/go") both give 3.1 GB. The measured table is 3,735 MB on 2026-12-01.
- **Two checks that a run published on the manifest it read, with no shared check in Publish.**
  - A crawl checks after the fact that the sequence moved by exactly one (`src/crawl/crawl.go:513`).
  - Compaction and gc (`src/query/storage.go:117-126`) check nothing.
  - One expected-parent-sequence check in `Run.Publish` would cover both.

## Not checked

- Cold times with a purged OS page cache (no root on the Mac).
- Any repository other than golang/go, and any language other than Go. Tree-sitter parse costs were not measured.
- Full-table rewrites of syntax_nodes. Its sizes are extrapolated from a 2-file sample after the disk alert.
- Writing the options through parquet-go (V2 pages, a level setting, bloom filters) rather than DuckDB.
- End-to-end timings through the running gateway and its MCP tools.
- calls sorted by callee at V2 with zstd 9.
- Load's cost when it rebuilds the dropped names and depth from the bytes (option 3a).
- The reader-gap trace against a real lake and a running gateway. How long the gateway keeps serving an old manifest after a publish was not measured.
- The spec models one table, one reader and three rows. Several tables, Drop (Supersede) and crash steps are left to `TestPublishCrash`.

## Appendix: the spec checked

These are the spec's actions and invariants, checked on 2026-12-01 with tla2tools 1.7.4 and MaxRows = 3. It is not in `atlas/specs/` yet; it belongs there, with a cfg each, in the change that fixes the gap.

The cfgs and their results:
- Serialized, mtime age: NoGap expected violated.
- Serialized, drop age: all three invariants hold.
- Not serialized: NoLostRows expected violated.

```tla
Append        == new file {row}; man[cur+1] = man[cur] \cup {f}   \* disabled while snap # None when Serialized
CompactRead   == snap' = man[cur]                                \* mt.m, at least 2 files
CompactPublish == new file = UNION content[snap]; man[cur+1] = {f} \* ManifestChange.Replace
Age(f)        == old' = old \cup {f}                             \* DropAge: f not in man[cur] nor the reader's manifest
Recover       == disk' = {f \in disk : f \in man[cur] \cup man[cur-1] \/ f \notin old}
ReaderOpen    == rseq' = cur        ReaderClose == rseq' = 0
NoGap      == rseq # 0 => man[rseq] \subseteq disk
NoLostRows == UNION {content[f] : f \in man[cur]} = appended
NoDupRows  == \A f, g \in man[cur] : f # g => content[f] \cap content[g] = {}
```
