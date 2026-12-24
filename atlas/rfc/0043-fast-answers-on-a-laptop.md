---
kind: rfc
number: 43
title: "Fast answers on a laptop: one memory budget, warm answers, a shorter path"
status: proposed
date: 2026-12-02
public: false
summary: "Every MCP call should answer in microseconds when ahto has seen the question before, and in a few milliseconds when it has not, on an ordinary laptop. Today ahto has seven separate in-memory caches, each bounded by a count of entries rather than bytes, one of them never evicts, and DuckDB may take half the machine's memory. The warm number we publish (about 3 µs) is measured inside the function service, not across the MCP call. This RFC proposes one configurable memory budget shared by every answer cache, a byte-weighted lru, an end-to-end MCP benchmark, a direct in-process call path, pre-warming that replays the questions agents actually asked, answers kept on disk across restarts, and precomputed read models for the cold path."
---

# Fast answers on a laptop: one memory budget, warm answers, a shorter path

## Asked (owner, 2026-12-02)

Make ahto through MCP very fast, everywhere, and design how. It has to run on an
ordinary MacBook, so it must not take a lot of memory, and the memory it takes must be
configurable. Extend what exists rather than build a second system.

## Targets

| Path | Target | Today (2026-12-02) |
|---|---|---|
| Warm: the same question at the same commit, across the whole MCP call | under 100 µs p50, under 1 ms p99 | about 3 µs inside the function service; the whole MCP call is not measured |
| Cold: a common agent tool on a crawled repository | under 10 ms p50 | `explain_symbol` about 42 ms, `impact` about 25 ms (RFC 0042) |
| Memory for answers | a fixed budget, 256 MiB by default | not bounded in bytes |
| Memory for DuckDB | a share the owner sets | 50% of RAM by default |

## Found (code at 1577f954, read 2026-12-02)

### The path of one MCP call

```mermaid
sequenceDiagram
  participant A as Agent
  participant G as Gateway (MCP surface)
  participant P as In-process gRPC (bufconn)
  participant F as Function service
  participant C as builtinCache
  participant D as DuckDB
  A->>G: tools/call (JSON)
  G->>G: admit, authorize, claim, JSON to proto
  G->>P: NewStream, SendMsg (HTTP/2 frames, proto encode)
  P->>F: Call (proto decode)
  F->>F: resolve HEAD to a full commit id
  F->>C: get(name, repo, commit, args, version)
  alt hit
    C-->>F: answer (about 3 µs so far)
  else miss
    F->>D: SQL (tens of ms)
  end
  F-->>P: proto encode
  P-->>G: proto decode
  G-->>A: proto to JSON
```

- `src/protocol/invoke.go` (`Gateway.Invoke`) runs every surface through one in-process
  gRPC connection made by `src/inproc` on `bufconn`. A warm answer still pays HTTP/2
  framing and two proto round trips on top of the JSON work. How much is not measured.
- `src/function/service.go` resolves an empty commit to `HEAD` before the cache, so a call
  at HEAD is cached like a call at a full id (study 0031, G7).
- The run log and the MCP call log are written behind the answer (RFC 0042, chunk 1;
  `src/protocol/calllog.go` keeps the last 1,000 calls in memory).

### The caches

| Cache | Where | Bound | Value size |
|---|---|---|---|
| `lru.Cache` (the one cache type) | `src/internal/lru/lru.go` | entries | any |
| Pure built-in answers | `src/function/builtin.go` (`batchCache`, 256) | 256 entries | up to 10,000 rows each |
| Wasm function results | `src/function/cache.go` (`MemoryCache`) | **none**: released only on `Close` | Arrow batches |
| Source answers per manifest | `src/source/cache.go` (`cacheEntries`, 1,024) | 1,024 entries | whole trees and files |
| Analyses kept across manifests | `src/source/cache.go` (`keptEntries`, 256) | 256 entries | code scans, security analyses |
| Lapses, Arrow streams | `src/source/streams.go`, `src/source/arrow.go` | 16 each | streams |
| Browse memos | `src/query/browse.go` (`lookEntries`, 4,096) | entries | trees |
| Blob store | `src/cas/cas.go` | **bytes** (`MaxBytes`, 20 GiB default, on disk) | blobs |
| DuckDB | `lake.limits.query_memory` (`src/lake/settings.go`) | 50% of RAM | |

