---
kind: study
number: 5
title: Phase 2 benchmarks and DuckLake spike
status: done
date: 2026-11-23
public: false
summary: "Benchmarks B1 to B6 of RFC 0004, run on 2026-11-23 against golang/go pinned at 4f55df07 with ahto at ce50aef: a full crawl takes 243 s and writes a 683 MB lake, an unchanged crawl 0.64 s, files_at is about 780 times slower than git ls-tree -r (the tree_files trigger fires). The DuckLake spike recommends keeping ahto's own manifest."
---

## What was asked

Run the Phase 2 benchmarks of RFC 0004 (section "Performance and benchmarks") on
github.com/golang/go pinned at `4f55df07b9744679e23218b5b277f6de9cb4bed7`, skipping B7 (Linux,
Phase 4) and B8 (parsing, Phase 3):

- B1: full crawl. Wall time, peak RSS, lake bytes per table and mirror bytes.
- B2: crawl again with no change.
- B3: crawl an older commit, then `4f55df07`, with the seen index rewrite time.
- B4: seen index lookups at 1M and 10M ids, hit and miss.
- B5: `cat-file --batch-command --buffer` against `--batch-all-objects`, in objects per second.
- B6: query latency, median of 5: commits by author, `files` at the head and `history` of one
  path, with `files` compared to `git ls-tree -r`.

Then run the DuckLake spike that RFC 0004 ("Own manifest versus DuckLake") asks for: can
DuckLake replace ahto's own manifest, using the DuckDB that ahto links? Record what ahto would
gain and lose (snapshots, concurrent writers, an extension download at run time against a single
offline binary) and give a recommendation.

## Machine and method

| Item | Value |
|---|---|
| Date | 2026-11-23 |
| Machine | Mac16,7, Apple M4 Pro, 14 cores, 48 GiB RAM (51,539,607,552 bytes) |
| Disk | internal APFS SSD, 460 GB volume, 111 to 114 GB free during the runs |
| OS | macOS 27.0.1 (26A434) |
| Git | 2.56.1 |
| Go | 1.27.4 darwin/arm64 |
| ahto | commit `ce50aef`, built in a scratch copy (`go build ./entrypoint`, 5.7 s, 140 MB binary) |
| DuckDB linked by ahto | v2.0.1, source id `8d78114e90`, through duckdb-go v2.20001.0 |
| Network | home connection; fetch times depend on it |

Every run used its own scratch lake (`--lake <scratch>/lake-...`). End-to-end numbers are the
median of 5 runs unless a row says one run. Wall time and peak RSS come from `/usr/bin/time -l`.
Older commit for B3: `addee8c2130be905557bc68a5237eea54c8fe194` (2026-10-22). The remote's
`master` at measurement time was `6b3455ecae5814f0e66bd8ead321c4654383834d`, 3 commits after
the pin.

To pin, B1 and B3 ran with `--commit <id> --baseline none`. The default baseline also selects
the default branch, which would have moved the crawl past the pin.

## What was found

### B1: full crawl

Command: `ahto --lake <scratch>/lake-b1 crawl --commit 4f55df07... --baseline none https://github.com/golang/go` (one run).

| Measure | Value |
|---|---|
| Wall time | 242.95 s (user 100.64 s, sys 11.78 s) |
| Peak RSS | 879,296,512 bytes (839 MiB); peak footprint 672,220,504 bytes |
| Rows | 68,999 commits, 376,716 trees, 251,459 blobs, 0 tags |
| Mirror | 489,983,987 bytes, one pack of 697,174 objects (468 MB pack, 20 MB idx, 2.8 MB rev) |
| Seen index | 20,554,600 bytes (tree 7.5 MB, file version 5.2 MB, blob 5.0 MB, commit 1.4 MB, diffed 1.4 MB) |
| Lake tables | 683,190,890 bytes in 14 Parquet files (zstd) |

