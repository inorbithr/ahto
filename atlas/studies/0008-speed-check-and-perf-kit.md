# 0008 Speed check and the perf kit

- Date: 2026-11-25
- Status: done for this pass; package init 2026-11-29 (ADR 0015)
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

The history answer is kept with its raw next position and the page token is encoded per call, because a
token carries the scope of the request that asked (the first build of this change kept a token of another
scope; the REST bodies of main and this change are identical for the five calls compared, php and geth).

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

**Follow-up, the same day.** The UI session reported lint still timing out after the
push. `actions/cache` saves only at the end of a green job, so a red main never stored a
cache and every run started cold. Now the workflow restores the cache, builds both tag sets
once (`go build ./...` and `go build -tags duckdb_arrow ./...`) so lint, vet and the tests
find DuckDB already compiled, runs `mise run ci`, and saves the cache in a separate step
with `if: always()` whenever the restore missed. The first run after the push is still
cold but leaves a warm cache even if a check fails. The same local run found a data race
in `TestP2PMembersCommands`: a P2P node's goroutines logged through zerolog's global
logger while the next CLI command replaced it in `logger.Setup`. Each node now keeps the
logger it was made with (`Node.lg`, `src/p2p/node.go`). Recorded in study 0009 too.

## Beating `git ls-tree` (2026-11-25)

**Asked.** The owner: "git ls-tree lists one tree in 0.024 s. Every ahto command first
pays about 0.12 s to start the process, open DuckDB and set up the lake. I want ahto to
win here", then "use pprof to measure below performances and if something can be
optimized even more".

**Found.** The span report (`--profile report`) on a cold `files --at` split the 0.12 s
floor into process start and package init (go-enry and rs/xid, about 25 ms), opening
DuckDB (about 11 ms) and `engine.views` (41 to 82 ms). `engine.views` was one
`CREATE VIEW` per lake table plus four macros, and DuckDB binds each one when it is
created, so it reads the footer of every Parquet file in the lake before the first
query. No amount of trimming gets a process that links DuckDB down to 17 ms.

The history answer is kept with its raw next position and the page token is encoded per call, because a
token carries the scope of the request that asked (the first build of this change kept a token of another
scope; the REST bodies of main and this change are identical for the five calls compared, php and geth).

**Decided and built.**

1. **Two binaries.** `entrypoint/main.go` is now the `ahto` front: standard library only,
   built with `CGO_ENABLED=0`. `entrypoint/engine/main.go` is `ahto-engine`, DuckDB and
   every command. The front answers the plainest `files` form (global `--lake` and
   `--env`, then `--repo`, `--at`, `-o` and one path prefix) from the lake's cache and
   `exec`s the engine, with the same arguments and environment, for everything else.
   `mise run build` and `mise run release` build and ship both, side by side.
   **Reverted 2026-11-26 (atlas/adr/0008):** ahto is one binary again; the cache path
   below stays in it, before DuckDB opens.
2. **A listing cache.** `src/filelist` (standard library only) saves each listing the
   engine prints to `<lake>/cache/files/<key>`, keyed on `--repo` and `--at` as given and
   stamped with the build's version, the lake id and the current manifest's name. Any
   change to the three is a miss, so a crawl or a new build never serves a stale listing.
   It keeps the newest 8. A build with version `dev` never uses the cache.
3. **Front cuts from pprof.** The front turns the garbage collector off (it lives for a few
   milliseconds; a 512 MiB memory limit stays as the guard) and `Load` slices the file it
   read instead of copying each string (1.6 MB for golang/go).
4. **Lazy views.** No `CREATE VIEW` at open. A DuckDB replacement scan maps a table name
   to the same `SELECT` the view held, when a query first names it. The plan is the same
   and filters are still pushed into the Parquet scan. `SHOW TABLES` no longer lists them.
5. **Lazy macros.** The four macros (`files_at`, `commits_of`, `head_tree`, `head_files`)
   are created in one batch on the first statement whose text names one (`withMacros` in
   `src/query/query.go`), for `SQL`, `Each`, `Explain`, `Export`, `QueryArrow` and
   `SelectEach`. Creating them binds their bodies, which read the footers of seven tables
   (about 14 ms).

**Numbers.** golang/go, 16,514 files at one commit, `dist/` binaries, median of 9 (git and
cache hits) or 5 runs, 2026-11-25, load average 14 to 20:

| Command | Before | After |
|---|---|---|
| `git ls-tree -r` (whole tree) | 16.6 to 17.1 ms | |
| `ahto files --at`, cached | 180 ms | 10.7 to 10.9 ms |
| `ahto files --at`, not cached | 180 ms | 132 to 134 ms |
| `ahto history src/runtime/proc.go` | 200 ms | 142 to 146 ms |
| `ahto query sql "SELECT 1"` (the floor) | 120 ms | 62 ms |

Engine builds side by side on a cold `files --at <commit> src/net/http`, median of 5,
three rounds: eager views 177 to 187 ms, lazy views 139 to 144 ms, lazy views and macros
124 to 127 ms. With lazy macros `engine.views` takes 0.7 ms (was 12 to 17 ms with lazy
views alone). The cold span report is now about 11 ms DuckDB open, 12 ms resolving
`--at`, 19 ms `git ls-tree`, 4 ms loading the listed files, 20 ms of SQL and 1 ms saving
the cache. The output of `files`, `history` and queries calling the macros is
byte-identical to the eager build.

**Proof.** `entrypoint/main_test.go` tests the front's parser (repeated flags, unknown
`AHTO_*` variables, `--config`, a flag after the prefix, `-o=json`, `--env=x`, a `dev`
build) and that its environments equal `config.Environments()`. `src/filelist` tests the
round trip and every stamp miss. `TestEmptyViewsLatestRowsMacros` checks that no macro
exists after `Open` and all four exist after a query calls one. `mise run ci` exits 0.

## Speed pass for the site, Mac and demo server (2026-11-25)

**Asked.** One measuring pass for the Speed section of the site, on the owner's Mac and on
the demo server, with the git equivalent next to each ahto number. Every number had to
be measured (none estimated), as the median of 5 runs, on golang/go pinned at
`4f55df07`. The site reads one JSON file per machine (schema `ahto.speed/v1`, rows keyed
by id).

**Built.** `scripts/speed.sh` measures every row and prints the JSON on stdout. It
replaces the one-off bench script of the first site measurement (a scratchpad `run.sh`,
never committed). It reuses that script's queries and git commands, so the numbers
compare. The JSON holds no host name, address, path or email; the author row shows
`<author>`. Settings are `LAKE` (required), `AHTO`, `SOURCE`, `PIN`, `RUNS`, `CRAWL`,
`AUTHOR`, `KIND` and `LABEL`, all described in the script's header. The first crawl writes its
source to `<lake>/.speed-source`, and later runs use it as the default. Crawling another
source adds a second repository to the lake, and then `history` asks for `--repo`.

