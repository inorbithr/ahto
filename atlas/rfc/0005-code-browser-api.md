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

### Not built yet

- Chunk 2: `tree_files`, `FindFiles`, `/arrow`, `GetActivity`, the Arrow build tag.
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
- The B8 cold misses above.