The mirror is a full clone with blobs and with fsck on. From process start times, the fetch with
fsck took about 190 s and the ingest about 50 s. The logs do not time phases, so this split is
approximate. For comparison, RFC 0004 measured a blobless clone of the same repository at 10 s.

Bytes per table:

| Table | Rows | Bytes | Share |
|---|---:|---:|---:|
| tree_entries | 21,265,595 | 600,158,570 | 87.8% |
| changes | 400,859 | 31,329,463 | 4.6% |
| commits | 68,999 | 20,336,063 | 3.0% |
| trees | 376,716 | 9,277,755 | 1.4% |
| file_versions | 261,040 | 8,182,788 | 1.2% |
| blobs | 251,459 | 7,229,336 | 1.1% |
| commit_parents | 69,329 | 4,303,721 | 0.6% |
| repo_commits | 68,999 | 2,325,706 | 0.3% |
| refs | 567 | 27,138 | |
| languages | 804 | 7,454 | |
| crawl_runs | 1 | 5,907 | |
| remotes | 1 | 2,677 | |
| repositories | 1 | 2,454 | |
| snapshots | 1 | 1,858 | |
| ref_updates, tags, submodules | 0 | 0 | |

`tree_entries` is a single file of 21,265,595 rows, although `lake.parquet.max_file_rows`
defaults to 10,000,000. The setting is validated in `src/lake/settings.go` but no writer reads
it (see "Likely bugs").

### B2: unchanged crawl

The same command as B1, 5 more times on the same lake.

| Measure | Value |
|---|---|
| Wall time | 0.60, 0.62, 0.64, 0.67, 0.71 s; median 0.64 s |
| Peak RSS | 59 to 61 MB |
| `git ls-remote --symref` alone | median 0.60 s |

The unchanged crawl is almost all `ls-remote`, as RFC 0004 expected. Each run still writes one
`crawl_runs` Parquet file and one manifest: after 5 runs, `crawl_runs` had 6 files and the
manifest was at sequence 6. An hourly schedule would add about 8,760 small files a year to that
table until something compacts it.

### B3: incremental crawl

| Run | Wall | Peak RSS | Commits | Trees | Blobs |
|---|---:|---:|---:|---:|---:|
| `addee8c2` into an empty lake (full clone) | 305.07 s | 806,092,800 bytes | 68,177 | 370,405 | 247,074 |
| then `4f55df07` | 14.81 s | 219,627,520 bytes | 822 | 6,311 | 4,385 |
| default branch on a copy of the B1 lake (3 new commits) | 1.94 s | 133,169,152 bytes | 3 | 9 | 17 |

One run each. 68,177 plus 822 equals the 68,999 commits of B1. The debug log has one line per
run (config loaded), so the seen index rewrite time is not in the logs. B4's merge benchmark
stands in for it: merging 100,000 ids into a 1M-id index takes about 15 ms, and golang/go's five
indexes hold about 1M ids in total, so the rewrite is well under 1 s of the 14.81 s. The old
index generation (`*-1.seen`) stays on disk next to the new one (`*-2.seen`) until recovery
removes unreferenced files older than one hour (`src/lake/recover.go`), which is by design.

### B4: seen index lookups

`go test ./src/lake -run '^$' -bench BenchmarkB4 -count 5 -benchmem`, with a benchmark written
only in the scratch copy. It probes 65,536 ids in random order, so lookups are not cache
friendly. The existing `BenchmarkSeenHas` covers only 1M ids with mixed hits and misses. Medians
of 5 (benchstat was not installed):

| Ids | Hit | Miss | MergeSeen of 100k added ids |
|---|---:|---:|---:|
| 1,000,000 (20 MB) | 225 ns | 214 ns | 15.0 ms (range 14.4 to 36.9) |
| 10,000,000 (200 MB) | 730 ns | 657 ns | 277 ms (range 92 to 287) |

No allocations per lookup. The merge allocates 1,051,400 bytes in 14 allocations whatever the
index size. At 10M ids the merge time varies threefold between runs; the page cache probably
causes this, but it was not checked.

### B5: cat-file throughput