### Machines

| | Mac | Demo server |
|---|---|---|
| Label | Apple M4 Pro, 48 GB | Cloud server, 8 vCPU, 16 GB |
| CPUs, memory | 14, 48 GiB | 8 vCPU, 15.2 GiB visible |
| OS | macOS 27.0.1 | Ubuntu 26.04 LTS |
| git | 2.56.1 | 2.53.0 |
| ahto | `7622239-dirty` | `7622239-dirty` |
| Started (UTC) | 2026-11-25 20:42:38 | 2026-11-25 20:43:33 |
| Load average, start / end (1 min) | 19.72 / 37.76 | 0.14 / 4.72 |
| First crawl from | a local bare mirror of golang/go | github.com/golang/go |

The demo server is a cloud server (8 vCPU, 16 GB). The kernel shows 15.2 GiB. The
site label says only "Cloud server". The run there used `nice -n 10`, in a scratch
directory with its own lake. It did not touch the running service, its lake or its config, and the
directory was deleted afterwards. Both builds come from the same checkout: HEAD
`7622239` plus another session's uncommitted work in the same tree. The Mac used
`mise run build`. The server used `scripts/deploy.sh`'s two `go build` lines (native
linux/amd64, `-tags duckdb_arrow` for the engine), writing to the scratch directory.

### Numbers

golang/go at `4f55df07`: 68,999 commits, 16,513 files at the commit, 59,145,220 call rows.
Each cell is the median of 5 fresh processes, with the fastest and slowest in brackets, in
seconds. The first crawl is one run.

| Row | Mac ahto | Mac git | Server ahto | Server git |
|---|---|---|---|---|
| Go calls by package (top 5 of 59,145,220 rows) | 0.107 (0.101 to 0.116) | | 0.143 (0.137 to 0.150) | |
| Commits, authors, merges (over 68,999 commits) | 0.072 (0.070 to 0.074) | | 0.102 (0.100 to 0.106) | |
| Crawl again, nothing new | 0.267 (0.254 to 0.290) | | 0.936 (0.928 to 1.062) | |
| First crawl | 190.81 | | 289.81 | |
| History of `src/runtime/proc.go` (777 commits) | 0.263 (0.228 to 0.277) | 1.221 (0.972 to 2.382) | 0.361 (0.340 to 0.398) | 1.428 (1.391 to 1.458) |
| Same file, `git log --follow` (808 commits) | | 1.468 (1.141 to 1.971) | | 1.688 (1.606 to 2.022) |
| One author's commits (7,580 rows) | 0.105 (0.103 to 0.112) | 0.472 (0.469 to 0.479) | 0.188 (0.176 to 0.223) | 0.757 (0.724 to 0.909) |
| `files --at`, cached (16,513 files) | 0.0108 (0.0104 to 0.0113) | 0.0201 (0.0193 to 0.0204) | 0.0178 (0.0148 to 0.0182) | 0.0198 (0.0188 to 0.0202) |
| `files --at`, not cached | 0.131 (0.129 to 0.139) | 0.0201 | 0.217 (0.205 to 0.234) | 0.0198 |
| `query sql "SELECT 1"` (the floor) | 0.069 (0.068 to 0.103) | | 0.099 (0.084 to 0.102) | |

| First crawl | Mac | Server |
|---|---|---|
| Wall time | 190.81 s | 289.81 s |
| Peak RSS | 4,573,642,752 bytes (4.26 GiB) | 2,498,830,336 bytes (2.33 GiB) |
| Parquet in the lake | 5,538,629,641 bytes (5.16 GiB) | 5,538,349,582 bytes (5.16 GiB) |

The row counts match git on both machines: 777 for the history (first parent, no
renames), 7,580 for the author and 16,513 for the listing. The listing also beats
`git ls-tree -r` on the server, but only just: 17.8 ms against 19.8 ms. On the Mac it is
about twice as fast.

### Method

- Every number is a fresh process, start-up included, timed by one perl process
  (`Time::HiRes` around `system`) with output sent to `/dev/null`. The median, min and max
  come from 5 runs; every run is in `runs_s` in the JSON.
- git reads the lake's own bare mirror (`git -C <mirror>`), with `GIT_CONFIG_GLOBAL=/dev/null`.
  The ahto commands run with `--lake <lake> --log-level error`, except the cached listing.
- The first crawl is `ahto crawl --commit 4f55df07... --baseline none <source>` on an
  empty lake, timed with `/usr/bin/time -lp` (macOS) or GNU `/usr/bin/time -f '%e %M'`
  (Linux). Peak RSS is that tool's maximum resident set of the crawl process. The front
  `exec`s the engine, so it is the engine's. git child processes are not added in. The
  Parquet size is the sum of every `*.parquet` file under the lake.
- "Crawl again" is the same crawl command, run 5 times on the crawled lake.
- "Not cached" is `ahto --log-level error files --at <commit>`. Any flag other than
  `--lake`, `--env`, `--repo`, `--at` and `-o` makes the front hand the command to the
  engine. The engine lists the tree every time: it writes the listing cache but never
  reads it. "Cached" is the plain `ahto --lake <lake> files --at <commit>`, after one run
  that fills the cache.
- No config file was loaded on either machine: the CLI has no default config paths.
- The author is the lake's most frequent `author_email`. It is the same 7,580-commit author as
  in the first site measurement, and the script never prints it.

### Commands

As the JSON shows them, with the lake and mirror paths left out:

```sh
ahto query sql "select import_path, count(*) as calls from calls where import_path is not null group by 1 order by 2 desc limit 5"
ahto query sql "select count(*) as commits, count(distinct author_email) as authors, count(*) filter (where parent_count > 1) as merges from commits"
ahto crawl --commit 4f55df07 --baseline none https://github.com/golang/go   # server; <mirror> on the Mac
ahto history --at 4f55df07 src/runtime/proc.go
git log --no-renames --first-parent --format=%H 4f55df07 -- src/runtime/proc.go
git log --follow --format=%H 4f55df07 -- src/runtime/proc.go
ahto query sql "SELECT commit_oid, author_ts, message FROM commits WHERE author_email = '<author>' ORDER BY author_ts DESC"
git log --author=<author> --format='%H %at %s' 4f55df07
ahto files --at 4f55df07                       # cached
ahto --log-level error files --at 4f55df07     # not cached
git ls-tree -r 4f55df07
ahto query sql "SELECT 1"
```

