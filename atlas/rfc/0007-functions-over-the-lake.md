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
| 2 | WebAssembly modules through wazero (Rust, Go, AssemblyScript, JS through QuickJS) | no network or disk unless granted; memory and fuel limits | after G1 |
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
- wazero speed against native Go for parsers is not measured; measure on one parser first.

## Plan (after RFC 0006 G1)

1. F1: manifest, cache keyed by (name, version, input id), SQL functions (tier 1) as derived
   tables and views; one built-in derived table rewritten as a function to prove it.
2. F2: wazero runtime, grants, limits, a TinyGo or Rust example over blobs; benchmark against
   the same function in Go.
3. F3: rules (violations table per commit) and functions as rpcs and MCP tools.