All 697,174 objects of the B1 mirror, 5 runs each, `GIT_CONFIG_GLOBAL=/dev/null`.

| Variant | Median | Objects per second |
|---|---:|---:|
| `--batch-all-objects --batch` (hash order) | 15.86 s | 43,959 |
| `--batch-all-objects --batch --unordered` (pack order) | 7.47 s | 93,343 |
| `--batch-command --buffer`, ids in hash order | 15.80 s | 44,138 |
| `--batch-command --buffer`, ids in pack order | 7.56 s | 92,266 |
| `--batch` without `--buffer`, ids in pack order | 8.77 s | 79,543 |

The command form does not matter: `--batch-command --buffer` is as fast as `--batch-all-objects`
when the ids come in the same order. The order does matter: pack order is 2.1 times faster than
hash order. `--buffer` gains 16% over unbuffered `--batch`. ahto's ingest uses
`--batch-command --buffer` (`src/git/catfile.go`) with ids in walk order, and the B1 ingest of
about 50 s is well above the 7.6 s that cat-file alone needs. So the ingest is bound by ahto's own
work (diffs, Parquet writing), not by cat-file.

### B6: query latency

Each row is the median of 5 runs of the `ahto` process, so the times include start-up: the
process floor is 0.047 s (`ahto --help`) and 0.072 s (`ahto query sql "SELECT 1"`, which also
opens the lake).

| Query | Lake | Median | Rows | Reference |
|---|---|---:|---:|---|
| commits by author (`query sql`, `author_email = '<author email>'` for one frequent author, newest first) | B1 | 0.365 s | 7,580 | |
| `files --at 4f55df07...` | B1 | 16.309 s | 16,513 | `git ls-tree -r`: 0.021 s, 16,513 |
| `SELECT count(*) FROM files_at('<tree>')` | B1 | 16.088 s | 16,513 | |
| `SELECT * FROM tree_entries WHERE tree_oid = '<tree>'` | B1 | 0.078 s | | |
| `files` (default branch) | B1 copy, default branch crawled | 16.435 s | 16,518 | |
| `history src/runtime/proc.go` | B1 copy, default branch crawled | 0.195 s | 778 | `git log --no-renames --first-parent`: 0.929 s, 778 |

`files_at` is about 780 times slower than `git ls-tree -r` on the mirror (16.3 s against
0.021 s). RFC 0004 adds a materialized `tree_files` table when `files_at` is more than 10 times
slower, so that trigger fires. Almost all of the time is the recursive walk: one level of the walk
joins against all 21 million `tree_entries` rows, while a single-tree lookup takes 78 ms
including start-up. `history` returns the same 778 commits as Git and is 4.8 times faster.

Hex against binary ids, listed for B6 in RFC 0004, was not measured.

`files --at HEAD`, `files` and `history` all failed on the pinned B1 lake, for the reasons under
"Likely bugs". The `files` default and `history` rows above were measured on an APFS copy of the
B1 lake after a default crawl had added the 3 commits up to `master`.

### DuckLake spike

A scratch Go program (`<scratch>/src/spike/ducklake`) opens the DuckDB that ahto links through
duckdb-go, loads ducklake and creates two catalogs stored in DuckDB files. Into `dl` it writes the
B1 tables `commits`, `refs` and `tree_entries` with `CREATE TABLE AS`. Into `reg` it registers
ahto's existing Parquet files with `ducklake_add_data_files`. It then runs the same queries,
in-process, against plain `read_parquet` views (what ahto does today), `dl` and `reg`.

Extension state of the linked DuckDB (`duckdb_extensions()`):

| Extension | State |
|---|---|
| core_functions, json, parquet | statically linked, v2.0.1 |
| ducklake, httpfs, sqlite_scanner, postgres_scanner | not installed |

`autoinstall_known_extensions` and `autoload_known_extensions` are both true, in the spike and in
`ahto query sql`. The first `LOAD ducklake` downloaded the extension (43 MB,
`ducklake.duckdb_extension`, version `08089b16dc`) and took 105 s, one observation on this
network. Later loads from the cache took 20 ms.

