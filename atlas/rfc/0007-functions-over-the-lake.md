---
kind: rfc
number: 7
title: Functions over the lake
status: draft
date: 2026-11-23
public: false
summary: "Local functions, like cloud functions but on immutable input: run on a crawl, a blob, a commit, a view or a call, sandboxed, and cached forever by (function version, input id). They write derived tables, return views or report rule violations. SQL first, then WebAssembly through wazero, a subprocess only for trusted local tools."
---

# Functions over the lake

## Asked (owner, 2026-11-23)

"if we introduced something like local lambda functions like AWS have into it, what could we
get?" Answered in chat on 2026-11-23; the owner said to go ahead without asking, so this RFC
records the answer as a plan. No code yet.

## What exists (read 2026-11-23)

- `src/adapters/duckdb/functions.go`: Go functions callable from SQL (`Scalar0` to `Scalar3`,
  `ScalarRaw`, `Table`, `TableRaw`, `DB.Register`). Go only, compiled into the binary.
- DuckDB macros (`files_at` in `src/query/query.go`) and, planned in RFC 0006, named SQL views
  that return nodes and edges.
- RFC 0006 section 5: a derive stage after the base tables writes derived Parquet tables
  (`tree_files`, `change_stats`, co-change, layout, Phase 3 symbols).
- RFC 0005: `WatchSnapshots` says when a crawl published; the gateway turns every rpc into
  REST, MCP and other surfaces.
- No WebAssembly runtime in ahto. `github.com/tetratelabs/wazero` is pure Go, latest v1.12.0
  on the Go proxy (checked 2026-11-23).
- `src/git/catfile.go` `Stream`: about 92k objects/s (B5), so a function over every blob of
  golang/go reads its input in seconds; its own work decides the rest.

## The idea

A blob, tree or commit id never changes what it names. A function that is deterministic over
such input runs once per (function name, function version, input id) and its answer is kept
forever, as in Bazel or Nix. Cloud functions cannot do this because their input changes.

```
 triggers: on_commit  on_blob  on_snapshot  on_view  on_call (rpc and MCP)
              │
              ▼
 function (sandboxed: no network, no disk unless granted, time and memory limits)
   reads: the lake through SQL, blob bytes from the mirror
              │
   ┌──────────┼───────────────┬─────────────────────┐
   ▼          ▼               ▼                     ▼
 derived    a named view    rule violations       an answer
 table      (nodes, edges)  (table per commit)    (rpc, MCP tool)
```

## What it gives

1. **A pluggable derive stage.** The built-in derived tables are functions; others add their
   own: TODO counts over time, complexity per function, licence headers, test to file maps,
   secrets ever committed, dependency versions from `go.mod` or `package.json` across history.
   Each runs only on new input.
2. **Phase 3 parsing as `on_blob` functions**, one per language parser, not a core change.
3. **Views without UI work**: a function that returns nodes and edges is a 3D map, a diagram
   and an MCP tool at once (RFC 0006 graph contract).
4. **Architecture rules on every crawl**: "`cli/` does not reach into `src/protocol`
   internals", "no file over 1 MiB", "no dependency without an allowed licence". Violations
   per commit show when drift started.
5. **Tools for agents**: every function is an rpc through the gateway, so an MCP tool. An
   agent can write a function, run it over the cached history and show the result.

## Proposed

| Tier | What | Isolation | When |
|---|---|---|---|
| 1 | SQL: DuckDB macros and named views | no code runs; the API engine is locked (RFC 0004 Safety) | with RFC 0006 G1 |
| 2 | WebAssembly modules through wazero (Rust, Go, AssemblyScript, JS through QuickJS) | no network or disk unless granted; a memory limit and a deadline per batch (wazero has no fuel metering; Wasmtime has) | after G1 |
| 3 | A subprocess, any binary | none: it runs as the user | trusted local tools only, behind a flag |

Rules for every tier:

- A function declares its name, version, trigger, input (commit, blob, path glob, language),
  output (table schema, view, rule, answer) and the grants it needs.
- Its output is cached by (name, version, input id). A new version recomputes lazily, or in
  the derive stage for tables marked eager.
- A function must be deterministic; tier 2 gets no clock, random source or network unless
  granted, so the cache stays true.
- Tier 2 functions can also be registered as DuckDB scalar or table functions through the
  existing `functions.go` wrappers, so SQL can call them; no second registry.
- Functions are configured in the lake (a `functions/` directory of modules plus a manifest),
  never fetched from the network by ahto.

## What exists outside ahto (researched 2026-11-23)

Versions and dates from the Go proxy (`proxy.golang.org`) and the GitHub API on 2026-11-23.

| Project | Latest | Last activity | What it gives | Fit |
|---|---|---|---|---|
| wazero (`github.com/tetratelabs/wazero`) | v1.12.0, 2026-05-28 | active | pure Go runtime, no cgo, WASI preview 1; no component model or WASI preview 2 | the runtime for tier 2 |
| wasmtime-go (`bytecodealliance/wasmtime-go/v51`) | v51.0.0, 2026-11-20 | monthly releases | the reference runtime (Rust), cgo; Wasmtime has the component model and WASI preview 2, whether the Go binding exposes them is not checked | fallback; ahto already uses cgo for DuckDB (ADR 0003) |
| Extism Go SDK (`extism/go-sdk`) | v1.7.1, 2025-03-02 | last push 2025-05-14 | plugin framework on wazero: plugin kits in many languages, host functions, memory and time limits | ready made, but quiet for 18 months |
| go-plugin (`knqyf263/go-plugin`) | v0.9.0, 2025-03-11 | last push 2025-10-28 | plugin interfaces written as `.proto`, Go code generated for host and plugin, on wazero, TinyGo plugins | same proto-first idea as the gateway; small project |
| Javy (Bytecode Alliance) | active in 2026 | | JavaScript to WebAssembly on QuickJS | how tier 2 runs JS functions |
| wasilibs (e.g. `go-re2` v1.13.0, 2026-09-25) | | active | C libraries compiled to WebAssembly and run under wazero from Go | the pattern for tree-sitter parsers without cgo |
| DuckDB-Wasm | | | JavaScript UDFs in the browser build | no WebAssembly UDFs in native DuckDB found |
| Redpanda data transforms | | | functions over a stream, on Wasmtime | prior art for functions over data |

Sources: https://github.com/wazero/wazero/releases, https://github.com/extism/go-sdk,
https://github.com/knqyf263/go-plugin, https://github.com/bytecodealliance/wasmtime-go,
https://github.com/bytecodealliance/javy, https://docs.redpanda.com/ (data transforms).

Decided for F2: wazero as the runtime. The host to function contract is ours and small:
Arrow IPC bytes in (a batch of rows: commits, blobs, paths), Arrow IPC bytes out, plus a few
host functions (read a blob, run read-only SQL), written as a `.proto` like the gateway's
services, borrowing go-plugin's idea of generating both sides. Not Extism (quiet since
2025-05, and its own contract would sit next to ours). Because the contract is plain bytes,
moving to wasmtime-go later for the component model is a runtime swap, not a rewrite.

## Contract sketch (owner asked "how would request and response and wasm look like", 2026-11-23)

A sketch to agree the shape. Chunk F-a built most of it on 2026-11-23; the places where the
build changed the sketch are marked "Changed in F-a" and explained under Built below.
Example: `todo_count`, an `on_blob` function.

The manifest, in the lake at `functions/todo_count/function.yaml`:

```yaml
name: todo_count
module: todo_count.wasm            # version = sha256 of this file
trigger: on_blob
input:
  match: { language: [go, rust, python], max_bytes: 1MiB }
  columns: [blob_oid]
output:
  table: fn_todo_count             # derived Parquet table, one row per blob
  columns: { blob_oid: varchar, todos: int32, fixmes: int32 }
grants: [blobs]                    # may call read_blob; no sql, no network, no disk
limits: { memory: 64MiB, deadline_per_batch: 5s, batch_rows: 4096 }
```

Changed in F-a: `max_bytes` takes a size like `memory` does, and the input is only
`blob_oid`, since the module never read `path` or `language`. The built example is
`examples/functions/todo_count/function.yaml`.

The contract, `proto/ahto/function/v1/function.proto`:

```proto
syntax = "proto3";
package ahto.function.v1;

enum Trigger {
  TRIGGER_UNSPECIFIED = 0;
  TRIGGER_COMMIT = 1;
  TRIGGER_BLOB = 2;
  TRIGGER_SNAPSHOT = 3;
  TRIGGER_VIEW = 4;
  TRIGGER_CALL = 5;
}

// The host writes this into guest memory and calls ahto_run.
message RunRequest {
  string function = 1;           // "todo_count"
  string version = 2;            // "sha256:..." of the module
  Trigger trigger = 3;
  string repository = 4;         // "github.com/golang/go"
  string commit_oid = 5;         // on_commit, on_snapshot, on_view
  bytes input = 6;               // Arrow IPC stream, columns from the manifest
  map<string, string> args = 7;  // on_call and on_view arguments
}

// ahto_run returns this.
message RunResponse {
  bytes output = 1;              // Arrow IPC stream, columns from the manifest
  repeated string logs = 2;      // capped at 64 KiB per run
  Error error = 3;
}

message Error {
  string code = 1;
  string message = 2;
  string input_id = 3;           // the row that failed, if one did
}

// Functions the guest may import, each gated by a grant.
service Host {
  rpc ReadBlob(ReadBlobRequest) returns (ReadBlobResponse); // grant: blobs
  rpc Query(QueryRequest) returns (QueryResponse);          // grant: sql (read only, row limit, Arrow out)
}
message ReadBlobRequest { string blob_oid = 1; }
message ReadBlobResponse { bytes data = 1; }
message QueryRequest { string sql = 1; int32 row_limit = 2; }
message QueryResponse { bytes rows = 1; }  // Arrow IPC
```

Changed in F-a (the built file is `proto/ahto/function/v1/function.proto`): there is no
`service Host`, since the imports are wasm imports and not rpcs, and a service would
generate gateway routes nobody may call. The messages stay. The module sees a `Batch` of
typed columns (`rows` on RunRequest and RunResponse, and the rows of QueryResponse) instead
of Arrow IPC; the host converts to and from Arrow. `ReadBlobResponse` and `QueryResponse`
carry an `Error`. `RunResponse` has `cached`.

What wazero sees (the ABI under the proto):

```
guest exports  memory
               ahto_alloc(len u32) -> ptr u32
               ahto_run(ptr u32, len u32) -> u64          (ptr << 32 | len) of RunResponse
               ahto_reads_uint64() -> u32                 optional, see "uint64 columns"
host imports   "ahto" read_blob(ptr u32, len u32) -> u64  proto in, proto out, same packing
               "ahto" query(ptr u32, len u32) -> u64
               "ahto" log(ptr u32, len u32)
```