### What is missing

- **G1. Counts, not bytes.** Every answer cache is bounded by a count. 1,024 cached files
  of 1 MiB each is 1 GiB. Nobody can say how much memory ahto takes for answers.
- **G2. One cache never evicts.** The wasm `MemoryCache` grows for as long as
  `ahto serve` runs.
- **G3. No single knob.** There is no setting for answer memory at all, and the DuckDB
  default (50%) is 4 GiB on an 8 GiB MacBook.
- **G4. Warm-up covers the boards only.** `Server.warm` (`src/source/posture.go`) reads
  repository stats, security analyses and code scans on each new manifest. The agent
  tools (`explain_symbol`, `impact`, `relevant_tests`, `explain_change`) start cold after
  every sync, which is when an agent is most likely to ask.
- **G5. Answers die with the process.** A restart starts every answer cold, though a pure
  answer at a full commit id never changes.
- **G6. The warm number is not end to end.** The 3 µs figure stops at the function
  service. The gateway, the gRPC hop and JSON are outside it.
- **G7. Cold answers join at call time.** `explain_symbol` and `impact` build co-change
  pairs from commit rows on every miss (`CoChangeSQL`, RFC 0042 D9).

## Proposal

### D1. One memory budget, set next to the DuckDB limit

```yaml
lake:
  limits:
    query_memory: 25%      # DuckDB, as today; see the open question on the default
    answer_memory: 256MiB  # every in-memory answer cache together; a size or a share of RAM
    answer_disk: 2GiB      # answers kept on disk across restarts (D5); 0 is off
```

- `answer_memory` uses the parser `query_memory` already has (`memorySize`), so the same
  "4GB" or "5%" forms work.
- The budget is split in fixed shares, so one busy cache cannot starve the others and the
  split is easy to reason about: pure built-in answers 40%, source answers 35%, browse
  memos 15%, wasm results 10%.
- The gateway's status answer (`src/base`) reports each cache's bytes, entries, hits and
  misses, so the owner can see whether the budget fits.

### D2. A byte-weighted lru, the one cache type

- `src/internal/lru` gains a byte weight: `lru.NewSized[V](maxBytes int64, size func(V) int64)`.
  `Add` evicts the least recently used entries until both the count and the bytes fit.
  `New(n)` keeps working, so callers move one at a time.
- Each answer type gets a cheap size: an Arrow batch's buffer lengths, a proto's
  `proto.Size`, a file's length.
- The wasm `MemoryCache` is folded onto `lru`, which closes G2 and removes the second
  cache implementation.
- An entry larger than an eighth of its share is not cached: one huge answer must not
  flush every small one.

### D3. Measure the whole call first

- A benchmark drives `tools/call` through the real gateway and MCP server on an in-memory
  transport, for a warm and a cold `explain_symbol`, `impact` and `get_file`, and reports
  ns/op, p50, p99 and allocations. The RFC records the numbers by date.
- Profiles come from `src/perf` (CPU and allocation), which already exists for this.
- Every later chunk states its before and after on this benchmark.

### D4. A shorter in-process path

- Replace the `bufconn` hop for local services with a direct channel that implements
  `grpc.ClientConnInterface` and calls the registered handler in the same goroutine: no
  HTTP/2 frames, no encode and decode between the gateway and the service. Interceptors
  and metadata keep working, because the gateway already builds the outgoing context.
- Streams keep `bufconn` until the direct channel supports them; unary calls are the hot
  path for agents.
- Aliasing (decided 2026-12-02, built in chunk 2): the direct channel still encodes and
  decodes each message once, with grpc's own proto codec. It does not hand the gateway's
  request to the handler, or the handler's reply to the gateway. Three reasons. Shared
  memory would let a handler keep or change a message the caller still holds. The gateway
  speaks `dynamicpb` and the handlers speak generated types, so `proto.Merge` cannot copy
  between them. And going through the codec keeps UTF-8 checks, size limits and every error
  text the same as on `bufconn`. `BenchmarkDirect` in `src/inproc` measured the cost on an
  Apple M4 Pro: about 0.5 µs and 9 allocations for a 64-byte request and reply, and about
  2 µs for 9 KB. The whole direct call takes about 2 µs, against about 22 µs on `bufconn`.