The runs: `LAKE=<scratch> SOURCE=<mirror> AHTO=<build>/ahto LABEL="Apple M4 Pro, 48 GB" scripts/speed.sh`
on the Mac, and `nice -n 10 env LAKE=<scratch> AHTO=<build>/ahto LABEL="cloud server, 8 vCPU, 16 GB" scripts/speed.sh`
on the server.

The site then changed the JSON contract: no `rows_text`, `load_avg` as the one-minute
load at the start, the commit written short in commands, the label "Cloud server", and a
`repos_cost` object. The script was changed to match and checked on the server lake with
`CRAWL=0 RUNS=1`. The two measured files were converted to the new contract without
measuring again. Every number and row count is unchanged.

### What could not be measured, or does not compare

- **The Mac's first crawl did not use the network.** The brief ruled out a fresh
  multi-GB clone over the office uplink, so the Mac crawled the local bare mirror from the first site
  measurement. Its 190.81 s has no download in it. Its 0.267 s "crawl again" asks a local
  repository rather than GitHub, so neither compares with the server or with the first site
  measurement (213 s and 0.90 s). One later check run of the script on the Mac did fetch golang/go
  from GitHub, because `SOURCE` was not set. That run is not in any number. The script now
  remembers its source, so it cannot happen again.
- **The Mac was busy.** Other sessions were building and testing: the load average was
  19.72 at the start and 37.76 at the end, on 14 cores. The Mac numbers are an upper
  bound. The server was idle (0.14 at the start). Its 4.72 at the end is the crawl itself.
- **The build is not a commit.** `7622239-dirty` includes another session's uncommitted
  changes. Measuring the plain commit would need a clean worktree, and this project works
  in place on `main`.
- **Peak RSS differs by machine.** It was 4.26 GiB on the Mac and 2.33 GiB on the server, with the same
  Parquet. The likely reason is that DuckDB sizes its memory limit (`query_memory` 50%)
  and threads to the machine. This was not measured further.
- **`git log --follow` is not what `ahto history` does.** `ahto history` lists the 777
  first-parent commits that changed the path, as `--no-renames --first-parent` does.
  `--follow` also follows the file back through its rename from `proc.c`, which gives 808.
  Both are in the JSON (`git` and `git_follow`), and the like-for-like pair is first-parent.
- **The gateway was not measured.** Every number is a fresh CLI process.

## Package init at start-up (2026-11-29)

### Asked

