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

## What is built and what is not

Built 2026-12-02 (issue 289): each client SQL query runs in a child process of the same
binary with a wall-time kill, a CPU cap (`RLIMIT_CPU` plus a `getrusage` check every 100 ms
on every unix) and, on Linux, an `RLIMIT_AS` cap, so a query the check cannot foresee ends
its own process and not the server. Every path a client reaches is capped: RunQuery and
StreamQuery, the Arrow route (the worker writes Arrow IPC frames over the same pipe),
stored function SQL, and queries of the run views (the parent reads the rows after
admission and hands them over). At most `query_running` workers run at once in every mode,
and each gets `query_memory` divided by that count, so together they stay within
`query_memory`. A worker ends when the gateway is killed (`Pdeathsig` on Linux, a `getppid`
poll on every unix). RFC 0004's Client SQL section holds the design and the choices.

The tests, all in `src/source/isolate_test.go`: `TestQueryWorkerCap` (a runaway query is
stopped with a CPU-cap error and the next query answers; no skip on macOS),
`TestQueryWorkerSameRows`, `TestQueryWorkerEveryPath` (Arrow route, function SQL and run
view stopped by the CPU cap), `TestQueryWorkerBounds` (slots, memory share, a second query
gets 429 while the one slot is taken), `TestStreamQueryCancelKillsWorker`,
`TestQueryWorkerEndsWithParent` and, on Linux, `TestQueryWorkerMemoryCap`. Fail before
(2026-12-02, each guard removed in turn): the parent-death test reports the worker still
runs after its parent was killed; the bounds test reports 200 where 429 is wanted; the
Arrow path run in process does not stop and the test times out. `TestQueryWorkerCap` passed
12 of 12 runs, each a fresh process, on macOS.

Latency, measured 2026-12-02 on a gateway at its own port: `SELECT 1` takes a median of
1.2 ms in process and 54 ms through a worker (95th percentile 58 ms). A pooled worker would
cut that and is a follow-up.

Added 2026-12-03: macOS does not enforce `RLIMIT_AS`, so the same 100 ms `getrusage` check
also compares the peak resident memory (`Maxrss`, bytes on macOS and KiB on Linux) with a
cap of 1.5 times the share plus 1 GiB, and ends the worker with the memory-cap answer
(`RESOURCE_EXHAUSTED`). It covers the Go heap and the Arrow buffers, which DuckDB's
`memory_limit` does not. A peak sampled every 100 ms can be passed by a fast allocation, so
it is a backstop with a small overshoot, not an exact limit. Test `TestQueryWorkerRSSCap`
(a worker holding 1 GiB of Go memory under a 600 MiB cap): without the check the query ran
to its timeout (504), with it the worker was stopped with the memory error, on macOS. Only the internal built-ins and a program that does not call
`RunQueryWorker` stay in process.

## Record of the 2026-12-02 change (issue 289)

Asked: run each client SQL query in its own process with an operating-system cap, so a
query that outruns its limits cannot take the server with it.

Found (2026-12-02, tested on macOS and Linux CI): the memory cap through an address-space
limit is enforced on Linux only; macOS ignores it, so there DuckDB's memory_limit is the
only memory bound. A race-built worker on macOS does not stop at the CPU limit through
`RLIMIT_CPU`, so a `getrusage` check in the worker backs it up on every unix. The race
runtime reserves more address space than the memory cap, so the memory test skips under
race. Starting a worker costs about 53 ms over an in-process query.

Decided: opt-in per process through RunQueryWorker, the same code path for in-process and
worker queries (streamSelect, queryStatus); every client SQL path uses the worker, and the
slot channel bounds them in every mode.

Built: src/source/isolate.go, isolate_unix.go, isolate_linux.go, isolate_notlinux.go,
isolate_other.go, and the tests listed above.

## Record of the 2026-12-09 change (issue 1374)

Asked: `TestQueryWorkerMemoryCap` failed on main (Linux CI, run 48329883026, 2026-12-09): the
over-cap query answered 429 "the query's process failed" instead of a message naming memory.

Found (read from code on 2026-12-09; the CI failure was not reproduced): that text is the
last branch of `exitMessage` in `src/source/isolate_unix.go`, reached when the worker ended
on its own with a non-zero exit and no signal. Under the `RLIMIT_AS` cap the Go runtime can
fail an mmap and end the process with its own `fatal error: runtime: out of memory` (exit
status 2) before the worker writes the memory error (`memoryCapMessage`) that
`outOfMemory` produces for DuckDB's error. The parent then sees an exit, no signal, and the
line only on stderr. Twenty runs of the test on a quiet Linux host
passed, so it depends on which allocation fails first. A helper worker that caps its address
space and allocates past it (Linux, single process, 2026-12-09) ends with the runtime's out-of-memory
fatal and exit status 2, and reached "the query's process failed" until the fix.

Decided: `exitMessage` takes whether the worker's stderr said "out of memory" or "cannot allocate"
(`tailBuffer.memory`, set when the line is written: a Go fatal error prints it first and a long
goroutine dump after it pushes it out of the 2 KiB tail, which the first Linux run of the
helper test showed). With a memory cap set, a non-signal non-zero exit with that note answers `memoryCapMessage`. A
signal exit, a worker with no memory cap and any other stderr keep their messages.

Built: `src/source/isolate_unix.go` (`tailBuffer.memory` in `isolate.go`, which also has the callers, the stub in
`isolate_other.go`). Tests in `src/source/isolate_exit_test.go`: the cases of `exitMessage`,
and a helper worker that caps its address space and allocates past it, so the Go runtime
ends it with its own out-of-memory fatal (Linux only).

Later, issue 2006: the same test failed once more on a slow runner, with "context deadline exceeded" after
34 seconds. Its cap was 2 GiB over the headroom, and the runner had not filled that before the query's time
ran out. The test now caps the worker 256 MiB over the headroom, so it reaches the cap much sooner. What it
proves is the same: without a cap, the answer does not name memory and the test fails.