- What the direct channel keeps (tested over both paths in `src/inproc/direct_test.go`):
  - unary interceptors, in order;
  - incoming metadata built from the outgoing metadata, with reserved headers dropped, and
    nothing else from the caller's context;
  - `SetHeader`, `SendHeader`, `SetTrailer` and the `Header` and `Trailer` call options;
  - deadlines and cancellation;
  - the same status codes and messages, size limits included. One exception, found
    2026-12-05 (issue #892): a deadline that expires while the call is in flight. The
    transport races it, so `bufconn` answers `DeadlineExceeded` with either "context
    deadline exceeded" or "stream terminated by RST_STREAM with error code: CANCEL"
    depending on host load. `TestDirectMatchesBufconn/deadline_expires` therefore compares
    the code only (`codeOnly` in the case table); every other case, including a deadline
    that has already passed, still compares the message exactly.
- What it does not keep: the call returns when the handler does. A handler that ignores
  its context holds the caller past the deadline. On `bufconn` the caller returns at the
  deadline and the handler runs on.
- `NewStream` always goes to `bufconn`. So do methods that were not registered through
  `Pipe.RegisterService`, and every call after `Close`.
- Only if D3 shows the warm call still above 100 µs after this: a gateway answer cache that
  keeps the encoded JSON of a read-only, pure call at a full commit id, keyed by method,
  request bytes, the caller's visibility (public or local, and the person when `Authorize`
  names one) and the backend's version. It shares the D1 budget.

### D5. Pre-warm what agents actually ask

- `Server.warm` already runs after each new manifest. After the boards, it replays the
  agent-tool calls from the call log (the last 1,000 calls, in memory) at the new head:
  the same tool, repository and arguments, one at a time, newest first, until a time cap
  (30 s by default) or the D1 share runs out. No guessing which symbols are hot: the hot
  ones are those asked for.
- A replay runs through the same `callBuiltin`, so it fills the same cache and records a
  run marked as a warm-up, not as a caller's call.
- It stops when a newer manifest arrives, as `warm` does now.

### D6. Keep answers on disk across restarts

- A pure answer at a full commit id, under a given `Version`, never changes. On a miss in
  memory, the function service looks in a disk store before running the SQL, and writes
  the answer there after running it.
- The store is a second `cas.Store` (byte-bounded, least recently used, already on disk)
  under the data directory, bounded by `answer_disk`. Answers are Arrow IPC bytes, keyed
  by the hash of the existing cache key.
- A disk hit should cost well under a millisecond. That is measured in the chunk, not
  assumed.

### D7. Cold answers from precomputed tables

- The crawl or the derive step writes the co-change pairs per snapshot into the lake, so
  `explain_symbol` and `impact` read pairs instead of building them.
- Other read models follow only where D3's cold numbers show a join is the cost.
- Target: the common agent tools under 10 ms cold on the benchmark repository.

## Memory on an ordinary laptop

| Machine | DuckDB (`query_memory`) | Answers (`answer_memory`) | Answers on disk |
|---|---|---|---|
| 8 GiB MacBook | 25% (2 GiB) | 256 MiB | 2 GiB |
| 16 GiB MacBook | 25% (4 GiB) | 256 MiB | 2 GiB |
| Server | as set | 1 to 4 GiB | as set |

Warm answers are small: an `explain_symbol` answer is a few kilobytes, so 256 MiB holds
tens of thousands of them.

## Chunks

1. **Measure and bound.** D3 benchmark; D2 byte-weighted `lru`; D1 `answer_memory` with
   its shares; the wasm cache folded onto `lru`. Proof: the benchmark's numbers, a test
   that the caches never pass the budget, a test that the wasm cache evicts.
2. **Shorter path.** D4 direct channel for unary calls. Proof: warm MCP call before and
   after on the D3 benchmark.
