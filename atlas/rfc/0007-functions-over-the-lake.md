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
  module compiles once per process (or once per machine with `Options.CompileDir`).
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
