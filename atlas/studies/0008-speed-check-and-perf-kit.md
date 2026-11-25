# 0008 Speed check and the perf kit

- Date: 2026-11-25
- Status: done for this pass
- Code: `src/perf`, `cli/cli.go` (`--profile`, `--pprof-listen`), `src/git/lstree.go`
  (`EachListed`), `src/query/find.go` (`listed_files`), `src/query/browse.go` and
  `src/query/arrowtext.go` (Arrow read of `Files`), `cli/output.go` (tables)

## What was asked

The owner read the Speed section of the site and asked whether it is true. The site
says "Measured on golang/go, not promised" and lists:

- Go calls by package: 0.13 s over 59,145,220 rows.
- Commits, authors and merges: 0.12 s over 68,999 commits.
- A second crawl: 0.9 s. The first crawl: 3 min 33 s, 5.5 GB of Parquet.
- ahto against git:
  - proc.go history: ahto 0.29 s, git 0.96 s.
  - one author: ahto 0.40 s, git 0.47 s.
  - every file at a commit: ahto 0.43 s, git 0.02 s.

The owner also asked:

- whether ahto should be much faster than this;
- whether it should use mdbx;
- for a profiling and tuning kit (pprof and the rest);
- for code that allocates as little as it can, with zero copy where possible.

## What was found

The site's figures are true. They come from the site repo's `atlas/prd/0001`
(lines 75 to 92), measured at build 38549e1 on an M4 Pro with git 2.56.1, as the median
of 5 runs. I measured the git comparisons again on a golang/go lake pinned at commit
4f55df07, and they matched within a few hundredths of a second.

The slow cases were not slow because of storage. A profile of `files --at` (16,514
files) split its 0.43 s like this:

- About 0.12 s is the floor of any command: starting the process, package init, opening
  DuckDB and creating the lake's views. `query sql "SELECT 1"` takes 0.12 s.
  - Package init is 28 ms (`GODEBUG=inittrace=1`). go-enry's data tables take 11 ms and
    43,398 allocations. rs/xid takes 14 ms.
  - `engine.views` takes 40 to 100 ms, depending on machine load.
- `git ls-tree` itself takes 0.024 s. ahto then turned every file into Go strings three
  times:
  1. once from git's output;
  2. once as four `VARCHAR[]` arguments bound to DuckDB;
  3. once scanned back through `database/sql`, several allocations per cell.
- The run made 652,000 allocations. 197,000 of them were the bound arguments and
  163,000 were the scan back.
- Printing went through `text/tabwriter` with one write per cell. It also built JSON
  records for text output that it never printed.

## Decision: no mdbx

mdbx is a key-value store. None of the time above is spent reading storage: the Parquet
reads behind these queries take a few milliseconds. Adding mdbx would bring a second
storage format and more cgo, and it would remove nothing from the hot path. I would look
at it again only if a profile shows a lookup by key that DuckDB serves slowly, such as
the history of one path at tens of thousands of commits. No profile shows that today.

"Much faster than GitHub" holds for any answer the lake already has: a local command
costs 0.12 to 0.2 s, and the gateway keeps the engine open between requests. I did not
measure the gateway's latency in this pass.

## What was built

1. **`src/perf`, the profiling kit.**
   - `--profile DIR` writes Go's profiles to that folder: cpu, allocs, heap, mutex, block,
     goroutine and an execution trace. Read them with
     `go tool pprof -sample_index=alloc_objects -top dist/ahto DIR/allocs.pprof`.
   - `--profile DIR,report` (or `report` alone) also prints a table of named spans on
     stderr. Each span shows its start, wall time, share, allocations and bytes.
   - `--pprof-listen 127.0.0.1:6060` serves `net/http/pprof` while the command runs. This
     is for long crawls and for `serve`.
   - `perf.Span(ctx, name)` marks a stage. It costs nothing when no recorder is on the
     context.
   - Spans exist today for `catalog`, `at`, `files`, `git.ls-tree`,
     `listed_files.insert`, `files.sql`, `sql` and `print`. Adding a span is one line.
2. **`git.EachListed`** hands each `ls-tree -r -z` entry to a callback as slices of
   git's output, with no allocation per entry. `ListTree` is now built on it.
3. **`listed_files`.**
   - The tree git lists goes from git's bytes into Arrow builders (`BinaryBuilder.Append`,
     no Go string), and from there into a DuckDB table through an Arrow view
     (`INSERT ... SELECT` from `RegisterView`).
   - A Repo keeps its last 8 listings by id, so typing a search letter by letter does not
     list the tree again.
   - A build without `-tags duckdb_arrow` uses the appender instead.