3. **Pre-warm.** D5 replay. Proof: after a new manifest, the first agent call is a hit.
4. **Disk answers.** D6. Proof: after a restart, the first call is a disk hit, and the
   store stays under `answer_disk`.
5. **Cold read models.** D7, guided by chunk 1's numbers.

## Alternatives considered

- **An external cache (Redis, memcached).** Rejected: ahto is one binary on a laptop.
- **A cache library (ristretto and similar).** Rejected for now: `lru` with a byte weight
  is a small change, and one more module is one more thing to keep current. Revisit if
  lock contention shows in the D3 profile.
- **Caching only at the MCP surface.** Rejected: REST, gRPC and the UI ask the same
  questions; the function-service cache serves all of them.
- **Raising the entry counts.** Rejected: it makes G1 worse, not better.

## Open questions

- `query_memory` default: lower it from 50% to 25%? A large derive may then spill to disk
  sooner (study 0007). Proposed: 25% on machines under 32 GiB, as today above that.
- Pre-warm on battery: replay only on mains power on a laptop? Proposed: a follow-up.

## Status log

- 2026-12-02: proposed.
- 2026-12-02: D3 answer shape built (PR perf/mcp-payload). Wire bytes per answer, `mise run bench:mcp`, before to after:
  explain_symbol warm 9605 to 8274, cold 25989 to 21095; impact warm 8924 to 8922, cold 16526 to 16510 (about 16000
  to 16500 on the cold fixture runs); get_file warm 3464 to 3024. Nothing was lost: the `matched` column when it is
  "name", null cells, false flags and unspecified enums are left out, and a real 0 is kept. ns/op was too noisy on the
  loaded laptop to compare (see study 0031, G27).
- 2026-12-02: chunk 2 (D4) built.
  - What changed: `inproc.Direct` is a `grpc.ClientConnInterface` on the existing `Pipe`.
    It calls a local service's unary handler in the caller's goroutine. `Gateway.Invoke`
    sends a local service's unary calls through it, and streams stay on `bufconn`. The
    task CLI uses it too.
  - The hop alone (`BenchmarkDirect`, Apple M4 Pro): about 22 µs and 177 allocations on
    `bufconn`, against about 2 µs and 55 allocations direct, for a 64-byte call. With a
    9 KB reply, about 28 µs against about 4 µs.
  - The whole MCP call (D3 benchmark, warm, best p50 of six interleaved runs):

    | Tool | p50 before | p50 after | allocs/op before | allocs/op after |
    |---|---|---|---|---|
    | `explain_symbol` | 797 µs | 808 µs | 6,651 | 6,524 |
    | `impact` | 799 µs | 732 µs | 6,752 | 6,622 |
    | `get_file` | 484 µs | 440 µs | 2,515 | 2,391 |

  - Every warm call saves about 125 allocations and 6 to 9 KB. The time saved is about
    20 µs, which is smaller than the noise on a shared, loaded machine, so this run does
    not show it.
  - Warm is not under 100 µs p50, so the target is not met. The direct hop was about 3% of
    a warm call. The rest is the MCP and HTTP layers and the JSON work, so they are the next
    thing to profile. The D4 gateway answer cache is the fallback.
- 2026-12-03: code search from memory built (ADR 0045, study 0050).
  - `source_search` reads the code kind from an in-memory index of each head's text,
    bounded by `lake.limits.search_memory` (1GiB) and built in warm. A head with no index
    yet still runs git grep.
  - Benchmark repository, Apple M4 Pro: a new code search went from about 13 ms to about
    7.6 µs, and a cached one is about 1.1 µs. A search over every kind went from about 64 ms
    to about 35 ms. The rest is the DuckDB kinds, which issue 403 follows up.
  - 2026-12-03 (issue 447): the file, symbol, commit and person kinds read an in-memory
    index too, in the same LRU and warm path. A search over every kind went from about
    12.4 ms to about 38 µs on the benchmark repository (ADR 0045 update).
