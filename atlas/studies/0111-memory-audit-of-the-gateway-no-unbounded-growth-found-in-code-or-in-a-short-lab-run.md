---
kind: study
number: 111
title: Memory audit of the gateway, no unbounded growth found in the code or in a short lab run
status: done
date: 2026-12-14
public: true
summary: "A read of the gateway's long-lived maps, caches, goroutines and timers found each one bounded by a count, a byte budget, a TTL or the life of its stream. A 12-minute lab on one Mac (5 small repositories, 24,428 MCP calls) showed the Go heap after GC at 116 MB before, 110 MB under load and 115 MB after, with 40 goroutines throughout. The process footprint rose about 110 MB and had not fallen back after 4 minutes idle. A multi-hour run on a large repository is not done."
---

## What was asked

The owner asked whether ahto's gateway holds memory it should release, or grows without bound, and for performance and memory-leak findings. The 2 GB seen on the Mac earlier was another application's web view, so no ahto leak was proven. This study answers with evidence from the code and from a short live run, and fixes nothing.

Existing documents this extends: ADR 0032 (the first crawl samples CPU, memory and disk), ADR 0045 and study 0050 (the in-memory code index, bounded by `lake.limits.search_memory`), ADR 0067 (compaction out of memory). The existing tools were used: `--pprof-listen` (`cli/cli.go:260`, loopback only, refused in public mode), the memory limits of `scripts/lib/dev-limits.sh` (GOMEMLIMIT 2GiB, query 2GB, search 512MiB), and `footprint` and `ps` from macOS.

## What was found

### Static (2026-12-14, origin/main e2fce6c8)

No map, slice or goroutine was found that grows without bound under normal traffic. What was read, with its bound:

- `Server.kept`, per-state `cache`, `lapses`, `arrows` (`src/source/source.go:211,412`, `cache.go:19,25`): LRUs bounded by entries and by `lake.limits.answer_memory` (256MiB default, split 45/15/30/5/2.5 percent, `lake/settings.go:503`).
- `Server.codeIndexes` (`codeindex.go:27`, `source.go:215`): 256 entries and `search_memory` bytes, one index per slot (`slots`, `codeindex.go:385`, an old key is deleted when its slot is refilled).
- `st.stamps`, `st.loaded`, `heldStream` map (`searchindex.go:38`, `raw.go:225`): per state or per repository; the stream closes after 1 minute idle (`heldIdle`, `raw.go:206`).
- `CallLog` (`protocol/calllog.go:22`): 100 sessions, 1,000 calls, 2 KiB and 4 KiB per call.
- `queryservice` waiting statements: `maxPending`, a TTL timer, `parked` deleted at zero (`service.go:286-312`).
- Identity nonces: pruned on each insert (`identity/service.go:496`). Sessions: file with idle and life limits.
- Phone hub (`p2p/phonelink.go`): items, pending, results (ring) and details all capped and deleted. Member lane: `max` addresses with least-recently-seen eviction (`p2p/memberlane.go`).
- Debug mapper `maxMemo` 10,000 (`debug/code.go:30`); efficiency stat groups capped by a limit; `buildhealth.Log` `MaxEntries`; idempotency record on disk with `max_keys` and `key_ttl`.
- All 18 `time.NewTicker` calls have a `Stop` nearby; `time.Tick` has one use, in the query worker process (`source/isolate_unix.go:97`), which exits with its parent. `sync.Pool` users hold small things, and the tree-sitter pool refuses trees over 16,384 nodes (`parse/treesitter.go:402`).
- MCP is stateless (`protocol/mcp.go:235`), so no per-session state exists on the gateway for it. Query workers retire after 256 statements or 5 minutes idle (`source/isolate.go:204-210`).

Items to watch, none proven to leak:

1. Medium. `state.retire` waits on `st.users` with no timeout (`source/source.go:765-769`). A call or index build that never returns pins the old state: its DuckDB engine and its caches (up to `answer_memory`). An index build holds a user for its whole run, up to `workTimeout` 15 minutes (`codeindex.go:370`, `flight.go:20`). Severity depends on a stuck stream; none was seen.
2. Medium. The byte budgets count estimates, not retained heap: `sizeOf` uses `proto.Size` (wire size), `len`, and 512 bytes for an unknown type (`source/cache.go:43,51`). Go heap per entry is larger, so the real use of `answer_memory` is above the setting by an unmeasured factor. `defProbe` (16 MiB, `agenttools.go:1601`) is outside the budget.
3. Low. `flight.items` grows for the life of one flight, at most 15 minutes (`flight.go:43`).
4. Low. `blobs.held` and `buildhealth` entries are keyed by repository and never removed when a repository is removed (`raw.go:231`); a few hundred bytes each, bounded by repositories ever added.
5. Low. Wazero's in-memory compilation cache keeps every compiled module until close (`function/function.go:75`); the count follows `function_add` calls.
6. Low. `zstdPool` encoders (`protocol/encode.go:144`) are megabytes each and dropped by the pool at GC; churn, not growth.
7. Design, not a leak. Go's soft limit defaults to 75 percent of RAM minus the DuckDB budget, never under a quarter (`lake/settings.go:259`). On a large Mac the heap may float to many GB before the runtime collects hard; the dev scripts cap it at 2GiB. DuckDB memory sits outside it.

### Live lab (one Mac, 2026-12-14)

Setup: one binary (`go build -tags duckdb_arrow`), data under a scratch folder, port other than the owner's, GOMEMLIMIT 2GiB, query 2GB, search 512MiB. Repositories: pflag, uuid, cobra, mux, testify (3,369 commits). Load: 4 threads of MCP calls (`source_search` of all, code and symbol kinds, also at older commits; `source_run_query` with varying SQL; `function_call explain_symbol`; `source_list_history`), 24,428 calls, 0 failures, about 68 per second. Samples every 15 s: `ps` RSS, `footprint` (macOS counts compressed pages), pprof heap and goroutines, children RSS.

Run B (full cycle, 90 s idle, 360 s load, 240 s idle; the first, longer run was cut off by a session restart during load):

| Phase | RSS MB (min-max) | Footprint MB | Go HeapInuse MB (min-max) | Goroutines | Query workers |
|---|---|---|---|---|---|
| idle, 90 s | 309-326 | 315 | 121-136 | 36 | 0 |
| load, 360 s | 406-686 | 396-501 | 127-211 | 40 | 2, 213-250 MB |
| idle, 240 s | 278-503, ends 285 | 476, ends 426 | 162-232 (sawtooth) | 40 | 2-3, 206-229 MB |

Heap after a forced GC (`heap?gc=1`), in-use: 116 MB before, 110 MB at the end of load, 115 MB after idle. The top retainers are the same in all three: protobuf descriptors (`protodesc.FileOptions.New` 25 MB flat, 46 MB cumulative), go-enry language tables 12 MB, `parquet-go newRowGroupRows` 5 MB, `protocol.keep` 5 MB (appears under load and stays; this is the call log and answer keeping, bounded as above), `source.buildCodeIndex` 2 MB. Nothing in the profile grew between load and idle. Goroutines: 40 before and after.

Run A (first run, 600 s idle, then load until the cut at about 950 s): idle RSS fell from 861 MB right after start to 71-120 MB after 2 minutes while the Go heap stayed at 121-213 MB, while footprint was 597 MB at the first idle sample: on macOS `ps` RSS is not a safe signal, the system compresses idle pages. Under load RSS was 420-666 MB, footprint peak 878 MB, children up to 3 workers and 266 MB, goroutines 44.

Verdict: the Go heap returns to its idle level after load (116 to 115 MB live), goroutines return to baseline, and no retainer grows. The process footprint was 110 MB above its first idle after 4 minutes idle (426 against 315 MB); it is DuckDB and allocator memory outside the Go heap, and 4 minutes is too short to say whether it falls further.

## What is decided

- No fix in this change. No leak is proven, so none is invented.
- The two medium items above are the candidates to harden if a longer run points at them: a deadline on `retire`, and a measured heap cost per cache entry.
- Sampling in this study used only existing tools; no new endpoint was added.

## What is next (not run)

A run on a server, not on a laptop: crawl one large repository (for example 100,000 commits and 50,000 files), start `ahto serve --pprof-listen 127.0.0.1:<port>` with default limits and again with the dev limits, and sample every 15 s: process RSS (cgroup `memory.current`), children RSS, `heap?gc=1` in-use and `goroutine?debug=1` totals. Phases: 30 minutes idle, 2 hours of mixed MCP load with a new crawl commit every 10 minutes (this forces state swaps and exercises `retire`), 1 hour idle. Take heap profiles at the start, the end of load and the end of idle, and compare with `go tool pprof -base`. The pass mark is the live heap and goroutines after the final idle within 10 percent of the first idle.