Owner, 2026-11-29, on the site's server row (cached `ahto files` 80 ms next to `git
ls-tree` 17 ms): "we need to severely speed it up", look at CPU, garbage collection,
memory and goroutines and what Go 1.27.4 added, start-up first, "as zero allocation as
possible", and whether Redis or another cache would help.

### Found

- **The 80 ms row is real.** ADR 0008 folded the two-binary build back into one cgo binary
  of 143 MB and accepted about 40 ms for a cached listing on the Mac. The front of the
  two-binary build answered in 10.8 ms (Mac) and 17.8 ms (server); the one binary pays
  every package init before `main`, also on the fast path in `entrypoint/main.go`.
- **Where start-up goes.** `GODEBUG=inittrace=1 ahto --version` on the Mac, 2026-11-29:
  456 package inits, 71,412 allocations and 20.7 MB before `main`. On a quiet run they took
  30.5 ms of clock and the last ended at 35 ms. Two packages were 80% of it:
  - `github.com/rs/xid` 14 ms (24 ms on a busy run): it runs `ioreg` in a child process to
    read the machine ID (ADR 0015).
  - `github.com/go-enry/go-enry/v2/data` 10 ms (23 ms busy), 16.2 MB and 43,399
    allocations: `frequencies.go` (11.7 MB of source) builds
    `LanguagesLogProbabilities` and `TokensLogProbabilities`, the classifier's tables, as
    maps at init. The enry root package sets `defaultClassifier` from them in a package
    variable, so any import of enry keeps and builds them. Go 1.27's compiler wraps a big
    global map init so the linker can drop it (`cmd/compile/internal/staticinit/sched.go`,
    `wrapGlobalMapInit`), but only when nothing refers to the map. ahto's only classifier
    user is `src/crawl/changes.go` (`enry.GetLanguage`); `src/filerole` and
    `src/function/derive` use the cheap path, extension and type functions.
  - The rest are small: `encoding/gob` 1.1 ms, parquet-go `hashprobe` 0.41 ms, `go/types`
    0.38 ms, `src/secscan` 0.29 ms and 580 KB.
- **The demo server** (8 cores, read on 2026-11-29 at 20:29 UTC, build e4e6bf1). The last
  package init ends at 67 ms. go-enry's data is 28 ms of that and 16.3 MB; rs/xid is not in
  the top 12, because on linux it only reads `/etc/machine-id`. Seven runs: cached
  `files --at` median 79.0 ms, `--version` 64.7 ms.
- **Why the server's 2026-11-29 run was slower than 2026-11-26's.** Two causes. First, the
  2026-11-29 run measured the one binary (`v0.1.1-2-gde04626`), so every start pays the
  package inits above; that alone turns the files row from ahto 1.3 times faster into git
  4.6 times faster. Second, the server was busy: the run logged a load average of 8.65 at
  the start and 14.67 at the end on 8 cores (2026-11-28: 9.08 and 14.52), while the
  gateway's demo syncs were parsing. `ahto-speed.timer` starts at 03:30 UTC whatever the
  load, so a busy run is published as it is. At the time of the check the load was
  still 8.4 with a full `ahto parse` running, so a quiet re-run was not possible then.
- **Seen on the way:** the server's journal shows password logins for root and other
  accounts being tried every few seconds (2026-11-26 and 2026-11-29). That is sshd
  accepting password attempts, which is for the owner to close.
- **Go 1.27.4** (read in `GOROOT`, 2026-11-29). On by default: the Green Tea garbage
  collector, size-specialized malloc, `encoding/json/v2` under `encoding/json`, and a
  randomized heap base. New checks: the `goroutineleak` profile in `runtime/pprof`, which
  reports goroutines blocked on something no other goroutine can reach. New APIs that cut
  allocations: `database/sql/driver.RowsColumnScanner`, `encoding/json/jsontext` streaming,
  `strings.CutLast` and `bytes.CutLast`, `hash/maphash.Hasher`. `GODEBUG=tracebacklabels`
  now defaults to 1.
- **Redis or another cache: no.** ahto is one local-first process. The listing cache is
  already in the lake, and a cached `files` is spent in process start-up, not in reading
  the cache. Redis would add a network hop, a daemon and a dependency, and save none of
  the init time.

### Built

- rs/xid is replaced by `third_party/xid`, a module of the same import path that does no
  work at init (ADR 0015). Same commit built twice on the Mac (load average 30, 31
  interleaved runs): `ahto --version` median 56.0 ms before, 40.8 ms after; all package
  inits 35.2 ms before, 16.9 ms after.

## Parse profile (2026-11-29)

### Asked

Owner, 2026-11-29: use what Go 1.27.4 added, profile with pprof "even more extreme", find
what does the most damage to memory, CPU and processing time, and say when the cause is
an external library.

### Found

Measured on tokio (16,777 blobs) on the 14-core Mac with `ahto parse --profile DIR`, a
copy of one crawled lake per run, the same rows in every table after each run. The
machine's load average was about 45 throughout, so the wall times are high; the CPU,
instruction and allocation counts are the comparison.

| build | wall | user CPU | instructions | max RSS | GCs | objects allocated |
|---|---|---|---|---|---|---|
| main (2f59c5e) | 20.84 s | 59.00 s | 686.5 G | 558 MB | 194 | about 78M |
| C library allocator | 12.16 s | 49.80 s | 576.7 G | 537 MB | 209 | about 78M |
| allocator and one-call tree copy | 10.21 s | 29.96 s | 303.1 G | 520 MB | 157 | 34M |

Bytes allocated went from 21.5 GB to 16.9 GB. The goroutineleak profile found no leaked
goroutine in any run.

Where the time and memory went on main, by owner:

- **External: go-tree-sitter v0.25.0.** Its init points tree-sitter's allocator at Go
  callbacks that only call the C library again, so every malloc and free of a parse crossed
  cgo twice. Its `Node` wraps a C `TSNode`, and every accessor (kind, range, field,
  children) is its own cgo call; the old cursor walk in `copyTree` made tens of millions of
  them, and `newNode` alone allocated 42M objects per tokio parse.
- **External: tree-sitter's C parser** (`ts_parser_parse_with_options`): 8.29 s, 79% of
  the time spent in cgo after the fix. That is the parse itself.
- **External: klauspost/compress zstd, through parquet-go.** `ensureHist` allocated
  3.17 GB and encoder set-up 1.0 GB: the encoders are rebuilt, probably after a GC empties
  the pool that holds them. parquet-go's dictionary inserts and `AppendByteArray` follow.
- **Ours: the syntax_nodes writer.** `src/parse/run.go` shares one `locked[T]` writer per
  table between all workers and holds its mutex across `WriteGroup`. The mutex profile
  shows 68 s of waiting in a 10.7 s run: about 6 of 14 workers wait at any time. This is
  why wall time fell less than CPU.
- **Ours: rows.** `lake.Text` 16.9M objects, `copyTree` 3.6 GB (now one slice per tree),
  `NodeRows` 1.86 GB, `tsNodes` 1.27 GB, the tsx docs 0.68 GB.
- Other external modules in the profile with small shares: arrow-go v18.9.0 and
  duckdb-go v2.20001.0.

Go 1.27.4 tools used: the `goroutineleak` profile (on by default since Go 1.27; one extra
GC that lists goroutines no one can wake), the mutex profile at fraction 1 and the block
profile at 10 µs, `GODEBUG=inittrace=1`, and the execution trace. The trace records every
cgo call with its stack: on tokio it took a quarter of the CPU and wrote 3 to 4.6 GB, so it
is now opt-in.

### Decided

- Keep go-tree-sitter and fix both costs from ahto's side, without a fork:
  - set tree-sitter's allocator back to the C library's own (`ts_set_allocator(NULL...)`),
    which is what tree-sitter does without go-tree-sitter; memory taken one way is freed
    the other way safely, because both are the same malloc and free;
  - copy each tree with one C call that walks it with a cursor and writes 24-byte records
    in preorder, instead of one cgo call per node and field. Go builds the node slice from
    the records.
- Check at init that go-tree-sitter's `Node` and ahto's record still have the C layout, so
  a future go-tree-sitter fails at start and cannot corrupt memory.
- The writer lock and the zstd churn are not changed here; see Next.

### Built

- `src/parse/treesitter_c.go`: the allocator switch, the layout check, `ahto_ts_flatten`
  and a pool of record buffers (kept up to 65,536 records, 1.5 MB, so a big file's buffer
  goes back to the GC).
- `src/parse/treesitter.go`: `copyTree` reads the records.
- `src/parse/treesitter_c_test.go`: the allocator is the C library's after init; for 16
  grammars the new copy equals the old cursor walk node for node, also on the retry path
  when the count is short and on broken sources.
- `src/perf`: `--profile DIR,trace` turns the execution trace on; `goroutineleak.pprof`
  is written with the other profiles.

### Linux and the demo server

Each line says whether it was measured, extrapolated or read from the code.

- **Linux benefit of the allocator switch: not proven (measured, inconclusive).** cargo in
  Docker with 2 CPUs on a host with load average 41, this change against its base, three
  runs each, 2026-11-29: medians of 172 s with the change and 182 s without. The base alone
  ranged from 172 s to 255 s, so the difference is inside the noise. The one-call tree copy
  removes cgo crossings on any OS (extrapolated from the macOS instruction counts); the
  allocator part may matter less with glibc's `malloc`. To re-measure: an idle 8-core Linux
  machine.
- **The demo server's memory during a long parse (measured, 2026-11-29 22:01 UTC, 15 GB
  RAM, 8 cores).**
  - The gateway's resident set is 6.18 GB, all anonymous memory: Go heap, C (tree-sitter)
    and DuckDB together.
  - Its `git cat-file` child shows 2.93 GB resident, but 2.79 GB of it is file-backed: the
    pack files mapped with mmap. That is page cache the kernel takes back under pressure,
    not memory the process holds. Adding the two resident sets overstates use by that much.
  - Memory did not grow with the history parsed so far.
- **Several DuckDB engines, each with its own cap (read from the code).** Every
  `query.Open` (`src/query/query.go`) opens its own DuckDB with `memory_limit` set to
  `lake.limits.query_memory`, 50% of RAM by default (about 7.5 GB on the demo server). The
  gateway keeps one open (`src/source/source.go`); a parse opens another to list its
  candidates (`candidates` in `src/parse/run.go`, closed once they are read, and loaded as
  rows in Go first); a derive opens another. So two engines in one process may together
  reach the whole machine. One engine per process with a single cap, or caps that add up
  to the setting, would close that.
- **Not measured yet.** DuckDB's own split (`SELECT tag, memory_usage_bytes FROM
  duckdb_memory()`) inside the gateway, and a heap and CPU profile of the gateway. `ahto
  query sql` opens the lake itself, so it would report a new engine, not the gateway's.
  Both wait for the next natural restart of the gateway with `--pprof-listen`, after the
  current parse, since restarting mid-parse loses it.

## Parse speed: writers, zstd and allocations (2026-11-30)

### Asked

The owner (2026-11-30) asked to keep going on parse speed: the writer lock, the zstd and
parquet cost, tree-sitter's C parser and scaling to more cores. They wanted profiles and
greps for CPU, GC, memory and concurrency wins, every external cost named as external,
and an answer on whether ahto uses `sync.Map`.

### Found

All numbers are from a shared Linux bench machine (AMD Threadripper 3960X, 48 threads,
256 GB) with tokio's lake (16,777 blobs). Each parse was pinned with `taskset` to the cores
named, ran under `nice -n 19` next to other work, and was timed with `time`.

- **External, where most of the CPU goes.** The shz12 build at 8 cores took 47.97 s of CPU.
  Of that:
  - `cgocall` took 29.28 s (61%), mostly tree-sitter's C parser (external);
  - zstd in klauspost/compress took about 3.9 s (external);
  - parquet-go's `byteArrayDictionary.insert` took 2.91 s (external);
  - ahto's own code took less: `copyTree` 0.84 s flat, `tsx.walk` 1.95 s cumulative and
    `rustVisit` 1.39 s;
  - `mallocgc` took 1.02 s, and GC about 2%.
  The modules are the latest on the Go proxy on 2026-11-30: parquet-go v0.33.0,
  klauspost/compress v1.20.5, go-tree-sitter v0.25.0 and duckdb-go v2.20001.0.
- **The writer lock (ours).** Every worker wrote syntax_nodes through one writer and one
  mutex. That was 68 s of waiting in a 10.7 s parse (2026-11-29).
- **zstd (external, worked around in ahto).** parquet-go's zstd codec hands every page to
  one encoder shared by all writers, and that encoder splits each page over GOMAXPROCS
  goroutines. With a writer per core, that is a lock and a hand-off for every page, and an
  8 MiB window for every encoder.
- **go-tree-sitter's `readUTF8` (external, removed).** Parsing through go-tree-sitter's
  `ParseString` copied every source once into Go memory and once more into C. It cost
  0.78 s of CPU and 177 MB of Go allocations on tokio, and as much again in C.
- **Serial close (ours).** Closing the tables one after the other left the other cores idle
  for 0.25 to 0.35 s at the end of every run.
- **`sync.Map`: not used.** ahto uses `sync.Pool` for the tree-sitter record buffers, the
  protocol encoders and the tree-sitter trees, and plain mutexes elsewhere. No hot path
  was found where `sync.Map` would win: the shard rotation below takes an uncontended
  `TryLock` rather than a map lookup.
- **A relative `--lake` failed to parse (ours).** `ahto --lake rel-l parse` stopped with
  `fatal: not a git repository: 'rel-l/git/<id>.git'`, because git runs in another folder
  and was given a path relative to ahto's own.
- **Null results.**
  - Building tree-sitter's C with `-O3` instead of `-O2` measured 7.53 to 7.58 s against
    7.55 to 7.64 s, which is noise.
  - Delta encoding for `blob_oid` cost 0.7 s more CPU, 0.12 s more wall and 2 MB more, so
    the dictionary encoding stays.
  - Batching rows per worker before taking the old single lock raised resident memory from
    0.52 GB to 0.91 GB with no wall gain (6.76 s against 6.91 s).
  - One writer per table and worker held the most memory. Going back to one writer per
    table cut peak RSS on a 40 MB repository from 1.44 GB to 1.14 GB and the live heap from
    460 MB to 105 to 156 MB, which is why the shards below are fewer than the workers.

### Decided

- **Shard the writers.** Each table has a few writers (shards). A worker takes the next free
  shard with `TryLock` in rotation and blocks only on its own start shard when all are busy.
  syntax_nodes carries most rows, so it gets one shard per two workers. The other tables
  get one per four. At 16 cores, 8 and 4 shards gave 4.30 s and 895 MB, and 4 and 2 shards
  gave 5.08 s and 683 MB, so the default is the faster one.
- **Own the zstd codec.** It still writes standard zstd frames, so DuckDB reads the files as
  before. Each page takes a single-threaded encoder from a stack and returns it, so the
  stack grows only to the number of pages compressed at once. The window is 1 MiB, since a
  page is compressed on its own and stays under that. It uses the lower-memory encoder, no
  frame checksum (zstd frames do not require one), and one shared low-memory decoder.
- **Cut allocations in the parse path.**
  - One cgo call parses the source (`parseSource`), which removes the `readUTF8` copy.
  - The one-call preorder walk (`ahto_ts_flatten`, already on main) no longer asks each
    node for its child count before stepping into it.
  - syntax_nodes rows go to the writer in chunks of 4,096 from one buffer per worker
    (`WriteGroupSeq`).
  - A generic `slab[T]`, a streaming FNV body hash, `appendCollapse`, `appendDoc`,
    `memberKey` and `lake.TextOf` (no copy for valid UTF-8) build rows without a string or
    slice per node.
- **Close the tables in parallel**, one goroutine per shard.
- **Make the lake directory absolute** when the lake is opened.

### Built

- `src/parse/run.go`: sharded writers (`locked`, `shard`, `take`), the shard counts in
  `newTables`, the parallel close, and chunked syntax_nodes rows (`nodeRows`).
- `src/adapters/parquet/zstd.go`: the codec. `parquet.go` registers it for `zstd`.
- `src/parse/treesitter_c.go`: `ahto_ts_parse` and `parseSource`, with a layout check for
  go-tree-sitter's `Parser` and `Tree`. `treesitter.go`, `treesitter_chain.go`, `golang.go`,
  `scope.go` and `nodes.go` use it and the new text helpers.
- `src/lake/writer.go`: `WriteGroupSeq`. `src/lake/schema.go`: `TextOf`.
- `src/lake/layout.go`: the absolute lake directory, with `TestOpenRelativeDir`.
- Tests: `nodes_test.go`, `text_test.go` (the new text helpers give the same strings as the
  old ones, and `slab`), `treesitter_c_test.go`.

### Proof

- **Same rows.** The new build and the one before it parsed copies of the same lake, and
  every table matched in row count and in the sum of `hash()` over its rows (for
  parse_status, over every column but `duration_us` and `run_id`, which change on every
  run):

  | table | rows |
  |---|---|
  | parse_status | 16,777 |
  | symbols | 325,867 |
  | imports | 202,451 |
  | symbol_refs | 777,169 |
  | calls | 1,103,531 |
  | comments | 2,189,339 |
  | syntax_nodes | 23,171,887 |

- **Speed and memory against main (de0a0f4).**

  | cores | main wall | new wall | main CPU | new CPU | main max RSS | new max RSS |
  |---|---|---|---|---|---|---|
  | 4 | 17.59 s | 14.55 s | 46.22 s | 43.57 s | 478 MB | 391 MB |
  | 8 | 12.72 to 13.11 s | 7.15 to 7.29 s | 49.5 to 50.1 s | 46.65 to 47.17 s | 513 to 572 MB | 591 to 594 MB |
  | 16 | 11.05 s | 4.31 s | 55.31 s | 50.18 s | 490 MB | 910 MB |

  Wall time falls 17% at 4 cores, 44% at 8 and 61% at 16. Before, main stopped scaling past
  8 cores; now it keeps scaling. The cost is memory at 16 cores: more shards hold more
  writer buffers.
- **Allocations.** Per tokio parse, allocated objects fell from 14.48 M to 2.92 M and bytes
  from 5.28 GB to 4.75 GB. The zstd codec alone took allocations from 11.73 GB to 5.58 GB
  earlier in the work. The summed parse time per blob (`duration_us`) went from 39.28 s to
  37.30 s.
- **Relative lake.** `ahto --lake rel-l parse` exits 0 and the symbols query returns
  325,867 rows.
- `go test -race -count=1 -tags=duckdb_arrow` for `src/parse`, `src/lake`,
  `src/adapters/parquet` and `src/crawl`, `go vet` and golangci-lint with and without the
  tag pass.

## Crawl against the 2026-11-25 build (2026-11-30)

### Asked

The owner asked how crawling stands now: still slow, or showing progress, which
optimizations are left, and which bottlenecks sit in external libraries.

### Found

Setup: the bench server, 8 cores (`taskset -c 0-7`, `GOMAXPROCS=8`, `nice -n 19`, the box
shared with other work), a full crawl of golang/go at the same pin
(4f55df07b9744679e23218b5b277f6de9cb4bed7, `--baseline none`), fresh lake per run. Old is
the 2026-11-25 build (7622239, Go parsing only); new is main after #92, with the
tree-sitter languages and the `fn_` tables.

| build | wall | max RSS | parquet |
|---|---|---|---|
| old (2 runs) | 300.24 to 301.15 s | 2.52 to 2.55 GB | 5.54 GB |
| new (3 runs, one profiled) | 369.30 to 370.71 s | 1.41 to 1.53 GB | 6.08 GB |

- **The new build does more work, not the same work slower.** `parse_status` per language:

  | language | old files | new files | new nodes | new parse CPU |
  |---|---|---|---|---|
  | Go | 191,257 | 191,250 | 1,037,563,280 (same as old) | 482.7 s (old 492.5 s) |
  | C | 0 | 17,966 | 77,471,632 | 145.4 s |
  | Python | 0 | 278 | 3,506,204 | 6.3 s |
  | JavaScript | 0 | 135 | 221,995 | 0.5 s |

  The Go part is identical in nodes and slightly cheaper. The C files golang/go carries
  (runtime/cgo, test data, misc) add about 150 s of parse CPU, which is the 70 s of extra
  wall at 8 cores.
- **Memory fell 44%** (2.55 GB to 1.41 GB max RSS), from #92's sharded writers and own zstd
  codec.
- **Bytes per table** (one more run per build with the lake kept): `syntax_nodes` 3.117 GB
  to 3.537 GB, `comments` 585 to 621 MB, `calls` 402 to 436 MB, `symbols` 352 to 387 MB,
  `symbol_refs` 366 to 381 MB, `parse_status` 7.5 to 9.2 MB. Everything crawl writes
  (`tree_entries`, `commits`, `changes`, `blobs`) is unchanged. `syntax_nodes` is 58% of
  the lake.
- **Where the CPU goes** (profiled run, 1208 s of samples over 370 s):
  - Parse workers 82%: `parse.Parse` 43%, writing rows 38.6%, of which `syntax_nodes`
    alone is 27.6%.
  - parquet-go (external): `writeRows` 27%, `writeDataPage` 16.5%, the byte-array
    dictionary insert 9.2% (110.9 s, 92.6 s of it map lookups).
  - klauspost/compress zstd `EncodeAll` (external, called by our codec): 12.4%.
  - Go's `go/parser` (standard library): 15.3%; `go/token.Lookup` 8.8 s.
  - tree-sitter through cgo (external): 10.3%.
  - `regexp` backtracking under `crawl.writeFileVersion`: 39 s (3.2%), 17 s of it in
    go-enry's `GetLanguage` (external).
  - GC: about 9%.
- **Allocations:** 2.015 G objects, 314 GiB, 1055 GC cycles. `parse.Go` 257 GB cumulative;
  our `extractor.nodes` 117 GB (a `reflect` type name and an `Op.String()` per node, and a
  slice sized `len(src)/7` per file), `extractor.tables` 74 GB, `go/parser` 66 GB,
  `scope.decl` 52 GB.
- **A trap.** pprof on the stripped cgo binary prints wrong function names unless it runs
  with `-symbolize=none`.

### Decided

- Crawl is not slower on the same work: Go parsing is the same, memory is down 44%, and the
  extra wall time is the C, Python and JS parsing added since 2026-11-25. The 190.81 s Mac
  and 289.81 s demo-server baselines of 2026-11-25 are Go-only numbers and should not be
  compared with today's crawl without saying so.
- The next gains are ranked in Next below, ours first.

### Built

Nothing in code. The scripts and lakes lived on the bench server only and were deleted
after the run.

## `ahto function call` compiled every module first (2026-12-01)

### Asked

Built-in history functions (co_changes, hot_files, security_fix_commits) took 2 to 4 s
from the CLI, while `ahto query sql` on the same lake answered in 0.2 s. Why, and make
them as fast as the query under them.

### Found

`--profile report` on `function call security_fix_commits` against a nine-repository lake
showed `engine.open` starting at 2,141 ms of a 3,255 ms run. The CPU profile put the gap in
`function.Server.Start`, which compiled every WASM module in the lake's functions folder
with wazero. Nothing kept the compiled code: `ServerOptions.CompileDir` was unset in the
CLI, so the cache lived in memory and died with the process. Every command paid the
compile again, and a built-in runs no module at all.

### Decided

- `function call <built-in>` does not start the functions folder.
  `function.Server.IsBuiltin` says which names are built-ins.
- The CLI sets `CompileDir` to `<lake>/cache/wasm`. The lake layout already says `cache`
  holds files any ahto may rebuild from the lake, so deleting it is safe.

### Built

`cli/function.go` (`openBackends`), `cli/settings.go`, `src/function/service.go`
(`IsBuiltin`) and `TestIsBuiltin`.

### Proof

Same lake, same machine, a busy Mac (load average 100 to 230, so single runs vary):

| Call | Before | After |
|---|---|---|
| security_fix_commits, profiled | 3.25 s (`engine.open` at 2,141 ms) | 0.94 s (`engine.open` at 115 ms) |
| hot_files | 1.5 to 1.6 s | 0.7 to 0.9 s |
| co_changes | 1.2 to 1.3 s | 0.7 to 1.0 s |
| todo_count (a WASM module), after the first run | 1.1 to 1.9 s | 0.17 s |

## The Mac speed job died at exit 143 (2026-12-03)

### Asked

ahto.dev showed the Mac half of the speed page from 2026-12-01, while the server half was
from 2026-12-03. Why did the Mac not publish?

### Found

- The first scheduled Mac run of `scripts/speed-publish.sh` (03:00 local, `MAXLOAD=4`,
  `WAIT=150`) waited on a high load average. About an hour later it ended.
- Its log has one line, `Terminated: 15 sleep 60`. launchd shows `last exit code = 143`,
  and no file was written.
- Cause: the wait loop ran `sleep 60` under `set -e`. A SIGTERM that reached only the
  `sleep` child made `sleep` fail, and `set -e` ended the whole script long before its
  `WAIT` deadline. Where the signal came from is not known.

### Decided

- The loop runs `sleep 60 || true`, so a killed `sleep` only ends that one wait. The loop
  then checks the load and the deadline again.
- A signal to the script itself, which launchd sends when it stops the job, still ends it.

### Built

`scripts/speed-publish.sh` (the wait loop) and RFC 0010, "Found (2026-12-03)".

### Proof

Repro: run the script with `MAXLOAD=0 WAIT=1` and send SIGTERM to its `sleep` child.

| | Exit | After the kill | Log |
|---|---|---|---|
| Before | 143 | 0 s | `Terminated: 15 sleep 60` |
| After | 0 | 60 s (the deadline) | `load 3.59 is above 0; skipped, the last file stays` |

## The first file summary, history and authors read after a start or a crawl (2026-12-09, issue 1368)

**Asked.** The demo's GetFileSummary took 10.5 s (torvalds/linux) to 17.7 s (rust-lang/rust) cold
and up to about 5 s warm; ListHistory and ListAuthors took 10 to 17.7 s cold and 0.3 to 0.9 s
warm (the UI session's runs of 2026-12-09, issue 1368). Why, and how to remove the cold wait.

**Read in the code.**

- `FileSummary` (`src/query/workbench.go:163`) runs the whole StatsQuery as one materialized
  query: every file of the tree joined to `blobs` and `file_versions`, and the per-path changes
  joined to the first-parent chain, grouped by path. It is a full pass over the repository's
  change rows for every call, so its warm cost is its compute cost, not a cache miss.
- The first call on a state also builds what the query layer keeps in memory per repository
  and per state: the commit graph (`graphLocked`, `src/query/graph.go:40`), the first-parent
  chain (`chain`, `src/query/browse.go:1211`) and the author columns over the graph
  (`peopleLocked`, `src/query/graph.go:135`). The warm-up before this change loaded the
  graph and the chain (`WarmChain`) and the mailmap (`WarmAuthors`), not the authors.
- The answer caches of the calls (`cached`, `src/source/service.go`) belong to one state. A
  manifest (a crawl of any repository, a sync that found nothing) starts a new state with a cold
  cache and new `query.Repo` values, so these three answers were computed again for a
  repository whose snapshot had not changed. `GetFile` already kept its answer across
  states (`s.kept`, issue 348, ADR 0041); these three did not. The repository stats warm
  (`readStats`, `src/source/repositories.go`) runs the same three queries once per
  snapshot and month, but keeps only its own numbers, not the answers.

**Measured here (Mac, own scratch lake, `GOMEMLIMIT` 2500 MiB, query 2 GB, search 512 MiB).**
Repositories: php/php-src (151,756 commits) and ethereum/go-ethereum (17,587 commits), one
build of main (base) and one of this change (pr), first call after the port opened, then the
second and third. The demo's 10 to 18 s did not reproduce at this size: the lake here is
smaller than rust's and linux's, and on the public demo (curl, 2026-12-09, read-only, two calls each) the
first call took 1.3 to 1.6 s for files/summary, 0.8 s for history and 0.5 to 3.8 s for
authors (linux), the second 0.2 to 1.0 s, so the table is the effect of the
change on this host, not the demo's figure.

| php-src, first call | main | this change |
|---|---|---|
| after a start: files/summary | 0.20 to 0.73 s | 0.0008 s |
| after a start: history | 0.06 to 0.11 s | 0.0008 s |
| after a start: authors | 0.012 to 0.016 s | 0.010 s |
| after a new manifest (another repository crawled): files/summary | 0.25 s | 0.0007 s |
| after a new manifest: history | 0.18 s | 0.0008 s |
| after a new manifest: authors | 0.17 s | 0.006 s |

The second and third call took 1 to 25 ms on both builds. go-ethereum: files/summary 0.27 to 0.30 s
on main after a start and 0.12 s after a new manifest, 0.002 s with the change.

The history answer is kept with its raw next position and the page token is encoded per call, because a
token carries the scope of the request that asked (the first build of this change kept a token of another
scope; the REST bodies of main and this change are identical for the five calls compared, php and geth).

**Decided and built.** The three answers are kept across states and the first reader never
computes them: `keptRead` (`src/source/service.go`) puts an answer in `s.kept`, keyed by
lake, repository, snapshot, author logins files and the request with the repository and the
commit resolved (so a call by name, by id, by HEAD or by branch, and `top` 0 or 10, is one
answer). Only the argument-free form is kept (`argless`: nothing but the repository; for
GetFileSummary also `top` 0 or 10): a path, a since or until, a limit, a page size or a page
token has as many answers as a client has arguments, and a client that pages would push the
code scans and security analyses out of `s.kept` (`TestKeptOnlyArgumentFree`); those stay in
the state's cache. The kept answer is raw: public mode hides names and emails on the way out
(`authors`, `history` in `src/source/workbench.go` and `service.go`), so one key serves both
modes and toggling `SetPublic` never serves a hidden answer to a plain call
(`TestReadStatsPublicMode`). A new manifest with an unchanged snapshot finds the answers kept;
a new commit changes the snapshot and the head, so it does not (`TestKeptFollowsSnapshot`).

**`readStats` folded in (2026-12-09).** `readStats` (`src/source/repositories.go`) no longer runs
FileSummary, Authors and History itself: it reads the same raw kept answers (`authors`,
`fileSummary`, `history` with `public` off), so one computation per snapshot serves the stats
and the three calls. The repository stats warm (`warm`, `src/source/posture.go`) therefore
fills them for every repository after the heads, which is the warm-up: an earlier build of
this change added `warmAnswers`, three heavy calls per repository inside the heavy slot, and
it is removed, because `readStats` already asks the same three with the same arguments and
the extra pass held the slot that the security warm, the head uses index and the code index
wait on (review of 2026-12-09, point 3). `TestReadStatsUsesKeptAnswers` shows a read of the
stats leaves the three answers kept.

**Review of 2026-12-09, point 1 (public mode).** The first build read the redacted answers
in `readStats`, and `ByName` merged authors whose names are addresses that public mode masks to
one text. Fixture of three authors, two of them named by an address (`nameRepo` in the tests),
`readStats` on the head of 801c5037 with `SetPublic(true)`: 2 people, top `[email hidden]`,
`Cy Lee`; with public off, and on main: 3 people. With the raw kept answers: 3 people in both modes.

**Warm-up against the code index (point 3), measured 2026-12-09 on a Linux test host under the
short-scratch rule.** Eight small repositories (150 commits each, 12 directories of Go
files, generated by the script), a lake of their own under `~/scratch`, `ahto serve` on a
loopback port with query 2 GB, search 512 MiB, answer 128 MiB and `GOMEMLIMIT` 2500 MiB, main
(`origin/main` at merge time) against this head, two runs each, folder deleted after. Start to
the last of 16 `code index built` and `search index built` log lines: main 2.27 and 2.33 s,
head 2.30 and 2.23 s. Port open 1.21 and 1.27 s on main, 1.27 and 1.21 s on head. First
`files/summary` after the port opened: 0.040 and 0.038 s on main, 0.011 and 0.010 s on head.
Repositories this small cannot show the slot contention of linux-sized ones; the finding rests
on the code: after the removal of `warmAnswers` the heavy slot holds the same work as on main.
A lake with large repositories was not measured.

**Size of the kept ListAuthors answer (point 2).** An owner with a 21 character name, a 34
character address, a count and two times encodes to 80 bytes (`proto.Size`, measured), 82 with an
empty profile. Linux has on the order of 40,000 distinct authors (an assumption, not counted
here), so its answer is about 3.2 MB. `answer_memory` defaults to 256 MiB, of which kept gets 5%
(12.8 MiB), and a value over an eighth of that, 1.6 MiB, is refused: at the default a repository
with more than about 20,000 authors is not kept (its stats entry, 2 KB, still is) and is read
once per state as before; a larger `answer_memory` keeps it.

**Not done, and why.** FileSummary's warm time for a path other than the root, or a `top`
other than 10, is still its compute cost, and a request unlike the warm-up's is computed
once per state. Making the compute itself cheaper (the changes join) was not tried: it
needs the rust and linux lakes to measure, which this run did not have. Single-flight of the
same call from `warm` and a client was not added.

## Next

- **`extractor.nodes` allocations (ours).** 117 GB per golang/go crawl: intern the kind
  names instead of `reflect` per node, keep the operator strings static, reuse one node
  buffer per worker.
- **`syntax_nodes` encoding.** 58% of the lake and 27.6% of crawl CPU. Try plain or delta
  encoding for its `name` column instead of parquet-go's dictionary (external), and a lower
  zstd level for this table only (klauspost/compress, external). `--no-syntax-nodes`
  already turns the table off.
- **Which languages a crawl parses.** C in golang/go costs 150 s of CPU through tree-sitter
  (external). A setting for the languages to parse, or parsing them on first query, would
  cut it.
- **go-enry regexps in crawl (external).** 39 s of backtracking: cache the language by
  extension and skip content checks when the extension decides it.
- **tree-sitter's C parser (external).** 61% of parse CPU. `-O3` gives nothing. What is
  left is parsing less (skipping unchanged blobs already happens) or more cores.
- **parquet-go's dictionary insert (external).** 2.91 s at 8 cores in the parse bench and
  110.9 s in a full crawl. A cheaper encoding for high-cardinality columns was not better
  for `blob_oid`. The other string columns are not measured yet.
- **Memory at 16 cores and more.** 910 MB at 16 cores. A cap on shards per table, or
  smaller writer buffers, trades some of the speed back. A 48-core run is not measured.
- **Ours, smaller.** `copyTree`'s Go part, `tsx.walk` and `rustVisit` (about 4 s of CPU
  together at 8 cores), the `tsn` and `Node` sizes, the `bytes.Clone` in `feed` and the
  `string(src)` copy, and overlapping start-up with the first parses.

- **go-enry's tables.** 10 to 23 ms and 16.2 MB of every start. Building them on first
  use needs a fork of go-enry (its tables are generated Go source); dropping the
  classifier changes crawl's language for files whose extension is ambiguous. The owner
  decides which.
- **A cache miss.** The rest of a cold `files --at` is `git ls-tree` (19 ms), resolving
  `--at` (12 ms) and the SQL that joins languages (20 ms).
- **`EachListed` in crawl and derive.** `crawl/treefiles.go` and `query/derive.go` still
  call `ListTree`.
- **Gateway latency.** Measure the same queries through the gateway, where the engine
  stays open.

## On the demo after #1371 (2026-12-09)

Measured from a client over HTTPS, so each time includes the network round trip (about 0.2 s here). The demo was deployed at 9dbfbbfd (main with #1371) and the calls ran right after the deploy script's restart reported ready, on github.com/rust-lang/rust, the repository with the slowest first call in the #1260 report:

| Call | First call | Second call |
|---|---|---|
| files/summary | 0.20 s | 0.21 s |
| history | 0.21 s | 0.23 s |
| authors | 0.58 s | 0.45 s |

Before #1371, the #1260 report measured these calls on the demo at 10.5 s (torvalds/linux) to 17.7 s (rust-lang/rust) on a cold first call, and the #1368 work read 0.5 to 3.8 s first and 0.2 to 1.0 s second across the repositories (both 2026-12-09, main without #1371).

Not shown: whether the warm-up had already finished before the first call. The deploy script waits for readyz, and readyz answered at once, so these first calls may have been served from the warmed answers. That is the case the change was made for (a visitor after a start), but it is not a measurement of a call racing the warm-up.