4. **`Files` reads Arrow.** With the tag, `Repo.Files` reads record batches. For each
   text column, `columnText` copies the whole column into one string and slices that
   string per row. That is two allocations per column per batch instead of several per
   cell.
5. **Output.**
   - `newTable` and `add` keep a table's cells in one backing array.
   - `writeTable` pads columns itself and writes through one 64 KiB buffer.
   - Text output no longer builds JSON records it does not print, and JSON output no
     longer builds a table.

The tagged and plain builds print byte-identical JSON for `files --at`. The full tagged
test suite, `go vet` with and without the tag, and an untagged `go build ./...` all
pass. All direct Go modules were at their latest versions on the proxy on
2026-11-25.

## Before and after

All runs below are on the same lake on 2026-11-25, as the median of 5 runs. The load
average was 9 to 13, so treat the small differences as noise.

| Command | Site | After |
|---|---|---|
| `files --at` (16,514 files) | 0.43 s | 0.18 s |
| `history src/runtime/proc.go` | 0.29 s | 0.20 s |
| commits of one author (7,580) | 0.40 s | 0.15 s |
| `query sql "SELECT 1"` (the floor) | | 0.12 s |

Allocations in `files --at` went from 652,000 to 11,500. The `files` span went from
462,280 allocations to 3,659, and `files.sql` within it went from 363,497 to 3,314. Most
of what remains is go-enry's package init and pprof itself.

ahto still loses to `git ls-tree` (0.024 s) at listing one tree from a cold start. Each
command pays the 0.12 s floor before it does anything.

## CI lint timeout (2026-11-25)

**Asked.** The UI session reported that CI's Go lint timed out on main (run
45652639788) and on its PR #2 (run 45660322142), with "context loading failed ...
context deadline exceeded". The lint task and `mise.toml` are this session's.

**Found.**

- Every CI run on main since at least run 45568982048 failed the same way. On a cold
  runner, golangci-lint loads packages by compiling DuckDB's cgo code while vet and the
  tests compile it too, and that took longer than golangci-lint's default 5m timeout.
  Locally, with a warm cache, lint takes about 10 s.
- When lint failed, mise stopped the other tasks, so the timeout hid four more problems:
  1. 36 lint findings, 7 of them from the perf commit above (errcheck, errorlint, gosec,
     nilerr, noctx, staticcheck, unconvert).
  2. `govulncheck` found two reachable bugs in modules libp2p pulls in: GO-2026-6165 in
     `pion/dtls/v3` v3.1.2 and GO-2026-6163 in `pion/stun/v3` v3.1.1. Both are panics on
     crafted network input, reachable from `p2p.Node.Sync`.
  3. A data race in `TestLogin`: the test read the auth server's user list without its
     lock while git was still talking to the server.
  4. `TestStreamTimeLapse` called the Arrow binary in the build without
     `-tags=duckdb_arrow` (the `test:plain` task), where it answers Unimplemented.

**Decided and built.**

- `.golangci.yml`: `run.timeout: 15m`. `.github/workflows/ci.yml`: the job may run 30
  minutes, and `actions/cache` v6.1.0 (pinned by commit) keeps Go's module cache, Go's
  build cache and golangci-lint's cache, keyed on `go.sum` and `mise.toml`. A warm run
  does not compile DuckDB again.
- Each finding is fixed in code, except three narrow exclusions in `.golangci.yml`, each
  with its reason: gosec in tests (fixtures use the modes they test), G304 (ahto reads
  the files its owner points it at) and G115 (counts, line numbers and sizes from git
  and DuckDB stay inside the narrower types).
- `pion/dtls/v3` to v3.1.16 and `pion/stun/v3` to v3.1.7, their latest versions.
- `TestLogin` reads the last user under the lock. `TestStreamTimeLapse` checks the Arrow
  binary only when `duckdb.ArrowBuilt` is true, as `checkArrow` already does.

**Proof.** `mise run ci` exits 0 locally: fmt, tidy, mod verify, proto, vet with and
without the tag, lint with and without the tag, both test runs with the race detector,
vuln ("No vulnerabilities found") and secrets ("no leaks found"). It has not run in
GitHub's CI yet; that needs the push.

## Next

- **Package init.** Load go-enry's tables on first use, and find out why rs/xid takes
  14 ms at init. Together they are 25 ms of every command.
- **`engine.views`.** This is 40 to 100 ms per command. Either create views only for the
  tables a query names, or keep them in a persisted catalog.
- **`EachListed` in crawl and derive.** `crawl/treefiles.go` and `query/derive.go` still
  call `ListTree`.
- **Gateway latency.** Measure the same queries through the gateway, where the engine
  stays open.