No WASI by default; a module built for WASI (Javy, TinyGo, Go's `wasip1`) gets WASI
preview 1 with no preopened directories, a fixed clock and a seeded random source, so the
cache stays true. (Built so in F-a. Go needs WASI: `GOOS=wasip1` always imports it.)
Memory through `RuntimeConfig.WithMemoryLimitPages`, time through
`WithCloseOnContextDone` and a context deadline.

A guest in Rust, with a small helper crate generated from the proto (`ahto_fn`; not built
in F-a, the Go helper `src/function/guest` was built instead):

```rust
use ahto_fn::{function, Batch, Host, Result};

#[function]
fn run(input: Batch, host: &Host) -> Result<Batch> {
    let mut out = Batch::builder().str("blob_oid").i32("todos").i32("fixmes");
    for oid in input.column_str("blob_oid")? {
        let bytes = host.read_blob(oid)?;
        let text = String::from_utf8_lossy(&bytes);
        out.push((oid, text.matches("TODO").count() as i32, text.matches("FIXME").count() as i32));
    }
    out.finish()
}
```

One run in the crawl's derive stage:

```
new blobs of the crawl that match the manifest
  │ drop those already in the cache for (todo_count, sha256:..., blob_oid)
  ▼
batches of 4,096 rows → RunRequest (Arrow input) → guest memory → ahto_run
  │ guest calls read_blob per row (host reads the held git.Stream)
  ▼
RunResponse → host checks the output schema equals the manifest → Parquet fn_todo_count
  │ an error marks that batch failed for this version; the crawl still publishes
  ▼
SQL: select path, todos from fn_todo_count join file_versions using (blob_oid) ...
```

The same function on demand through the gateway (an `ahto.function.v1.FunctionService`
`Run` rpc, so REST, MCP and the rest come free):

```
POST /v1/function/run
{"function":"todo_count","repository":"github.com/golang/go","commit":"<oid>","path":"src/runtime/"}

200 {"version":"sha256:...","cached":true,"rows":[{"path":"src/runtime/proc.go","todos":41,"fixmes":3}]}
```

Bulk answers come as Arrow from `/arrow/v1/function/todo_count?commit=<oid>`.

Open in the sketch: Arrow inside the guest. arrow-rs builds for wasm32, but how large it
makes a module is not measured, and no Arrow library for TinyGo or Javy is checked. If it is
too heavy, the guest side of the helper crate can read and write a fixed column layout and
the host converts to Arrow.

Settled in F-a for Go: a guest that links arrow-go v18.9.0 is 16.1 MB, one on the column
layout is 1.9 MB (2.6 MB for todo_count), so the module sees the column layout (`Batch`)
and the host converts.

## Not adopted

- **A function server or queue.** ahto is one local binary; functions run in the crawl's
  derive stage or in `serve`.
- **Subprocess by default.** It is the easiest to write but gives a function everything the
  user has, and code in a crawled repository is untrusted.

## Open questions and risks

- Cost of a function over every blob of a large repository: input reads are seconds
  (92k objects/s), parsing is not measured.
- Versioning: how a function version is derived (hash of the module is the safe default).
- Cache size: outputs per (version, input) grow; `storage gc` needs to drop old versions.
- wazero speed against native Go: measured for todo_count in F-a (Built, below): 58 to 64
  times slower than native Go, most of it in the module's own byte scan. A parser is not
  measured yet.

## Plan (after RFC 0006 G1)

1. F1: manifest, cache keyed by (name, version, input id), SQL functions (tier 1) as derived
   tables and views; one built-in derived table rewritten as a function to prove it.
2. F2: wazero runtime, grants, limits, a TinyGo or Rust example over blobs; benchmark against
   the same function in Go. The runtime half was built first, as chunk F-a on 2026-11-23,
   with a Go example instead of TinyGo or Rust (see Built); F-b wires it into the crawl.
3. F3: rules (violations table per commit) and functions as rpcs and MCP tools.

## Built (chunk F-a, 2026-11-23)

Asked: the wazero half of F2 ahead of F1. That means the contract as a proto, a runtime
that runs a module over a batch of rows with grants and limits, a Go guest helper, the
`todo_count` example, tests, and a benchmark against native Go over the golang/go blobs.

### What was built

| File | What |
|---|---|
| `proto/ahto/function/v1/function.proto`, `src/pb/ahto/function/v1/` | the contract: RunRequest, RunResponse, Error, Batch and Column, ReadBlob and Query messages |
| `src/function/manifest.go` | `function.yaml`: parse, defaults, every error at once, sizes like `1MiB`, `Version` = `sha256:` of the module |
| `src/function/function.go` | `Runtime` (compile once, one wazero runtime per memory limit, one shared compilation cache), `Load`, `Compile`, the export and import checks |
| `src/function/host.go` | the `ahto` imports read_blob, query and log, the grants, the error codes, logs capped at 64 KiB |
| `src/function/run.go` | `Run`: Arrow in, batches, cache, instance per batch, output check, Arrow out |
| `src/function/columns.go` | Arrow to `Batch` and back, and the check that the output matches the manifest |
| `src/function/cache.go` | the `Cache` interface and `MemoryCache` |
| `src/function/guest/` | the Go guest helper: `guest.Handle(run)`, `Request`, `Batch`, `Host` (ReadBlob, Query, Log), the codec and the wasip1 ABI |
| `examples/functions/todo_count/` | the example manifest and module source |
| `src/function/testdata/probe/` | a module with one mode per thing the runtime must handle |
| `src/function/function_test.go`, `src/function/guest/codec_test.go` | the tests |
| `src/function/bench_test.go` | the benchmark, behind `AHTO_FUNCTION_BENCH_GITDIR` |

How a run goes. `Run` reads the Arrow IPC input and takes the manifest's input columns. For
a row-keyed trigger (on_blob, on_commit), the first input column is the id. It looks each id
up in the cache under (function, version, id, args). It cuts the missing ids into batches of
`batch_rows` and runs each batch in a fresh instance of the compiled module, under the
batch deadline. It checks that every output id belongs to the batch and that the output
columns equal the manifest. It caches the output rows per id, and returns one Arrow IPC
stream in input order (a duplicate input id gives a duplicate output row). For on_call and
the other triggers the whole request is the cache key.

Error codes, in `RunResponse.error`: `permission_denied` (an import without its grant),
`deadline_exceeded`, `out_of_memory`, `trap`, `bad_output`, `bad_input`, `not_found` and
`too_large` (read_blob), `unavailable` (no blob reader or SQL configured), or the module's
own code. A run stops at the first failed batch and returns no rows. The batches that
finished before it stay cached, and the failed batch is not. A canceled caller context, or a
cache that fails, returns a Go error instead of a code.

### Decisions and why

- **The module sees a column layout, not Arrow.** A Go guest with arrow-go v18.9.0 is
  16.1 MB, one on the `Batch` layout is 1.9 MB. The host already has Arrow (the adapter
  `src/adapters/arrow`) and converts. Arrow stays the format on both sides of `Run`.
- **No `service Host` in the proto.** The imports are wasm imports. A proto service would
  make the gateway generate routes for them.
- **Errors inside host responses.** A denied or missing blob is an answer the module can
  handle; todo_count skips `too_large` and `not_found` blobs and logs them.
- **One wazero runtime per memory limit.** wazero caps memory per runtime
  (`WithMemoryLimitPages`), not per module. The runtimes share one `CompilationCache`, so a
  module compiles once per process (or once per machine with `Options.CompileDir`). The CLI
  sets it to `<lake>/cache/wasm`, since each `ahto function` command is its own process, and
  `function call` on a built-in skips loading the functions folder: it runs no module.
- **A fresh instance per batch, no pool.** Measured: the fixed cost of a batch (instantiate,
  the Go runtime's `_initialize`, one call) is 1.4 ms on an Apple M4 Pro. At 4,096 rows per
  batch that is under 0.5% of a todo_count batch. A pool would save that and lose two
  things: a batch could see what an earlier batch left in memory, and the seeded random
  source would depend on batch order, so the same input could give different output.
- **WASI only for modules that import it, with fake clocks and a seeded random source.**
  wazero's clocks are fixed unless asked otherwise. The random source is ChaCha8 seeded
  with the sha256 of the module version. A test proves a module that reads `time.Now` and
  `crypto/rand` gives the same output on every run.
- **The cache key has the args.** (function, version, input id) alone gave a stale answer
  when the same blob ran with other args. `Key.Args` is a digest of the args, empty when
  there are none, so the on_blob case is the key the RFC proposed.
- **Errors are classified after the fact.** wazero reports a context deadline as
  `sys.ExitError` with `ExitCodeDeadlineExceeded`. Memory exhaustion is not a distinct
  error (the Go guest aborts with "out of memory" on stderr), so `out_of_memory` is the
  log saying so, or the memory within 1 MiB of the limit.
- **The guest helper lives in the main module** at `src/function/guest`, with the ABI in a
  `wasip1` build file. A separate module would need its own release.
- **Modules are built by the tests, not checked in.** `go build -buildmode=c-shared` with
  `GOOS=wasip1` makes a reactor, about 0.4 s per module once cached, and a checked-in
  2 to 3 MB binary would go stale with every change to `guest`.
- **The cache is in memory for now.** The interface is what the derive stage will put
  Parquet behind.

### Numbers (Apple M4 Pro, Go 1.27.4, wazero v1.12.0, 2026-11-23)

The golang/go mirror at commit 6b3455ec (2026-11-23), every Go, Rust and Python blob of its
tree up to 1 MiB: 11,928 blobs, 88.7 MiB. Read once into memory with `git.Stream`, so neither
side pays for git. Two runs:

| | Time | Blobs/s | MiB/s |
|---|---|---|---|
| list the tree and read the blobs with `git.Stream` | 274 to 359 ms | 33,000 to 43,500 | |
| native Go, `bytes.Count` for TODO and FIXME | 19 to 20 ms | 582,000 to 619,000 | 4,300 to 4,600 |
| wazero, todo_count, 3 batches of 4,096 | 1.20 to 1.23 s | 9,700 to 10,000 | 72 to 74 |

Both find 3,206 TODO and 46 FIXME. wazero is 58 to 64 times slower here. An experiment with
the same module minus the counting took 0.32 s for the same bytes. So about a quarter is
moving the bytes into the module (read_blob, the guest's allocation, the codec), and the
rest is the guest's `bytes.Count`, which on wasm is plain Go while native Go uses SIMD
assembly. todo_count is close to the worst case: the native side does almost no work per
byte. A parser does more, and the gap should be smaller. That is the next thing to measure.

Other numbers: todo_count.wasm is 2.6 MB, the test probe 3.0 MB. Compiling todo_count takes
0.45 s (about 7 s under `-race`, which is why the tests compile each module once). The fixed
cost per batch is 1.4 ms.

Run it with:

```
AHTO_FUNCTION_BENCH_GITDIR=<lake>/git/<mirror>.git AHTO_FUNCTION_BENCH_REV=<commit> \
  go test -run TestBenchTodoCount -v ./src/function
```

### Not built

- the derive stage: `on_blob` over a crawl's new blobs, the BlobReader over the held
  `git.Stream`, and the output to Parquet
- the Parquet cache
- `ahto function` in the CLI
- the `FunctionService.Run` rpc and the `/arrow/v1/function/...` route
- the Rust helper crate
- tier 1 (SQL functions)
- registering modules as DuckDB functions
- `storage gc` of old versions
- running batches on several cores (a Run is sequential today)

### Next chunk (F-b)

1. The derive stage runs `on_blob` functions from the lake's `functions/` directory over a
   crawl's new blobs. Their BlobReader is the crawl's `git.Stream`, and they write
   `fn_<name>` Parquet tables that the cache reads back.
2. `ahto function list|run|test`.
3. `ahto.function.v1.FunctionService` `Run` through the gateway (REST, MCP) and
   `/arrow/v1/function/<name>` for bulk output.
4. A parser function (tree-sitter through wasilibs) as the second benchmark, and batches
   across cores.

## Built: function management API (2026-11-24)

Asked (owner, 2026-11-24): the UI should manage functions ("lambda functions") the way it
manages repositories, so the API has to list, add, remove and call them and show their runs.
When the first draft had stuttering routes (`/v1/function/functions/{name}`), the owner
rejected them. The routes are plural and say each noun once. There is no sign-in, so adding a
function from a folder follows the same rule as AddRepository.

### What existed (read 2026-11-24)

- `src/function`: `Runtime`, `Load`, `Compile`, `Run` and the cache, all from chunk F-a.
  There was no service, no routes and no place on disk for functions.
- `src/source`: `blob` (the cat-file read behind GetFile) and the lake's `SelectArrow`
  through `acquire`. Both are what a function's read_blob and query imports need.
- `src/syncer/jobs.go` had a local-folder check of its own (`localPath`). The function test
  file had its own wasm module builder.
- `src/protocol`: a `Local` service gets REST, gRPC, MCP, JSON-RPC and GraphQL from its
  `google.api.http` options. `Surface` mounts any handler beside them. Every built-in
  surface reads at most `MaxBodyBytes` (4 MiB) of a body. The in-process gRPC server took
  grpc-go's default 4 MiB message.

### Routes

`ahto.function.v1.FunctionService` (`proto/ahto/function/v1/service.proto`):

| Rpc | Route | MCP tool |
|---|---|---|
| List | `GET /v1/functions` | `function_list` |
| Get | `GET /v1/functions/{name}` | `function_get` |
| Add | `POST /v1/functions` | `function_add` |
| Remove | `DELETE /v1/functions/{name}` | `function_remove` |
| Call | `POST /v1/functions/{name}/call` | `function_call` |
| ListRuns | `GET /v1/functions/{name}/runs` | `function_list_runs` |
| GetRun | `GET /v1/functions/{name}/runs/{id}` | `function_get_run` |
| WatchRuns | `GET /v1/functions/{name}/runs/watch` (stream) | `function_watch_runs` |

- **Add** takes `folder` (a path on the server's machine, absolute or starting with `~/`)
  or `upload` (`manifest` and `module` bytes), and `replace`.
  - A folder is refused with 403 unless the server allows local folders. `serve` allows them
    when the gateway does not listen beyond this machine, as it does for AddRepository.
  - The module must compile, or the answer is 400.
  - A name that is taken gives 409 unless `replace` is set.
  - The files go to `<lake>/functions/<name>/` through a temporary folder and one rename.
    The server loads that folder again when it starts.
- **Call** takes `rows` (a `Batch`) or `input` (Arrow IPC), not both. It also takes
  `repository` (an id, name or identity key, for read_blob), `commit_oid` and `args`.
  - A function that fails is an answer with `error` set and a failed run, not a failed call.
  - Each call leaves a `FunctionRun` with status, logs, rows in and out, `cached` and the
    duration.
  - The server keeps the last 50 runs per function, in memory.
- **Upload over 4 MiB.** A module can be bigger than the REST body limit: todo_count is
  2.6 MB and a parser will be more. The surface `function-upload` sits on
  `/v1/functions` and takes `multipart/form-data` with the parts `manifest`, `module` and,
  if wanted, `replace`.
  - It reads up to `MaxModuleBytes` (64 MiB) plus 2 MiB. More than that is 413.
  - It calls Add through `Gateway.Call`, so the allow and deny lists, the timeout and the
    log line still apply.
  - Every other request on that path (GET, a JSON POST) goes on to the REST surface.
  - The in-process gRPC server now takes messages up to `protocol.MaxLocalMsgBytes`
    (80 MiB), so the upload reaches Add whole.

Example:

```
curl -F manifest=@function.yaml -F module=@todo_count.wasm -F replace=true \
  http://127.0.0.1:8080/v1/functions
```

### Decisions and why

- **Plural, flat routes** (owner, 2026-11-24). The service is `function`, so the MCP tools
  are still `function_<rpc>`.
- **Upload and folder in one Add.** The UI sends bytes. The CLI and a local user point at
  a folder. A folder is only allowed under the AddRepository rule, because without sign-in
  anyone who reaches the API could read the server's disk through it.
- **Multipart as a surface, not a raise of `MaxBodyBytes`.** Only this one route takes big
  bodies. Every other route keeps the 4 MiB limit.
- **The cache key is the module version and the input**, not the repository. A blob oid
  names the same bytes in every repository, so a second call for the same oid comes back
  `cached` even when it names another repository. The test asserts this.
- **Runs are in memory.** They are for the UI's "what just happened" view. Keeping them
  across restarts waits for the derive stage, which will write runs next to `fn_<name>`.
- **read_blob and query come from the source server.** `FunctionBlobs` reads through the
  same `blob` path as GetFile. `FunctionSQL` runs the lake's `SelectArrow`, read only, with
  `query.MaxSelectRows`, and refuses arguments. It holds the lake state until the reader
  is released. Without `-tags=duckdb_arrow` it answers `ErrArrowNotBuilt`.

### Files

| File | What |
|---|---|
| `proto/ahto/function/v1/service.proto`, `src/pb/ahto/function/v1/service*.go` | the service and its messages |
| `src/function/service.go` | `Server`: load at start, Add (folder or upload, compile, atomic write), Remove, Call, runs |
| `src/function/surface.go` | the multipart upload surface |
| `src/function/functiontest/` | `Module(tb, pkg)`: builds a Go package into a wasip1 reactor, cached per package |
| `src/source/function.go` | `FunctionBlobs` and `FunctionSQL` over the source server |
| `src/config/folder.go` | `LocalFolder`: the one check for a folder path from a request |
| `src/protocol/http.go`, `registry.go` | `MaxLocalMsgBytes`; `WriteJSON` exported for surfaces |
| `cli/settings.go` | `serve` builds the function server on `<lake>/functions` and mounts its surface |

### Duplicates folded

- `syncer`'s `localPath` and the folder check in Add are now `config.LocalFolder`.
- The wasm module builder in `src/function/function_test.go` is now `functiontest.Module`,
  which the source tests use as well.
- The upload surface wrote JSON by hand without `nosniff`. It now uses `protocol.WriteJSON`,
  which was `writeJSON` and is used by every built-in surface.
- `src/source/sync_test.go`'s `send` is built on a new `sendAs`, which the function tests
  use for multipart bodies.

### Tests (2026-11-24)

`src/source/function_test.go`, `TestFunctions`, runs through the real REST gateway over a
crawled repository:

- a JSON upload gives 200, and the same name again gives 409;
- a multipart replace with a module padded past 4 MiB by a wasm custom section gives 200;
- a multipart Add with no module, or with a broken manifest, gives 400;
- a folder Add gives 403, then 200 once local folders are allowed;
- list and get, and 404 for an unknown name;
- a call by repository id counts 2 TODO and 1 FIXME in the crawled blob;
- a call with both rows and input gives 400;
- a missing blob is skipped and logged;
- the same input is answered from the cache;
- runs come newest first, and GetRun returns the same run, or 404;
- a second server on the same folder loads the function;
- remove gives 200, then 404, and the folder is gone.

`TestFunctionSQL` checks a query and a refused argument, and `ErrArrowNotBuilt` without the
tag. `TestBatchIPC` in `src/function` sends every column type through Arrow IPC and back.
`cli` checks the seven new MCP tools.

`mise run lint` reports 0 issues. `mise run test` passes, and so does `mise run test:plain`.
Every direct Go module was at its latest version on the proxy (2026-11-24T11:54Z).

### Not built

- the Arrow surface (`/arrow/v1/functions/{name}`) for bulk output
- runs kept across restarts
- triggers: on_blob in the derive stage, on_commit, schedules
- `ahto function` in the CLI
- size or count limits on the functions folder

## Plain errors, typed inputs and the path rule (built 2026-11-24)

Asked (the UI session, 2026-11-24): (1) a second `POST /v1/functions` on a taken name
answered 409 with the message `rpc error: code = AlreadyExists desc = a function
"todo_count" exists; ...`, while other errors are plain text; (2) `FunctionInfo` gave input
column names but no types, and `Call` refuses an untyped column, so the UI guessed varchar;
(3) which rule `input.match.paths` uses.

Found:

- (1) `Add` returned `errors.Join(status, fn.Close(ctx))`. grpc-go's `status.FromError`
  takes a wrapped status but sets its message to the whole `err.Error()`, which is the
  status's own `rpc error: ...` text. Both the 409 and the 500 after a failed write did it.
- (2) The manifest took input columns as a list of names. `Run` turned any Arrow type of
  the input into a Batch type and never checked it against the manifest.
- (3) `input.match` was parsed and checked with `path.Match`, but nothing applied it, and
  the manifest comment said the derive stage did. The derive stage is not built.

Decided:

1. `closing` closes the module and returns one plain status; a close error goes into the
   message. No change to `FromError`.
2. `input.columns` takes a list of names, each varchar (the example's `[blob_oid]` stays
   valid), or a mapping of name to type, the same as `output.columns`. Both read through
   one `Columns` type. `FunctionInfo.inputs = 16` gives the typed columns in order;
   `input_columns` stays, as the names. `Run` refuses an input column whose type is not
   the manifest's (`input column a is int64, the manifest says varchar`). The id column of
   `on_blob` and `on_commit` must be varchar.
3. `Match.Matches(path, language, size)` is the rule, written once in Go for the derive
   stage to call: an empty list or a zero `max_bytes` takes all; languages compare
   without case; a pattern with a slash is `path.Match` against the whole path from the
   repository root; one without a slash matches the base name at any depth, as in
   `.gitignore`. There is no `**`. The proto comment on `match_paths` says the same, so the
   UI's mirror has one place to follow.

Built: `src/function/manifest.go` (`Column`, `Columns` with `Names`, `Index`, `read` and
`UnmarshalYAML`, `Match.Matches`, `typeName`; `outputIndex` folded into `Columns.Index`),
`src/function/run.go` (the type check), `src/function/service.go` (`closing`,
`columnInfo` for inputs and outputs), `proto/ahto/function/v1/service.proto`
(`FunctionInfo.inputs`, the match comment).

Proof (2026-11-24): `go test ./src/function ./src/source ./src/protocol` passed:
`TestMatch` (ten paths), new manifest cases (typed inputs in order, an int64 id column, an
unknown input type, a name twice), a Run with an int64 `blob_oid`, and the REST test now
checks the 409 body is the plain message and that `inputs` is `blob_oid: varchar`.
`mise run lint`: 0 issues.

## WatchRuns (built 2026-11-24)

The runs panel polled ListRuns. `WatchRuns` streams the runs instead: `reset` and the runs
ListRuns lists, then each run as it is recorded, all runs again with `reset` after a
replace, and NOT_FOUND when the function is removed. It is declared before GetRun because
the first matching route wins. Details and tests are in RFC 0005, "The last three streams".

## Close waits for compiles (fixed 2026-11-26)

- **Found.** CI run 45802232597 on 575c082 (2026-11-26) failed in `src/source` TestFunctions, in `test:plain` (`-race`). The first `POST /v1/functions` answered 504 after the gateway's 30 s default for one unary call: compiling the Go-built `todo_count` module with `-race` on a busy runner took longer. The test then failed, its cleanup closed the function runtime, and the Add still compiling on the server panicked in wazero (`assignment to entry in nil map`, `engine_cache.go:94`). Closing the shared compilation cache closes the engine under a running compile.
- **Decided.** `Runtime.Close` marks the runtime closed, waits for the compiles that are running, then closes the runtimes and the cache. `Compile` after `Close` returns `ErrClosed`. A second `Close` does nothing. The 30 s product default stays. Only the source test gives the function service 5 minutes.
- **Built.** `src/function/function.go` (`closed`, `compiling`, `ErrClosed`). Test `TestCloseDuringCompile` closes the runtime under four compiles. `src/source/function_test.go` sets `local.Timeout`.
- **Proof.** `go test -race -tags= ./src/function/... ./src/source/...` passes. The tagged function tests pass. golangci-lint 2.15.0 reports 0 issues.
- **Not done.** An Add of a large module on a slow server can still pass 30 s. If that happens in use, the function service should get its own `Timeout` in `Local()`.

## A blob not found is not cached (fixed 2026-11-27)

- **Asked.** The third MCP retest (2026-11-27) found that a fake blob id answered `cached: true` with 0 rows on the second call, and its logs were gone. The example's comment, "no row: the blob is cached as done", was the bug.
- **Found.** `Run` cached every id of a batch, including an id with no output rows (`src/function/run.go`, the per-id `cachePut`). The no-id path cached the whole answer the same way. A guest that skips a missing blob writes no row, so the miss was stored as a finished answer.
- **Decided.** The host decides, not the guest: `read_blob` already knows when a blob is `not_found` or `unavailable`. The call records those inputs in `unsettled`, and `Run` does not cache them (per id), or does not cache the answer at all (no id column). `too_large` stays cached, because the same blob is always too large. No new guest signal is needed, so every existing module gets the fix.
- **Built.** `src/function/host.go` (`call.unsettled`, set in `readBlob`), `src/function/run.go` (`runBatch` takes the set; both cache paths skip it), the todo_count comment.
- **Proof.** The todo_count end-to-end test in `src/function/function_test.go` now checks: the cache holds 4 inputs, not 5; the second call reads the missing blob again, logs "skip missing" and is not `cached`; a call without it is `cached`; once the blob exists its row is answered. `go test ./src/function/...` passes with and without `-tags=duckdb_arrow`.

## A call's commit is its repository's (fixed 2026-11-27)

- **Asked.** The third MCP retest (2026-11-27) found that a wasm call ran at a `commit_oid` of another repository. The retest also asked for a choice on what a function may read outside its repository: scope `host.Query` to the call's repository, or give `read_blob` a repository argument. The choice had to be written down.
- **Found.** `Server.Call` passed `commit_oid` to the runtime as given (`src/function/service.go`). The only check was `ServerOptions.Repos`, which mapped a repository name to its id. `query.Repo.At` peeled a full commit id against the whole lake's `commits` table (`src/query/browse.go`), so another repository's full id resolved too. A prefix went through `Expand`, which already checked `repo_commits`. Built-ins passed the commit to their SQL, where a foreign commit only answered 0 rows. A call with a commit and no repository also ran.
- **Decided.**
  - One resolver runs before the split into built-in and wasm, for `Call` and `Stream`. `ServerOptions.Resolve` replaces `Repos`. It maps the repository (an id or a name) to its id, and the commit (a full id, a prefix, a branch, a tag or HEAD) to the full id of one of that repository's commits. Another repository's commit answers NotFound. A commit with no repository answers InvalidArgument.
  - The call then runs and caches by the full id, so a call at `main` and a call at its full id share answers, and a built-in at a ref is cached.
  - `query.Repo.At` checks a full commit id against `repo_commits`, like a prefix. Every other caller of `At` (browse, blame, the agent tools) gets the same check.
  - **Read scoping: `read_blob` is scoped, `host.Query` is not.** `read_blob` already reads only the call's repository (`function.Repository(ctx)` in `src/source/function.go`), so it needs no repository argument. `host.Query` stays a read-only query over the whole lake, capped at `query.MaxSelectRows`, like the SQL workbench. A function that compares repositories needs that, and the lake on one machine is the person's own. Scoping it would need a rewrite of every guest query. If a hosted lake ever serves several people, `host.Query` must get a per-repository view first.
- **Built.** `src/function/service.go` (`Resolve`, `resolve`, used by `Call`), `src/function/builtin.go` (`Stream`), `src/source/function.go` (`FunctionResolve` replaces `FunctionRepos`), `cli/settings.go`, `src/query/browse.go` (`At`, the full-id branch).
- **Proof.** `TestFunctionResolve` in `src/source/function_test.go` crawls two repositories into one lake. The resolver maps the full id, an 8-character prefix, `main` and `HEAD` to the full id, and answers NotFound for the other repository's commit. `Call` at the other repository's commit is NotFound, and a commit with no repository is InvalidArgument. With Arrow, a call at `main` is cached after a call at the full id. `go test` of `src/function`, `src/source`, `src/query` and `cli` passes with `-tags=duckdb_arrow`; `src/function` and `src/source` pass without it. golangci-lint reports 0 issues.
- **Not done.** Without the Arrow tag, `cli` TestFunctionCommand fails, because the built-in it calls needs Arrow. That was already so at dc30385, and CI runs untagged tests only for the adapters and `src/source`.

## Method callers by nearness, and cut answers say so (fixed 2026-11-27)

- **Asked.** The third MCP retest (2026-11-27) found two gaps. explain_symbol listed the callers and tests of `Runtime.Run` by name only: it showed `cmd.Run` in `cli/*_test.go` and missed `s.rt.Run` in `src/function/service.go`. explain_symbol and impact also cut a section at `limit` with no total and no sign that rows were left out. A later item added: similar_code with a name but no path answered 0 rows with no reason.
- **Found.**
  - The Go parser kept a qualifier only when the call was `x.Sel()` with `x` a name (`src/parse/scope.go`). For `s.rt.Run()` the qualifier was NULL and the resolution none. callersSQL matches a method only through a call with a qualifier, so `s.rt.Run` was never a caller. Worse, a NULL qualifier with resolution none is how a package-level call looks, so such a call could be matched to a package function of the same name in the same directory.
  - The tree-sitter languages already keep a dotted qualifier up to 256 bytes (`simpleName` in `src/parse/treesitter.go`). Go was the odd one out.
  - A method call has no type information in the lake, so every method of the name matched with the same weight, in path order. The wrong callers came first because `cli/` sorts before `src/`.
  - On the gateway (2026-11-27), similar_code with no path answered 2 rows and did not list the target itself; that part of the item no longer reproduced. An empty answer still had no reason: the name was missing, or the target calls fewer than 3 names and has no exact copy.
- **Decided.**
  - The Go parser keeps a chain of names (`s.rt` of `s.rt.Run()`) as the qualifier, like the tree-sitter languages, at most 256 bytes. It is `local` when the chain starts at a local name. A chain never resolves as an import, so `os.Stdout.Write` is not an import call of `os`. A call through another expression (`f().Run()`, `x[i].Run()`) still has no qualifier and is still not matched to a method.
  - `parse.Version` is now 2. The next `ahto parse` run parses every Go blob again and replaces its rows, so a lake picks up the new qualifiers with no rebuild by hand.
  - Method calls are still matched by name, but ranked by how near they are, and the detail says which: `method in package` (the caller's file is in the definition's directory), `method via an import` (the caller's file imports that directory), `method by name only`. Same-file, import and package calls rank first, as before. The test section of explain_symbol uses the same rank. A receiver-type match was not built: the lake has no types, and a ranking with a stated reason is honest about that.
  - explain_symbol and impact share one final query (`cut` in `src/source/agenttools.go`). Each section keeps at most `limit` rows; a section cut short ends with a row of section `more`, name the section, and detail "N more of M; raise limit to see them".
  - similar_code with no match answers one row: the definition it compared, with match `none` and `shared_calls` the number of names it calls, or match `not_found` when the tree has no function or method of the name.
- **Built.** `src/parse/scope.go` (`chain`), `src/parse/golang.go` (`Version = 2`), `src/lake/parse.go` (the qualifier doc), `src/source/agenttools.go` (callersSQL `near`, `cut`, the similar_code reason row, the tool descriptions).
- **Proof.** `TestGoChainQualifier` in `src/parse/golang_test.go`: `s.rt.in.Close()` has qualifier `s.rt.in`, local; `os.Stdout.Write` is `os.Stdout`, none; `f().Run()` has none. `TestAgentTools` in `src/source/agenttools_test.go` adds `pkg/srv` (`s.t.Run()` through a field, importing `pkg/a`) and `cmd/other` (an unrelated `R.Run`): explain_symbol `Run` of `T` lists the srv caller as `method via an import` above the other as `method by name only`; limit 1 ends the callers with a `more` row; similar_code `Use` answers one `none` row with 1 shared call, and `Nope` one `not_found` row. `go test` of `src/parse` and `src/source` passes with `-tags=duckdb_arrow` and without it; golangci-lint reports 0 issues.
- **Duplicates.** The Go qualifier rule now matches the tree-sitter one. The two sectioned answers share `cut` instead of two final queries.

## Small fixes from the second play retest (fixed 2026-11-27)

- **Asked.** The second play retest of the functions (2026-11-27) listed:
  - lone_maintainer lists generated files (on ahto its top 3 answers were `.pb.go`);
  - time columns give no unit;
  - function_list with `kind: wasm` answers the facets of all functions;
  - function_list_runs with no name answers `no function ""`;
  - an add answers only the first manifest error;
  - todo_count and the built-in todo_comments do the same job; keep todo_count only as the labelled wasm example.
- **Found.**
  - lone_maintainer had no file role filter. The lake already has `role` per file (`src/filerole`, go-enry reads the path and the header).
  - The `last_time` columns of lone_maintainer and directory_churn had no description; hot_files already says "Unix seconds".
  - `List` counted facets over what the query matched, before any filter, so a filter never changed a count.
  - `get` turned an empty name into a lookup of "".
  - `ParseManifest` returned at the first YAML load error: an unknown field (for example `title`, which item 6 adds) hid every error of the check, which already joins them all.
- **Decided.**
  - lone_maintainer leaves out files of role `generated` and `vendor`, with the same filter as stale_files. hot_files keeps them: a generated file that churns is still a finding there.
  - A field's facets count the functions that the query and the other fields' filters match (the usual faceted search rule): the counts follow the filters, and the chosen field still lists its other values so a person can switch.
  - A request that names no function answers InvalidArgument "give the function's name" (Get, Remove, Call of a wasm function, ListRuns, WatchRuns).
  - A YAML load error (wrong type, unknown field) still loads the rest, so the check runs too and both are joined. Text that is not YAML answers its syntax error alone.
  - todo_count stays as the example only: its doc comment and its function.yaml say so and point to todo_comments. The manifest description that the UI shows comes with item 6 (the manifest gets title and description). The UI source is someone else's and is not touched here.
- **Built.** `src/source/builtins.go` (role filter, "Unix seconds" on both `last_time`), `src/function/service.go` (`List` facets, `errNoName`), `src/function/builtin.go` (`facets` counts one field), `src/function/manifest.go` (`ParseManifest`), `examples/functions/todo_count`.
- **Proof.**
  - `TestAgentTools` adds `pkg/a/a.pb.go` with a "Code generated ... DO NOT EDIT." header, changed 3 times by one person: lone_maintainer lists `pkg/a/a.go` and not it.
  - `TestBuiltinList`: with category security the kind facet counts 1, and both categories still show; with kind wasm the only facet is kind builtin 2.
  - `TestBuiltinGuards`: ListRuns with no name is InvalidArgument.
  - `TestManifest`: an unknown `colour` and a bad name are both answered; `name: [a` answers only the YAML error.
  - `go test` of `src/source`, `src/function/...`, `cli` and `src/protocol/...` passes with `-tags=duckdb_arrow`, and `src/source` and `src/function/...` pass without it; golangci-lint reports 0 issues. The direct Go modules were current on the proxy on 2026-11-27.

## A wasm function says what it is, as a built-in does (built 2026-11-27)

- **Asked** (the play retest of the functions, 2026-11-27): a wasm manifest refused title, description,
  category, tags and params, so the catalogue showed a wasm function as its bare name and its
  args went unchecked. Share the built-ins' path, so both kinds have one schema and one check.
  Also say that `todo_count` is the WebAssembly example (`todo_comments` does the same job).
- **Found**: built-ins had `Param` and `Builtin.check` (`src/function/builtin.go`); `info()` in
  `service.go` gave a wasm function `Title: name` and nothing else; `Server.Call` passed a wasm
  call's args to the module as they came; nothing checked a built-in's own param definitions or
  its category.
- **Decided**:
  - The manifest takes `title`, `description`, `category`, `tags` and `params`, and `params` is a
    list of the same `Param` type the built-ins use (YAML tags on it), not a mirror type.
  - One argument check, `checkArgs(fn, params, args)`, is what `Builtin.check` calls after its
    repository check and what a wasm `Call` runs before the module: unknown args are refused,
    required ones demanded, defaults filled, ints bounded, choices held, paths trimmed. A manifest
    with no params takes no args, like a built-in.
  - One definition check, `checkMeta(category, tags, params)`: the category is one of
    `Categories`, no tag twice, each param has a valid name and type, choices only on a choice
    (and a choice has some), min and max only on an int with min not above max, no default on a
    required param, and the default passes its own check. `Manifest.check` adds its errors to the
    others (every problem at once), and `NewServer` refuses a built-in that fails it.
  - `info()` and `builtinInfo()` share `paramInfo`; a wasm title falls back to the name.
  - The derive stage (item 8) passes no args, so the defaults it needs will come from the same
    `checkArgs` when it is built.
- **Built**: `src/function/builtin.go` (`Categories`, YAML tags on `Param`, `checkArgs`,
  `checkValue`, `checkMeta`, `paramNames`, `paramInfo`), `src/function/manifest.go` (the five
  fields and the call to `checkMeta`), `src/function/service.go` (`NewServer` checks built-ins;
  `Call` checks a wasm call's args under the entry's read lock; `info()`),
  `examples/functions/todo_count/function.yaml` (title, description, category `quality`, tags).
- **Proof**:
  - `TestManifest`: the example's title, category and description; a manifest with params parses
    a YAML number as a default; `checkArgs` fills `limit=50`, trims `dir`, and refuses an out of
    range int, an unknown choice and an unknown arg; twelve bad definitions are each answered.
  - `TestPublicCall`: a wasm Call with an unknown arg answers InvalidArgument "takes no arg"; Get
    of `todo_count` answers the manifest's category, title, description and tags; `NewServer`
    refuses a built-in with category `fun`.
  - `go test` of `src/source`, `src/function/...`, `cli` and `src/protocol/...` passes with
    `-tags=duckdb_arrow` (the real built-ins pass `checkMeta`), and `src/source` and
    `src/function/...` pass without it; golangci-lint reports 0 issues; the direct Go modules
    were current on the proxy on 2026-11-27.
  - Not touched: the UI. It shows whatever Get answers, so `todo_count` now reads as the example.

## Function runs outlast a restart (built 2026-11-27)

- **Asked** (the play retest of the functions, 2026-11-27): runs were kept in memory only (the last 50), so
  after a restart every built-in read "Not run yet". Keep them in the lake or the settings
  store, whichever already persists, with no new store; give run ids per function, or filter a
  global id per function. The UI side (the trigger shown as "when called", no table named that
  does not exist) is not part of this item; the `fn_<name>` table becomes real with item 8.
- **Found**:
  - `ServerOptions.Dir` is `<lake>/functions` (`cli/settings.go`), inside the lake folder, so it
    already outlasts a restart. `Start` skips a folder whose name is not a function name.
  - Runs lived in each entry (`runsMu`, `runs`) and took their id from one `atomic.Uint64` on
    the server, so ids were global and started again at 1 after every restart.
  - Five copies of "write a temp file next to it, then rename": `settings.write`,
    `p2p` `Log.Save`, `filelist`, `syncer` `schedule.write` and `query` `exportArrow`. They
    differed in temp names, in whether they synced and in clean-up on error.
- **Decided**:
  - Runs are kept in the lake: `<lake>/functions/.runs/<name>.json`, the protojson of a
    `ListRunsResponse`, newest first, at most `MaxRuns` (50). `.runs` is not a function name,
    so `Start` skips it. No new store, and the settings store is not used (it holds settings,
    not results).
  - Ids count per function. `runLog` (`src/function/runs.go`) holds a function's runs and its
    counter, seeded from the highest id it reads back. Built-ins and wasm functions share it.
  - A replace hands the same log to the new version, so history and ids go on across versions
    (WatchRuns still sends a reset on a replace). Remove deletes the file, so a function added
    again starts at 1. A file that does not read is logged and the log starts empty; the next
    run writes it again.
  - The five temp-and-rename copies are one package, `src/internal/atomicfile` (`Write`,
    `WriteFunc`): a hidden temp file next to the target, 0600, synced, closed, renamed, removed
    on any error. Callers keep their own folder creation and permissions.
- **Built**: `src/function/runs.go` (`RunsDir`, `runLog`, `openRunLog`, `runSeq` moved here),
  `src/function/service.go` (entries hold a `*runLog`; `record`, `ListRuns`, `WatchRuns`,
  `GetRun`, `Add`, `Remove` use it; the global counter is gone), `src/function/builtin.go`
  (no id set there), `src/internal/atomicfile`, and `settings`, `p2p/members.go`, `filelist`,
  `syncer/schedule.go` and `query/find.go` moved onto it.
- **Proof**:
  - `TestRunsOutlastRestart`: the ids of `words` ([2 1]) and `todo_count` ([1]) outlast a new
    server on the same folder; GetRun `words/1` keeps RowsOut 3; the next `words` run is 3; a
    replace of `todo_count` goes on at 2; Remove deletes `.runs/todo_count.json` and a function
    added again has no runs; a file holding `{` gives no runs and the next run is 1.
  - `TestWrite` (`atomicfile`): an overwrite, mode 0600, a failed write keeps the old file and
    leaves no temp file, a missing folder fails.
  - Gateway, on a lake in a scratch folder with a one-commit repository (not the owner's lake):
    two `POST /v1/functions/todo_comments/call` gave runs 2 and 1 and wrote
    `functions/.runs/todo_comments.json` (0600). After a stop and a new `ahto serve`,
    `GET /v1/functions/todo_comments/runs` still listed 2 and 1, `GET .../runs/1` answered,
    and the next call was run 3. A function never called (`hot_files`) answers `{"runs":[]}`.
  - `go test` of `src/function/...`, `src/internal/...`, `settings`, `p2p`, `filelist`,
    `syncer`, `query`, `protocol`, `cli` and `src/source` passes with `-tags=duckdb_arrow`, and
    the tag-free packages and `src/source` pass without it; golangci-lint reports 0 issues; the
    direct Go modules were current on the proxy on 2026-11-27.
  - Not touched: the UI.

## On_blob functions run in the crawl (built 2026-11-27)

- **Asked** (the play retest of the functions, 2026-11-27): an `on_blob` function runs over the new
  blobs of every crawl and writes `fn_<name>`, a Parquet table that is also a lake view, so SQL
  joins it with symbols, commits and file versions. Accept when, after a crawl of ahto,
  `SELECT count(*) FROM fn_todo_count` answers through run_query, and a second crawl with no
  new blobs runs the function on 0 blobs. Later: `on_commit`, schedules, modules as DuckDB
  functions.
- **Found**:
  - The lake already had what a derived table needs except the parts listed under Built: a
    run (`Begin`, `Publish`), table writers, seen indexes per kind and format, and views from
    the manifest. The parse stage already read blobs from the mirrors with its own loop.
  - The brief says to join on `tree_files`. In a fresh crawl `tree_files` holds no rows for the
    commits `file_versions` covers, so `file_versions` (blob_oid, path, language) is the table
    to join, and the one the stage reads its candidates from (with `tree_files` for the blobs
    `file_versions` does not have).
  - parquet-go v0.32.1 writes the zero value of an optional column as NULL, so a count of 0
    read back as NULL. Non-null values are written as pointers.
  - enry decides on content when an extension is ambiguous: a `.rs` file holding only a comment
    came out as XML. The test fixture holds real Rust.
  - A function's `Version` is the hash of its module only, so a manifest that narrowed the
    match did not start the table over.
- **Decided**:
  - New package `src/function/derive`, `Run(ctx, lake, logger, progress)`, called by
    `syncer.Refresh` after the read models and the GitHub logins and before the parse stage.
    A failure is logged and the next sync runs the functions again; the crawl still succeeds.
  - It loads the lake's functions folder with `Runtime.LoadDir` and keeps the `on_blob`
    functions whose output table starts with `fn_`, is unique, and whose input columns are among
    `blob_oid`, `path`, `language` (varchar) and `size` (int64). The others are logged and
    skipped.
  - Each function has a seen index of its own (kind `SeenFunction`, key per table and object
    format), so a blob it has run over is never sent again. A blob that a read_blob call could
    not read is not marked seen, and a batch whose module answers an error is counted as failed
    and not marked seen, so the next crawl tries both again.
  - The table's version is the module's version plus a hash of the manifest's input and
    output. The manifest's `Functions` map keeps it per table; a new version replaces the
    table's files and empties its seen index, so the table starts over.
  - Batches are cut at the function's `batch_rows`; the stage flushes its held blob bytes at
    64 MiB or 4096 blobs. One run publishes every function's rows and seen index at once.
  - A function taken out of the folder keeps its table and rows until something removes them.
    The stage does not fill the `Repository` of a call, and the interactive cache backed by the
    `fn_` tables is left for later, as are `on_commit`, schedules and DuckDB functions.
- **Built**:
  - `src/function/derive/derive.go` and `derive_test.go`.
  - `src/syncer/syncer.go`: Refresh runs `derive.Run`, reports `StageDerive` progress with the
    detail "functions" and logs one line per table (blobs, rows, failed).
  - `src/lake`: `ManifestChange` gains `Functions` and `Replace`, `Manifest.Functions` and
    `Derived()`, `DerivedPrefix`, `SeenFunction`, `EachBlob`, `LiveRepos`; Publish skips files
    with 0 rows; verify and the seen kinds know the new kind.
  - `src/query`: the `fn_` tables of the manifest are views, their columns from the files.
  - `src/adapters/parquet`: a writer option for a schema built at run time.
  - `src/function`: `Runtime.LoadDir`, `Dir(lakeDir)`, `DirName`; `git.OID.Format`.
- **Duplicates found and folded**:
  - The parse stage's mirror and blob stream loop is now `lake.EachBlob` and `LiveRepos`, used
    by both stages.
  - The functions folder path was built in `cli/settings.go` by hand; it is `function.Dir`.
  - `Server.Start`'s folder loader is `Runtime.LoadDir`, used by the server and the stage.
  - `parse.formatOf` is `git.OID.Format`.
  - Not folded: the parse stage's candidates query and the stage's are alike (both pick blobs
    with their paths and languages) but select different columns and filters; noted for later.
- **Proof**:
  - `TestRun` (`src/function/derive`): no functions folder runs nothing; with `todo_count`
    installed the first run sends 2 blobs (`a.go` and `c/a.go` are one blob, `b.py`, the
    README is not matched) and writes 2 rows; a join with `file_versions` gives (1 TODO, 0
    FIXME) and (2, 1) at 2 paths; a second run sends 0; a new `d.rs` sends 1 and the table has
    3 rows; a manifest narrowed to `language: [go]` restarts the table with 1 row.
  - Gateway, on a lake in a scratch folder (not the owner's lake), with `todo_count` built from
    `examples/functions/todo_count` in its functions folder: `ahto crawl` of the ahto checkout
    logged "ran a function over the new blobs blobs=1451 failed=0 rows=1451
    table=fn_todo_count"; a second crawl logged the functions step with total=0. On `ahto
    serve`, MCP `source_run_query` `SELECT count(*), sum(todos), sum(fixmes) FROM
    fn_todo_count` answered [1451, 83, 69], and a join with `file_versions` by language gave Go
    1451, which is every Go, Rust and Python blob of ahto (ahto has no Rust or Python blobs).
  - `go test` of `src/function/...`, `src/lake/...`, `src/query/...`, `src/parse/...`,
    `src/syncer/...`, `src/git/...` and `src/adapters/...` passes, and `src/source`, `cli` and
    `src/protocol` pass with `-tags=duckdb_arrow`.
  - Not touched: the UI.

## A write-and-try loop for agents (built 2026-11-27)

- **Asked** (the play retest of the functions, 2026-11-27): a dry run (`function_test` with an inline module,
  or an unregistered call) so trying a module does not replace a shared function or add runs
  everyone sees; deploy from a remote gateway (a URL, or a source upload with a server build),
  since `folder` works only on the same machine and `upload` over MCP needs the 2.6 MB module in
  base64; build without the ahto checkout (a small guest module, or a `function new <name>`
  scaffold); and the CLI `ahto function list|run|test` (F-b item 2), sharing code with the MCP
  tools.
- **Found**:
  - `Add` and `Call` each held their whole path in one method: Add read a folder or an upload,
    parsed the manifest and compiled; Call checked the input and arguments, ran, recorded the
    run and filled the cache. A dry run needs both halves but neither side effect.
  - The guest package (`src/function/guest`) imports only protobuf and the standard library,
    so it can be copied into a function's own module; the `replace` line was only there to
    reach it.
  - The CLI already had `function list` and `function call`, through the same gRPC server the
    MCP tools use, so the CLI and MCP share code by calling the server, not by a second copy.
  - The MCP tools come from the service descriptor, so a new RPC is a new tool with no MCP code.
- **Decided**:
  - A new RPC `Test(TestRequest) returns (TestResponse)`, tool `function_test`: the source is a
    `folder`, an `upload` or a `fetch`, with the same repository, commit, args, rows and input
    as a call. The module is compiled, run once and closed: it is never added to the server,
    its run has no id and is not recorded, and it neither reads nor fills the cache (the
    `dry` flag of a `Function`). It is refused in public mode like `Add`.
  - A new source `Fetch {manifest, module_url, module_sha256}` for `Add` (oneof field 4) and
    `Test`: the gateway downloads the module itself. `module_url` must be https; http only
    while the gateway takes no remote clients (the same switch as local folders). The body is
    capped at `MaxModuleBytes` (64 MiB), `module_sha256` (hex, optional) must match, and errors
    print the URL redacted. A source upload with a server build is not built: it needs a Go
    toolchain on the gateway's host; a fetch from a CI artifact or release covers the remote
    case without one.
  - `function new <name> [folder]` (`function.Scaffold`) writes a module named for the
    function whose go.mod needs only protobuf: a copy of the guest package (embedded in the
    binary as `guest.Source`), `main.go`, a `lines.go` that counts the lines of each blob, its
    test, `function.yaml` and a `.gitignore`. No guest module is published, since the guest
    package lives in this repository and would version with it.
  - CLI: `function test [folder] [key=value...]` with `--rows <SQL>` (the rows of a query over
    the lake become the input, as Arrow IPC), `--module-url`, `--sha256` and `--manifest`, plus
    `--repo`, `--at` and `-o`; it prints the logs and one line "<fn> <status>: N rows in, M
    out, X ms (not kept)" to stderr and the rows to stdout. `call` gains the alias `run`.
- **Built**:
  - `proto/ahto/function/v1/service.proto`: `Fetch`, `AddRequest.fetch`, `TestRequest`,
    `rpc Test`; `src/pb` regenerated with `mise run proto` (the UI TypeScript was not
    regenerated).
  - `src/function/service.go`: `compile` (the source loading of Add) and `exec` (the body of
    Call) are shared by Add, Call and Test; `download`; `Test`.
  - `src/function/function.go` and `run.go`: the `dry` flag skips the cache.
  - `src/function/scaffold.go` and `src/function/guest/source.go`.
  - `cli/function.go`: `test`, `new`, the `run` alias; `docs/querying.md`.
- **Duplicates found**:
  - Folded: Add's source loading into `compile` and Call's body into `exec`, each shared with
    Test; the CLI's key=value parsing (`keyValues`), the gRPC status unwrapping (`plain`) and
    the call answer printing (`responseRows`), shared by `call` and `test`; `withFunctions` is
    now `withBackends` with the function client only.
  - Not folded: five default HTTP clients are built separately, in `src/forge/forge.go`,
    `src/advisory/sync.go`, `src/base/update.go`, `src/agent/mcp.go` and the new `download`.
    Each sets its own timeout; one shared client is left for later.
- **Brief corrections**: none for this item; the 2.6 MB module size holds (the scaffold's
  module is 2,642,725 bytes).
- **Proof**:
  - `TestTryLeavesNothing`: a test run of an upload answers status ok, 2 rows in, no run id,
    not cached; afterwards the function is not listed and the cache is empty. With the
    function added, a test run between two calls is not cached and has no id, the calls get ids
    1 and 2 (the second cached), and the run list has 2 runs. A folder is PermissionDenied
    until local folders are allowed; an empty request is InvalidArgument; public mode is
    PermissionDenied.
  - `TestFetch` (TLS and plain test servers): the right sha and no sha load; a wrong sha, a
    bad sha, a 404, a module over the cap, http to a remote gateway, not a URL, a file URL, no
    manifest and an unreachable host each fail with their code, and a URL with a password does
    not print it; Add from a fetch works and its call gets run id 1.
  - `TestScaffold`: a bad name and a non-empty folder are refused; the files are written;
    go.mod has no ahto module; `go mod tidy`, `go test` and the wasip1 build run offline
    (GOPROXY=off); the module's test run over 2 blobs and a missing one gives 3 lines and 1.
  - CLI, on a lake in a scratch folder: `ahto function new line_count` wrote the folder;
    `go mod tidy`, `go test ./...` (ok) and the wasip1 build passed, with go.mod requiring only
    protobuf. `ahto function test ./line_count --rows 'SELECT DISTINCT blob_oid FROM
    file_versions ORDER BY blob_oid LIMIT 5'` printed "line_count ok: 5 rows in, 5 out, 18 ms
    (not kept)" and 5 rows (392, 1111, 136, 251, 199 lines); `function list` then had no
    line_count and the functions folder still held only `todo_count`.
  - Gateway (`ahto serve` on that lake, loopback): `tools/list` has `function_test`.
    `function_test` with the folder over 3 blobs answered status ok, run id "", not cached
    (496 ms wall, first compile); with an upload (a 3,524,780-byte request) the same. After
    both, `function_list` had no line_count. `function_add` with a fetch from a local file
    server (a 953-byte request) added it at version sha256:d2e9657c...; a wrong sha answered
    invalid_argument naming both hashes; the first `function_call` then got run id 1, so the
    tests had recorded none. `function_remove` left the folder as it was.
  - `go test` of `src/function/...` passes, and `src/source`, `cli` and `src/protocol` pass with
    `-tags=duckdb_arrow`; golangci-lint: 0 issues; every direct module is current on the Go
    proxy (2026-11-27).
  - Not touched: the UI.
- **Fixed after it landed (2026-11-27)**: CI run 46059379109 failed at `proto:lint`, because
  `Test` answered with `CallResponse`, which `buf lint` refuses (one response type per RPC,
  named after it). The commit had passed the Go tests and golangci-lint but not the whole
  `mise run ci`, which runs `buf lint`. `Test` now answers `TestResponse`, with the fields of
  `CallResponse` under the same names and numbers, so the JSON a client reads (MCP, REST, CLI)
  is unchanged; the server copies the call's answer into it, and the CLI reads both through
  one small interface. `mise run ci` passes locally (2026-11-27).

## Play retest 6 fixes (2026-11-29)

- **Asked.** The sixth play retest (2026-11-29, a gateway at 4fe21fa) listed eight items:
  list_authors shows emails; no tool has an outputSchema; function_test has no field
  descriptions and is marked destructive; source_get_schema and information_schema miss the
  `fn_` tables; todo_count has an empty description and `params: []`; the scaffold's next
  hint lacks `--repo`; a missing module answers with a raw `stat` error; explain_symbol
  ranks the callers of `Runtime.Run` wrong (`runner.Run` in `bench_test.go:50`, a git
  runner, first, with 14 `cli.Command.Run` calls, and `s.rt.Run` in `service.go` missing
  from the first rows). Its suggested fix: resolve the receiver's type, or at least drop
  calls whose receiver is a known other type.
- **Not changed, with the reason.**
  - Emails in list_authors and no outputSchema: decided in atlas/rfc/0004 (loopback shows
    the owner's own lake; public mode hides emails; text-only results). See the line there.
  - todo_count's empty description: the lake the retest used had todo_count added before
    the manifest description existed (2026-11-27). `ahto function add
    examples/functions/todo_count --replace` adds it again with its description. `params: []`
    is right: an on_blob function takes rows, not arguments.
- **Decided and built.**
  - `function_test` is a no-side-effects RPC (`proto/ahto/function/v1/service.proto`), so
    MCP marks it read-only and not destructive, and every field of `TestRequest` is
    described. It keeps nothing: no run id, no cache row, no folder.
  - GetSchema lists the tables the lake's functions wrote (`lake.Manifest.Derived()`, the
    `fn_` prefix), with the columns DuckDB reads from their files (`DESCRIBE`), after the
    lake's own tables (`src/source/workbench.go`). information_schema still does not list
    them: DuckDB finds them by a replacement scan, which the catalog never sees. The
    GetSchema comment in `source.proto` says so.
  - A module that is not built answers FailedPrecondition "the module ... is not in ...:
    build it first (function.yaml says how)" (`readFolder` in `src/function/service.go`).
  - The scaffold's next hint names `--repo <id>` and `head_files('<id>')` (`cli/function.go`).
  - Callers of a method (`callersSQL` in `src/source/agenttools.go`). The lake has no type
    checker, but one type is written in the source: a Go parameter's, in the caller's
    signature. A call `x.Run()` where `x` is a parameter (resolution `local`, no dot in the
    qualifier) reads the parameter's type from the caller's `symbols.signature`. Of the
    method's type (`*a.T` or `T` for `T.Run`) it ranks first, as `method of a parameter of
    its type`. Of another type (`t *testing.T`, `cmd *cli.Command`) it is not a caller. Any
    other call keeps its nearness rank. Within one rank, files that are not tests come
    first, then tests, then path and line, in explain_symbol and impact.
- **Proof.**
  - `TestAgentTools` adds `pkg/use/use.go` with `func Do(x *a.T, o *other.R) { x.Run();
    o.Run() }`: explain_symbol `Run` of `T` lists `x.Run` first as `method of a parameter of
    its type`, above the srv caller, and does not list `o.Run`.
  - `TestGetSchemaFunctionTables` (`src/source/schema_test.go`): after todo_count runs,
    GetSchema has the lake's tables and `fn_todo_count` with `blob_oid VARCHAR`, `todos`
    and `fixmes`; `fn_nope` is an error.
  - A gateway built from this change on a spare port, over an APFS clone of a development
    lake (2026-11-29): explain_symbol `Run` of `Runtime` in the ahto repository lists
    `src/function/derive/derive.go:376` (`method of a parameter of its type`), then
    `builtin.go:270`, `builtin.go:297` and `service.go:616` (`Server.exec`, the `s.rt.Run`
    call), then the test files. Of 57 callers, the 14 in `cli/` are all `method by name
    only`, after every `src/` caller.
  - `go test -tags=duckdb_arrow` of `src/function/...`, `src/source`, `src/protocol/...`
    and `cli` passes; `src/source` passes without the tag; `buf lint` passes.
  - Direct Go modules checked against the proxy on 2026-11-29: only parquet-go was behind,
    v0.32.1 to v0.33.0 (bitpack and jsonlite move with it); `src/adapters/...` and
    `src/function/derive` pass on it.
- **Not done.**
  - A field's type is not in the lake (only the struct's name and a body hash), so
    `s.rt.Run` stays `method in package`, not proven.
  - A local bound from a call (`runner := gittest.Runner(t)`) has no known type, so
    `runner.Run` in `bench_test.go` is still listed; it now ranks after the files that are
    not tests. A parameter shadowed by a local of another type can be dropped wrongly; the
    names of a group `(a, b T)` but the last keep no type; a call through a parameter of an
    interface type is not listed under the concrete method.
  - Not in this change, noted for later: todo_count back in the examples' lake by default,
    host.Query scoping, keeping runs across restarts (chunk 3).

## Numbers and booleans in a call's args (fixed 2026-12-01)

- **Found.** On a local gateway on 2026-12-01, `function_call` with
  `{"name":"run_summary","args":{"limit":5}}` was refused: `transcode:
  ahto.function.v1.CallRequest: proto: (line 1:39): invalid value for string field value: 5`.
  With `{"limit":"5"}` it was accepted. `CallRequest.args` is a `map<string, string>`, and
  protojson reads only strings there. Agents send a function's arguments with the JSON types
  they mean, so every built-in that takes `limit`, `since` or a flag cost a refused call.
- **Fix.** Every JSON surface reads its request through one function, `unmarshal` in
  `src/protocol/transcode/enum.go`: `FromJSON` (MCP, JSON-RPC, GraphQL, WebSocket, MQTT) and
  `Bind` (REST, so `POST /v1/functions/{name}/call`) both call it. There is no second
  transcoder. Before protojson runs, `fixFields` (was `fixEnums`) also rewrites each value
  of a `map<string, string>` field in any request (`mapStrings`): a JSON number becomes its text as written
  (`5` is `"5"`, `1.50` is `"1.50"`, a 20 digit number keeps every digit) and a boolean becomes
  `"true"` or `"false"`. An object, a list or null is refused with the field and the key:
  `field args: key "limit": want a string, number or boolean, not an object`. The proto does
  not change, and the built-ins still check each value against their params (`checkArgs`), so
  `{"limit":true}` reaches `hot_files` as `"true"` and is refused there as `limit is a whole
  number, not "true"`. No new input reaches SQL: the built-ins bind `limit` as before.
- **Two fixes, one walk.** #177 (c6e97dd, merged 2026-12-01 while this change was open) shipped
  the number and boolean rewrite first, as `mapStrings` in the same walk; this change was then
  merged onto it rather than kept beside it. What it adds to #177: an object, a list or null is
  refused naming the field and the key (before, protojson refused it naming neither), the walk
  is named `fixFields` for what it does, one test covers both the MCP and REST paths, and the
  instructions sentence below.
- **Reused.** The enum pass of G9 (study 0031) already walked the decoded JSON before
  protojson; the map rewrite is one more case in the same walk. `intArg` in
  `src/protocol/mcpsize.go` (#167, G10) reads the MCP size arguments `max_bytes` and `skip`
  as numbers or strings; it is a separate check on two tool arguments, not a second
  transcoder, so it stays.
- **Schema.** See the schema note below: the tool schema now says what the walk reads.
- **Instructions.** The MCP server instructions in `src/protocol/mcpsize.go` gain one
  sentence: "For agent runs, call run_summary for one line per run and run_changes for what
  one run changed, rather than SQL over run_events." The two built-ins are from RFC 0033.
  No byte budget applies to the instructions; `TestMCPPrompts` checks they name both.
- **Proof.**
  - `TestMapStrings` (`src/protocol/transcode/transcode_test.go`, #177's test extended) reads a
    `CallRequest` through `FromJSON` and through `Bind` with `limit` 5, `all` true, `merges`
    false, `ratio` 1.50 and a 20 digit number, and gets `"5"`, `"true"`, `"false"`, `"1.50"`
    and every digit; an object, a list and null are refused naming key `"limit"`.
  - `TestBuiltinArgTypes` (`src/source/function_test.go`) calls `hot_files` on a three file
    fixture over REST and over MCP `function_call`: `{"limit":1}` gives one row,
    `{"limit":true}` reaches the built-in and is refused there, `{"limit":{"n":1}}` is a 400
    naming key `"limit"`. On main after #177 it fails only there: the 400 named no key.
  - A gateway built from this change on a spare loopback port, 2026-12-01: MCP
    `function_call` `hot_files` with `{"limit":5}` returned 4 rows (the repository has 4
    files) and `{"limit":2}` 2 rows; `run_summary` with `{"limit":5}` succeeded with 0 rows (no
    runs yet). REST `hot_files` with `{"limit":2}` returned 2 rows, and an object value was a
    400 naming the key. `initialize` returned the new instructions sentence.

### Note (2026-12-01): the schema says what `mapStrings` reads

After #176 and #177 the transcoder accepted a JSON number or boolean as a value of any
`map<string, string>` field, but the published tool schema still said
`additionalProperties: {"type":"string"}`. A client that checks arguments against the schema
refused `function_call` with `{"name":"run_summary","args":{"limit":5}}` before it reached the
server. `field` in `src/protocol/transcode/schema.go` now publishes
`additionalProperties: {"type":["string","number","boolean"]}` for a map whose value kind is
string; objects, arrays and null stay refused, as in `mapStrings`. Maps of another value kind
keep the schema of their value (no such map exists in the protos today; a test builds one).
This replaces the earlier "Schema" bullet above. The same function also describes answers,
where it now allows a little more than the server sends; that is harmless for a check. The
brief tool list (`mcpbrief.go`) keeps only each property's top-level type, so a map stays
`"object"` there and the list size is unchanged; no byte budget test covers the full list.
Test: `TestSchemaMapScalars`.

## uint64 columns in the Batch (fixed 2026-12-01)

- **Found.** `appendValue` in `src/function/columns.go` put an Arrow `Uint64` column (a DuckDB
  UBIGINT, such as `hash()`) into `Column.ints` as int64, under a `nolint`. A value above
  2^63-1 wrapped: 9223372036854775808 became -9223372036854775808 and 18446744073709551615
  became -1, on every surface and in what a module's `query` read. UINTEGER fits in int64
  and stays an int64 column.
- **Layout.** `ColumnType` gains `COLUMN_TYPE_UINT64 = 7` and `Column` gains
  `repeated uint64 uints = 9`. Both are new numbers; nothing was renumbered, and `buf
  breaking` against main passes. The manifest type is `uint64`. Every reader of a `Batch`
  reads the new list: `appendValue`, `toRecord` and `arrowType` (Arrow, so the CLI's table
  and IPC answers), `checkShape`, `queryRows` (a module's `query` across record batches),
  the guest codec (`Uints`, `AddUint64`), derive (`schemaOf` writes a Parquet unsigned 64-bit
  integer, which DuckDB reads as UBIGINT, and `mapRows` fills it), MCP rows (`jsonval.Uint`:
  a number up to 2^53, a decimal string beyond) and the UI (`batchTable`, `batchJson`, the
  designer's type list and Go starter). REST and gRPC are protojson and the proto, so a
  uint64 is a decimal string there, as proto3 JSON says. `function_get_run` answers a run
  record, not a `Batch`.
- **Old readers.** A module built before this change skips a field it does not know
  (`fields` in `src/function/guest/codec.go`), so it would read a uint64 column as
  `column_type(7)` with no values: quiet data loss, so a hole, not a limit. The guest
  package now exports `ahto_reads_uint64() -> i32` (`src/function/guest/abi_wasip1.go`);
  exports are how a module already tells the host what it has, and `Compile` records it.
  For a module without it, the `query` import sends each uint64 column as INT64 when every
  value fits (`narrowUint64` in `src/function/host.go`) and otherwise answers `too_large`
  naming the column and the value, and the batch fails with that error even if the module
  ignores it (`call.failed`). Never a wrapped number, never an empty column. Such a module
  cannot declare a uint64 input or output column: `Compile` refuses it, naming the column.
  Proto SDKs generated before this change keep `7` as an unknown enum value and `uints` as
  unknown fields; a strict proto3 JSON parser refuses the unknown name `uints`, a lenient
  one (`DiscardUnknown`) drops it.
- **Proof.** `TestUint64Surfaces` (`src/function/uint64_test.go`) calls a built-in answering
  2^63, 2^64-1, 2^53, 2^53+1 and a null through a served gateway on REST, gRPC and MCP. With
  the built-in's column typed as before (int64) it fails: REST and gRPC answer
  `COLUMN_TYPE_INT64` with `"-9223372036854775808"` and `"-1"`, MCP
  `[["-9223372036854775808"],[-1],…]`. With the fix all three read every value back exactly,
  and MCP keeps 2^53 a JSON number. `TestCodecSkipsUnknownColumn` decodes a batch with a
  column type and a value field the codec does not know, as a module built before this change
  sees a uint64 column: the column reads empty and the next column reads whole.
  `TestOldModuleUint64` runs the probe with its `ahto_reads_uint64` export renamed, as an
  old module: a query of 1, 2 and 2^63-4 read as int64 sums to 2^63-1, a query holding 2^63
  fails the run with `too_large` naming column `u` although the module ignores the error,
  and an old module with a uint64 column does not compile. Without `narrowUint64` both runs
  answered `n=0` and no error.
  `TestCodecMatchesGenerated` carries 2^63 and 2^64-1 through the guest codec, `TestUint64Table`
  writes them to Parquet as an unsigned 64-bit integer and reads them back, and
  `TestMCPRowsNumbers` covers the MCP cell.
- **Duplicates folded.** `toRecord` had one append loop per type; one generic `build` serves
  them all and now releases its builders, which the loops did not. The manifest's
  `columnTypes` map is built from `guest.ColumnType.String` instead of a second list of names.

## A built-in across several repositories (built 2026-12-01)

`CallRequest.repositories` runs a built-in at the head of each repository named and
answers one table, a `repository` column first (ADR 0030, Study 0037). `Server.Call`
sends it to `callAcross` in `src/function/builtin.go`, which runs each repository through
`Call` itself, so the cache, the run record and the error rules are the single call's.
`mergeAcross` checks every answer has the same columns and keeps nulls in step.
`ahto function call --repos` and MCP's `function_call` use it. Tests:
`TestCallAcross`, `TestMergeAcrossCut`, the two-repository part of `TestFunctionResolve`
and `TestFunctionCommand`.

## Column descriptions and a missing manifest (built 2026-12-02, issues 294 and 304)

A manifest column is the type alone (`todos: int32`) or a mapping with a description
(`todos: { type: int32, description: TODO comments in the blob }`), for `input.columns` and
`output.columns` alike (`Columns.read`, `src/function/manifest.go`). `GetSchema` reads the
manifests of the loaded functions (`function.Server.ColumnDocs`, wired with
`source.Server.SetColumnDocs`, so no manifest is read again per call) and gives each `fn_` column
its description, else the fixed text "written by a function of the lake". The function listing
(`columnInfo`) carries the same descriptions (`TestWasmColumnDescriptions`). A load error names
the folder path, not only its base name. Adding or testing a folder
with no `function.yaml` answers "no function.yaml in <folder>", the folder as the caller wrote it,
and a missing folder "no folder <folder>"; neither names a resolved path. Tests:
`TestManifestColumnDescription`, `TestReadFolderMissingManifest`, `TestGetSchemaFunctionTables`.
Every built-in output column now has a description (129 of 181 had none on 2026-12-02), written
from the code that fills it; `TestBuiltinColumnsDescribed` fails when a built-in column has none.
similar_code now answers the declaration line like largest_functions and duplicate_functions
(`query.DeclLineSQL`), with line assertions for all three in `TestAgentTools`; its declaration-line subquery runs
only for the rows that pass the score filter. Built-in columns that many tools share (path,
language, role, author) are one value each (`pathCol` and the others in `src/source/agenttools.go`).
Open: this document's schema test fails on a tree with PR 332, whose shared_authors and
relevant_tests columns have no description yet.

## A built-in's cache follows the lake snapshot (built 2026-12-03, ADR 0052)

The full commit id does not make a built-in's answer final: a parse, a parser upgrade or a
read model built later rewrites the rows of a commit already crawled. Every lake built-in's
`Version` is the lake snapshot (`atVersion`), joined with its own when it has one (the
advisory files of `explain_symbol` and `explain_change`). `Server.lake` sets it, so a new
built-in is covered without a line of its own.

## A Go method that is not exported is called in its own package only (2026-12-24)

Diagram: art-976b0fad012e5f1c5b09 (artifacts/diagrams/go-callers-own-package.json)

- **Found.** On the ahto repository on 2026-12-24, explain_symbol for `Store.compact`
  (`src/history/store.go`) listed two calls in `src/identity/counts.go` as `method by name only`.
  Both are `c.compact()`, and package `identity` declares its own `compact` in that file. A call
  matched by the method's name was kept for every definition of the name, wherever it was.
- **Decided.** Go lets a name that does not start with a capital be used only in its own package.
  So a call matched by name is no caller of such a method from another directory (`goReach` in
  `callSitesSQL`). This is certain by the language and needs no receiver type: it also drops
  `method via an import` and a parameter whose type only has the same name in another package.
- **The receiver's type is not in the lake** for a local, a field or a method's own receiver:
  `calls.qualifier` is the text before the dot and `resolution` says `local` or `none`. Only a
  parameter's type is read from the signature.
- **An exported name stays**, listed last as `method by name only`, also when the caller's package
  declares a method of that name. Dropping those was measured and rejected: 3,226 rows are of that
  kind, and they include right ones such as `s.Decide.SetDefaults()` in `cli`, a package with its
  own `SetDefaults`.
- **Measured.** ahto's Go code, `explain_symbol` for 3,041 method names, limit 1000, without the 8
  names whose answer was cut: `method by name only` went from 23,098 rows to 11,199,
  `method via an import` from 2,938 to 2,399, one parameter row went, no row was added. A random
  sample of 50 removed rows was read in the source; none was a right caller.
- **Not covered.** The page's code graph (`ui/app/src/code-graph.ts`) has its own rules and never
  links a Go method by name across files, so it did not have this fault.

## A use is counted once (2026-12-24)

Diagram: none (one count, no part changed)

`explain_symbol` said 62 uses of a Swift test helper that the text uses 32 times. The name has two definitions, an instance and
a static method, and each use is linked to both, since the call does not say which. A test row now counts the places: calls by
their first byte, references by theirs. The caller and reference rows still name each definition, because there the row says
which one. `TestAUseIsCountedOnce` said 2 and 4 before for one use and two.
