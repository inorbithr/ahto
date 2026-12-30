---
kind: rfc
number: 5
title: The code browser API
status: draft
date: 2026-11-23
public: false
summary: "How ahto serves the lake to a browser and to agents fast: content-addressed and cached forever, one long-lived engine in serve, a SourceService on the existing gateway, Arrow IPC for bulk answers and raw bytes from the mirror."
---

# The code browser API

## Asked (owner, 2026-11-23)

"We need somehow to display code similar to what github is doing but on a new and much more
intelligent way. The UI itself that we started to build would essentially show the
information but before we go anywhere with that, we need to somehow get this information
into the APIs so plan it, lets see how we can get things from duckdb on a extremely fast way
to browser ui or anywhere else - plan and show me".

So: a plan, no code yet. The API comes before the UI (`ui/app`, built by the ahto-ui
session) and must serve the browser and other callers (MCP agents, scripts) alike.

## What exists (read 2026-11-23)

- The gateway (`src/protocol`, `ahto serve`) serves every rpc of a gRPC service as REST,
  MCP, JSON-RPC, GraphQL, WebSocket, MQTT and gRPC. An in-process service is a
  `protocol.Local` (`src/protocol/registry.go`), like `base`. New HTTP routes are added with
  `protocol.NewSurface` (`src/protocol/surface.go`). Server streams are SSE or WebSocket.
- RFC 0004 already plans a `SourceService` proto as a `protocol.Local` backend in Phase 5
  (list repositories, files at a ref, history of a path, symbols, read-only SQL with a row
  limit). This RFC pulls it forward and widens it for a code browser.
- `src/adapters/arrow`: `Querier`, `WriteIPC`, `ReadIPC`, `ContentType`. DuckDB implements
  `QueryArrow` with `-tags=duckdb_arrow` only.
- `src/query.Engine` opens views over the lake manifest. The `files_at` macro is in
  `src/query/query.go`, but the SQL of `ahto files` and `ahto history` is in `cli/files.go`.
  A service must not copy it: it moves into `src/query` and both callers use it.
- `src/git/catfile.go`: `Stream`, one long-lived `git cat-file --batch-command` process. B5
  measured about 92k objects/s through it.
- Blob bytes stay in the mirror; `blobs` has size and line count only. Slice B of Phase 2
  (2026-11-23) added `blob_contents`: the text of UTF-8 files up to 1 MiB, by default only
  for the files in the tree of the baseline commit. It can serve search; file bytes for the viewer still come from
  the mirror, which has every version.
- The UI calls the gateway through `/api` (Vite proxy :8081 to :8080), today only
  `/v1/base/info`.

## Measured (2026-11-23, golang/go lake of study 0005, 69,002 commits, Apple M4 Pro)

Times inside DuckDB come from `EXPLAIN ANALYZE` (warm OS cache). Times with "CLI" include
starting the process and opening the engine.

| Question a browser asks | Time | How |
|---|---|---|
| One directory listing | 2 of 175 row groups read | `tree_entries` is sorted by `tree_oid`, with min and max per row group, so a lookup skips the rest |
| Every entry of `src/runtime/` with its last change, commit count and author count | 23 ms | `changes` joined with `commits` |
| History of `src/runtime/proc.go` | 45 ms | same |
| Files most often changed together with `proc.go` | 26 ms | same |
| Commit by id | 82 ms CLI warm; 1.01 s CLI with a cold OS cache | about 70 ms of it is the process and engine start |
| `select 1` through the CLI | 188 ms first, about 80 ms after | process start and engine open only |
| Bytes of `proc.go` (245,115 bytes) | 38 ms | a new `git cat-file` process; a held `Stream` avoids the start |
| `git blame` of `proc.go` (22,272 porcelain lines) | 1.98 s | too slow for a click |
| Every file of the tree (`files_at`) | 16.3 s (B6) | recursive SQL; `tree_files` fixes it |

Conclusion: DuckDB answers the browser's questions in 2 to 45 ms once the engine is open.
The cost is in starting a process per question, in recursive tree walks and in blame. A
server with one open engine, `tree_files`, and cached blame removes all three.

## Decided

### 1. Everything below a commit is addressed by content and cached forever

A commit, tree or blob id never changes what it names. A directory at a commit, a file at a
commit, the history of a path up to a commit, the blame of a file at a commit and the diff
of two commits never change either. Only one thing is mutable: which commit a branch or tag
points to.

So the API has two kinds of call:

- **Resolve** (mutable, small): repository plus ref or commit plus path gives the commit id,
  the tree or blob id and the snapshot id. Not cached past the snapshot.
- **Everything else** takes a commit or object id. Its HTTP answer carries
  `Cache-Control: public, max-age=31536000, immutable` and an `ETag` of its key. The browser
  never asks twice, and the server keeps a small in-memory cache of the same keys.
  Since 2026-12-30 a repository whose history was cut (a crawl with a depth) answers with `no-cache` instead,
  and its Version is part of the ETag (ADR 0096).

A URL like `/<repo>/blob/main/src/x.go` in the UI resolves `main` once, then fetches by id.
Prefetching on hover costs nothing extra because the answers are immutable.

### 2. `ahto serve` holds one engine and swaps it on a new snapshot

One `query.Engine` opens when `serve` starts. When a crawl publishes a new manifest, `serve`
opens a second engine on it and swaps it in; queries in flight finish on the old one, which
then closes. `storage gc` must not delete a file an open engine still reads: the server
holds a reader lease on its manifest version and gc keeps the files of leased versions.
The engine for the API opens with external access off, directories limited to the lake and
the configuration locked (RFC 0004, Safety).

### 3. Each question goes to the store that answers it fastest

| Question | Store |
|---|---|
| File bytes | the mirror, through one held `git cat-file` `Stream` per repository |
| Directory listing with language, flags and per-entry history | DuckDB: `tree_entries`, `file_versions`, `changes`, `commits` |
| Every path of a tree (find file, `files`) | DuckDB `tree_files` (next item on the roadmap) |
| History, churn, owners, co-change, activity over time | DuckDB |
| Blame | `git blame` on the mirror on first request, then cached by (commit, path) in the lake; a `line_origins` table computed at crawl time if that is still too slow |
| Diff of two commits | `git diff` on the mirror, cached by the pair |
| Symbols, outline, references | DuckDB tables of Phase 3 |

### 4. One API, three wire formats

1. **Typed rpcs**: `ahto.source.v1.SourceService` as a `protocol.Local` backend. The
   browser calls it as JSON over REST; agents get the same rpcs as MCP tools, and so do
   JSON-RPC, GraphQL and gRPC callers. For shaped answers up to a few thousand rows.
2. **Arrow IPC streams** (`application/vnd.apache.arrow.stream`): a surface at
   `/arrow/v1/...` that runs the same named queries as the rpcs and writes them with
   `arrow.WriteIPC`. For bulk columns: all paths of a tree, every commit of a timeline,
   heat maps. The browser reads them with the apache-arrow JS library into typed arrays,
   with no JSON parse. Needs `serve` built with `-tags=duckdb_arrow`; release builds use cgo
   already (ADR 0003), so the tag becomes the default for the `ahto` binary.
3. **Raw bytes**: a surface at `/raw/v1/<repo>/blob/<oid>` with the file's content type,
   range requests and the immutable cache headers.

Plus **live updates**: a `WatchSnapshots` server stream (SSE or WebSocket through the
gateway) says when a crawl published, so an open page re-resolves its refs.

### 5. The rpcs

| Rpc | Takes | Gives |
|---|---|---|
| `ListRepositories` | | repositories, default branch, last snapshot |
| `Resolve` | repo, rev, path | commit, tree or blob id, kind, snapshot |
| `GetTree` | repo, commit, path | each entry: name, kind, mode, id, size, lines, language, vendored, generated, test, docs, last change (commit, time, author, subject), commits, authors |
| `GetFile` | repo, commit, path | the entry fields plus binary or text, top owners, files changed with it; bytes through `/raw` |
| `ListHistory` | repo, commit, path, page token, limit | commits, first-parent, keyset pages by (time, id) |
| `GetCommit` | repo, commit | author, committer, message, parents, changed files with status |
| `GetDiff` | repo, from, to, path | changed files and hunks |
| `GetBlame` | repo, commit, path | line ranges with their commit |
| `FindFiles` | repo, commit, text | matching paths (the full list as Arrow) |
| `GetActivity` | repo, path, bucket | commits and authors per bucket |
| `Query` | read-only SQL, row limit | rows (agents and power users) |
| `WatchSnapshots` | | stream of published snapshots |

### 6. What "more intelligent than GitHub" means here, and where it comes from

All of these are in the lake already or planned: per-entry churn and authors in every
listing (23 ms measured), files that change together (26 ms), owners per file and
directory, the age of every line (blame, cached), language and generated, vendored, test
and docs flags per file, activity over time, and in Phase 3 symbols, outline and
references, in Phase 5 the lineage of a symbol across renames. The API returns them next to
the code, so the UI shows them without extra calls.

### Not adopted

- **DuckDB-WASM in the browser reading the lake's Parquet over HTTP.** Possible because
  the files are plain Parquet with min and max per row group, but `tree_entries` alone is
  572 MB for golang/go, every lookup is several range requests, and the server cache is
  lost. Kept as an option for an offline or shared read-only view.
- **JSON for bulk answers.** Fine for a page of 50 rows, not for 69,000 commits or 15,000
  paths.
- **A process per question** (the CLI path): 70 to 190 ms before the first byte.

## Plan (chunks, tests grouped per chunk)

1. **Serve core.** Move the files and history SQL from `cli/files.go` into `src/query`
   (one implementation for CLI and API). Proto `proto/ahto/source/v1/source.proto`; backend
   `src/source` as a `protocol.Local`; the held engine with swap and gc lease; `Resolve`,
   `ListRepositories`, `GetTree`, `GetFile`, `ListHistory`, `GetCommit`, `WatchSnapshots`;
   the `/raw` surface on `git.Stream`; cache headers. Tests: `GetTree` and `ListHistory`
   equal `git ls-tree` and `git log --first-parent` for 100 commits and 20 paths (the Phase 2
   checks, reused); benchmark B8 on golang/go: p50 and p95 per rpc through REST.
2. **Bulk and find.** `tree_files` (already next), `FindFiles`, the `/arrow` surface,
   `GetActivity`, the Arrow tag in the default build. Tests: Arrow and JSON answers hold
   the same rows; B8 extended.
3. **Blame, diff, co-change, owners.** On-demand with a cache table; `line_origins` only if
   B8 says so.
4. **After Phase 3:** symbols, outline, references in `GetFile`.

The UI pages (tree, file, history, commit, blame, find) are the ahto-ui session's, built on
these rpcs once chunk 1 lands.

3D maps and engineering diagrams build on the same server, the `/arrow` surface and the
cache rules: [RFC 0006](0006-views-from-the-lake-3d-and-diagrams.md) adds named views
(nodes and edges by SQL) and comes after chunks 1 and 2.

Target for B8: on golang/go, p50 under 30 ms and p95 under 100 ms per rpc at the server,
measured cold and warm; a repeated click costs no request.

## Risks and open questions

- Holding a reader lease across gc is new; until it exists, `serve` reopens its engine
  after any gc.
- `src/protocol`, `src/base` and `proto/` are also edited by the ahto-ui session; chunk 1
  adds new files there (`proto/ahto/source`, the `Local` and surface registration) and
  agrees the edit with that session first.
- Blame cost on large files is measured (1.98 s for `proc.go`); a crawl-time `line_origins`
  table would cost crawl time and space that are not measured yet.
- `GetCommit` with lines added and removed per file needs a diff per commit; the lake
  stores no line counts per change today.

## Built (chunk 1, 2026-11-23)

Chunk 1 ("Serve core") is built: `ahto serve` serves the lake as
`ahto.source.v1.SourceService` and serves blob bytes at `/raw/v1/`. There is no
authentication, and the gateway stays on 127.0.0.1 (README, Security).

### Files

| File | What it is |
|---|---|
| `proto/ahto/source/v1/source.proto`, `src/pb/ahto/source/v1/` | The service: `ListRepositories`, `Resolve`, `GetTree`, `GetFile`, `ListHistory`, `GetCommit`, `WatchSnapshots` (a server stream); generated with `mise run proto` |
| `src/query/browse.go` | The tree, file, history and commit SQL, moved out of `cli/files.go`. The CLI (`ahto files`, `ahto inspect`) and the service share one implementation |
| `src/source/source.go` | `Server`: the held engine, the swap, the manifest poll, `protocol.Local` and the surfaces |
| `src/source/service.go` | The rpcs, a per-state answer cache, and `RawURL` |
| `src/source/cache.go` | The LRU, plus the REST surface that adds the immutable headers and an ETag |
| `src/source/raw.go` | The `/raw` surface on one held `git cat-file` `Stream` per repository |
| `src/source/source_test.go` | The tests below |
| `cli/settings.go` | Registers the service and its surfaces in `serve` and `mcp-tools` |
| `src/protocol/http.go` | Two exported one-line wrappers: `Gateway.RESTHandler` and `Problem.Write` (see Changes) |
| `src/git/gittest/gittest.go` | `LsTree` and `Log`: the Git side of the comparison tests, moved from `cli/files_test.go` |
| `docs/gateway.md` | "The source service" section |

### Changes from the plan, and why

- **No gc reader lease.** The server checks the lake's manifest every second
  (`source.PollInterval`). On any change of sequence or lake id, `storage gc` included, it
  opens a new engine, swaps it in, and closes the old one once its calls finish. A file
  that gc drops stays on disk until recovery deletes it, and recovery deletes only
  orphans older than one hour (`lake.orphanAge`). So a call that is still running keeps
  its files. This is the fallback the Risks section names. A lease is still open work.
- **Every swap starts a new answer cache and closes the held `cat-file` streams**, so
  nothing from an older lake is served.
- **The immutable rpcs take a full commit id only** (`GetTree`, `GetFile`, `ListHistory`,
  `GetCommit`): `InvalidArgument` otherwise. A branch, a tag or a short id goes through
  `Resolve` first. Otherwise a cached URL could name a different commit later.
- **The `ListHistory` page token is the last commit id of the page.** The next page
  starts after that commit's place on the first-parent chain, not at a (time, id) key.
  The chain gives that order already, and commit times along a chain are not always in
  order, so a time key could skip or repeat commits.
- **The REST ETag** is the first 16 bytes of `sha256(ahto version, lake id, request URI)`.
  The cache headers go out only with a 200, so an error is never cached. `/raw` uses the
  blob id as its ETag. `If-None-Match` gives a 304 on both before any work.
- **`/raw` never serves active content as itself.** Only image, audio, video, PDF, Wasm,
  zip and gzip types are sent as they are. Any other blob is `text/plain` when it is
  UTF-8, else `application/octet-stream`. Every answer also carries `nosniff` and
  `Content-Security-Policy: default-src 'none'; sandbox`. So an HTML or SVG file in a
  crawled repository cannot run script on the gateway's origin.
- **No lake, no failure.** `serve` starts without a lake. The calls answer `Unavailable`
  until the poll finds one.
- **The answer cache** keeps 1,024 answers per engine state, least recently used out.
- **Two small edits in `src/protocol`**, because a wrapping surface needs the built-in REST
  handler and the gateway's error format:
  - `func (g *Gateway) RESTHandler() http.Handler`
  - `func (p Problem) Write(w http.ResponseWriter)`

  The edits add exports only and change no behaviour. `src/base` and the existing protos
  are unchanged.
- **`ListRepositories` names the default branch as the full ref** (`refs/heads/main`), as
  the lake stores it.

### Duplicates folded

- The tree, file and history SQL in `cli/files.go` moved to `src/query/browse.go`. The CLI
  now calls it.
- The repository lookup by id or name became `Catalog.Select`, used by the CLI and the
  service.
- The test helpers `lsTree` and `gitLog` in `cli/files_test.go` became `gittest.LsTree` and
  `gittest.Log`, used by the CLI tests and the service tests.
- A local `writeProblem` in `src/source/raw.go` was replaced by `protocol.Problem.Write`.

### Tests (`src/source/source_test.go`)

The fixture is 100 commits over 20 paths. The paths include one with a space and a
non-ASCII name, a binary, HTML, SVG, nested directories, a side branch of 9 commits merged
with `--no-ff`, a deleted file and a tag.

- `TestTreeHistoryMatchGit`:
  - every directory at 4 first-parent commits equals `git ls-tree`, and each entry's
    last change and commit list equals `git log --first-parent --no-renames`
  - `ListHistory` in pages of 7 equals the same `git log` for every path and its parent
    directories
  - also covered: `Resolve` of the empty rev, `HEAD`, a branch, a tag and a full id; the
    errors for short ids, missing paths and a limit over 1,000; `GetCommit` of a merge
- `TestRawAndCacheHeaders`:
  - every blob at head: the `/raw` bytes equal `git cat-file`
  - `Range: bytes=2-6` gives 206 with `Content-Range`; `If-None-Match` gives 304; `POST`
    gives 405
  - HTML, SVG and JS come back as `text/plain`
  - a missing blob, a tree id, a missing repository and a short id each give a 4xx without
    the cache headers
  - the REST tree, file, history and commit answers carry the immutable header and an
    ETag; resolve and errors do not
- `TestEngineSwap`:
  - 8 goroutines call tree, history, resolve, file and `/raw` while 5 new commits are
    crawled in
  - `Resolve` sees the new head and snapshot, and `WatchSnapshots` sends the new manifest
  - no call fails: 2,864 calls under `-race`
  - the engine refuses `read_text('/etc/hosts')` and `SET enable_external_access = true`
    (RFC 0004 lockdown)
- `TestNoLake`: `Unavailable` without a lake, then served after a crawl.
- `mise run ci` (fmt, tidy, mod verify, proto check and lint, vet, golangci-lint, vuln,
  all tests) passed on 2026-11-23 on a clean copy of the tree with these files.

### B8 (2026-11-23 17:53 UTC, Apple M4 Pro)

Setup:

- the golang/go lake of B6 (69,002 commits), served by `ahto serve` from the `mise run ci`
  build
- one client over loopback REST, sequential calls, times in ms, client side
- cold is the first request for a key: 20 different first-parent commits that changed
  `src/runtime/proc.go`, one per call
- warm is 200 repeats of one key on the same process
- the table shows one run on a fresh process; two more runs gave the same numbers within
  10%, apart from sub-millisecond values