Writes:

| Table | Rows | `CREATE TABLE AS` into DuckLake | `ducklake_add_data_files` |
|---|---:|---:|---:|
| commits | 68,999 | 155 ms | 14.7 ms, 1 file |
| refs | 567 | 6.9 ms | 12.8 ms, 1 file |
| tree_entries | 21,265,595 | 644 ms | 15.7 ms, 1 file |

The three tables take 620,521,771 bytes in ahto's lake (zstd) and 908,924,422 bytes written
through DuckLake (Snappy, its default here; tree_entries split into 2 files). Registering copies
nothing. Each catalog file is 12,288 bytes. `dl.snapshots()` listed 4 snapshots, one per
statement, and `AT (VERSION => 2)` time travel answered.

Queries, median of 5, in-process:

| Query | Plain views | DuckLake copy | Registered files |
|---|---:|---:|---:|
| commits by author | 42.8 ms | 28.4 ms | 46.0 ms |
| count of commits | 0.68 ms | 1.41 ms | 1.10 ms |
| all refs | 0.67 ms | 3.12 ms | 2.76 ms |
| tree_entries grouped by mode | 32.7 ms | 12.6 ms | 33.6 ms |
| tree_entries of one tree | 4.6 ms | 8.7 ms | 6.3 ms |

On the same files (registered), DuckLake adds 0.4 to 2 ms of catalog work per query and gains
nothing. The faster `dl` rows come from different files (Snappy instead of zstd, a different row
group layout), not from the catalog. That reading is likely but was not isolated.

Two processes on one DuckDB-file catalog (`<scratch>/src/spike/dllock`):

| First process holds | Second process attaches | Result |
|---|---|---|
| read-write | read-write | refused: "Could not set lock on file ... Conflicting lock is held" |
| read-write | READ_ONLY | refused, same error |
| READ_ONLY | READ_ONLY | works |
| READ_ONLY | read-write | refused |

ahto today lets any number of readers open the lake while one crawl writes, because files are
immutable and `manifest/current` moves atomically. A DuckDB-file catalog would make a running
crawl block every reader, the UI included.

Facts read on 2026-11-23:

- DuckLake 1.0 (spec 1.0, extension 1.0) was released on 2026-04-13 with DuckDB 1.5.2
  ([ducklake.select/2026/04/13/ducklake-10](https://ducklake.select/2026/04/13/ducklake-10/),
  [duckdb.org/2026/04/13/ducklake-10](https://duckdb.org/2026/04/13/ducklake-10.html)).
- DuckLake 1.1 (spec 1.1, extension 2.0) came with DuckDB 2.0.0 on 2026-10-21. The DuckDB 2.0
  docs say "DuckLake 1.1 was released together with DuckDB 2.0"
  ([duckdb.org/docs/2.0/core_extensions/ducklake](https://duckdb.org/docs/2.0/core_extensions/ducklake)).
  The release calendar still listed that date as "upcoming (tentative)"
  ([ducklake.select/release_calendar](https://ducklake.select/release_calendar)). So the
  DuckDB 2.0.1 that ahto links pairs with DuckLake 1.1, not the 1.0 that RFC 0004 names.
- ducklake is a core extension that autoloads on first use, but it must be installed, which
  downloads it (same DuckDB 2.0 page).
- Catalog databases
  ([choosing a catalog database](https://ducklake.select/docs/stable/duckdb/usage/choosing_a_catalog_database)):
  a DuckDB file allows one process, unless every process attaches read-only. SQLite allows
  several local clients with serialized writes. PostgreSQL is the choice for several users.
  MySQL is not recommended. SQLite and PostgreSQL each need one more extension
  (`sqlite_scanner`, `postgres_scanner`), which are not linked either.
- `ducklake_add_data_files` does not copy. "The ownership of the Parquet file is transferred to
  DuckLake", so compaction and cleanup may delete those files. Column types must match, and the
  function does not work on encrypted catalogs
  ([adding files](https://ducklake.select/docs/stable/duckdb/metadata/adding_files)).
- duckdb-go links prebuilt static libraries per target. The module ahto builds with on this
  machine, `go.duckdb.org/libduckdb/darwin-arm64@v0.20001.0` (checked in the Go module cache
  on 2026-11-23), holds the autocomplete, core_functions, icu, json, parquet, tpcds and tpch
  extensions plus httplib, not ducklake. The DuckDB v2.0.1 release publishes the same per-target
  archives
  ([duckdb-static-libs-osx-arm64.tar.gz](https://github.com/duckdb/duckdb/releases/download/v2.0.1/duckdb-static-libs-osx-arm64.tar.gz)).
  The bindings' README describes linking custom static libraries with the `duckdb_use_static_lib`
  build tag, with `libduckdb_static.a` linked last. A static ducklake therefore means building
  DuckDB and ducklake from source for every release target. That was not attempted.
- DuckDB 2.0.1 was released on 2026-11-20.

## What was decided or recommended, and why

**Keep ahto's own manifest. Do not adopt DuckLake in Phases 2 to 4.** RFC 0004's decision stands
and the spike gives it numbers:

1. ducklake is not in the libraries ahto links. Using it means a 43 MB download at run time,
   which breaks the rule that the default path downloads nothing, or building DuckDB and ducklake
   from source for every target. The SDK's release packaging (native per-target builds) does not
   do that today.
2. It gains nothing on ahto's queries: registered files are 0.4 to 2 ms slower per query, and the
   speed-ups seen came from file layout, which ahto can change without DuckLake.
3. The only catalog that needs no further extension (a DuckDB file) is worse for concurrency than
   the manifest: one writer blocks all readers. Multi-writer needs SQLite or PostgreSQL plus
   another extension.
4. `ducklake_add_data_files` takes ownership of ahto's files, so the manifest and DuckLake could
   not share one lake safely; DuckLake maintenance could delete files that ahto's manifest still
   names.
5. ahto already keeps every manifest (`manifest/m-*.json`), so snapshots by sequence are
   available without DuckLake. Its time travel is the one gain the spike confirmed.

Revisit in Phase 5, as RFC 0004 says, and only if two things hold: (a) a static ducklake build
works for every release target, and (b) multi-writer or object storage is a real requirement.
In that case, use a SQLite or PostgreSQL catalog, not a DuckDB file. The pairing to check then
is DuckLake 1.1 with DuckDB 2.0.

From the benchmarks:

- Build the `tree_files` table that RFC 0004 holds back, or otherwise replace the recursive
  `files_at` walk: B6 is about 780 times past the 10 times trigger.
- Turn `autoinstall_known_extensions` off in ahto's query engine, unless a setting turns it on.
  Today a `query sql` that touches ducklake, httpfs or another known extension downloads it at
  run time into `~/.duckdb`.
- Time the crawl phases at debug level (fetch, fsck, ingest, seen merge, publish), so B1 and B3
  can be split without guessing from process start times.
- B1's crawl time is mostly the full fetch with fsck (about 190 of 243 s), against a 10 s
  blobless clone in RFC 0004. That is the place to look if crawl time matters.

RFC 0004 asks for results in a dated section of the RFC. This study holds them instead; the RFC
can link here.

## Likely bugs

1. `history` prints only its header, without an error, when the default branch's tip is not in
   the lake. The pinned crawl records all 567 advertised refs in the snapshot, `master` among
   them, but crawled only the pin. `history` starts its first-parent chain at the uncrawled tip
   and finds nothing, and it has no `--at` flag.
   `ahto --lake <scratch>/lake-b1 history src/runtime/proc.go` (header only; 778 rows once the
   default branch is crawled).
2. `files` without `--at` fails on the same lake with `object 6b3455ec... is not in the lake`,
   for the same reason. It does fail clearly, but a crawl with `--commit` and `--baseline none`
   leaves a lake whose default `files` and `history` never work.
   `ahto --lake <scratch>/lake-b1 files`
3. `--at HEAD` is refused: `--at "HEAD" is not a ref of the last snapshot ... nor a full object
   id`. The snapshot stores the head as `head_target`, but `HEAD` is not accepted as a name for
   it. `ahto --lake <scratch>/lake-b1 files --at HEAD`
4. `lake.parquet.max_file_rows` (default 10,000,000) is never used by a writer: `tree_entries`
   is one file of 21,265,595 rows.
   `jq '.tables.tree_entries' <scratch>/lake-b1/manifest/m-00000006.json`
5. The query engine autoinstalls extensions at run time (see the recommendations).
   `ahto --lake <scratch>/lake-b1 query sql "SELECT current_setting('autoinstall_known_extensions')"`
   prints `true`.

## How to reproduce

```sh
S=<scratch>
git -C <ahto clone> archive ce50aef | tar -x -C $S/src
(cd $S/src && GOFLAGS=-mod=readonly go build -o $S/ahto ./entrypoint)
P=4f55df07b9744679e23218b5b277f6de9cb4bed7
# B1, then B2 (5 times)
/usr/bin/time -l $S/ahto --lake $S/lake-b1 crawl --commit $P --baseline none https://github.com/golang/go
# B3
/usr/bin/time -l $S/ahto --lake $S/lake-b3 crawl --commit addee8c2130be905557bc68a5237eea54c8fe194 --baseline none https://github.com/golang/go
/usr/bin/time -l $S/ahto --lake $S/lake-b3 crawl --commit $P --baseline none https://github.com/golang/go
# B4: add BenchmarkB4 to src/lake in the scratch copy (1M and 10M ids from the ids helper,
# 65,536 random hits, 65,536 misses, MergeSeen of 100,000 ids), then
(cd $S/src && go test ./src/lake -run '^$' -bench BenchmarkB4 -count 5 -benchmem)
# B5: list ids with cat-file --batch-all-objects --batch-check='%(objectname)', with and
# without --unordered, turn them into "contents <id>" lines plus "flush", and time each variant
G=$(ls -d $S/lake-b1/git/*.git)
git --git-dir=$G cat-file --batch-command --buffer < cmd-pack.txt > /dev/null
# B6 (AHTO_LOG_LEVEL=error), each 5 times
$S/ahto --lake $S/lake-b1 query sql "SELECT commit_oid, author_ts, message FROM commits WHERE author_email = '<author email>' ORDER BY author_ts DESC"
$S/ahto --lake $S/lake-b1 files --at $P
git --git-dir=$G ls-tree -r $P
cp -c -R $S/lake-b1 $S/lake-b6 && $S/ahto --lake $S/lake-b6 crawl https://github.com/golang/go
$S/ahto --lake $S/lake-b6 history src/runtime/proc.go
```

The DuckLake spike, in a Go program in the scratch copy that imports
`github.com/duckdb/duckdb-go/v2`:

```sql
SET extension_directory = '<scratch>/dl/ext';
INSTALL ducklake; LOAD ducklake;
ATTACH 'ducklake:<scratch>/dl/meta.ducklake' AS dl (DATA_PATH '<scratch>/dl/data/');
ATTACH 'ducklake:<scratch>/dl/reg.ducklake' AS reg (DATA_PATH '<scratch>/dl/reg/');
CREATE VIEW main.commits AS SELECT * FROM read_parquet([...manifest files...], union_by_name = true);
CREATE TABLE dl.commits AS SELECT * FROM main.commits;
CREATE TABLE reg.commits AS SELECT * FROM main.commits LIMIT 0;
CALL ducklake_add_data_files('reg', 'commits', '<file>');
SELECT * FROM dl.snapshots();
SELECT count(*) FROM dl.commits AT (VERSION => 2);
```

For the lock test, attach the same `meta.ducklake` from two processes, read-write and
`(READ_ONLY)`, while the first holds it.

Do not run `ducklake_add_data_files` against a lake you keep: DuckLake then owns those files.
