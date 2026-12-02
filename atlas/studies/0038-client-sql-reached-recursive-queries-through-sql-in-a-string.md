---
kind: study
number: 38
title: Client SQL reached recursive queries through SQL held in a string
status: accepted
date: 2026-12-01
public: false
summary: "The read-only check on client SQL reads DuckDB's parse of the query, but SQL passed as a string to query(), query_table() or json_execute_serialized_sql() is never parsed there, so a recursive query or files_at inside it ran. Fixed by refusing those functions in client SQL (ADR 0026)."
---

# Client SQL reached recursive queries through SQL held in a string

## What broke

Client SQL is every query a person or an agent writes: `ahto query sql`, the server's SQL
route, the MCP tool `source_run_query` and stored functions. Before it runs, `readOnly`
(src/query/workbench.go) serializes it with DuckDB's `json_serialize_sql` and refuses
recursive queries and `files_at`, whose tree walk is recursive. Both can run for a long
time on a large lake.

DuckDB's `query('...')`, `query_table('...')` and `json_execute_serialized_sql('...')` take
the SQL to run as a string. In the parse the string is a constant, so the check never sees
the SQL inside it. `SELECT * FROM query('WITH RECURSIVE ...')` and
`SELECT * FROM QUERY('SELECT * FROM files_at(...)')` passed the check and ran.

## Evidence (2026-12-01, origin/main 086fecd)

- Every client path reaches `readOnly`: `Engine.Select`, `SelectEach` and `SelectArrow` call
  `limited()`, which calls it. Stored functions use `SelectArrow`
  (src/source/function.go, src/source/arrow.go). Built-in functions run fixed SQL that
  ahto writes, not client SQL.
- The five forms (lower case, upper case, a quoted name, `query_table`,
  `json_execute_serialized_sql`) were written as test cases in `TestSelectReadOnly`, and
  all five ran before the change.
- The engine's other limits held: no external access, a locked config, a time limit
  (10 s default, 60 s maximum), and a memory cap at half the machine. So the gap was a
  long-running query within those limits, not a write or a read outside the lake.

## Fix chosen

`readOnly` refuses the three functions next to `files_at`. It matches the function name
DuckDB writes in lower case, so any spelling is caught. Parsing the string argument and
checking it too was turned down, because the argument can be an expression that is only
known when the query runs. ADR 0026 records the decision, and RFC 0004's Client SQL
section describes the check as it is now.

## What is not built

Built 2026-12-02 (issue 289): each client SQL query from RunQuery and StreamQuery runs in a
child process of the same binary with a wall-time kill, an `RLIMIT_CPU` backstop and, on
Linux, an `RLIMIT_AS` cap, so a query the check cannot foresee ends its own process and not
the server. RFC 0004's Client SQL section holds the design and the choices. The tests:
`TestQueryWorkerCap` (a runaway query is stopped with a CPU-cap error and the next query
answers; it failed before the change with a 30 s deadline error and no CPU error),
`TestQueryWorkerSameRows` (the same rows in process and from a worker, in and out of public
mode) and, on Linux, `TestQueryWorkerMemoryCap`; the whole `src/source` suite also passes
through workers on macOS and on a Linux host.

Not built: a memory cap by the OS on macOS (it does not enforce `RLIMIT_AS`; DuckDB's
`memory_limit` applies), and the Arrow answer route and run-view queries, which stay in the
server process.

## Record of the 2026-12-02 change (issue 289)

Asked: run each client SQL query in its own process with an operating-system cap, so a
query that outruns its limits cannot take the server with it.

Found (2026-12-02, tested on macOS and Linux CI): the memory cap through an address-space
limit is enforced on Linux only; macOS ignores it, so there DuckDB's memory_limit is the
only memory bound. A race-built worker on macOS does not stop at the CPU limit, so the
CPU-cap test skips there and runs on Linux under the race detector. The race runtime
reserves more address space than the memory cap, so that test skips under race. Starting a
worker per query costs time (about 0.7 s was seen under race); it is not yet measured in a
normal build, so the public-mode query_time test uses 2 s.

Decided: opt-in per process through RunQueryWorker, the same code path for in-process and
worker queries (streamSelect, queryStatus), built-ins, internal queries, run views,
lake-less engines and Arrow stay in process.

Built: src/source/isolate.go, isolate_unix.go, isolate_other.go, and tests in
isolate_test.go (CPU cap with a follow-up query, same rows, memory cap on Linux).