| Call | Cold p50 | Cold p95 | Cold max | Warm p50 | Warm p95 |
|---|---|---|---|---|---|
| `GetTree src/runtime` | 94.9 | 97.7 | 103.2 | 5.5 | 7.0 |
| `GetFile src/runtime/proc.go` | 76.0 | 78.6 | 79.1 | 0.1 | 0.2 |
| `ListHistory proc.go`, 50 | 42.8 | 43.8 | 44.0 | 0.2 | 0.3 |
| `GetCommit` | 8.4 | 9.7 | 10.3 | 0.3 | 0.4 |
| `Resolve` (rev and path; not cached) | 18.2 | 19.2 | 19.8 | 17.7 | 19.9 |
| `/raw` of `proc.go` (245 KB) | 0.7 | 1.1 | 21.4 | 0.2 | 0.3 |

At one commit (head), with paths not asked for before (how a person browses):

| Call | p50 | p95 | max |
|---|---|---|---|
| `GetTree src/<dir>`, 20 directories | 53.0 | 77.6 | 86.1 |
| `GetFile src/runtime/<file>`, 20 files | 69.8 | 81.3 | 87.0 |
| `ListHistory src/runtime/<file>`, 20 files | 21.6 | 43.9 | 44.0 |

Against the target (p50 under 30 ms, p95 under 100 ms):

- **Met:** every warm call; `GetCommit`, `Resolve` and `/raw` cold; the cold p95 of every
  call but `GetTree src/runtime`.
- **Missed:**
  - cold p50 of `GetTree` (53 to 95 ms), `GetFile` (70 to 76 ms) and `ListHistory` of
    `proc.go` (43 ms)
  - cold p95 of `GetTree src/runtime` (97.7 ms here; 104 and 107 ms in the other two
    runs)

The time is in the DuckDB queries, not in serving. A warm answer comes back in 0.1 to
0.3 ms, and the first `/raw` of a process takes 21 ms because it starts `git cat-file`.

- `GetTree` runs the listing, then per-entry stats (last change, commits, authors) over
  `changes` joined with the first-parent chain, for every entry of `src/runtime`. The warm
  5.5 ms is the JSON of that large answer.
- `GetFile` adds owners and co-change over `changes`.

Ways to close the gap belong to chunk 2:

- precompute per-directory stats per crawled head, the way `tree_files` precomputes paths
- warm the head's root and top directories after each swap
- profile the stats SQL with `EXPLAIN ANALYZE` on golang/go

A browser click on something already seen costs no request (immutable headers).

## Built (chunk 2, 2026-11-23)

Chunk 2 ("Bulk and find") is built: two read models fix the B8 cold misses, and the
service gains `FindFiles`, `GetActivity` and the `/arrow/v1/` surface. Arrow is in the
default build.

### Files

| File | What it is |
|---|---|
| `src/lake/schema.go` | Two read-model tables: `tree_files` (every path of a root tree, as `git ls-tree -r`) and `path_changes` (`changes` with the commit's author and subject and the blob's facts, sorted by path) |
| `src/crawl/treefiles.go`, `changes.go`, `crawl.go`, `ingest.go` | The crawl writes `tree_files` for the baseline root it lists; `listBaseline` is the one listing both use |
| `src/query/derive.go`, `derive_test.go` | `Derive`: adds each repository's head tree to `tree_files` when it is missing, and appends to `path_changes` the commits it lacks (or writes it anew when it does not match `changes`) |
| `cli/storage.go`, `cli/crawl.go` | `ahto storage derive`; a crawl runs `Derive` after it publishes |
| `src/query/browse.go` | Tree, file and history stats read `path_changes` when it covers the chain; `touching` is the one query of "commits of a chain that change a path" |
| `src/query/storage.go` | Read models are written in row groups of 16,384 rows |
| `src/query/query.go` | The macros' columns documented; the Parquet metadata cache set once, globally |
| `src/query/find.go` | `FindQuery`/`FindFiles`, `ActivityQuery`/`Activity`, `Named`, `Engine.QueryArrow`, the `arrow` export format |
| `proto/ahto/source/v1/source.proto`, `src/pb/` | `FindFiles` (`GET /v1/source/files/find`) and `GetActivity` (`GET /v1/source/activity`) |
| `src/source/service.go`, `cache.go`, `source.go` | The two rpcs (cached as immutable answers), `limitArg`, the Arrow surface registered, `ErrArrowNotBuilt` mapped to `Unimplemented` |
| `src/source/arrow.go` | `/arrow/v1/<repo>/files` and `/arrow/v1/<repo>/activity`, built with `protocol.NewSurface` |
| `src/source/find_test.go`, `source_test.go`, `cli/query_test.go` | The tests below |
| `cli/query.go` | `ahto query export --format arrow` |
| `mise.toml`, `scripts/build.sh`, `docs/adapters.md` | `-tags=duckdb_arrow` is the default; `vet:plain`, `lint:plain` and `test:plain` check the build without it |
| `README.md`, `docs/gateway.md` | The macros' columns, the read models, `storage derive`, the two rpcs and the Arrow surface |

### Changes from the plan, and why

- **Two read models, not one.** `tree_files` alone did not close the cold misses; the time
  was in the per-entry stats over `changes` joined with `commits` and `blobs`.
  `path_changes` holds those columns already joined and sorted by path, so a directory's
  stats read a narrow range of the file.
- **`tree_files` holds the baseline root of each crawl plus each repository's head**
  (`Derive`), not every crawled commit. Other commits walk `tree_entries` (see the gap
  below).
- **Row groups of 16,384 rows for the read models only.** A `path_changes` lookup took
  8 ms at 16,384 rows per group against 17 ms at the default. The same size for
  `tree_entries` made a tree lookup slower (11 ms against 4 ms), so the base tables keep
  the default.
- **No compaction of the base tables.** Rewriting `commits` with DuckDB `COPY` made a
  lookup by id go from 2.5 ms to 36 ms and `GetCommit` from 9.9 ms to 59 ms.
- **The Parquet metadata cache is set once with `SET GLOBAL` at open.** As a
  per-connection init it failed after `LockDown` (`lock_configuration`); `TestEngineSwap`
  caught it as 500s. It gives 5 to 8 ms per cold call (tree 44.5 against 48.9 ms, file
  46.4 against 54.1 ms, resolve 33 against 40.9 ms, on a lake without the read models).
- **`GetActivity` takes a full commit id** and counts the first-parent chain from it, so
  its answer is immutable and cached like the others. Buckets are hour, day, week (from
  Monday), month (the default) or year, in UTC; authors are distinct people: the author
  email, else the name, after the repository's `.mailmap` (2026-12-02, study 0047). The
  hour bucket and the since/until window were added on 2026-11-24 (section below).
- **`FindFiles` matches a substring of the path, ignoring case**, and returns the total
  with the page (limit 50 by default, 1,000 at most). It reads `tree_files` directly when
  `tree_files` has the root: the `files_at` macro plans its walk of `tree_entries` even
  then, and that scan took 2.1 s of 2.1 s at head on golang/go.
- **The Arrow surface and the rpcs run the same SQL** (`query.Named`). The rpc reads a
  page; the surface streams every row with the immutable headers and an ETag, as `/raw`.
  Without the build tag the surface answers 501.
- **Arrow is the default build** (`GOFLAGS` in `mise.toml`, `scripts/build.sh`, CI). A plain
  `go build ./...` still builds; the `:plain` tasks check that.

### Duplicates folded

- `listBaseline`: the crawl's baseline listing, used by `changes` and `tree_files`. Since
  the chunk 3 follow-ups only `changes` uses it; `tree_files` has one writer, `Derive`.
- `touching`: the history query and the activity query share it.
- `limitArg`: the limit check of `ListHistory` and `FindFiles`.
- `query.Named`: one query per question for the rpc and the Arrow surface.
- `query.ExportFormats` extends `duckdb.ExportFormats` with `arrow`, not a second list.
- The `vet:arrow`, `lint:arrow` and `test:arrow` tasks became the default tag plus
  `:plain`.

### Edits to shared areas

- `proto/ahto/source/v1/source.proto`: the two rpcs and their messages (added only).
- `src/source/source.go`: one line in `StatusOf`, one in `Surfaces`.
- `src/protocol` and `src/base`: unchanged.

### Tests

- `TestFindActivityMatchGit` (`src/source/find_test.go`): a repository of 40 first-parent
  commits over two years and three authors, plus a side branch of 5 commits merged with
  `--no-ff`. At 3 commits, with and without the read models:
  - `FindFiles` for 6 texts equals `git ls-tree -r` filtered ignoring case, with the
    total, and a page of 2
  - `GetActivity` for 5 paths and 5 buckets equals `git log --first-parent` bucketed
  - each Arrow answer holds the rows of the JSON answer, with the immutable headers, an
    ETag and a 304; without the tag, a 501
  - bad buckets, paths, limits, revisions, repositories and routes give a 4xx without the
    cache headers
- `TestDerive` (`src/query/derive_test.go`): the crawl writes `tree_files` for the root
  it brings, `Derive` flattens a head tree the crawl did not bring and keeps
  `path_changes` equal to `changes` by appending, and `files_at` answers as
  `git ls-tree -r` both from `tree_files` and from the walk.
- `cli/query_test.go`: an Arrow export reads back as the rows it was made from.
- `mise run ci` passed on 2026-11-23 on a clean copy of the committed tree.

### Measured (2026-11-23, golang/go, Apple M4 Pro)

`ahto storage derive` on the B6 lake: 16.3 s wall, 5.5 GB peak memory; `tree_files`
16,518 rows and `path_changes` 400,876 rows; the lake grew by 16.5 MB. A second run
takes 0.08 s.

B8 again, set up as in chunk 1 (times in ms):

| Call | Cold p50 before | Cold p50 now | Cold p95 before | Cold p95 now |
|---|---|---|---|---|
| `GetTree src/runtime` | 94.9 | 31.4 | 97.7 | 34.6 |
| `GetFile src/runtime/proc.go` | 76.0 | 32.5 | 78.6 | 34.8 |
| `ListHistory proc.go`, 50 | 42.8 | 6.0 | 43.8 | 9.5 |
| `GetCommit` | 8.4 | 8.7 | 9.7 | 14.8 |
| `Resolve` | 18.2 | 14.9 | 19.2 | 19.3 |
| `/raw` of `proc.go` | 0.7 | 0.8 | 1.1 | 1.4 |

Fresh paths at head (p50): `GetTree` 17.6 (was 53.0), `GetFile` 28.9 (was 69.8),
`ListHistory` 4.9 (was 21.6). Warm calls are unchanged (0.1 to 5.5).

Against the target, every p95 is met and every p50 but `GetTree src/runtime` (31.4) and
`GetFile proc.go` (32.5), the two largest of the repository, which are 1.4 to 2.5 ms over.

The new calls, one request each over loopback at head `6b3455ec`:

| Call | Time | Size |
|---|---|---|
| `FindFiles text=proc`, cold | 11 ms | 5.8 KB |
| `FindFiles text=runtime limit=1000` | 11 ms | 123 KB |
| `/arrow` files, every file (16,518) | 10 ms | 1.73 MB |
| `/arrow` files `text=_test.go` | 8 ms | 212 KB |
| `GetActivity src/runtime`, month | 12.9 ms | 10 KB |
| `GetActivity` of the repository, week | 23.0 ms | 62 KB |
| `/arrow` activity `proc.go`, day | 10.8 ms | 15 KB |
| `FindFiles text=proc` at `879b659a` (root not in `tree_files`) | 15.1 s | |

### Not built yet

- `FindFiles` at a commit whose root is not in `tree_files` walks `tree_entries`: 15 s on
  golang/go. Writing `tree_files` per crawled ref tip, or on first use, would fix it.
  (Built for every crawled ref tip on 2026-11-23, see the chunk 3 follow-ups below; a
  commit that is no crawled tip still walks.)
- Chunk 3: `GetDiff`, `GetBlame`, owners and co-change beyond `GetFile`'s top lists.
- Chunk 4: symbols.
- `Query`.
- The gc reader lease.
- Lines added and removed per file in `GetCommit`.

### Risks

- One `cat-file` stream per repository serializes `/raw` for that repository. That is fine
  for one person; parallel readers would need a small pool.
- `src/pb/descriptor.binpb` is one file for every proto. Another session's uncommitted
  protos change it; the committed version holds only committed protos.
- The B8 cold p50 of the two largest answers (`GetTree src/runtime`, `GetFile proc.go`)
  is still 1.4 to 2.5 ms over 30 ms (chunk 2).
- `path_changes` is rewritten whole when it does not match `changes` (after a gc or a
  crawl that rewrote history): 16 s and 5.5 GB on golang/go. Still true after the chunk 3
  follow-ups, which made the usual append cheaper but left the full rewrite as it was.

### Decided for chunk 3 (2026-11-23)

The chunk 2 agent asked three questions. The owner asked for a fast prototype with no
questions sent to them, so the session decided them:

- **`tree_files` at other commits.** A crawl writes `tree_files` for every ref tip it
  crawls, not only the baseline. The gateway does not write to the lake on first use,
  because the read path would then need the writer lock. A commit that is not a tip still
  walks `tree_entries`. It is revisited if that case turns out to matter.
- **Cold p50 of 31 to 33 ms** on the two largest answers is accepted. No cache warming
  after an engine swap.
- **Derive memory.** `Derive` becomes incremental: it appends the `path_changes` rows of
  new `changes` and rewrites the table in full only after a gc or a rewrite of history.
  This fixes the time and the 5.5 GB peak together, which splitting the same full rewrite
  into batches would not.

## Built (the chunk 3 follow-ups, 2026-11-23)

The two decisions above that change code are built, with the parse switches of RFC 0004
decided the same day (see RFC 0004, "Built (parse switches, reparse and rebuild,
2026-11-23)").

### `tree_files` at every crawled ref tip

- Tags (2026-11-26, study 0019): a tag the crawl did not select had no `tree_files` rows,
  so golang/go (531 tags, 529 with their commit in the lake) could not be pinned to
  `go1.27.4`. `lake.derive.tag_trees: true` (default false) adds those tags to the roots
  above when the lake has the commit (annotated: its peeled id); nothing is fetched. Cost:
  one `git ls-tree` per distinct root tree and about 14,000 rows per golang/go tag, so it
  is off by default. Test: `TestTreeFilesOfUnselectedTags`.
- `query.Derive` (`src/query/derive.go`) is the one writer of `tree_files`. It reads, from
  the last snapshot of each repository, the root tree of every ref the crawl selected
  (`--branch`, `--tag`, `--ref`, `--all-branches`; an annotated tag peeled) plus the head
  tree, keeps the roots `tree_files` does not have yet, once per root tree, and lists each
  one with `git ls-tree -r -z --full-tree` in a mirror that has it
  (`git.Runner.ListTree`, `src/git/lstree.go`). A crawl runs `Derive` after it publishes,
  so the crawl no longer writes `tree_files` itself.
- `git ls-tree` replaces the `files_at` walk that chunk 2's `Derive` exported: 0.021 s
  against 16.3 s on golang/go (study 0005). The gateway still never writes to the lake.
- Proof, `TestTreeFilesAtTips` (`src/query/derive_test.go`): a repository with a default
  branch, a branch on the same root tree, a branch `side` two commits ahead and an
  annotated tag on `side~1`, crawled with `--all-branches --tag v1`. `Derive` writes the
  rows of three root trees (the shared root once) and a second `Derive` writes none. At
  `side` and at `v1`, neither the default branch, `FindQuery` reads `FROM tree_files WHERE`
  and no `files_at`, and `FindFiles` equals `git ls-tree -r` with its total.
- Still open: a commit that is no crawled tip walks `tree_entries` (15 s on golang/go).

### `Derive` appends with less reading

Chunk 2's `Derive` already appended the `path_changes` rows of new commits and wrote the
table anew on a mismatch. The append still grouped all of `blobs` and `file_versions`; now
it groups only the blobs of the new changes. The row check stays: when the appended rows do
not add up to `changes`, `Derive` writes the table anew. `TestDerive` gains that step: a
rewrite drops one row of a commit `path_changes` still has, the append adds nothing, the
rows do not match, and `Derive` writes the table anew.

Measured on scratchpad copies of the B6 golang/go lake with 5 new commits on top (22 new
`path_changes` rows, no new root tree), `ahto storage derive`, three runs each, Apple M4
Pro, `/usr/bin/time -l`:

| Binary | Wall | User CPU | Peak memory |
|---|---|---|---|
| before | 0.33, 0.32, 0.32 s | 0.69, 0.70, 0.68 s | 452, 459, 454 MB |
| after | 1.37, 0.25, 0.24 s | 0.51, 0.53, 0.54 s | 392, 386, 399 MB |

The first run after has the same CPU time as the others; its extra wall time was spent
waiting, most likely the first launch of a new binary on macOS. The full rewrite after a
mismatch is unchanged (16.3 s and 5.5 GB on golang/go) and was not measured again.

### Duplicates folded

- The crawl's `tree_files` writer and chunk 2's `files_at` export in `Derive` became one
  writer, `deriveTreeFiles`, on `git ls-tree`.
- The map of entry kinds by mode moved to `git.EntryKinds`, used by the crawl's
  `tree_entries` and by `tree_files`.

### Tests

`TestDerive` and `TestTreeFilesAtTips` (`go test ./src/query/`); `mise run ci` exited 0
on 2026-11-23.

## Built (the workbench rpcs, 2026-11-23)

### Asked

The ahto-ui session asked on 2026-11-23 for the data of the Developer workbench boards of
PRD 0002, in this order: the code city (per file: path, size, lines, language, change
count, last change), the authors of a path, its upkeep, read-only SQL (rows by rpc and as
Arrow), blame, then dependencies and vulnerabilities. Everything new goes into
`SourceService`, served by the gateway like the other rpcs, with no authentication (owner
rule).

### What existed (read 2026-11-23)

- `GetFile` already counted the top owners of a file, with two copies of the owners SQL
  (with and without the derived tables).
- `FindQuery` already listed the files of a commit under a path; `GetActivity` already
  counted first-parent commits per bucket.
- `ahto query sql` ran SQL from the command line, and `query.Engine.SQL` behind it; the
  engine is read-only and locked down (RFC 0004), so `read_text` and writes fail there
  already.
- There was no blame anywhere: not in `src/git`, not in the lake.
- The gateway's transcoder bound only scalar fields from a query string, so a
  `google.protobuf.Timestamp` such as `as_of` could not be sent by `GET`.

### The rpcs and routes