- 2026-12-04: `ahto serve` opens its port once the heads are loaded (branch
  feat/serve-waits-for-warm-up).
  - Found: the gateway listened as soon as the manifest loaded, while the warm-up was still
    resolving heads, scanning security and building the code and search indexes of every
    repository. Calls that arrived then shared the machine with all of it.
  - Built: `source.Server.Warmed()` closes when `warmHeads` of the first manifest ends: each
    repository's head, its default branch chain, head_reach and the Rust rows (or at once
    when there is no lake, or on Close). The log says `source: heads ready` with the time it
    took. `ahto serve` on a port waits for it before it listens, capped by `--warm-wait`
    (`AHTO_WARM_WAIT`, default 2m; 0 listens at once). `--stdio` does not wait. Security
    scans and the code and search indexes keep warming after the port opens.
  - Changed 2026-12-09 (#1422, ADR 0060 update): `--warm-wait` now defaults to 0. The port opens
    at once, `/readyz` is 503 until the heads are in, and a repository still loading answers
    Unavailable with Retry-After.
  - Considered: waiting for the whole warm-up. Measured first (one run): the port stayed
    closed 23.4 s, then the five calls below took 3,195 / 433 / 344 / 729 / 3,010 ms, so the
    last answer came 31 s after start.
  - Measured on a laptop, a lake of 10 repositories, the ahto repository, first call of each
    tool after a restart, two runs, OS cache warm:

    | | No gate | Whole warm-up gate | Heads gate (run 1 / run 2) |
    |---|---|---|---|
    | Port opens after start | at once | 23.4 s | 2.6 s / 2.5 s |
    | explain_symbol | 9,415 ms | 3,195 ms | 6,328 / 6,466 ms |
    | impact | 552 ms | 433 ms | 1,028 / 1,144 ms |
    | relevant_tests | 471 ms | 344 ms | 574 / 1,093 ms |
    | explain_change | 1,434 ms | 729 ms | 1,954 / 1,710 ms |
    | function_call (explain_symbol) | 11,517 ms | 3,010 ms | 13,032 / 6,532 ms |
    | Last answer after start | | 31.1 s | 25.5 s / 19.5 s |

    A repeat of each call answered in 1 to 5 ms in every setup.
  - Decided: the heads gate. Every default branch head is ready when the port opens and
    the answers arrive 6 to 12 s sooner than with the whole warm-up gate. Each first call is
    slower than after the whole warm-up because it shares the machine with the security
    scans and the search indexes still being built. Recorded as ADR 0060
    (`atlas/adr/0060-serve-on-a-port-listens-once-the-heads-are-loaded.md`).
  - Trade-off: a client that connects in the first seconds is refused instead of waiting, so
    a service health check needs retries.
  - Follow-up: run the rest of the warm-up at a lower share of the machine while calls are
    running, and have the warm-up build what explain_symbol's first call reads (D5).
- 2026-12-04: symbol answers read only their own files (branch perf/ahto-alone-fewer-turns).
  - Found: the lake tables are parquet views, and DuckDB does not push a join's filter
    through them into the scan. The declaration line (a correlated subquery over
    `comments`) and the callers, callees and references joins (over `calls` and `symbols`)
    read every row in the lake for each answer.
  - Changed: `comments`, `calls` and the callers' `symbols` are filtered by
    `blob_oid IN (SELECT blob_oid FROM <the matched symbols or uses>)` at the top level, which
    is pushed into the scan; the declaration line comes from an aggregate joined back; a CTE
    named more than once is materialized. Recorded as ADR 0061
    (`atlas/adr/0061-symbol-answers-read-comments-and-calls-for-their-own-files.md`).
  - Also: two query workers are kept started ahead of the next query; `commits_of` without
    `'head'` walks no repository's head; `commits_of` takes a rev and the history tools find
    the repository from a path; the folder summary gives files and lines per language;
    explain_symbol refuses an unknown section as an invalid argument.
  - Measured on a laptop, a lake of 10 repositories, main `7b3757f4` against the branch;
    first call after a restart and about 75 s of warm-up, and warm as the median of five
    later calls with a different `limit` each:

    | Probe | main first | branch first | main warm | branch warm |
    |---|---|---|---|---|
    | explain_symbol, 5 symbols on golang/go and tokio, mean | 4,515 ms | 952 ms | 2,877 ms | 888 ms |
    | impact, relevant_tests, explain_change, exported_api, impact, similar_code, mean | 678 ms | 612 ms | 714 ms | 586 ms |

    The same rows for every probe; impact on tokio's `Semaphore.acquire` has the same 104
    rows with tied rows in another order.
  - History bench, 16 lookup questions x 3 seeds x 3 arms, 144 runs: ahto alone 48/48,
    6.67 s mean against 6.68 s for files and git, 0.0179 against 0.0231 USD a run, 2.35
    turns (was 2.60). Study 0009, section "Symbol answers that read only their own files".
  - Follow-up: D5 (have the warm-up build what explain_symbol's first call reads) is still open.

## Startup memory under a host limit (2026-12-07)

### Asked

A public demo gateway runs under a service manager with a memory cap (10 GiB on a 15 GiB
host), `query_memory: 4GB` and the default `search_memory` (1GiB), over seven repositories
from golang/go to nodejs/node. After every start the kernel killed it within about two and
a half minutes, in the middle of the code and search index builds, and it restarted in a
loop. Does `search_memory` bound the indexes, what is the peak while one builds, and does
anything set the Go memory limit from the cgroup?

### Found (code at 10447c76, 2026-12-07)

- `search_memory` bounded what the cache kept, not what a build held. Each build was cut
  at 75% of it on its own (`Server.codeIndexLimit`, `src/source/source.go`), so node's code
  index (612 MB) and search index (405 MB) both passed. The cache evicted older repositories
  only after the new index was stored, so held indexes and the build coexisted in memory.
  The code text also grows by `append`, which holds the old and the new array while it
  copies.
- The warm ran one repository at a time, but nothing kept a second warm (a new manifest),
  a search that starts a build, or `indexHeads` from running beside it; a security warm of
  a large repository (35 to 45 s for the largest) and an index build held their working sets
  together.
- Go sets no memory limit from a cgroup, and ahto set none. The heap grew to twice its live
  size past `search_memory`, the answer caches and the garbage of the builds, outside the
  4 GB DuckDB takes.
- `sysmem.Total` read `MemTotal`, so `query_memory: 50%` and the other shares were shares of
  the host's 15 GiB, not of the 10 GiB the unit allowed.

### Decided

1. At startup, with no `GOMEMLIMIT`, the gateway sets the Go soft limit to 75% of the
   memory it may use (the machine's, or its cgroup v2 `memory.max`, the lowest up the tree),
   less `query_memory`, never below a quarter of it. One log line names it. An owner's
   `GOMEMLIMIT` wins. `search_memory` is not taken off: the code and search index text is
   Go heap, so it stays inside this limit. The free quarter is for what no budget counts:
   DuckDB past its `memory_limit`, cgo (tree-sitter, index builds) and stacks.
   Note (2026-12-07): the first share was 90%. On a 10 GiB unit with `query_memory` 4GB that
   gave a Go limit of 5.66 GB, so Go plus DuckDB was 9.66 GB and 0.34 GB was left; the
   kernel OOM-killed the unit four times that day (anon-rss 9.8 GB at the last). With 75%
   the limit is 4.05 GB, Go plus `query_memory` is 75% of the unit and 25% is free. A host
   with `GOMEMLIMIT=4GiB` and `query_memory` 3GB, nine parallel history, upkeep and
   activity calls peaked at 6.9 GB with no kill.
2. `sysmem.Total` is the lower of the machine's memory and the cgroup's, so every share
   (`query_memory`, `answer_memory`, `search_memory`) means a share of what the process may
   use.
3. A build gets the room `search_memory` leaves, by its real size. It evicts nothing when it
   starts: as the text it holds grows past what is known to fit, it evicts the oldest
   indexes of other repositories just far enough (`Server.indexReserver`), and when even
   that is not enough the index is `too_big` before more memory is held. Indexes that fit
   with the build stay. The other kind's index of the same repository narrows the limit.
   (A first version reserved the 75% worst case up front and evicted three 200 MB indexes
   in 1 GiB for a build that had not started; the gate caught it.)
4. One slot (`Server.heavy`) serves every index build and every repository's security warm,
   so they never run on top of each other.

### Built

`src/internal/sysmem` (`CgroupLimit`, `Total`), `lake.Limits.GoMemoryLimit` and
`lake.HostMemory`, `setGoMemoryLimit` in `cli/settings.go`, `Server.indexLimit` and
`Server.acquireHeavy` in `src/source/codeindex.go`, the slot in the security warm
(`src/source/posture.go`). Tests: the cgroup parser, `GoMemoryLimit`, `setGoMemoryLimit`,
the room made before a build, and builds running one at a time.

Update 2026-12-08 (#1177): the slot was taken open-coded in four places (index build, security
warm, head author warm-up, head uses warm-up). `Server.withHeavy(ctx, fn)` in
`src/source/codeindex.go` now does it for all four: it waits for the slot, returns the context
error without running fn, and frees the slot when fn returns or panics. No behaviour change.

Measured on a Linux build host under a cgroup scope (not the demo), three repositories
(about 100 MB of indexes in all), main against the branch, max RSS: default limits and a
12 GB cap 1.22 GB on main, 1.31 GB on the branch; `search_memory: 64MiB`, `query_memory:
512MB` and a 1.5 GB cap 1.04 GB on main, 1.03 GB on the branch. These are equal within
noise: the repositories are too small for the builds to matter. What the runs show is that
the branch reads the scope's cap (a Go limit of 0.9 GB for the 1.5 GB scope) and serves the
code search. The demo's multi-gigabyte peak is not proven.

### Still open

The append of the code text holds the old and new array while it grows (a size known
before the read would allocate once). A new manifest opens a second DuckDB engine while the
old one drains, so `query_memory` can count twice for a moment. Each is a follow-up.

## Follow-ups to the startup memory bound (2026-12-07)

Issues #1088, #1089 and #1090, found while bounding startup memory above.

### Found (code at 261580a9, 2026-12-07)

- `buildCodeIndex` appended each blob to `x.text`. While the slice grows, the old and the
  new array live together, up to about twice the final text, and the allocation total is a
  few texts. `cat-file` reports every blob size before its body.
- A new manifest opens a second DuckDB engine in `Server.open`. The old state keeps its
  engine until its calls end (`state.retire`). The configuration of an engine is locked
  after `LockDown`, so the old engine's `memory_limit` cannot be lowered. What fills the
  new engine is the warm-up (`warmHeads`), which `swap` started at once.
- `indexHeads` started one `WarmAuthors` goroutine per repository.

### Decided

1. Two passes over the blob ids: the first asks `cat-file` for the sizes only (the `info`
   verb, no contents) and sums the blobs; the text is allocated once at that sum, capped by
   the limit. Binary blobs are in the sum, so it is an upper bound; when more than an
   eighth of it stays unused the text is copied once to its exact size.
2. The new state's warm-up waits for the old state to retire (`state.retired`), or for the
   new state to be replaced. The old engine is closed before the new one fills. The first
   state has nothing to wait for. A lowered limit on the old engine was ruled out by the lock.
3. `warmAuthors` runs the authors warm-up with at most `authorWarmers()` (GOMAXPROCS, at most four) at a time (the same
   `errgroup.SetLimit` the schema reader uses), off the goroutine that builds the head index.

### Built

`src/source/codeindex.go` (two passes), `src/source/source.go` (`swap`, `retire`,
`warmAuthors`). Tests: `TestCodeIndexTextIsOneExactArray`, `TestCodeIndexTextAllocatedOnce`,
`TestWarmAuthorsRunsAtMostLimitAtOnce`, `TestWarmUpWaitsForOldEngine`. The text allocation and
the author cap come from draft PR #1099 (the two-pass size read and the cap of four warmers);
this change supersedes it, drops its up-front reservation (summing binary blobs could evict other
repositories' indexes for room the text never takes) and adds #1089. Each kept blob still asks
the reserver for its own room.

Bench of the final head (2026-12-07, a Linux build host, a 4.4 GB lake of six public
repositories, GOMEMLIMIT=2500MiB, query_memory 2GB, search_memory 512MiB, alternating runs):
ready 3.6-4.0 s against main's 3.2-6.0 s; peak RSS 2,618-2,706 MB against 2,670-2,877 MB;
code index build of loki 1,523 ms against 2,238 ms, consul 466 against 545 ms, cli 154 against
199 ms. The code index output is byte-identical to main's on five repositories.


## Flaky spill-cap test (#1444, 2026-12-10)

Asked: `TestSearchIndexUnderTinySpillCapSurfacesTheError` (added by #1413) sometimes got a
DuckDB out-of-memory error instead of the one naming `max_temp_directory_size`. Seen in CI on
#1441 (run 48524345673, check and check-full) and once in a grouped Mac run; it passed alone.

Found: the test built its server with `serveSettings`, which calls `Start`. `Start` opens the
engine and runs the warm-ups (graph, chain, head_reach, rust, security, search index) in the
background, on the same engine with `query_memory` 4MB. Setting `warming` to false after `Start`
does not stop warm-ups already begun. When a warm-up held memory at the same time as the
timed build, the 4MB limit was reached by the warm-up's allocation and the error was a memory
error, not the spill cap. A tight memory limit is needed (a build only spills when memory is
short), so a larger limit would remove what the test proves.

Decided: the test builds its server with `New` and no `Start`; `acquire` opens the lake on
demand and nothing else runs on the engine. The assertion is unchanged: the build returns no
index and an error naming `max_temp_directory_size`. The same build under the default limits
still succeeds. No product change: a memory error under warm-up load is the engine doing what
the limit says.

Built: `src/source/searchindex_test.go` only. Run 20 times on the Mac and once with the
package's tests.

## Rust rows kept across a restart, kept files pruned (2026-12-13, #1429, #1430)

Asked: the Rust rows of the head load were derived again on every start (190.7 ms of a 376.7 ms head load on the ahto repository). Found: this RFC's "answers kept on disk across restarts" had no code behind it on main; the commit graph snapshot of #1431 was closed unmerged, and the Rust rows are the first kept derived state. Decided: one kept-file layout (`src/query/keptfile.go`) with the repository, snapshot, lake schema and format version in a CRC-checked header, and the head tree id in the Rust body; a stale or damaged file is rebuilt, never used. `PruneKept` removes the files of repositories the lake no longer holds after the Rust warm-up. Built and measured on the Mac: Rust step 190.7 ms first start, 7.5 ms with the kept file (80.5 ms when the file is deleted and the cache is warm); reading 20,000 rows 699 microseconds, 11 allocations. Study 0116 has the sources and the table.

## A name nothing defines ends early in explain_symbol (2026-12-24)

Diagram: art-4a741f1b713286afd22c (artifacts/diagrams/explain-symbol-a-missing-name-ends-early.json)

Asked: a review of the public demo found that a name that does not exist was the slowest question of
all: 7.7 to 16.0 s, against 2.0 to 2.6 s for names that exist. Agents guess names all the time.

Found: `explainSymbol` reads the definitions first (`langsAndDefs`), and so knows at that point that
there are none. It went on all the same: it built the callers, the references and the history with an
empty list of files, and the final query then joined them to no definition and answered the one
`not_found` row.

Decided: with no definition, no section is built and the `not_found` row is the whole query. Callers and
references are read from the definitions (`FROM d JOIN calls`), so a name that is only used and nowhere
defined answered `not_found` before too. No answer changes.

Measured on 2026-12-24 on golang/go in a lake of five repositories, on a Mac under heavy load from other
work, two fresh gateways of each kind in turn, the first call of each name:

| | main (75c48b13) | with this change |
| --- | --- | --- |
| three names that do not exist, middle of six calls | 463 ms | 50 ms |
| the first question to a fresh gateway, a name that does not exist | 691 and 637 ms | 168 and 175 ms |
| `ReadFile`, which exists | 1,396 and 401 ms | 476 and 665 ms |

The last row shows the noise of the load, not a gain: that path is the same code.

Built: `src/source/agenttools.go`; `TestExplainSymbolScansTheNameOnce` now also reads the query of a
missing name and finds no callers, references or history in it. Not done: `impact` and `relevant_tests`
for a missing name, and the search for the definition itself (task 01MAJ1PY5TQ4HPJ9CCQ8XCZB9F).