| Rpc | REST | Takes | Gives |
|---|---|---|---|
| `ListFileStats` | `GET /v1/source/files/stats` | repo, commit, path, limit | `files` (path, kind, size, lines, language, commits, authors, last_commit, last_time), `total` |
| `ListAuthors` | `GET /v1/source/authors` | repo, commit, path, since, until (half-open, added 2026-11-25) | `authors` (name, email, commits, first_time, last_time) |
| `GetUpkeep` | `GET /v1/source/upkeep` | repo, commit, path, as_of | last_change, months_idle, active_authors, authors, as_of |
| `GetBlame` | `GET /v1/source/blame` | repo, commit, path | `hunks` (commit, path, original_line, line, lines), `commits` (commit, author, email, author_time, subject, boundary, previous, previous_path) |
| `RunQuery` | `POST /v1/source/query` | sql, limit, timeout | columns, rows (JSON values), truncated |

Arrow: `GET /arrow/v1/<repo>/stats?commit=<id>&path=<path>` (the full `ListFileStats`,
immutable) and `GET /arrow/v1/<repo>/query?sql=...` or `POST` with the SQL as the body,
with `limit` and `timeout` (`Cache-Control: no-store`). `Owner` (used by `GetFile` too)
gained `first_time` and `last_time`. The plan's table above named the SQL rpc `Query`; it
is `RunQuery`, to read as a verb next to the others.

### Decided, and why

- **One owners query.** `ListAuthors`, `GetUpkeep` and the owners of `GetFile` are the
  same question (who changed this path along first-parent history), so they are one
  method, `query.Repo.owners`, with the derived and the base-table variant. `GetUpkeep`
  calls `ListAuthors` through the cache and computes the rest in Go (`query.UpkeepOf`), so
  it costs nothing after the authors are cached and its moving `as_of` never poisons an
  immutable answer.
- **Months idle are calendar months** from the last change to `as_of`, and an active
  author is one whose last change is in the twelve months before `as_of`. `as_of` is a
  parameter so the answer can be tested and replayed; empty is now.
- **`ListFileStats` reuses the file list of `FindFiles`** (`filesOf`: `tree_files` at a
  crawled tip, else the `tree_entries` walk) and joins `blobs`, `file_versions` and the
  first-parent changes. Counts follow `git log --first-parent --no-renames`, like
  `GetActivity`.
- **Read-only SQL is checked by DuckDB's own parser.** `json_serialize_sql` must give one
  statement and it must be a `SELECT` (which covers `WITH`); anything it cannot serialize
  is refused. The locked-down engine is the second wall. Rows default to 1,000 (at most
  100,000) and the timeout to 10 s (at most 60 s); one row more than the limit is read to
  set `truncated`. The SQL is never logged: the access log has only the route, and the
  engine's own error is returned to the caller only. A failed query is `InvalidArgument`
  (it is the client's), a timeout `DeadlineExceeded`.
- **RunQuery is engine-wide.** The lake's views hold every repository; `<repo>` in the
  Arrow route is checked to exist and keeps the route shape of the others.
- **Blame runs git, not the lake.** A per-line blame in SQL would need line-level diffs
  the lake does not store; `git blame --porcelain` on the mirror is exact and follows
  renames. The commit is checked to be an object id first (it then never starts with a
  dash) and the path goes after `--`; `--end-of-options` is not used because `git blame`
  then reads `--` as a revision. The answer is cached in the LRU and carries the immutable
  headers, since the commit fixes it. A git failure is logged with the repository and
  answered with a fixed message, so the mirror's directory never reaches a client.
- **Timestamps in a query string.** Rather than turn `as_of` into a string, the shared
  transcoder (`src/protocol/transcode/bind.go`) now binds `google.protobuf.Timestamp`,
  `Duration` and `FieldMask` from their JSON text, so every rpc gets it.
- Blame is not an Arrow route: its answer is small and nested.

### Files

- `src/query/workbench.go` (new): `StatsQuery`, `FileStats`, `owners`, `Authors`,
  `Upkeep`/`UpkeepOf`, `Select`, `SelectArrow`, `SelectArgs`, the read-only check.
- `src/query/browse.go`, `src/query/find.go`: `File` uses `owners`; `filesOf` shared.
- `src/git/blame.go` (new): `Runner.Blame` and the porcelain parser.
- `src/source/workbench.go` (new): the five rpcs; `src/source/service.go` (`GetFile`
  owners); `src/source/arrow.go` (`stats` and `query` routes); `src/source/cache.go`
  (immutable routes).
- `src/protocol/transcode/bind.go`: well-known types from a query string.
- `proto/ahto/source/v1/source.proto` and the generated `src/pb`.
- `docs/gateway.md` and `README.md`: the API list.

### Duplicates folded

- The two owners queries of `GetFile` became `query.Repo.owners`, now also behind
  `ListAuthors` and `GetUpkeep`; the Go conversion is one `owners()` in `src/source`.
- `FindQuery` and `StatsQuery` share `filesOf`.
- `GetUpkeep` reuses `ListAuthors` instead of a second query.
- The transcoder was extended once instead of a per-rpc string parameter.

### Tests

Grouped, each against git on the fixtures of `find_test.go` (`activityFixture`: 46
commits, three authors, a merged side branch), with the lake derived and not:

- `TestWorkbenchMatchGit` (`src/source/workbench_test.go`): `ListFileStats` equals
  `git ls-tree` plus `git log --first-parent` per path at three commits and four paths,
  with its pages, total and the Arrow `stats` route; `ListAuthors` equals a `git log`
  aggregate and is immutable; `GetUpkeep` at a fixed `as_of` and at now, never immutable;
  `RunQuery` columns, values and truncation, `400` for `DROP`, two statements, a bad
  column, a limit over 100,000, a 1 h timeout and `read_text('/etc/hosts')`, `504` for a
  slow cross join with a 50 ms timeout; the Arrow `query` route by `GET` and `POST`
  (`no-store`, `501` without Arrow), `DELETE` refused, the error routes `4xx` without
  cache headers.
- `TestBlameMatchGit` (`src/source/blame_test.go`): every line's commit, path and lines
  equal `git blame --line-porcelain` for three files at three commits, each commit's
  author, email, time and subject equal `git log`, the answer is immutable; a branch name,
  a folder and `../x` are `400`, a missing path and an unknown commit `404`, and no answer
  holds the lake's directory.
- `TestBlameMatchesGit` (`src/git/blame_test.go`): four commits with edits and a rename to
  a quoted name; per line equal to `git blame --line-porcelain`, the hunks before the
  rename carry the old path, the root is the boundary; a missing path and `--help` fail;
  broken framing is refused.
- `TestSelectReadOnly`, `TestUpkeepOf` (`src/query/workbench_test.go`) and the transcoder
  test for `as_of` (`src/protocol/transcode/transcode_test.go`).

`go test ./src/query/... ./src/source/... ./src/protocol/... ./src/git/...` passed with
and without `-tags=duckdb_arrow` on 2026-11-23. Not measured on golang/go yet.

The rpcs are MCP tools as well (`source_list_file_stats`, `source_list_authors`,
`source_get_upkeep`, `source_get_blame`, `source_run_query`); `TestProtocolSection`
(`cli/cli_test.go`) lists them. `mise run test`, `mise run test:plain` and
`scripts/build.sh` passed on 2026-11-23. `mise run ci` exited 3 that day, on the `vuln`
step alone: GO-2026-6278 (a weak mask key PRNG) in `github.com/gorilla/websocket` v1.5.3,
an indirect dependency through `mochi-mqtt`, which this change does not touch. v1.5.3 is the
latest tag on the Go proxy; the fix exists only as the pseudo-version
`v1.5.4-0.20240701034025-d67f41855da4`, so pinning it is left to the owner.

`clamp32` in `src/source/workbench.go` repeats `clamp32` of `src/crawl/ingest.go` (one
takes `int`, the other `int64`); they could move to one shared place.

### Not built yet: dependencies and vulnerabilities (next)

The sixth ask is written down, not built:

- A `dependencies` read model: the `require` lines of every `go.mod` in a commit's tree,
  parsed with `golang.org/x/mod/modfile` (module path, version, indirect, the `go.mod`
  path), derived per root tree like `tree_files`. `ListDependencies(repo, commit, path)`
  reads it.
- A `vulnerabilities` lake table filled by a new `ahto vuln` command, off by default,
  that runs `govulncheck -json` on the mirror's worktree at a commit and stores each
  finding (OSV id, module, version, fixed version, called symbol or not). With no
  `govulncheck` on `PATH` the command and the rpc say so plainly (`FailedPrecondition`,
  "govulncheck is not installed; go install golang.org/x/vuln/cmd/govulncheck@latest").
  `ListVulnerabilities(repo, commit)` reads the table and never runs the tool itself.
- Before adding `golang.org/x/mod`, check its latest version on the Go proxy.

## Fixed: empty folder history on a lake crawled before the diff step (2026-11-23)

### Reported

The workbench (ahto-ui) found that `GetActivity` and `ListHistory` answered empty for
every path of `github.com/golang/example` at `7f05d21` (`gotypes`, `gotypes/`, `go.mod`,
`hello/hello.go`), while the whole repository (`path` empty) gave 76 commits.

### Found

- The path filter was not the cause: `pathFilter` in `src/query/browse.go` trims a
  trailing slash and matches the path itself or anything under it.
- The lake had 76 commits, 225 trees and 220 blobs, but 0 rows in `changes`,
  `file_versions` and `path_changes` (`ahto query tables`).
- `crawl_runs` showed why: the one published run was ahto `5ad13e4`, before the diff step
  (`src/crawl/changes.go`) existed. Every later run was `unchanged`: the refs had not
  moved, so step 4 of `src/crawl/crawl.go` returned before listing, and step 6 would only
  have listed objects outside the complete tips anyway. Nothing ever diffed that history.

### Decided

- `lake.RepoState` gets `Diffed`: every commit under `CompleteTips` has its changes rows.
  A manifest from an older ahto reads as `false`.
- A crawl is `unchanged` only when the repository is also `Diffed`. When it is not, step
  6 lists the whole mirror as a first crawl does; the commits the lake already has are
  read again for their parents only and diffed (the existing `again` path), so no commit,
  tree or blob is written twice. A whole-history run publishes `Diffed: true`; a `--depth`
  run keeps the old value.
- No new command: the next `ahto crawl` of such a repository fills the diffs by itself.

### Built and proved

- `src/lake/manifest.go`, `src/crawl/crawl.go`, `src/crawl/ingest.go`.
- `src/crawl/backfill_test.go` `TestCrawlDiffsAnOldLake`: crawl, then make the lake look
  like an old one (no changes or file versions, empty diffed and fileversion seen
  indexes, `Diffed` false), crawl again: the run is `published` with no new commits and
  the same changes and file versions as the first crawl; the next crawl is `unchanged`.
  It fails without the crawl change (the second run is `unchanged` with 0 changes).
- The local lake: `ahto crawl https://github.com/golang/example` wrote 230 changes;
  `ahto history gotypes`, `hello/hello.go` and `go.mod` list their commits. A running
  `ahto serve` keeps the lake state it opened, so it needs a restart to see them.

## Built: keeping repositories in sync, and the update check (2026-11-24)

### Asked

The workbench (ahto-ui) asked on 2026-11-24 for six things. The first was a bug: `ListHistory`
at the repository root answered nothing. That was fixed in `b937550`. The other five were:

1. sync one repository now, with its progress and result;
2. remove a repository from the lake;
3. a sync interval per repository, readable and settable;
4. add a repository from a git URL or a local folder, with an optional depth (the UI's +
   button);
5. Settings > About: is the running ahto the latest?

### What existed (read 2026-11-24)

- `ahto crawl` (`cli/crawl.go`) crawled and then derived and parsed. `ahto serve` could
  not write the lake at all.
- `crawl.Remove` (`src/crawl/identity.go`) already marked a repository removed. `ahto repo
  remove` calls it.
- `crawl_runs` keeps each run's remote, selection and depth, so a sync can repeat the last
  run without being told how.
- The lake has one writer at a time, guarded by its write lock (`src/lake/layout.go`).

### Decided, and why

- A new package, `src/syncer`, holds the steps after a crawl. `Refresh` is now shared by
  `ahto crawl` and the server, and `cli/crawl.go` calls it instead of its own copy.
  `Again` repeats a repository's last run. `Syncer` runs a queue of add and sync jobs. It
  is its own package because those steps need `src/query` and `src/parse`, and the tests
  of `src/query` import `src/crawl`.
- **Jobs.**
  - They run one at a time inside the server. A job waits up to 2 minutes for the write
    lock of another process, such as an `ahto crawl` in a terminal, then fails with
    `Unavailable`.
  - The queue holds 64 jobs; beyond that a call gets `ResourceExhausted`.
  - The server remembers the last 200 jobs since it started. They are not in the lake.
  - Syncing a repository that already has a job queued or running returns that job, so a
    double click does not crawl twice.
- **Progress.** A job reports its state: queued, running, done or failed. While running,
  its stage says waiting, crawling, deriving or parsing, and its `step` names the crawl
  step with its done, total and detail (added later the same day, see "Sync job steps"
  below). When it finishes, the job carries the crawl result: its status and its counts.
  Clients poll `GetSyncJob`; there is no stream yet.
- **Schedule.**
  - The interval is 0 (off), or between 1 minute and 30 days.
  - It is kept in `sync.json` in the lake directory, not in a lake table. A lake copied
    without the file keeps its data and loses only the schedule.
  - The server looks at it every 30 seconds. A repository is due at its last run plus its
    interval.
  - After a failed scheduled sync, the next try is at the interval or 10 minutes, whichever
    is shorter.
- **Local folders.** A folder is accepted only when the gateway listens on this machine
  only (`protocol.allow_remote` off). Otherwise any caller could make the server read any
  folder on the host, so the call gets `PermissionDenied`. There is no authentication
  (owner, 2026-11-23), so this is the only guard.
- **Remove** uses `crawl.Remove`, the same as `ahto repo remove`, and the schedule entry
  is deleted with it.
- **Update check.** `CheckUpdate` (base service) compares the running commit with the
  latest commit on the default branch on GitHub.
  - It takes the running commit from the version (a short hash, a `git describe`, or a Go
    pseudo-version) or from the build info.
  - When the latest commit starts with the running one, the build is current. Otherwise
    it calls `compare`: `ahead` or `diverged` means an update is available.
  - It asks GitHub at most once an hour, and keeps an error for 5 minutes. `refresh` asks
    GitHub now.
  - It never fails the call: what went wrong is in `error`.
  - The Go module proxy was tried first, but `proxy.golang.org` and `api.github.com` both
    answered 404 for `github.com/0x19/ahto` on 2026-11-24, as the repository is not public
    yet. GitHub gives the latest commit without a tag, so the check is built on it. Until
    the repository is public, the answer is that error, worded since the afternoon of
    2026-11-24 as "GitHub does not show the repository to anyone signed out".
  - The install hint is the README's build from source: `git pull && mise run build`.

### The rpcs and routes

| Rpc | Route |
|---|---|
| `AddRepository` | `POST /v1/source/repositories` with `url`, `depth`, `branches`, `tags`, `all_branches` and `sync_interval_seconds` |
| `SyncRepository` | `POST /v1/source/repositories/{repo}/sync` |
| `RemoveRepository` | `DELETE /v1/source/repositories/{repo}` |
| `SetSyncSchedule` | `PUT /v1/source/repositories/{repo}/schedule` with `interval_seconds` |
| `GetSyncJob` | `GET /v1/source/sync-jobs/{id}` |
| `ListSyncJobs` | `GET /v1/source/sync-jobs?repo=` |
| `CheckUpdate` | `GET /v1/base/update?refresh=` |

`Repository` gains fields 7 to 11:

- `sync_interval_seconds`;
- `last_sync_time` and `last_sync_status`, from the last crawl run;
- `next_sync_time`;
- `sync_job`, the job queued or running for the repository.

### Found while testing

A repository crawled with a depth is never `unchanged`. Step 4 of `src/crawl/crawl.go`
skips the short cut for a shallow crawl on purpose, so each sync of it publishes again.
That is existing behaviour, and it is noted here so a client does not read it as a change
upstream.

### Files

- New: `src/syncer/syncer.go`, `jobs.go` and `schedule.go`; `src/source/sync.go`;
  `src/base/update.go`.
- Changed:
  - `proto/ahto/source/v1/source.proto` and `proto/ahto/base/v1/base.proto`, with the
    generated code;
  - `src/source/source.go` and `service.go`; `src/base/base.go`;
  - `cli/crawl.go`, `cli/parse.go` and `cli/settings.go`; `src/crawl/crawl.go`.

### Duplicates folded

- The steps after a crawl were in `cli/crawl.go` and `cli/parse.go`. They are now
  `syncer.Refresh`, and `runParse` is gone.
- The parsing of a run's stored selection is now `crawl.ParseSelection`.

### Tests

- `src/syncer/syncer_test.go`:
  - the schedule's bounds and reload;
  - every refusal of `Add`;
  - add a repository, then sync it after a new commit (1 new commit);
  - sync again (`unchanged`);
  - the job list and the next due time;
  - the tick before and after the due time;
  - remove, after which sync and remove answer `NotFound`.
- `src/source/sync_test.go` (`TestSyncRoutes`) goes through the REST gateway:
  - the list's sync fields;
  - set a schedule, and a refused one (400);
  - an unknown repository or job (404);
  - a folder while local folders are off (403), then the same folder allowed: it is added
    and polled to `published`;
  - a sync to `unchanged`, the job list newest first, and remove.
- `src/base/update_test.go`:
  - six version forms against a stub GitHub: a hash, `-dirty`, `git describe`, an older
    commit that is behind, a pseudo-version, and a commit GitHub does not have;
  - the cache: two checks ask once, `refresh` asks again, and so does a check after the
    hour;
  - an error is kept for 5 minutes.
- The protocol, pb and CLI tests count the new rpcs and tools.
- `mise run` ran each step of `check` on 2026-11-24, and all passed except `vuln`.
  `vuln` fails on GO-2026-6278 (`github.com/gorilla/websocket` v1.5.3), which is
  already open and is not from this change. `scripts/build.sh` built.
- The direct Go modules were checked against the proxy at 2026-11-24T09:54Z, and none had
  an update.

### Not built yet

- Streaming job progress (clients poll for now).
- CLI parity for sync and schedule (`ahto repo sync` and `ahto repo schedule`).

## Built: sync job steps, and the update check's 404 (2026-11-24)

**Asked.** ahto-ui (a peer session building the web UI) asked on 2026-11-24 for two things:
done, total and detail per stage on a sync job, so the page can show a bar instead of a
spinner; and whether `GET /v1/base/update` answering "GitHub answered 404 for
/commits/HEAD (is the repository public?)" is expected, or the check should use another
endpoint.

**Found.**

- The crawl already reports `crawl.Progress` (stage, done, total, detail) every 100 ms per
  stage for the CLI's live view (RFC 0004, "Built (live crawl progress, 2026-11-24)").
  `src/syncer/jobs.go` received the same reports but kept only the coarse stage.
- On 2026-11-24 `api.github.com/repos/0x19/ahto` answered 404 without a token for the
  repository itself, not only for `/commits/HEAD` or `/commits/main`. `gh repo view` says
  the repository is private, and `git ls-remote` without stored credentials asks for a
  user name. GitHub answers 404, not 403, for a private repository asked anonymously, so
  no other endpoint would answer either. The check is right; the repository is not public.

**Decided.**

- Keep `SyncJob.stage` as it is (four values; ahto-ui already uses it) and add
  `SyncJob.step` (`SyncStep`: `name`, `done`, `total`, `detail`, `start_time`). `name` is
  the crawl's own stage: discover, fetch, keep, list, read, diff, blobs, write, publish,
  then derive and parse. `total` is 0 when not known (git's fetch, the listing).
- Every report updates the job: the reporter already throttles to 100 ms per stage, so no
  second throttle. Each report sets a new `Step` value, because `Jobs` hands out copies
  that share the pointer. The step is cleared when the job ends.
- No token for the update check (the owner's rule: no authentication). A 404 on the
  latest commit now says "GitHub does not show the repository to anyone signed out (it is
  private or not there), so there is nothing to compare with". It will work unchanged once
  the repository is public.

**Built.**

- `proto/ahto/source/v1/source.proto`: `SyncJob.step = 14` and `message SyncStep`;
  regenerated with `mise run proto`.
- `src/syncer/jobs.go`: `Job.Step *Step`, set from the crawl's progress func, nil when the
  job ends.
- `src/source/sync.go`: `syncJob` maps it.
- `src/base/update.go`: the 404 message for the latest commit.

**Tests.**

- `src/syncer/syncer_test.go` (`TestJobs`): polls the add every millisecond and checks it
  showed at least one step, that the steps it saw come in crawl order with a start time and
  done never above total, and that the finished job has no step. Ran 8 times in a row with
  `-race`.
- `src/source/sync_test.go` (`TestSyncJobStep`): the mapping, and no step on a job without
  one.
- `src/base/update_test.go`: the 404 case now expects the "private" wording.
- `mise run lint` (0 issues) and `mise run test` passed on 2026-11-24.

**Not built.** A stream of job updates (clients still poll), and a token for the update
check.

### GO-2026-6278 closed (2026-11-24)

- `mise run vuln` failed on GO-2026-6278: `github.com/gorilla/websocket` v1.5.3 makes
  client mask keys with a weak random source. ahto gets the module through
  `github.com/mochi-mqtt/server/v2` (the MQTT surface's websocket listener).
- The record at vuln.go.dev (read 2026-11-24) lists the fix as the pseudo-version
  `v1.5.4-0.20240701034025-d67f41855da4`; no tagged release has it, and v1.5.3 is still the
  latest tag on the proxy.
- ahto now requires the head of the module's main branch,
  `v1.5.4-0.20250319132907-e064f32e3674` (2025-03-19), which includes the fix. Replace it
  with the next tag when one is published.
- After the change: `govulncheck ./...` finds no vulnerabilities, the protocol tests pass,
  and `go list -m -u` showed no update for any direct module at 2026-11-24T14:28Z.

### One int32 clamp (2026-11-24)

- `src/crawl/ingest.go` (`clamp32(int64)`, `clamp16(int)`) and `src/source/workbench.go`
  (`clamp32(int)`) each had their own saturating narrow to int32 for lake columns and
  proto fields.
- Folded into `lake.Int32` and `lake.Int16` (`src/lake/narrow.go`), generic over the
  integer types, so callers no longer convert first. All 16 call sites use them; both old
  copies are gone. `TestNarrow` covers negatives, the top of int64 and uint64, and int16.

## Built: one search over files, symbols, commits, people and code (2026-11-24)

### Asked

The workbench (ahto-ui) asked on 2026-11-24 for one search the UI can call while someone
types:

- `GET /v1/source/search`, matching every word of the text, ignoring case;
- in one repository or all of them, for some kinds or all: files, symbols, commits, people
  and lines of code;
- up to a limit per kind (8 by default, 100 at most), and how many there are in all;
- ranked exact, then prefix, then the start of a word, then anywhere; commits newest first;
- each hit names its repository and commit;
- people by name only, never an email;
- lines of code with their path, line number, text and where the words matched;
- well under 200 ms.

### What existed (read 2026-11-24)

- `FindFiles` (`src/query/find.go`, rpc `FindFiles`) finds files whose path holds the text
  as one string, at any commit, in path order, with no rank.
- `filesOf` gives the files of a tree; `chain` gives the first-parent history of a head;
  `touching` gives the commits of that history with their authors. Search reuses all
  three.
- The `symbols` table comes from the parse step, so symbols are searchable only after
  `syncer.Refresh` has run.
- `blob_contents` only holds the files of the first crawl, so it cannot answer "which lines
  hold this" for the current head.

### Decided, and why

- **One rpc, one group per kind.** The groups come in the order of `SearchKind`. Each says
  its `total`, and `more` when that total is only a lower bound (git grep stopped early).
- **Where it looks.** Each repository's default branch at its last snapshot: files and
  symbols of its tree, commits and authors of its first-parent history.
- **Rank.** `RankExact` 0, `RankPrefix` 1, `RankWord` 2, `RankAny` 3. A file is ranked on
  its base name, a symbol on its name (or `container.name`), a person on their name.
  The start of a word is after a character that is not a letter or a digit, or a step
  from lower to upper case, so `conn` is a word start in `openConn` (`query.WordStart`).
  - Commits are not ranked by words: a single word of 4 hex digits or more that starts a
    commit id ranks that commit first. The rest are newest first.
  - Lines of code are `RankWord` when every word starts a word in the line, `RankAny`
    otherwise, then in path and line order.
  - Across repositories, hits of one kind are merged by rank, then by their place in each
    repository's answer, then by repository.
- **No emails.** `SearchPeople` matches and groups by `author_name` only. Neither
  `PersonHit` nor `CommitHit` has an email field, so a search cannot find or show anyone
  by email. A line of code can still hold an email that is written in the repository's
  own files; that text is already what `GetFile` shows.
- **Code comes from git grep on the mirror** (`git.Runner.Grep`): fixed strings, ignoring
  case, every word on the same line (`--and`), text files only (`-I`).
  - It reads at most 1000 lines per repository, and runs at most 150 ms per repository.
    Past either, the group answers what it found with `more` set.
  - Each hit carries at most 400 code points of the line, around the first match, and
    says `cut` when it was shortened. Ranges are in code points, end excluded, merged
    where they touch. Invalid UTF-8 becomes U+FFFD before ranges are counted.
- **Speed.**
  - Each (repository, kind) runs as its own part, with up to 8 at once.
  - The code matchers are compiled once per search, not per line, and only the lines that
    are returned are built into hits.
  - An answer is cached per snapshot like the other reads, except an answer git grep cut
    short.
- **Errors.** With one repository, any error fails the call. With all repositories, a
  repository that fails is logged and left out, so one broken mirror does not hide the
  rest.
- **Limits.** A limit above 100 or below 0, or `SEARCH_KIND_UNSPECIFIED`, is refused (400).
  An unknown repository is 404. Text with no words answers empty groups.

### The rpc and route

| Rpc | Route |
|---|---|
| `Search` | `GET /v1/source/search?text=&repo=&kinds=SEARCH_KIND_FILE&kinds=...&limit=` |

- Messages: `SearchRequest`, `SearchResponse`, `SearchGroup` and `SearchHit`.
- `SearchHit` carries `repo`, `commit` and one of `file`, `symbol`, `commit_hit`, `person`
  and `code`.
- Hit messages: `FileHit`, `SymbolHit`, `CommitHit`, `PersonHit`, `CodeHit` and
  `TextRange`.

### Measured (2026-11-24, the local lake of 2 repositories, Apple M4 Pro)

- Before the parts ran in parallel, "e" took 234 ms and "a" 200 ms. Most of that was the
  code kind (167 ms), which compiled a regexp for every line.
- After the change, every cold search took 25 to 48 ms. The texts were e, a, i, o, func,
  error, http, readme, "main test", context.Context and zzqqxx. A warm (cached) search
  took 0.8 ms.
- The counts did not change. For "e": FILE 84, SYMBOL 245, COMMIT 144, PERSON 17, CODE
  1865 or more.
- No author name in PERSON or COMMIT held an "@" for the texts e, a, com and gmail.

### Files

- New:
  - `src/query/search.go`: `Words`, `WordStart`, the ranks, `SearchFiles`,
    `SearchSymbols`, `SearchCommits` and `SearchPeople`;
  - `src/git/grep.go`: `Runner.Grep`;
  - `src/source/search.go`: the rpc, the parts, the merge and the code matcher;
  - `src/source/search_test.go`.
- Changed:
  - `proto/ahto/source/v1/source.proto`, with the generated code;
  - `src/source/source_test.go`: `serveLake` split so a test can serve a lake it parsed;
  - `cli/cli_test.go`: the tool list.

### Duplicates

- `FindFiles` and `SearchFiles` both find files by path. They are not folded:
  - `FindFiles` is a public rpc that matches the whole text as one string at any commit,
    in path order;
  - `SearchFiles` matches words at the head, ranked.
  - Both already share `filesOf`. If `FindFiles` moves to word matching later, it should
    call `SearchFiles`.
- The first draft built code hits with a regexp per line, in its own function. That is now
  the one `codeMatcher`.

### Tests

- `src/source/search_test.go` (`TestSearch`) uses a fixture of 4 commits by 3 authors with
  emails, crawled, refreshed and served through the REST gateway:
  - every kind, ranked: the file, symbol, commit, person and code groups, their totals,
    and that the code lines equal what git grep finds;
  - several words, chosen kinds, and the limit with `total`;
  - no email anywhere in the answer, for texts that match the emails;
  - a long line with non-ASCII text cut around its match, with ranges that point at the
    match;
  - the refusals: limit 101 or -1 and `SEARCH_KIND_UNSPECIFIED` (400), and an unknown
    repository (404).
- `TestCodeMatcher`: word starts across upper case non-ASCII letters, and invalid UTF-8.
- On 2026-11-24, `mise run lint`, `lint:plain`, `test` and `test:plain` passed. `mise run
  ci` fails only on `vuln`: GO-2026-6278, gorilla/websocket through the DuckDB driver,
  which was already open.
- The direct Go modules were checked against the proxy at 2026-11-24T11:17Z, and none had
  an update.

### Not built yet

- Code search reads the head only; there is no search at another commit or branch.
- No highlight ranges for file, symbol, commit or person hits; the UI marks those itself.
- No regex or exact-phrase search.

## Hour buckets and a time window for activity and history (built 2026-11-24)

### Asked

The workbench (ahto-ui session, 2026-11-24 15:06Z) asked for an `hour` bucket in UTC on
`GetActivity`, and for an optional `since` and `until` (google.protobuf.Timestamp,
half-open `[since, until)`) on `GetActivityRequest`, so a zoomed bar asks only for its
window instead of all of history. The same for the commit listing behind the bar's Play
stops, which reads `ListHistory` for the path.

### Found

- `touching` (`src/query/browse.go`) is the one query of the first-parent commits that
  change a path. History, activity, owners and people search all read it, in three
  variants: the root, `path_changes` and `changes`.
- `ListHistoryRequest` had no window. Its page token is the last commit of the page, so a
  filter on author time inside `touching` keeps paging correct.
- Author times are whole Unix seconds; a Timestamp may carry nanoseconds.

### Decided

1. One `query.Range{Since, Until time.Time}`; a zero end is open. `touchingIn` adds the
   filter to each variant of `touching`, which stays as the unfiltered form for the
   callers that need no window. No second history query.
2. Both ends round up to the next whole second, so `ts >= since` and `ts < until` hold
   exactly as they would on the Timestamp. `until` not after `since` is InvalidArgument.
3. The filter is on author time, the time the buckets and the commit summaries show, not
   committer time. A rebased branch keeps its author times, so the bar does not move when
   history is rewritten.
4. Fields: `GetActivityRequest.since = 5`, `until = 6`; `ListHistoryRequest.since = 6`,
   `until = 7`. REST takes them as RFC 3339 query values; the Arrow `activity` route takes
   RFC 3339 or Unix seconds.

### Built

- `src/query/browse.go`: `Range`, its check and SQL condition, `touchingIn`, and `History`
  with a window.
- `src/query/find.go`: `hour` in `Buckets`; `ActivityQuery` and `Activity` with a window.
- `proto/ahto/source/v1/source.proto` and `src/pb/`: the four fields.
- `src/source/service.go` (`rangeArg`) and `src/source/arrow.go` (`rangeParams`).
- `docs/gateway.md`: the buckets and the window.

### Proof (2026-11-24)

- `TestFindActivityMatchGit`: 6 buckets (hour added) for 5 paths at 3 commits, with and
  without the read models, equal `git log --first-parent` bucketed. For the hour and the
  default bucket, 4 windows as well: open at each end, one that starts half a second after
  a commit (it leaves that commit out), and one of exactly one second. The Arrow route
  gets the same rows, with Unix seconds where the window is whole seconds. `minute`, an
  empty window and an unreadable time give a 4xx.
- `TestTreeHistoryMatchGit`: `ListHistory` in a window, paged 2 at a time, equals
  `git log --first-parent` filtered by author time; a window after the newest commit is
  empty; `until` before `since` is InvalidArgument.
- `mise run lint`: 0 issues. `go test ./src/source ./src/query ./cli` passed.


## DiffFile: the client diffs, the server does not (decided 2026-11-24)

Asked (the UI session, 2026-11-24): the owner wants before and after diffs in the file
editor while the time bar plays. The UI built a line diff in the browser (Myers, with the
common prefix and suffix trimmed, a 4 MB cap per side) over two raw `GetFile` reads, and
shows binary files and images side by side. Should the server own a `DiffFile` rpc instead?

Found: the lake records changes per commit as `FileChange` with status A, D, M or T and the
old and new blob ids; there is no rename status, so a server diff could not follow a rename
without new crawl work. The editor already reads both sides to show them, and the time bar
steps one commit at a time, so a server diff would send the same bytes again with the hunks.

Decided: the client diff is right for now. When a caller without a browser needs diffs
(MCP, the CLI), add `ahto.source.v1.SourceService/DiffFile` then, with: `repository`,
`from_commit`, `to_commit`, `path`, `context_lines`; answering `binary`, `truncated`,
`old_oid`, `new_oid` and `repeated Hunk {old_start, old_lines, new_start, new_lines,
repeated Line {kind (context, add, delete), text}}`, capped per side like `GetFile`.
Rename following waits for rename detection in the crawl.

## A 5 minute sync by default (built 2026-11-24)

### Asked

The owner (2026-11-24): "we should shorten the sync interval". At the time no repository
had an interval (`sync.json` had no entries), so every repository synced only when asked,
and the UI's add form offered one hour.

### Decided, and why

- A new lake setting, `lake.sync_interval`, default 5 minutes, is the interval of every
  repository that has none of its own. A sync that finds nothing new only fetches, so 5
  minutes is cheap; it is one setting to change if a host needs less.
- A repository's own interval still wins, and an interval of 0 set for one repository now
  stays in `sync.json` as an "off" entry. Before, 0 deleted the entry, which would now fall
  back to the default and turn the repository back on.
- Removing a repository drops its entry, so a repository added again gets the default.
- `lake.sync_interval: 0` turns the default off and gives the old behaviour.
- The bounds (0, or 1 minute to 30 days) live once in `src/lake` (`MinSyncInterval`,
  `MaxSyncInterval`); `syncer.MinInterval` and `MaxInterval` point at them.
- `ListRepositories` reports the interval in force (own or default) and the next sync time
  from it, so clients show 300 seconds for a repository with no interval of its own.

### Files

- `src/lake/settings.go`: `SyncInterval`, its default and its check.
- `src/syncer/schedule.go`: the default, `interval` falls back to it, `set(id, 0)` keeps an
  off entry, `drop` for a removed repository, `active` in place of `all`.
- `src/syncer/jobs.go`: `New` passes the default, `Remove` drops the entry, `tick` asks
  `interval` per repository.
- `README.md`: the setting.

### Tests

- `TestSchedule`: an off entry, an own interval and the default survive a reload; `drop`
  goes back to the default; with no default and no entries the schedule is not active.
- `TestJobs`: after a remove the repository has no entry of its own.
- `TestSyncRoutes`: a crawled repository with no interval of its own lists 300 seconds and
  a next sync time 5 minutes after its last sync.
- `TestLakeSettings`: the default, and a 1 second interval is refused.
- `go test -count=1 ./src/syncer/... ./src/source/... ./src/lake/...` passed on 2026-11-24.

### Not done

- A running server picks the default up only after a restart.
- The UI add form still defaults to one hour; the UI session was told to use 5 minutes.


## Add a repository with sync off, and no email address in query answers (built 2026-11-24)

Asked (owner, 2026-11-24, relayed by the UI session): "there's no way to add a repository
with sync turned off. there should be". The UI session also asked (2026-11-24) that the
server stop RunQuery from returning email addresses, since the client-side mask in
`ui/app/src/query-data.ts` hides them only on the page, not in the API.

Found:

- `AddRepositoryRequest` had no interval: every added repository got the lake default.
  `syncer.AddRequest.Interval` (a `*time.Duration`) already told "not given" from "0, off".
- RunQuery (`POST /v1/source/query`), the Arrow query route (`src/source/arrow.go`) and
  WASM functions' SQL (`src/source/function.go`) all reach the lake through
  `query.Engine.limited` (`src/query/workbench.go`). Any of them answered
  `commits.author_email`, `committer_email`, `tags.tagger_email`,
  `path_changes.author_email` and the raw person blobs (`author_raw`, `committer_raw`,
  `tagger_raw`) to any caller.

Decided and built:

- `optional int64 sync_interval_seconds = 6` on `AddRepositoryRequest`: absent is the lake
  default (`lake.sync_interval`), 0 is off, else 60 to 2592000 seconds, as
  `SetSyncSchedule` takes it. `AddRepository` passes it as `AddRequest.Interval` only when
  present. Test: `TestSyncRoutes` adds with `"sync_interval_seconds": 0` and checks the
  repository lists with no interval and no next sync.
- `limited` now runs `DESCRIBE` on the client's SELECT and selects each column through
  `masked`:
  - VARCHAR has every address replaced by `[email hidden]`, using the UI's pattern in RE2.
  - VARCHAR[] has the same replacement in each item.
  - A BLOB holding an `@` byte becomes NULL.
  - A type that cannot hold text (numbers, times, booleans, UUID) passes unchanged.
  - Any other value whose text holds an address (struct, map, JSON) becomes NULL.
  - Column names and order are kept.
- Tests:
  - `TestSelectReadOnly` covers columns, aliases, window lists, structs, maps, text with an
    address, raw blobs, `SELECT *` on commits, tags and path_changes, and the Arrow reader
    when built with `duckdb_arrow`.
  - `TestWorkbenchRoutes` checks the same over REST.

Not done, on purpose:

- The mask reads the answer, not the question. SQL that changes an address before it
  leaves still reveals it: `hex(author_email)`, `replace(author_email, '@', ' ')`, or
  comparisons that test it one character at a time.
- A hard guarantee needs the views themselves to hold no address. That would also change
  GetCommit, Blame and Owners, which still return author emails. It is the owner's
  decision.
- The UI keeps its own mask until it chooses to drop it.
- `DescribeLake` (a sentence per table and column), asked by the UI session, is not built.

## Query errors that say what and where, and public mode (built 2026-11-24)

Asked (owner, 2026-11-24, relayed by the UI session): a parse error should say why and
where, because ahto is designed for a local environment; a public mode in the config should
mask those details when it is on. The UI session asked for a `public` setting (bool, default false,
`AHTO_PUBLIC`), DuckDB's own text and a structured position in the REST error body when it
is off, today's masked wording when it is on, and a way for the UI to read the setting.

Found (duckdb-go v2.20001.0, tried in Go tests on 2026-11-24):

- `json_serialize_sql` already gave the parser's error, which `readOnly` used only for its
  kind: `{"error":true,"error_type":"parser","error_message":"syntax error at or near
  \"SELEC\"","position":"0","location":"[0,5]",...}`.
- Binder, catalog and conversion errors come as text with a `LINE n: ... ^` excerpt. With
  `SET GLOBAL errors_as_json = true` they come as `Binder Error: {"exception_type":"Binder",
  "exception_message":"...","position":"49","location":"[49,4]",...}`, or as a bare `{...}`
  for some types.
- Positions are byte offsets into the statement DuckDB ran, which is the client's SQL
  trimmed and wrapped by `limited` (`DESCRIBE SELECT * FROM (\n...` and
  `SELECT <masked columns> FROM (\n...`).
- Every REST surface writes `protocol.Problem` (`code`, `message`, `details`), and
  `protocol.FromError` already renders each gRPC status detail as protojson with `@type`.
- Before this, RunQuery said "the query does not parse (parser error)" for a parse error
  and "the query failed: " plus DuckDB's whole text, `LINE` excerpt included, for the rest.

Decided and built:

- `src/adapters/duckdb/errors.go`: `SQLError` (kind, message, byte position and length),
  `AsSQLError` reading either form of DuckDB's error, and `ErrorsAsJSON`. The engine's
  `SQL` and `QueryArrow` return DuckDB errors as `SQLError`.
- `query.Engine.LockDown` turns `errors_as_json` on before it locks the configuration.
  Engines that are not locked down (the CLI) keep the text, with the `LINE` excerpt cut and
  no position.
- `query.QueryError` (`src/query/workbench.go`): kind, message, and position and length in
  UTF-16 code units of the SQL as the client sent it, so a browser can use it as a string
  index. `readOnly` and `limited` record the leading space they trim and the wrapper's
  length, and map a position back only when it falls inside the client's SQL. It still
  wraps `ErrInvalid`.
- Proto: `ahto.source.v1.QueryError` (`kind`, `message`, `optional int32 position`,
  `int32 length`) and `bool public = 13` on `GetInfoResponse`. int32 so protojson writes a
  number, `optional` so position 0 is sent.
- Setting `public` (`cli.Settings`, top level, `AHTO_PUBLIC`), passed to
  `source.Server.SetPublic` and `protocol.Options.Public`, which `base.Service` reports in
  `GetInfo`. README, Configuration section.
- `source.Server.queryError` (RunQuery and the Arrow query route):
  - the timeout still wins: DuckDB's "Interrupted!" after the deadline is
    `DEADLINE_EXCEEDED`;
  - public off: `INVALID_ARGUMENT`, message `<kind> error: <DuckDB message> (at character
    N)`, and a `QueryError` detail. Over REST:
    `{"code":"invalid_argument","message":"parser error: syntax error at or near \"SELEC\"
    (at character 0)","details":[{"@type":"type.googleapis.com/ahto.source.v1.QueryError",
    "kind":"parser","message":"syntax error at or near \"SELEC\"","position":0,"length":5}]}`;
  - public on: "the query does not parse (parser error)" or "the query failed (<kind>
    error)", no detail, and "the query failed" for any other engine error.
- The email mask is the same in both modes.

Tests:

- `TestSelectReadOnly`: a parse error, a binder error after leading space and a two-byte
  letter, a missing table and a failed cast, each with its kind, message and position.
- `TestWorkbenchMatchGit`: the REST body above for `SELEC 1`, then public mode for a parse
  and a binder error; the timeout case still answers 504.
- `TestUnary` in `src/base`: GetInfo's `public` false, then true.

Not done:

- SQL inside WASM functions (`src/function`) keeps its own errors.
- An error the Arrow route meets after the stream has started is not mapped; it is cut off
  like before.
- The CLI's query command does not lock its engine down, so it prints DuckDB's text without
  a position.

## Streams for the boards: StreamFileStats and StreamHistory (built 2026-11-24)

Asked (owner, 2026-11-24, relayed by the UI session): "http refreshes are OUT of the
question ... stream the bytes, build on the fly, especially time-lapse and changes". The UI
pages over the kernel were slow because the client fanned out many unary calls: ListFileStats
caps at 1000 files, ListHistory at 1000 commits a page, and the changes of each commit took
a GetCommit. The UI session listed six streams; every unary route stays.

Found (2026-11-24):

- The gateway already serves any server-streaming rpc that has a GET mapping as
  server-sent events (`src/protocol/http.go`): `event: message` per message, then
  `event: end`, or `event: error` with the problem body. It reads the first message before
  any header, so a bad argument is a plain 400. `/ws` carries the same streams. The 100
  item, 10 s cap of `protocol.streams` applies to MCP, JSON-RPC and GraphQL only.
- `query.Engine.SQL` collected every row before it returned, so a stream built on it would
  still wait for the last file.
- `changes` holds changes against the first parent only (`src/crawl/changes.go`: parent_idx
  is 0, NULL for a root commit) and is sorted by commit, so counting a page of commits reads
  only their row groups.

Decided and built (the order agreed with the UI session: these two, then ListFolders and
`crawl --sync-every`, then StreamTimeLapse and StreamActivity, then StreamQuery and the
two job watches):

- `query.Engine.Each` hands one row at a time to a callback and keeps none; `collect` and
  `Each` share `scan`. `Repo.EachFileStat` streams the rows of the FileStats query, each
  with its `count(*) OVER ()` total; `FileStats` collects through it, so the two cannot
  differ.
- `Repo.ChangeCounts`: changed, added and deleted per commit for a list of commits, from
  the same distinct rows GetCommit lists.
- Proto (`ahto.source.v1`):
  - `StreamFileStats`, `GET /v1/source/files/stats/stream`: repo, commit, path, chunk
    (2000 when 0, at most 5000). Each message: files, sent, total; the last has done set,
    with or without files.
  - `StreamHistory`, `GET /v1/source/history/stream`: repo, commit, path, since, until,
    chunk (500 when 0, at most 2000). Each message: `HistoryCommit` values (a
    `CommitSummary` with changed, added, deleted), sent, done. Newest first; it pages
    `Repo.History` and counts each page.
- `src/source/streams.go`: both handlers, `chunkArg`, and `fileStat`, which ListFileStats
  now uses too (it was written out inline). A stream holds the lake state for its whole
  run, like WatchSnapshots, and stops when the client goes or the server shuts down.
  Public mode hides emails as in ListHistory. The streams are not cached.

Tests (`CGO_ENABLED=1 go test -tags duckdb_arrow ./src/...`, all pass, 2026-11-24):

- `TestStreams` (`src/source/streams_test.go`), on a derived and a plain lake, over REST:
  the streamed files equal ListFileStats for the root, a directory and a missing path, in
  chunks of 2 and the default; sent and total add up and only the last message is done.
  The streamed commits equal ListHistory for three paths in chunks of 4, and each commit's
  counts equal `git diff-tree -r --no-renames --name-status` against its first parent
  (`--root` for the root commit), across a `--no-ff` merge and a commit that deletes a
  file. A chunk out of range is a 400.
- `TestPublicHidesEmails` also reads the history stream in public mode.

Not done yet: StreamTimeLapse, StreamActivity, StreamQuery, WatchSyncJobs and
WatchFunctionRuns, in that order.

## Pick a folder on the server, and `crawl --sync-every` (built 2026-11-24)

Asked (UI session, 2026-11-24): a folder picker for "add a repository" needs the folders of
the machine ahto runs on, and the CLI should be able to set how often a crawled repository
syncs. The UI also asked whether a repository added by `ahto crawl` syncs under
`ahto serve`.

Found (2026-11-24):

- Yes, it syncs: the syncer's tick walks every repository of the catalog, with the
  repository's own interval from `<lake>/sync.json` or `lake.sync_interval` (5m by default).
- But `ahto serve` read `sync.json` once at start and wrote its whole document back on each
  change, so a schedule written by another process while serve ran was not seen, and the
  next change in serve erased it.
- Adding a local folder is already refused while `protocol.allow_remote` is on
  (`syncer.allowLocal`, `ErrLocalRefused`, 403).

Decided and built:

- `ListFolders`, `GET /v1/source/folders` (tool `source_list_folders`): path (empty or `~`
  is the home folder; `file://` and `~/` accepted, otherwise an absolute path) and hidden.
  Answers path, parent (empty at the root), home, whether the folder itself is a
  repository, and its readable subfolders sorted by name, each with a repository flag
  (`.git` present, or a bare repository with HEAD, objects and refs). A link to a folder
  counts as a folder. At most 2000, then truncated. Files are never listed. It is refused
  (403) by the same switch as adding a local folder, so a gateway that accepts remote
  clients does not show the server's file tree. `src/source/folders.go`; the syncer gained
  `LocalAllowed` for it.
- `ahto crawl --sync-every <duration|off>`: from 1m to 720h (the bounds of
  `SetSyncSchedule`, through `syncer.CheckInterval`), or off. Checked before anything runs,
  dry run included. After a crawl that publishes or finds the repository unchanged, it is
  saved for that repository in `<lake>/sync.json` with the new `syncer.StoreInterval`.
  Without the flag the schedule is not touched.
- The schedule reads `sync.json` again when its modification time or size changed, before
  each read and each change, so serve sees a CLI write at its next tick and a change in serve
  keeps it.

Tests (all pass, 2026-11-24, `CGO_ENABLED=1 go test -tags duckdb_arrow ./src/... ./cli/...`):

- `TestListFolders` (`src/source/folders_test.go`): 403 while local folders are off; the
  sorted list with a git folder, a bare repository and a link; hidden folders on request;
  a repository folder; the home folder for no path; 400 for a file, a missing path and a
  relative path; 2001 folders give 2000 and truncated.
- `TestSchedule`: a schedule sees an interval written by another process and keeps it
  when it writes its own.
- `TestCrawlRepoQuery`: no `sync.json` without the flag; 10s, soon and 31d are refused;
  `--sync-every 2h` saves 7200 seconds.
- `TestProtocolSection` lists the new tools; it had not been updated for the two streams of
  the previous section.

## Streams for the time-lapse and the activity board (built 2026-11-24)

Asked: the third step of the order agreed with the UI session (see "Streams for the
boards" above). The time-lapse fetched every commit's changes with one GetCommit each, and
the activity board called GetActivity once per folder. The owner's rule still holds: no
refresh loops; stream it and build it on the fly.

Found (2026-11-24):

- GetActivity's query and a time-lapse need the same rows: the first-parent commits that
  touch a path, put in buckets by author time. A bucket is not a run of the chain: a commit
  merged in late can carry an older author date, so the same bucket can come back further
  down the chain (the first test version assumed runs and failed on the fixture's merge).
- `changes` may hold the same row twice, so every count reads distinct rows (as
  ChangeCounts already did).

Decided and built:

- `Repo.bucketed` (`src/query/find.go`) is the one place that checks the bucket and the
  range, cleans the path, walks the chain and tags each touching commit with its bucket
  start. `ActivityQuery` now reads from it; `TimeLapseQuery` is new and reads from it too,
  so the two cannot disagree on which commits fall in a bucket.
- A frame is one bucket: its start, its newest commit (the tree to show at the end of the
  bucket), how many commits and authors, and the net change per file over the bucket
  against the first parents: added, modified, deleted or type changed. A file that is
  added and deleted inside one bucket is left out; one deleted and added back is M. Size
  and line count come from the blob at the end of the bucket; language and role from
  `file_versions`, or from the path for a deleted file. A submodule has no size.
  `Repo.EachTimeLapse` hands one row at a time to the stream.
- Proto (`ahto.source.v1`):
  - `StreamTimeLapse`, `GET /v1/source/timelapse/stream` (tool
    `source_stream_time_lapse`): repo, commit, path, bucket (hour, day, week, month (default),
    year), since, until. One frame per bucket, oldest first, numbered `frame` of
    `frames`. A frame with more than 2000 changes comes in parts; `frame_end` marks its
    last part; `done` is on the last message. When nothing touched the path the stream is
    one message with `done` and zero frames.
  - `StreamActivity`, `GET /v1/source/activity/stream` (tool `source_stream_activity`):
    repo, commit, paths (repeated, at most 1000, empty means the root), bucket, since,
    until. One message per path, in the order asked: path, its buckets (the same as
    GetActivity), sent, total, done.
- `src/source/streams.go`: both handlers. StreamActivity calls GetActivity per path, so
  it reuses its cache and its checks. Neither carries a name or an email.
- `roleOf` in `src/query` was renamed `str` ("a nullable VARCHAR cell, empty when NULL")
  now that it reads language too.

Tests (all pass, 2026-11-24, `CGO_ENABLED=1 go test -tags duckdb_arrow ./src/... ./cli/...`):

- `TestStreamTimeLapse` (`src/source/streams_test.go`), on a derived and a plain lake, in
  parts of 2000 and of 1: for the root, a folder, a file and a missing path, by month and
  by day, every frame equals what git gives: the buckets of `git log --first-parent`, the
  newest commit, and per file the net status from `git diff-tree` against the first parent
  and the size from `git cat-file -s` at the newest commit. Frames are numbered 1 to
  frames, parts carry at most the part size, `frame_end` and `done` sit where they should.
  The last day of the fixture checks the two edge cases by name: a file added and deleted
  that day is absent, and a file deleted and added back is M.
- StreamActivity for four paths equals GetActivity per path, with sent, total and done.
  An unknown bucket on either route and 1001 paths are a 400.
- `TestPublicHidesEmails` also reads both streams in public mode.
- `TestProtocolSection` lists the two new tools.

StreamQuery, WatchSyncJobs and WatchRuns (asked for as WatchFunctionRuns) follow in the
next section.

## The last three streams: StreamQuery, WatchSyncJobs and WatchRuns (built 2026-11-24)

Asked: steps 5 to 7 of the order agreed with the UI session. The query workbench showed
nothing until RunQuery returned all its rows; the sync jobs panel and the function runs
panel polled their list routes. The owner's rule: no refresh loops, stream the bytes.

Found (2026-11-24):

- `query.scan` already handed rows to a callback one at a time; only `collect` kept them.
  So a stream needs no new reader, only a way to see the column names first.
- Every change to a sync job goes through `Syncer.enqueue` or `Syncer.update`
  (`src/syncer/jobs.go`), and every run of a function is recorded in one place in
  `src/function/service.go`. One signal in each place covers all changes.
- The REST routes match in proto order and the first match wins, so
  `/v1/source/sync-jobs/watch` would have reached GetSyncJob with the id "watch", and
  `/v1/functions/{name}/runs/watch` would have reached GetRun. Both watch rpcs are declared
  before the get rpc.
- A proto field named `reset` becomes `Reset_` in Go (it clashes with `Reset()`); the JSON
  name stays `reset`.

Decided and built:

- `StreamQuery`, `GET /v1/source/query/stream` (tool `source_stream_query`): sql, limit
  (1000 by default, at most 100000), timeout (10 s by default, at most 60 s), chunk (500
  by default, at most 5000). The same checks as RunQuery, the same hidden email addresses,
  never cached and never logged. The first message carries `columns`; each message carries
  up to chunk `rows` and the running count `sent`; the last has `truncated` and `done`. A
  query that does not parse or is not a single SELECT is a 400 before any row is sent.
  - `Engine.SelectEach` (`src/query/workbench.go`) runs the query as Select does and hands
    each row on without keeping it; `scan` takes an optional `head` callback for the
    column names.
  - Duplicates folded: RunQuery and StreamQuery share `selectArgs` (limit and timeout) and
    `listValue` (one row as JSON values) in `src/source/workbench.go`.
- `WatchSyncJobs`, `GET /v1/source/sync-jobs/watch` (tool `source_watch_sync_jobs`): repo
  (optional, as ListSyncJobs). The first message has `reset` and every job ListSyncJobs
  lists; after that each message has the jobs that are new or changed and, in `removed`,
  the ids of jobs the server forgot. The stream does not end on its own.
  - `Syncer.Changed()` returns a channel that is closed on the next change; the watcher
    takes it before reading the jobs, so no change is missed between the two.
  - Duplicate folded: ListSyncJobs and WatchSyncJobs share `jobsRepo`.
- `WatchRuns` in `ahto.function.v1`, `GET /v1/functions/{name}/runs/watch` (tool
  `function_watch_runs`): the first message has `reset` and the runs ListRuns lists, newest
  first; then each new run as it is recorded. When the function is replaced the stream
  sends all runs again with `reset`. When the function is removed the stream ends with
  NOT_FOUND; when the server closes it ends without an error.
  - `function.Server` has a `changed` channel, closed and replaced under its lock when a
    function is loaded, added, replaced or removed, when a run is recorded, and on Close.

Tests (all pass, 2026-11-24, `CGO_ENABLED=1 go test -tags duckdb_arrow ./src/... ./cli/...`):

- `TestWorkbenchMatchGit`: StreamQuery with limit 3 and chunk 2 sends two messages with
  the same rows as RunQuery, the columns only on the first, sent 2 then 3, truncated and
  done on the last. A query over author emails sends no `@`. A DROP, a parse error, a file
  read and chunk 5001 are each a 400.
- `TestSyncRoutes`: a watch on the new repository sends `reset` with its add job; after a
  sync it sends the sync job until the job is done, never `reset` again.
- `TestFunctions`: a watch sends `reset` with the three runs; a call sends one message with
  run 4; removing the function ends the stream with `not_found`. The two watch routes in
  these tests also prove they do not reach GetSyncJob or GetRun.
- `TestPublicHidesEmails` reads StreamQuery in public mode.
- `TestProtocolSection` lists the three new tools.

Not built: a watch for the repository list (the UI reads it with WatchSnapshots).

## Arrow on /ws for the time-lapse, and from_commit (built 2026-11-25)

Asked (owner through the UI session, 2026-11-24, "speak with ahto about arrow or however
we can do it to be really really fast"): the golang/go month time-lapse took 6.7 s. The
UI session asked to measure where the time goes (query, encode, wire, bytes), with goals
of a first frame under 150 ms, every frame under 1 s on the server and a few MB on the
wire; a binary Arrow answer on /ws, opt-in per call, with JSON kept for SSE, REST and MCP;
a start for the range by commit; and whether a better route than Arrow exists.

Found:

- golang/go month on the demo server, 2026-11-25, before: 6.3 s of SQL, then 18,987,892
  bytes of JSON in 234 messages (2,267,276 gzipped). The SQL was the cost, not the encode.
- The views span every repository's lake files and `changes` is sorted by commit_oid, a
  hash, so Parquet min and max never skip a file: one 2,000-row window of golang/go read
  1.4 GB of other repositories' changes (2026-11-24).
- Narrowing `changes` to the files that hold a commit of the repository is the gain.
  Narrowing commits as well left a 16-frame window at 319 ms against 310 ms, and blobs and
  file_versions sit in 12 and 13 of 17 files, so only `changes` is narrowed.
- arrow-go's `array.String.Value` returns a string that points into the batch's memory.
  The bucket's commit id outlived its batch and came out as garbage, then as "contains
  invalid UTF-8" in the proto encoder. Whatever outlives a batch takes `strings.Clone`.

Decided and built:

- `format` is a field of the WebSocket call frame (`{type:"call", id, rpc, format, body}`),
  not of the request body, so the request message stays the same on every surface. No
  format or `"json"` is the rpc's own answer; a format the rpc lacks is InvalidArgument.
  A program gives binary answers with `protocol.Options.Binary` (`src/protocol/binary.go`):
  the rpc, the format name and a Serve function that writes bytes and sends messages.
- A binary frame is `[u16 big-endian length of id][id, UTF-8][bytes]`; `Flush` sends what
  was written as one frame, `Send` flushes first and then sends a JSON data frame, so the
  order is kept. The call ends with the usual end frame and logs as a relayed call does,
  with the format.
- The time-lapse in Arrow (`src/source/lapse_arrow.go`): each bucket is a JSON data frame,
  a StreamTimeLapseResponse with no changes and frame_end true; the changes are one Arrow
  IPC stream with dictionary deltas, cut into binary frames that hold whole messages. The
  buckets of a record batch go before it. Columns: bucket u32 (the frame number), path
  dict<i32,utf8>, status dict<i8,utf8>, size u64, lines u32, language and role
  dict<i16,utf8> (null when empty). The first 16 frames are one batch; the rest go in
  batches of about 16,384 rows cut at a bucket's end. The encoder reads DuckDB's Arrow
  batches as columns and appends to builders, with no message per change. The answer is
  kept in the same LRU as the JSON answer, under its own key, as its pieces.
- The encoder is separate from `src/adapters/arrow` (WriteIPC, used by /arrow/v1) because
  it needs dictionary deltas and bucket frames between record batches. File stats and
  query on /ws can reuse WriteIPC when they get an Arrow form.
- `from_commit = 7` on StreamTimeLapseRequest: the window starts at that commit's author
  time. It is refused with `since` (both start the window); `until` still applies.
  StreamTimeLapse and the Arrow form share `lapseCall` (`src/source/streams.go`) for the
  checks, the range and the cache key.
- The query side: `Repo.ownRows` (`src/query/scope.go`) finds, once per engine, the lake
  files of `changes` that hold a commit of the repository; `relation` (`src/query/query.go`)
  is folded out of the view builder so the narrowed relation and the views build the same
  way.
- A better route than Arrow? permessage-deflate on the JSON gets about 8x on the wire (the
  measured gzip above) but the browser still parses 19 MB of JSON. Arrow with dictionaries
  is about as small and decodes as typed arrays, so Arrow, opt-in, and JSON stays the
  default.

Measured:

- golang/go month on the demo, 2026-11-25, after the query rework: build 400 to 600 ms,
  first window (16 frames, 2,974 rows) 285 to 320 ms, frames 17 on 1.12 to 1.27 s, a
  single pass of all 166,281 rows 0.98 to 1.17 s; a repeat comes from memory.
- Local :8090 over /ws, 2026-11-25 (`wsarrow.mjs`, cold then cached):

  | repository, bucket | Arrow bytes (text + binary) | JSON bytes | Arrow time | JSON time |
  |---|---|---|---|---|
  | solgo, month | 2,227 + 165,834 | 486,052 | 114 ms, 6 ms | 108 ms |
  | solgo, day | 14,761 + 261,923 | 1,010,792 | 181 ms (first frame 36 ms), 6 ms | 193 ms |
  | ledgerd, month | 685 + 38,610 | 82,155 | 60 ms, 6 ms | 40 ms |
  | ledgerd, day | 4,864 + 66,595 | 186,058 | 76 ms, 6 ms | 76 ms |

Tests (2026-11-25, `CGO_ENABLED=1 go test -tags duckdb_arrow ./src/... ./cli/...`):

- `TestWebSocketBinary`: binary frames carry the call id, data frames keep their order
  between them, a format the rpc lacks is invalid_argument, `"json"` is the JSON answer.
- `TestStreamTimeLapse`: for every bucket and path it already checks, the Arrow answer read
  back with `ipc.NewReader` has the schema, every bucket before its rows, and the same
  buckets and changes as the JSON answer. from_commit gives the same answer as the
  matching since, for day and month; from_commit with since, and a bad from_commit, are
  400.

Not built:

- A first frame under 150 ms cold for golang/go. It needs a per-repository index of blob
  stats (size, lines, language, role per path and blob) so a window reads no blobs or
  file_versions files.
- Arrow on /ws for StreamFileStats and StreamQuery.

## Changed paths on StreamHistory (built 2026-11-25)

### Asked

ahto-ui, 2026-11-25: the Overview, the City and the hot spots list each commit's changed
paths, and today get them with one GetCommit read per commit, 45 to 400 reads for a
screen. They asked for an opt-in `bool paths` on StreamHistoryRequest that fills a
`repeated string paths` on HistoryCommit, with a cap and a `paths_cut` flag.

They also said `GET /v1/source/authors` answers 404 on the local 8090 build. On the build
of 2026-11-25 it answers 200 when given a commit (`repo`, `commit` as a full id, optional
`path`) and 400 without one; the 404 was an older binary.

### Decided

- One more field on the stream we have, not a new rpc: `bool paths = 7` on
  StreamHistoryRequest, `repeated string paths = 5` and `bool paths_cut = 6` on
  HistoryCommit. Without `paths` the answer is as before, with no paths.
- The paths are the commit's changes against its first parent under the request's path
  (the path itself or below it; every path at the root), sorted, unique, at most
  `query.ChangePaths` (1000). `paths_cut` says the commit changed more paths under the
  request's path than were sent. The counts (changed, added, deleted) stay those of the
  whole commit, as before.
- Built into the query we already ran for the counts: `Repo.ChangeCounts` takes
  `paths` and `under` and adds a sorted `list(DISTINCT path)` with the same path filter
  (`pathFilter`) the other path questions use, cut with `list_slice`, and a count to set
  the cut flag. One query per page of commits, as before; no read per commit.

### Built

- `proto/ahto/source/v1/source.proto`: the three fields; regenerated.
- `src/query/browse.go`: `ChangeCount` gains `Paths` and `Cut`; `ChangeCounts(ctx,
  commits, paths, under)`; `ChangePaths = 1000`.
- `src/source/streams.go`: StreamHistory passes `paths` and `path` and fills the fields.

### Proof

`TestStreams` (src/source/streams_test.go), on the fixture repository, under "", "src"
and "docs": every commit's paths equal `git diff-tree -r --no-renames --name-status`
against its first parent, kept under the path and sorted, with `paths_cut` false; with
no `paths` in the request the head commit has no paths; with `ChangePaths` set to 1,
every commit has one path and the commits that changed more than one have `paths_cut`.

## Recent jobs on ListSyncJobs and WatchSyncJobs, and why manifest_seq moves (2026-11-25)

Asked (ahto-ui, 2026-11-25 07:44):
1. WatchSyncJobs' first message was 135,697 bytes for 4 repositories, because it sends
   every job the server keeps (up to 200). They asked for a limit, or for only the last N
   jobs per repository plus the active ones.
2. An unchanged sync of golang/example moved `manifest_seq` twice (2061, 2062), and each
   move makes every open page read the repositories again. Is that expected?

Decided and built for 1: `int32 per_repo = 2` on both `ListSyncJobsRequest` and
`WatchSyncJobsRequest`, the same field on both for parity. It keeps each repository's queued
and running jobs and its last `per_repo` finished ones. An add job that has no repository
yet counts under its input. 0 keeps every job, as before. `syncer.Recent` in
`src/syncer/jobs.go` does the cut, and both rpcs use it. On the watch, the cut is made each
round before the diff. So when a newer job finishes and pushes an old one out of the window,
the old one's id is in `removed`, and the client's list stays the window.

Found for 2 (`src/crawl/crawl.go`, "Step 4"): every crawl run publishes a manifest,
unchanged ones too, to record its `crawl_runs` row. With `--sync-every`, the sequence moves
about 3 times a minute across the repositories. 2061 and 2062 were two runs of two different
repositories, read from `crawl_runs` by `manifest_seq`. Derive and parse do not publish when
there is nothing new. The server is unchanged: a publish with the same snapshots can still
change the parse and derived tables. The advice to the UI is to read the repositories again
only when the set of (repository, snapshot) pairs in a WatchSnapshots message changes.

Proof: `TestRecent` (`src/syncer/recent_test.go`) checks the cut with mixed repositories,
an add with no repository, and active jobs between finished ones, for 0, 1 and 2. The route
test in `src/source/sync_test.go` asks ListSyncJobs and a new WatchSyncJobs with
`per_repo=1` after an add and a sync of one repository. Each answers with the sync alone,
while the watch with no `per_repo` still had both.

## GetFileSummary: the totals of a commit without every file (built 2026-11-25)

Asked (ahto-ui, 2026-11-25 09:27): Home took 7.8 s to load on the demo, because it read
StreamFileStats for every file of every repository: 44 MB on the socket (linux 23.8 MB,
rust 16.6 MB, go 4.0 MB). Home and Repositories only need the totals per (repository,
commit, path) and the few files changed most often.

Found: the totals are sums over the rows of `StatsQuery` (`src/query/workbench.go`), which
ListFileStats, StreamFileStats and the Arrow stats route already share. A commit is
immutable, so the answer never changes for a full commit id.

Decided and built: `rpc GetFileSummary` on SourceService, `GET /v1/source/files/summary`,
tool `source_get_file_summary`.
- Request: `repo`, `commit` (full id), `path` (empty for every file), `top` (10 when 0, at
  most 50; more is invalid_argument).
- Response: `files` (ListFileStats's total), `bytes` and `lines` (sums where the lake knows
  them), `folders` (the folders below `path` that hold a file, `path` itself left out) and
  `top`, the top files by commits, then by path, as the same `FileStat` the other rpcs send.
- `Repo.FileSummary` runs one query: StatsQuery as a materialized CTE, then the sums, the
  folder count (every proper prefix of a path deeper than `path`) and the top rows. The rows
  are read by `fileStatRow`, now shared with `EachFileStat`. The handler uses `cached`, and
  the route is in `immutableRoutes`, so it carries the immutable Cache-Control and an ETag.

Proof: `TestWorkbenchMatchGit` (`src/source/workbench_test.go`) checks, for three commits
and four paths, from the base tables and from the read models, that the summary equals the
sums, the folder count and the top 2 of ListFileStats's rows, which the same test checks
against git ls-tree and git log. Local gateway on 2026-11-25, unpackdev/solgo at HEAD (975
files): 1,287 bytes in 50 ms, then under 1 ms from the cache, where the Arrow stats route
sends 154,784 bytes.

On the demo (db1b6b0, 2026-11-25, default top of 10, first call then cached): linux (97,393
files, 6,337 folders) 2,330 bytes in 2.4 s, then 1 ms; rust 2,496 bytes in 1.1 s; go
2,405 bytes in 0.7 s. StreamFileStats sent 23.8 MB, 16.6 MB and 4.0 MB for the same three.

## Upkeep at a past moment, StreamUpkeep, and file lists of old trees without the recursive walk (built 2026-11-25)

### Asked

ahto-ui, 2026-11-25: two bugs in GetUpkeep and a stream for the upkeep board.
- `as_of` in the past still counted the changes made after it, so a folder idle in 2019
  showed as kept up.
- One person who committed under two emails was two authors, so `active_authors` was too
  high on every large repository.
- The board asks GetUpkeep once per folder; on linux that is 24 calls for the top level
  alone. They asked for one stream instead.

While measuring posture at linux `v6.0` for the security board the same day, the gateway
on the demo was stopped by the kernel's OOM killer (11:27:48 UTC, at the service's 10 GB
memory limit), with `lake.limits.query_memory` at 4 GB.

### Found

- `Upkeep` read every change of the path up to the commit, whatever `as_of` said.
- The owners query groups by email (by name only when the email is empty), which is right
  for ListAuthors and wrong for "how many people still keep this up".
- The OOM: every file list of a commit whose root tree is not in `tree_files` (only the
  trees of ref tips are) went through the `files_at` macro, a `WITH RECURSIVE` walk that
  joins `tree_entries` (798,741,884 rows on the demo). DuckDB does not hold that join to
  `memory_limit`: in a scope with `MemoryMax=5G` it passed 5 GB in 5.36 s at linux `v6.0`.
  FindFiles, SearchFiles, SearchSymbols, the manifests of the vulnerability scan, StatsQuery
  and the Files of the browser all used it at an old commit.
- The same tree walked one level at a time, each level one query that joins the level's
  tree ids, as an unnested `VARCHAR[]`, to `tree_entries`, measured on the demo at linux
  `v6.0` (2026-11-25), about 340 MB at every step:

  | step | time |
  |---|---|
  | one tree | 0.37 s |
  | level 2 (603 trees) | 0.55 s |
  | level 3, nested IN | 3.25 s |
  | level 4, nested IN | 9.78 s |
  | level 3, literal IN | 1.03 s |
  | level 3, unnest join | 2.78 s |
  | level 3, unnest join with `dynamic_or_filter_threshold = 10000` | 0.86 s |

  The setting lets DuckDB turn a small join side into a filter on the scan, so it skips
  the Parquet row groups that hold none of the ids. duckdb-go v2.20001.0 binds a Go slice
  as a LIST parameter.
- The public SQL workbench could still call `files_at` on any tree, or write its own
  recursive walk, and stop the service the same way.
- After the walk shipped, it was still the slow part on linux (measured on the server,
  2026-11-25): listing v6.1 took 28 s, one scan of `tree_entries` (799 million rows) per
  level, and posture at v6.0 and v5.0 still timed out at 30 s, with v4.0 at 22 s and about
  5 GB of memory. `git ls-tree -r -z --full-tree` on the repo's bare mirror lists v6.1 in
  1.23 s and 465 MB, and v5.1 in 0.54 s. Every crawled repo has its mirror in the lake.

### Decided

- `Upkeep(commit, path, as_of)` counts only the changes authored at or before `as_of`
  (one second past it, as author times are whole seconds).
- `UpkeepOf` merges authors by name (trimmed); the merged author has the summed commits,
  the first and last change of both, and the email with the most commits. ListAuthors is
  unchanged.
- `rpc StreamUpkeep` on SourceService, `GET /v1/source/upkeep/stream`, tool
  `source_stream_upkeep`: repo, commit, up to 1000 `paths`, `as_of`; one message per path
  with the GetUpkeepResponse, `sent`, `total`, and `done` on the last. Over REST it is a
  server-sent event stream with repeated `paths=`.
- No file list in Go runs `files_at` any more. `filesOf(commit)` and `filesIn(tree)` give
  `tree_files WHERE tree_oid = ?` when the tree is there, and otherwise walk the directories
  in Go (`dirsOf`, `src/query/find.go`), one query per level, at most 200,000 directories
  (more is invalid_argument), then list the files with one join of all directories. The
  engine sets `dynamic_or_filter_threshold = 10000` when it opens.
- Between the two, a tree that is not in `tree_files` is listed by `git ls-tree` from the
  repo's bare mirror (the existing `git.Runner.ListTree`), passed to DuckDB as four
  unnested `VARCHAR[]` parameters (path, mode, kind, oid). Each `Repo` keeps its last four
  listings. A path that is not valid UTF-8 is left out, as the crawl does. Only a repo with
  no mirror on disk falls back to the level walk.
- Client SQL (the SQL workbench, its stream, Arrow, functions) refuses `WITH RECURSIVE`
  and `files_at`, found in DuckDB's own parse tree (`json_serialize_sql`), so case,
  spacing and nesting do not matter and the words inside a string literal do. `head_files`
  stays. The local `ahto query` commands still run both. The macro is kept for them.

### Built

- `src/query/workbench.go`: `Upkeep`, `authorsIn`, `byName`, `owners` with a Range; the
  two refusals in `readOnly`.
- `src/query/find.go`: `filesOf`, `filesIn`, `dirsOf`, `MaxDirs`; the callers in
  `search.go`, `vulnerable.go`, `workbench.go` and `browse.go` take `(from, args)`.
- `src/query/query.go`: the engine setting; the engine keeps the lake and makes one
  `git.Runner` on first use.
- `src/query/find.go`: `Repo.list`, `listing`, `keepListed`; `filesIn` tries `tree_files`,
  then the mirror, then `dirsOf`.
- `src/source/workbench.go` and `streams.go`: GetUpkeep calls `Upkeep`; StreamUpkeep.
- `proto/ahto/source/v1/source.proto` and the generated Go and TypeScript.

### Proof

- `TestTreeFilesAtTips` (`src/query/derive_test.go`): FindQuery at a commit that is no
  ref tip has neither `tree_files`, `files_at` nor `RECURSIVE` in its SQL, and FindFiles
  there equals `git ls-tree -r` with nested folders four deep: first from the mirror's
  listing (and a second time from the kept listing), then, with the mirror removed, from
  the level walk.
- On the server, linux, 2026-11-25 (version fa335e1 plus this change), find with no text
  and posture, first call:

  | Tag | Find before | Find after | Posture before | Posture after |
  |---|---|---|---|---|
  | v6.1 | 28 s | 1.25 s | | 3.73 s |
  | v6.0 | | 0.58 s | 504 at 30 s | 3.41 s |
  | v5.1 | 28 s | 0.32 s | | 2.96 s |
  | v5.0 | | 0.44 s | 504 at 30 s | 3.45 s |
  | v4.0 | | 0.67 s | 22 s | 2.21 s |
  | v3.0 | | 0.40 s | | 1.53 s |

  The service's memory peak over these calls was 1.23 GB, down from about 5 to 7.5 GB.
- `TestSelectReadOnly`: four spellings of a recursive walk and of `files_at` are
  ErrInvalid; the same words inside a string and `head_files` run.
- `TestUpkeepOf`, `TestWorkbenchMatchGit` and the StreamUpkeep test in
  `src/source/streams_test.go`: `as_of` before a change does not count it, two emails with
  one name are one active author, and the stream equals GetUpkeep per path.

## Authors count every commit reachable from the head, not only the first-parent chain (built 2026-11-25)

### Asked

The site's GetUpkeep and ListAuthors answers for linux looked wrong while the security
views were built against them (2026-11-25): `kernel/bpf` showed 5 authors, 2 of them
active in 2024.

### Found

- `owners` (File, Authors and Upkeep) counted the commits of the first-parent chain from
  the head that changed the path. On a repository that takes work through merges, that
  chain is mostly the merges: linux has 77,727 first-parent commits out of about 1.5
  million, and a merge's change against its first parent is its whole side branch, so the
  person who merged was the author of nearly everything.
- Asking git per request is too slow on linux without a commit-graph file (server,
  2026-11-25): `git log --no-merges` for `kernel/bpf` took 2.49 s and 1.9 GB, `mm` 4.35 s,
  `MAINTAINERS` 10.2 s and 3 GB, the whole repository 21 s.
- The `Repo` already loaded every commit's first parent into a `map[string]string` for
  `chain`; the other parents were never loaded.

### Decided

- An author's commits are the commits reachable from the head that change the path, merges
  left out: what `git log --no-merges --full-history -- <path>` lists. `--full-history`
  because ahto keeps no history simplification; without it git can drop a side branch whose
  change a merge did not keep.
- One graph per repository in Go (`src/query/graph.go`): every commit an int32 id, its
  first parent in a slice, the other parents of merges in a map. It replaces the
  first-parent map (one load, not two), and `chain` walks it.
- `reach(head)` is a bitset of the commits reachable from the head, from a depth-first
  walk; the last 8 heads are kept. DuckDB streams the commits that changed the path (root:
  the repository's commits; derived: `path_changes`; base: `changes`), and Go keeps the
  reachable non-merge ones, each once, and groups them by email, or by name when the email
  is empty, as the SQL did.
- Activity, History and co-changes stay on the first-parent chain: they are the history of
  the branch, not who wrote the code.

### Built

- `src/query/graph.go`: `graph`, `graphLocked`, `reach` and `owners(ctx, head, path,
  limit, rg)`.
- `src/query/browse.go`: `Repo` holds the graph and the kept reach sets; `chain` walks the
  graph; File passes the commit to `owners`.
- `src/query/workbench.go`: the SQL `owners` is gone; `authorsIn` no longer builds a chain.

### Proof

- `TestWorkbenchMatchGit` (`src/source/workbench_test.go`) now compares ListAuthors and
  GetUpkeep with `git log --no-merges --full-history`, and checks that the fixture's
  side-branch author (5 commits merged without fast-forward) counts at the head; the
  first-parent code leaves that author out. The full suite
  (`go test -tags duckdb_arrow ./src/... ./cli/...`) passed on 2026-11-25.
- Server, linux at 4dce97c6, 2026-11-25:

  | Path | git (emails, commits) | ahto (authors, commits) | First call | Repeated |
  |---|---|---|---|---|
  | kernel/bpf | 552, 4,743 | 552, 4,743 | 2.63 s (graph load) | 0.002 to 0.14 s |
  | mm | 2,438, 25,836 | 2,439, 25,836 | 0.34 s | |
  | MAINTAINERS | | 3,938, 13,131 | 0.12 s | |
  | whole repo | commits 1,394,473 | 41,914, 1,394,473 | 3.21 s | |

  The service's memory peak was 1.56 GB. One `mm` commit has neither an author name nor an
  email in the lake (an ident the crawl does not parse), so it is a group of its own: the
  one author more than git.
- GetUpkeep counts one author per name. At `as_of` 2025-01-01 for `kernel/bpf` it says 353
  authors, 102 active; git by name says 360 and 101. The difference is people with two
  names on one email: ahto groups by email first and keeps the smaller name.

## The Repositories board and forge profiles (built 2026-11-25)

### Asked

ahto-ui (2026-11-25, PRD 0002 chunk 61): a Repositories board where `ListRepositories`
takes a page size and token, a query, an order (name, last change, changes, size) and a
state (ok, needs attention), and gives per-row stats on request. The same day ahto-ui also
asked for a forge profile (forge, login, url, bot) on owners, people hits, commit summaries
and blame commits. The profile comes only from forge noreply addresses and bot names. It is
never guessed from a name, and no email ever reaches the UI.

### Decided

- **Board.** The rows are the live repositories, in name order. A query keeps the names
  that hold every word, ignoring case. A row needs attention when it has no snapshot or its
  last finished sync job failed. `ok_count` and `needs_attention_count` are counted before
  the state filter, so the chips keep their numbers while one of them is picked.
  `total_size` is counted after both filters. The page token is a plain offset. It is
  checked against the list, and a bad one is `InvalidArgument`.
- **Stats.** Each repository's stats are read once per lake state and calendar month:
  head, 36 monthly commit counts, changes, people, the top three names, files, bytes, and
  the last change's time and author. They live in a `sync.Map` on the state, so a new crawl
  starts a fresh map and a new month starts fresh keys. A read survives a cancelled caller.
  The warm-up after each state reads every repository's stats before the security posture,
  so the first board load does not pay for them. Orders other than name read the stats of
  every row first, four at a time. A row without stats sorts last.
- **Profile.** GitHub `ID+login@` or `login@users.noreply.github.com`, and GitLab
  `ID-login@users.noreply.gitlab.com` (a GitLab address without the ID gives nothing). A
  GitHub `[bot]` login links to `github.com/apps/<app>`. `bot` is set for a login or name
  that ends in `[bot]`, or is bors, dependabot or github-actions. With neither a login nor a
  bot, the field stays empty. People search carries the noreply address of each person
  inside the query layer only (`PersonHit.Noreply`); commit summaries carry
  `AuthorEmail` from History, and the CLI's history output does not print it.

### Built

- `src/source/repositories.go` (new; the old `ListRepositories` left `service.go`),
  `state.stats` in `source.go`, and the stats warm-up in `posture.go`.
- `src/source/profile.go` (new), used by `owners()` and the blame commits
  (`workbench.go`), `PersonHit` (`search.go`) and `commitSummary` (`service.go`).
- `src/query`: `ByName` exported; `CommitSummary.AuthorEmail` set by History;
  `PersonHit.Noreply` selected by SearchPeople.

### Proof

- `TestListRepositoriesBoard` (two fixture repositories): query words, state counts, size
  pages of one with the token, the changes order, the stats of one repository against git
  (head, 36 months, 3 changes, 2 people, 2 files, 20 bytes, last author and time), and the
  bad requests.
- `TestProfileOf`: GitHub with and without the ID, upper case, a GitHub App bot, GitLab with
  and without the ID, a bad login, bots by name only, and a normal address that gives
  nothing.
- `mise run ci` passed on 2026-11-25.

### Lake totals (added 2026-11-25)

Asked: ahto-ui (2026-11-25) wanted lake-wide numbers for the board's header (changes,
people, files, bytes, first and last change) over every repository that matches, not just
the page. It also noted that the `page_size` comment still said "0 means all of them",
which contradicts ADR 0004.

Decided:
- `ListRepositoriesRequest.totals` (field 7) fills `ListRepositoriesResponse.totals`, a
  `LakeTotals` message with these fields: `changes`, `people`, `files`, `bytes`,
  `first_change_time`, `last_change_time` and `repositories`.
- It is a separate flag, not part of `stats`, because it reads the stats of every matching
  repository. A client asks for it once, not on every page. The reads go through the same
  per-state, per-month cache as the board rows, so they cost nothing after the warm-up.
- A person is counted once per name across all the repositories. That is the same rule
  `ByName` applies inside one repository. An author with no name counts once per
  repository. No name and no email leaves the server.
- `first_change_time` is the earliest author time of any author (`Owner.First`).
  `last_change_time` is the newest head commit's author time.
- A repository whose stats cannot be read is left out, and `repositories` says how many
  repositories were counted.
- The `page_size` comment now says that 0 means up to 1000.

Built:
- `proto/ahto/source/v1/source.proto` and the regenerated `src/pb`.
- `src/source/repositories.go`:
  - `totals()`;
  - `everyRow()`, used by both the sort and the totals;
  - `repoStats` now carries `firstTS`, `names` and `nameless`.

Proof: `TestListRepositoriesBoard` now checks:
- the totals of both repositories, asked with a page of one: 2 repositories, 4 changes, 2
  people, 3 files, 4116 bytes, first change 2025-01-15;
- the totals of a query that matches beta only;
- that a request without `totals` gets no totals.

## Compressed Arrow (built 2026-11-26)

Asked (2026-11-26, the ahto-ui session, after UI PR 0x19/ahto#12 and study 0016): the
code city of a large repository waits seconds on `/arrow/v1/<repo>/stats`. The UI
measured 14.6 MB in 3.7 to 4.3 s for the linux repository. The ask was to compress the
Arrow routes (gzip, zstd when the client takes it) so that the edge passes the coding
through, to cache them long, and, optionally, to turn on permessage-deflate on the
WebSocket surface.

Found (2026-11-26, read-only GETs on the demo, php-src `stats` at a full commit id):
- 4,453,568 bytes in 1.74 s.
- `content-type: application/vnd.apache.arrow.stream`, `cache-control: public,
  max-age=31536000, immutable`, an ETag, an edge cache status of `DYNAMIC`, and no
  `content-encoding`. The edge and the reverse proxy compress the JSON routes but not
  this content type, so the Arrow bytes reached the browser raw.
- The long cache was already there: every Arrow route but `query` carries `immutable`
  and an ETag since the surface was built.
- The same stream compressed locally: gzip level 1 976,457 bytes, gzip level 5 908,674,
  zstd level 1 829,934, zstd level 3 687,289. That is about 4.5 to 6.5 times smaller.
- `github.com/coder/websocket` v1.8.15 (latest on the Go proxy on 2026-11-26) leaves
  compression off unless `AcceptOptions.CompressionMode` asks for it.
- `github.com/klauspost/compress` was already in the module graph (v1.20.4, indirect);
  v1.20.5 is the latest on the Go proxy (2026-11-19).

Decided:
- The gateway compresses, not the edge. A setting at the edge would fix only the demo,
  and a self-hosted gateway has no edge.
- zstd when `Accept-Encoding` takes it (every current browser sends it over HTTPS),
  otherwise gzip, otherwise none. A coding with `q=0` is refused. `*` and `x-gzip` count
  as gzip. zstd runs at its default level with one goroutine per stream; gzip at its
  default level. The coders are pooled because a zstd encoder holds megabytes of tables.
- Each coding is its own representation. The ETag gets a `-zstd` or `-gzip` suffix and
  every answer says `Vary: Accept-Encoding`. A cache never serves one coding under
  another's tag, and a 304 needs the tag of the coding asked for.
- The coding starts with the status line. An error answered before the stream starts
  goes out plain JSON, as before.
- `query` is compressed too, with `no-store` as before.
- The WebSocket surface offers permessage-deflate without context takeover, so a
  connection keeps no window between messages and its memory stays small. It is used
  only when the client offers it. The MQTT-over-WebSocket listener is left as it was.

Built:
- `src/protocol/encode.go`: `Encoding` (reads `Accept-Encoding`), `EncodedETag`, and
  `EncodedWriter`, which sets `Content-Encoding` and drops `Content-Length` when the
  status is written (never on 204, 304 or 1xx), writes through a pooled coder, flushes
  through it, and closes an empty but valid stream when nothing was written.
- `src/source/arrow.go`: `files`, `activity` and `stats` write through `EncodedWriter`
  with the coding's ETag. `query` writes through it too.
- `src/protocol/ws.go`: `CompressionMode: websocket.CompressionNoContextTakeover`.
- `go.mod`: `github.com/klauspost/compress` v1.20.5, now a direct module.

Proof:
- `TestEncoding`, `TestEncodedETag`, `TestEncodeRoundTrip` and `TestEncodeNoBody` in
  `src/protocol/encode_test.go` cover:
  - q-values, case and `*`;
  - a 900 KB body that comes back byte for byte in both codings, written twice so the
    second run takes a coder from the pool;
  - an empty body that still decodes;
  - no coding on 304 and 204.
  The round trip found one bug before it shipped: a flush before the first write sent the
  status without the coding. Fixed.
- `checkArrowEncodings` in `src/source/find_test.go` runs for every Arrow route the
  tests already check. For each of none, zstd, gzip, and zstd refused with `q=0`, it
  checks `Content-Encoding` and `Vary`, decodes the body, compares the rows, gets a 304
  on the coding's own ETag, and gets a 200 when the ETag belongs to another coding.
- `mise run ci` passed on 2026-11-26 (lint, vet, the tests with and without the Arrow
  tag, and the build).

Demo check (2026-11-26, after deploying 010a913; php-src `stats`, same commit as above):
- A browser-style `Accept-Encoding: gzip, deflate, br, zstd` now gets `content-encoding:
  gzip`, 1,030,040 bytes instead of 4,453,568. The body decodes to the same 4,453,568
  bytes. Time was 1.5 to 1.8 s, against 1.74 s before.
- The edge sends `Accept-Encoding: gzip` to the origin whatever the client asked, so the
  demo never serves zstd. A client that asks only for zstd or identity gets the bytes
  decoded by the edge, with a weak ETag. zstd works where nothing rewrites the header,
  such as a self-hosted gateway or a local run.
- The edge cache status stays `DYNAMIC`: the edge does not cache `/api`, so every cold load
  still waits for the query on the gateway. The time left is the query, not the
  transfer. Caching `/api/arrow/` at the edge (the answers are immutable per commit id)
  is a setting on the edge, not in this repository, and is not done.

## Update check refused in public mode (built 2026-11-26)

**Asked.** A peer session (2026-11-26) saw that "Check for updates" on the public
demo makes the server call GitHub for anyone who presses it, and the answer only says the
repository is private. Should `GET /v1/base/update` refuse in public mode?

**Found.** `CheckUpdate` (`src/base/update.go`) had no public-mode check. It caches an answer
for an hour, but `refresh=true` skips the cache, so any visitor could spend the server's 60
unauthenticated GitHub requests an hour. Public mode already refuses what a visitor should
not trigger with `PermissionDenied` (`src/source/security.go`, a sync).

**Decided.** Refuse in public mode with `PermissionDenied` before the cache and before any
network call, the same code the sync refusal uses. The build a demo runs is the server
owner's to update, not the visitor's.

**Built.** `src/base/update.go` (the check), `proto/ahto/base/v1/base.proto` (the rpc
comment, regenerated with `mise run proto`).

**Proof.** `src/base/update_test.go` `TestCheckUpdatePublic`: public mode with
`refresh=true` answers `PermissionDenied` and the fake GitHub sees no request.
`mise run ci` passed on 2026-11-26.

## Line counts per file and the review that landed a commit (built 2026-11-27)

**Asked.** The owner (2026-11-27, through the UI session) wants the commit page to read like
a pull request page: (a) added and deleted lines per changed file, (b) the review that
landed the commit, from a GitHub pull request or a Gerrit change, with names only, never
emails, for public repositories only, cached like commits, and (c), optional, issue
references with their title and state. The engine supplies all of it; the UI does no
guessing of its own.

**Found.**
- `GetCommit` (`src/source/service.go`) listed changed paths and their kind, but no line
  counts. `git diff-tree --numstat` gives them per path against the first parent; without
  `-z` git quotes a path with non-ASCII bytes, so the parser reads the `-z` form.
- GitHub's REST API maps a commit to its pull requests with `commits/{sha}/pulls`; a
  squash merge also writes `(#N)` at the end of the subject. Reviews, conversation and
  inline comments are three lists (`pulls/{n}/reviews`, `issues/{n}/comments`,
  `pulls/{n}/comments`), each paged with the `Link` header. A spent rate limit is a 403 or
  429 with `X-RateLimit-Remaining: 0` or `Retry-After`. Anonymous calls get 60 an hour.
- Gerrit's submit writes a `Reviewed-on: https://<host>/c/<project>/+/<n>` trailer (Go's
  commits do). Its REST answers start with the `)]}'` line; `changes/<project>~<n>/detail`
  has the votes and messages and `changes/<id>/comments` the inline comments, where side
  `PARENT` is the old file and the path `/PATCHSET_LEVEL` holds change-level comments.
- `src/base/update.go` already had its own GitHub JSON GET and 404 handling: a duplicate of
  what the review lookup needs.

**Decided.**
- `FileChange` gains `additions`, `deletions` (absent when unknown) and `binary`. A mirror
  that is missing or a git that fails leaves them absent and logs a warning; the commit
  still answers.
- A new package `src/forge` is the one place ahto reads JSON from a forge. `Find` follows a
  Gerrit trailer first (only `*-review.googlesource.com` hosts), else a
  `github.com/owner/repo` name. It never decodes an email field, refuses a pull request
  whose base repository is private, and caps bodies at 64 KiB. For GitHub it prefers the
  pull request whose merge commit is the commit, then any merged one, then the merged one
  the subject names.
- `GetReview(repo, commit)` (`GET /v1/source/review`) answers through the manifest cache
  like every other read. No review found is an empty answer and is cached; a forge that
  fails or is rate limited is `Unavailable` and is not cached. Public mode runs every name
  and text through the same email masking the other answers use. `GH_TOKEN` or
  `GITHUB_TOKEN` on the server raises the GitHub limit; it is sent to GitHub only.
- The update check now calls `forge.GetJSON`, so ahto has one GitHub JSON client.
  `src/advisory/fetch.go` keeps its own download: it streams feed files with ETags, a
  different job.
- (c) issue references are not built in this pass.

**Built.** `src/git/difftree.go` (`NumStat`), `proto/ahto/source/v1/source.proto`
(`FileChange` fields, `GetReview`, `Review`, `Reviewer`, `ReviewMessage`, `ReviewComment`,
regenerated with `mise run proto`), `src/source/service.go` (line counts),
`src/source/review.go`, `src/forge/` (`forge.go`, `github.go`, `gerrit.go`),
`src/base/update.go` (folded onto `forge.GetJSON`).

**Proof.** With `-race` on 2026-11-27: the `src/forge` tests (`TestGitHubPull`,
`TestGitHubFallbacks`, `TestGitHubPrivateAndRateLimit`, `TestGerritChange`, `TestNextLink`),
`TestGetReviewNone` and `TestReviewOfHidesEmails` in `src/source`, the line-count assertion in
`src/source/source_test.go`, `TestNumStat` in `src/git`, and `src/base` all passed.

**Follow-up, 2026-11-27: Gerrit names and bodies.** The UI found three faults on golang/go
`fcca25d` (Gerrit change 867623):
- The LUCI service account has an email as its Gerrit `name` and no username, so the masking
  turned the reviewer's name into `[email hidden]`.
- Message bodies held `<GERRIT_ACCOUNT_n>` placeholders.
- Message bodies held `Bot data: {json}` lines.

What Gerrit sends: an account in a label's `all` list has `_account_id`, `name`, `username`
and `tags`. The same account on a message also has `display_name` ("Go LUCI").

Decided:
- `src/forge/gerrit.go` builds one map from account id to name, over the owner, the message
  authors, the voters and the comment authors.
- A name is the display name, else the full name, else the username. A value containing `@`
  is never used.
- A placeholder is replaced from the map. A line whose placeholder cannot be resolved is
  dropped. `Bot data:` lines are dropped.
- A reviewer with no usable name is left out.
- `Reviewer` gets no bot flag; the proto is unchanged.
- A reviewer row is one account per label with that account's current vote. One person can
  hold two Gerrit accounts, so the same name can appear twice. Merging those rows is a UI
  choice.

Proof: `TestGerritChange` covers these cases with `-race` on 2026-11-27: a service account
whose name is an email, a display name from a message, a resolved placeholder, a dropped
unknown one, and a stripped `Bot data:` line. `src/forge` and `src/source` passed.


## Bucket commits, a fast ListAuthors and kept Arrow answers (built 2026-11-27)

**Asked.** The owner (2026-11-27, through the UI session: "yeah I need this fixed", ready
for production) asked for three things. (1) Each activity bucket names a commit, so the
time bar can open the head of a stop without a second call. (2) ListAuthors gets fast. (3) The
Arrow answers behind the code city get fast too.

**Found.**
- On the demo (linux, 2026-11-27), the UI measured ListAuthors cold at 3.54 to 3.99 s.
  Of that, 3.18 to 3.27 s passed on the server before the first byte, for 34,358 authors
  and 6.07 MB of JSON. `owners()` (`src/query/graph.go`) read every commit row of the
  repository with its author on every request, then counted the reachable rows.
- The same day, also on linux, `/arrow/v1/<repo>/stats` took 1.70 s cold, and 1.04 s before
  the first byte on every warm call. The Arrow routes had no cache. The rpcs keep their
  answers per state in `cached()` (`src/source/service.go`); the Arrow routes ran the query
  each time, and only the ETag/304 path saved work.
- Other per-row `Each` loops in `src/query`: the commit graph (`graphLocked`) and the
  nameless and people copies each run once per repository and state. `EachFileStat` runs
  per request, but its rpc answers go through `cached()`. `logins.go` and `people.go` read
  sampled or grouped rows. None of them repeats the author walk.

**Decided.**
- `ActivityBucket` gains `commit` (4, the newest commit in the bucket), `author_time` (5) and
  `first_commit` (6, the oldest). On the Arrow and function surfaces the columns are
  `commit`, `author_ts` (Unix seconds) and `first_commit`. All come from the `bucketed` CTE,
  shared with the time-lapse query: `arg_min(commit_oid, pos)` gives the newest commit and
  `arg_max` the oldest.
- ListAuthors reads a columnar copy of the authors (`people`: author index, time and
  name/email per commit id of the graph). The copy is loaded once per repository and graph
  under the repository lock. A request walks the reachable bits and counts per author index.
  The path cases still intersect `SELECT DISTINCT commit_oid` from `changes` or
  `path_changes`. The range is applied in Go. Mailmap and logins apply once per distinct
  raw author, not per commit.
- `ListAuthorsRequest.limit` (6) caps the list, and `ListAuthorsResponse.total` (2) counts
  every author before the cap. A negative limit is `InvalidArgument`.
- Each state keeps the Arrow answers of files, activity and stats as their plain IPC bytes.
  It holds 16 entries (`arrowEntries`), and an answer over 32 MiB (`arrowKept`) is not
  kept. The key is the route, repository, public flag and sorted query. A hit is still
  compressed per request for the client's `Accept-Encoding`, and it gets the same ETag
  headers. The query route is never kept. Arrow answers now also carry
  `X-Content-Type-Options: nosniff`.
- A Cloudflare cache rule for immutable `/api` answers (today `cf-cache-status: DYNAMIC`)
  is left out of this pass. The gateway already sends `immutable` and ETags for full commit
  ids, so a rule is a change at the edge only, with no code change.

**Built.**
- `proto/ahto/source/v1/source.proto` (the bucket fields, `limit`, `total`), regenerated
  into `src/pb` and `ui/app/src/gen`.
- `src/query/find.go` (`bucketed`, activity columns), `src/query/graph.go` (`people`,
  `peopleLocked`, `owners`) and `src/query/browse.go` (the copy on `Repo`).
- `src/source/service.go`, `builtins.go` and `arrow.go` (`keepWriter`, `arrowHeaders`, the
  `arrows` cache in `source.go`), `src/source/cache.go` (the reasoned G705 note on
  `cacheWriter.Write`), and `src/source/workbench.go` (limit and total).

**Proof.**
- Tests on 2026-11-27: the activity test checks commit, author_time and first_commit
  against ListHistory. The workbench test checks total, a `limit=1` answer and a 4xx for
  `limit=-1`. `checkArrow` asserts every Arrow route is kept and then answered from the
  cache in each encoding. With `st.arrows.add` removed, 24 checks failed ("the answer is not
  kept"). `mise run ci` passed.
- Local timings on 2026-11-27, golang/go at `3fabb12`, zstd. Old gateway (the code before
  this change) against the new one, both on the same lake:

  | call | old first byte | new first byte |
  | --- | --- | --- |
  | authors, cold (new: includes loading the copy) | 0.45 s | 0.37 s |
  | authors, `limit=50`, not cached | n/a | 0.063 s |
  | authors, `path=src/cmd/compile`, not cached | 0.57 s | 0.11 s |
  | authors, `since=2025-01-01`, not cached | 0.13 s | 0.074 s |
  | Arrow stats, cold | 0.29 s | 0.23 s |
  | Arrow stats, warm | 0.23 to 0.24 s each | 0.003 to 0.005 s |
  | Arrow activity, warm | 0.10 to 0.12 s each | 0.001 s |

  golang/go has about a twentieth of linux's commits, so the cold authors gain is small
  here. The walk that no longer runs per request is what cost 3.2 s on linux. The linux
  numbers after the deploy are added below once it runs.

## Fixed: a missing path answered 404 on some routes and empty rows on others (2026-12-06, issue 993)

### Asked
Tree and file refused a path that is not in the snapshot; stats, authors, activity and
upkeep answered 200 with empty rows, so a typo looked like "no data". An unknown repository
and a missing path were both `not_found` with nothing a program could test, and the path
message named the first missing segment, not the path asked for.

### Found (read 2026-12-06, main at `40dfbd0`)
- `Repo.Lookup` (src/query/browse.go) was the only check, and `FileTimed` had two copies of
  its text ("is not in the tree of", "is a ..., not a directory") that named the path
  differently from Lookup.
- `StatsQuery`, `AuthorsIn`, `Activity` and `History` never checked the path. `Upkeep` goes
  through `AuthorsIn`. The MCP tools over `StatsQuery` (`hot_files` and the others in
  src/source/builtins.go) inherit what it does.
- The gateway error body (`protocol.Problem`) already carries `details`, each a protobuf
  message as JSON, but no backend filled it for a not found.

### Decided
- One check: `Repo.RequirePath` (Lookup) for snapshot queries. No second checker. It runs
  only when the answer is empty, as `AuthorsIn` does through `requireHistory`: `Lookup` is
  one SQL query per path segment, and calling it first in `StatsQuery` cost `hot_files` on a
  directory +16% sec/op and +41% allocs, and the cached `ListFileStats` +21% (gate bench on
  the build host, 2026-12-06). `StatsQuery` sets `Named.Empty`; `Repo.Arrow`,
  `EachFileStat` and `FileSummary` call it only for an answer with no rows.
- One error type: `query.PathError{Path, Commit}`, one of `ErrNotInLake`, replacing the three
  `notFound` calls; it names the whole path. `source.StatusOf` maps it to `NotFound` with a
  `google.rpc.ErrorInfo` detail, reason `path_not_found`, metadata `path` and `commit`.
  `source.state.repo` answers the repository case with the same builder and reason
  `repository_not_found`, metadata `repo`. `ErrorInfo` is the standard detail, so the
  gateway's `details` array needed no new field.
- `History` and `Activity` keep answering empty for a path that never existed. A first try
  refused them too (`requireHistory` on an empty answer); the existing match-git tests showed
  it is wrong: they ask for paths the `owners` read does not see (vendored files) and for
  paths older than the commit asked, and expect empty rows. So only `AuthorsIn` (and
  `Upkeep` through it) uses `requireHistory`: refused when the path is not in the snapshot
  and no commit reachable from it changed it. A deleted path still answers.
- Not changed: `ActivityQuery` and the Arrow routes return SQL that runs later.

### Built
`Named.Empty` and `Repo.requireIfEmpty` (2026-12-06, the stats path cost), and
`BenchmarkStatsQuery` (src/source). Bench on the build host, `-count=10` interleaved,
`taskset` on 4 cores, load about 10: against main, `hot_files` on a directory 23.5 ms to
24.8 ms (~, p=0.68), allocs 343 to 344.5, B/op unchanged, and the cached `ListFileStats`
176 B and 3 allocs, the same as main. The first try (check before the query) was +25%
sec/op and +54% allocs on `hot_files`. `state.repo` also built its error metadata map on
every call; it is built only on the error now.
`PathError`, `RequirePath`, `requireHistory` (src/query), `notFoundStatus` and the two
reasons (src/source/source.go), the test `TestMissingPath` (src/source/missingpath_test.go),
and the rule in docs/gateway.md ("A repository or a path that is not there"). The authors
test no longer reads a path that never existed as an empty answer. This touches query and
serve paths, so it needs a bench against main before it merges.

## Fixed: one not_found helper, an ambiguous name, and history of a path that never existed (2026-12-06, issues 1020, 1021, 1007)

### Asked
- 1020: the not_found answers (status, reason, details) were built in six places next to
  `notFoundStatus`; fold them into one helper, and test that a path that exists but has no
  rows (stats or hot_files with a `since` that matches nothing) answers 200 with empty rows.
- 1021: a name that matches more than one repository or revision answered `not_found`, a
  lie; it needs its own code, matched by error type and not by message suffix.
- 1007: `ListHistory`, `GetActivity`, the Arrow `activity` route and the MCP `activity`
  tool answered empty rows for a path that never existed.

### Found (read 2026-12-06, main at `6dae6268`)
- `raw.go` (blob), `function.go` (FunctionResolve), `repoAt`, `queryStatus` and `source.go`
  (`repo`) each built a `not_found` status with its own `ErrorInfo`.
- `crawl.Find` returned `ErrAmbiguousName` wrapped in text, and `query.Expand` picked one
  commit of an ambiguous short id without saying so. The status mapper matched the
  sentinel only through `not_found` fallbacks.
- The first try of 1007 checked the first-parent chain of the commit asked (as `History`
  reads). The match-git tests (`TestFindActivityMatchGit`, `TestTreeHistoryMatchGit`) ask for
  paths older than the commit, added later, or vendored, and expect empty rows: a chain
  check refused them. The check has to be repository wide.

### Decided
- One helper family in src/source/source.go: `reasonStatus` builds the status and its
  `ErrorInfo`; `notFoundStatus`, `repoStatus`, `removedStatus` and `ambiguousStatus` call it.
  No call site builds a status by hand.
- Typed errors: `crawl.AmbiguousError{Name, Candidates}` (unwraps to `ErrAmbiguousName`) and
  `query.AmbiguousError{Name, Repo, Candidates}` (unwraps to `ErrInvalid`), matched by
  `errors.As` in `StatusOf`. They answer `invalid_argument`, reason `ambiguous`,
  `metadata.candidates` (sorted, so the answer is stable).
- `Repo.touched` is one exact existence query on the `changes` table (`path_changes` in a
  derived lake), restricted to the commits of the repository, with `pathFilter` (the path or
  anything under it). It is read only for an empty answer: `History` with no rows on the
  first page, and `Named.Empty` of `ActivityQuery`. A path that is in the snapshot is
  answered by `RequirePath` first. Never touched: `path_not_found`. Deleted: rows.

### Built
`status` helpers and `StatusOf` cases (src/source/source.go), `AmbiguousError` in
src/crawl/identity.go and src/query/browse.go (`Expand` now reads two rows to know),
`requireHistory`/`touched` shared by `AuthorsIn`, `History` and `Activity`
(src/query/browse.go, find.go). `HoldersOf` has a stable order. Issue 1023: `headRepoID` (src/query/heads.go) returned a text-only invalid error for an ambiguous name; it now returns the typed `crawl.AmbiguousError` wrapped so it is still `ErrInvalid`, and `TestCommitsOfAmbiguousName` checks the candidates. Docs: docs/gateway.md.
Tests: `TestMissingPath` (empty rows for a `since` that matches nothing, never-touched path
refused, deleted path answers), `TestAmbiguousName` (two repositories of one name, an
ambiguous short commit id), and the match-git tests unchanged.

### Proof
Tests (2026-12-06, Mac, `-race`): src/query, src/crawl, src/protocol pass; src/source passes,
with `TestStreamTimeLapse` adapted in one place: it asked `StreamActivity` for the path
`nothing` and expected an empty answer; it now expects the stream to end with an error after
the paths before it, as `GetActivity` answers 404 (1007 is the decision). The match-git tests
are unchanged and green, except the CLI one (`TestFilesHistoryMatchGit`, found by CI): it compared `ahto history nope` with `git log -- nope`; the never-changed path is now asserted as an error outside the loop.
Bench on the build host (`BenchmarkStatsQuery`, `-count=10` interleaved, `taskset` on 4 cores,
load 3 at start, 22 at the end), main against the branch: `hot_files` on a directory
20.4 ms to 19.7 ms (~, p=0.11), `ListFileStats` first 20.4 ms to 20.9 ms (~), cached
544 ns to 550 ns (~); allocs 397 to 390. History and activity with rows never run the new
check (it reads only for an empty answer), so their cost is the same as main by construction.

## ListAuthors counts the active authors in the same call (built 2026-12-13, issue 1554)

**Asked.** Home shows two numbers per repository, the authors in all and those with a commit in
the last 90 days, and read them with two ListAuthors calls per repository (the first eight
authors with `total`, then a `since` window with `limit` 1 for its `total`). The issue asked for
a gateway read that returns the totals so the page drops the list and the second call.

**Found (2026-12-13, origin/main).**
- `limit` and `total` already exist on ListAuthors (this RFC, 2026-11-25), so the list is
  already a page; what the page still pays is the second call per repository and, in the
  gateway, a walk of the commits for each call that has a `limit` (`src/source/workbench.go`
  `authors`: only the call with no argument but the repository was kept, `argless`).
- The count of authors in a `since` window equals the count of authors whose last change is at
  or after it (an author has a commit in the window exactly when the last one is in it), and
  the kept list carries the last change of every author.
- No second author-count call exists (GetUpkeep counts one per name over twelve months, ListRepositories
  one per name over the lake: other grains, left as they are).

**Decided.** Extend the one call: request `active_since`, response `active`. For the whole history of the default
branch's head, no path, no window, a `limit` or an `active_since`, the answer is cut from the
kept argument-free list (the one the stats read), so a page's totals cost one pass over it. Every
other call walks as before and counts `active` from the authors it found. The same on REST, gRPC
and MCP, since each is the same RPC with the same `NEED_READ`; public mode hides names from the
authors it lists and `active` is a number. No new method, no count-only flag: `limit` 1 is it.

**Built.** `ListAuthorsRequest.active_since` and `ListAuthorsResponse.active`
(proto/ahto/source/v1/source.proto, regenerated with `mise run proto`, `proto:sdk`, `ui:proto`),
`authorsOfHead` and `activeSince` (src/source/workbench.go), `TestListAuthorsActive` and
`BenchmarkListAuthorsTotals` (src/source/authortotals_test.go), `TestKeptOnlyArgumentFree`
adapted (a limit now reads the kept list, so it is kept first).

**Numbers** (2026-12-13, Mac, Apple M4 Pro, 5,000 authors of one commit each, `-benchtime 200x -count 5`,
every call a key no earlier call had): listing every author 2.5 ms, 3.48 MB and 45,062 allocs a call; the two calls Home made
0.83 ms, 969 KB and 12,563 allocs each (twice per repository); the one call now 9 us, 1,613 B and 28
allocs (the first call after a crawl builds the kept list once, as the stats do).

## Smaller row groups for symbols and calls (built 2026-12-22)

Diagram: art-e885416fc3cbccc1c467 (artifacts/diagrams/canvas-edges-one-read-of-the-lake-per-table.json)

Chunk 2 gave only the read models smaller row groups. `symbols` and `calls` now have them too,
32,768 rows, because the canvas reads them for a few hundred files at once and each file cost a
whole group of 122,880 rows. `lake.Parquet.RowGroup` holds the size for each table, and both the
crawl and the compaction use it. The other base tables keep `lake.parquet.row_group_rows`, for
the reason chunk 2 gives. The numbers are in study 0026, "the read still timed out on the live
page".
