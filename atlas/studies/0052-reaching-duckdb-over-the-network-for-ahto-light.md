---
kind: study
number: 52
title: Reaching DuckDB over the network for ahto-light
status: done
date: 2026-12-04
public: false
summary: "ahto embeds DuckDB through cgo in nearly every package. This study lists where, compares the real ways to put DuckDB behind a network service (Quack, Flight SQL with GizmoSQL or our own, HTTP and Postgres-wire extensions), says honestly where a remote DuckDB is faster and slower than an in-process one, and recommends an ahto-owned Flight SQL service that reuses the query worker."
---

## Asked (owner, 2026-12-04)

An "ahto-light" build that does not embed DuckDB and reaches it through a separate service in a
Docker image we build, as a faster option for advanced users. Part of PRD 0011.

## How ahto uses DuckDB today

Measured by `grep -l duckdb` over non-test `.go` files on main at 84ab5320 (2026-12-04):

| Package | Files | What it does with DuckDB |
|---|---|---|
| `src/query` | 12 | `Engine` (`query.go`): an in-memory DuckDB with one view per lake table over the files the manifest names, plus the browse, find, heads, search and analysis SQL. 29 exported `Engine` methods. |
| `src/adapters/duckdb` | 10 | The one wrapper (`DB`, a `database/sql` pool): `Open`, `OpenStore`, `Appender`, parquet import and export, `Register` (Go functions called from SQL), `ReplacementScan`, `Attach`, extensions. `arrow.go` (tag `duckdb_arrow`) adds `QueryArrow` and `ImportArrow`; `arrow_off.go` returns `ErrArrowNotBuilt` without the tag. |
| `src/adapters/arrow` | 1 | Pure Go, no tag: the `Querier` and `Importer` interfaces and `WriteIPC`. DuckDB implements both. |
| `src/source` | 3 | `isolate.go`: every client SQL runs in a child process of the same binary (the query worker) with an OS memory cap, reading the SQL on stdin and returning rows or an Arrow IPC stream on stdout (RFC 0004, study 0038, #289). `source.go`, `workbench.go` call the engine. |
| `src/runs`, `src/task`, `src/debug` | 3, 2, 2 | Each keeps its own DuckDB file (`runs/runs.duckdb`, the task file, the debug file) through `duckdb.OpenStore`, with migrations. A second process opening one fails with "Conflicting lock". |
| `src/parse` | 1 | Builds SQL with `duckdb.QuoteText` for parsing. |
| `cli` | 4 | `query`, `migrate`, `doctor`, `version`. |

Build: `scripts/build.sh` runs `CGO_ENABLED=1 go build -tags duckdb_arrow -trimpath`. The tag
makes `ahto serve` answer `/arrow/v1/` and `query export --format arrow` work (RFC 0005). Release
binaries are 151 to 176 MB and DuckDB is a large part of that (#578, chunk 1 measures the split;
nothing here claims a number). The DuckDB Go module is `duckdb-go/v2 v2.20001.0` (released
2026-11-23), DuckDB v2.0.1 (2026-11-20).

The lake: plain Parquet files, bare git mirrors and a manifest (`docs/lake.md`). The engine opens
DuckDB in memory and reads the Parquet files through views. A remote DuckDB therefore needs the
same files: a shared volume, or the object store (`src/objstore`) through DuckDB's httpfs.

Two facts shape the seam:

1. Client SQL already crosses a process boundary (`source/isolate.go`). The worker protocol is a
   request on stdin, rows or Arrow IPC on stdout. A network version swaps the pipe for a stream.
2. Much SQL is not client SQL. The `source_*` and `function_*` tools, the head index
   (`head_reach`), `HoldersOf`, the macros and the memo tables run in process through
   `Engine`, and Go code sits between statements (`heads.go` fills tables in steps, with state in
   Go maps). That logic cannot move behind a plain "run this SQL" call without moving it too.

## The options

All versions and dates read from the primary sources on 2026-12-04.

### A. Quack, DuckDB's own client-server protocol

- Source: github.com/duckdb/duckdb-quack (MIT, last push 2026-12-02); announced 2026-05-12
  (duckdb.org/2026/05/12/quack-remote-protocol); docs at duckdb.org/docs/2.0/quack/overview.
- The earlier assumption that DuckDB has no network server is out of date: `CALL quack_serve('quack:localhost', token = ...)`
  starts one and the DuckDB docs name Quack as the way to write from several processes
  (duckdb.org/docs/2.0/connect/concurrency).
- The README calls it a pre-release and experimental. The FAQ says it is beta, "breaking changes
  are expected" and "the protocol is not yet stable". Quack v3 (DuckDB 2.0) is not wire
  compatible with v1 (DuckDB 1.5), per the search summary of the docs.
- Clients are other DuckDB instances. The FAQ says both client and server are DuckDB. The format
  is `application/duckdb`, DuckDB's internal serialization, with no published spec. A Go client
  without libduckdb would have to reimplement an unstable private format.
- Fit: the server side is excellent (official, MIT, concurrent clients, FAQ: a few thousand
  writes per second on 8 CPUs and 32 GB; scales to "a few terabytes"; no distributed query).
  The client side defeats the goal: a gateway that speaks Quack through DuckDB still links
  libduckdb, so it is not light.

### B. GizmoSQL, Flight SQL over DuckDB

- Source: github.com/gizmodata/gizmosql, release v1.42.5 (2026-12-01); image
  `gizmodata/gizmosql` on Docker Hub; C++.
- Core is Apache 2.0, enterprise features are proprietary (README). TLS, mTLS, password and
  JWT auth, init SQL, Linux amd64 and arm64. DuckDB v1.5.6 stable, v1.4.5 LTS, v2.0.1 edge.
- The README says GizmoSQL "is in maintenance mode" and recommends a successor named
  Hardcharger, which this study did not evaluate.
- Clients: JDBC, ODBC, Python ADBC built on the Go ADBC driver (README). The Go side is the
  Apache Arrow ADBC Flight SQL driver, pure Go.
- Fit: runs today with no code, but it is a third party in maintenance mode, it would not know
  ahto's views, macros or lake manifest (we would ship init SQL that rebuilds them), and the
  split between core and proprietary code is a risk for an image we publish.

### C. An ahto-owned Flight SQL service (recommended)

- A Go service built on `github.com/apache/arrow-go/v18/arrow/flight/flightsql` (arrow-go
  v18.9.0, 2026-11-16, Apache 2.0, `flightsql` has a server, `server.go`) wrapping the existing
  `src/query` engine and `src/adapters/duckdb`. The repository already depends on arrow-go
  (`src/adapters/arrow`, `source/isolate.go`).
- The client is the same module's Flight SQL client (`flightsql/client.go`) or the ADBC Go
  driver. Both are pure Go: the light gateway needs no cgo, so it cross-compiles with plain
  `go build` and ships small.
- Reuse: `query.Open` and `Engine` (views, macros, `LockDown`, the read-only check),
  `duckdb.DB.QueryArrow` and `ImportArrow` (needs `duckdb_arrow`), `arrow.WriteIPC`, the worker
  admission and caps of `source/isolate.go` (memory cap, slots, timeout), `OpenStore` for the
  three store files.
- Cost: we own it. Auth, TLS and version handshake are ours (arrow-go has basic auth and
  middleware hooks, `server_auth.go`).

### D. HTTP extensions (Query.Farm httpserver)

- github.com/Query-farm/httpserver, MIT, last release v0.1.9 (2025-08-12), pushed 2026-12-01.
  Serves SQL over HTTP with JSON results. JSON is the wrong format for the volumes ahto
  streams (Arrow IPC exists for that reason), and the extension is community, not core.
  Rejected.

### E. Postgres wire front

- PostHog duckgres (MIT) says it was discontinued on 2026-10-08. Snowflake-Labs pg_lake
  (Apache 2.0, v3.7.4, 2026-11-30) and duckdb/pg_duckdb (MIT, v1.2.2, 2026-11-23) put DuckDB
  inside Postgres, which adds a Postgres to run and a type translation (Arrow to the Postgres
  wire text or binary rows) on every result. Rejected for the engine path; it could be an extra
  surface later.

### F. MotherDuck and the Query.Farm airport extension

- MotherDuck is a hosted service with its own protocol (per its own blog on Quack's relation);
  it fails "a Docker image that we build". Airport is a DuckDB client for Flight servers
  (github.com/Query-farm/airport, MIT), so it is the opposite direction: DuckDB reading from
  a Flight server. Neither fits.

## Is it faster? An honest account

Nothing below is measured by ahto. Each line cites a source or says what to measure.

Faster or better for a remote service:
- No cgo in the client: a plain static Go binary. #578 is already working on size; whether
  the light binary is "faster" at start-up, and by how much, is for #578 chunk 1 to measure.
- A shared warm cache: today every `ahto` process rebuilds DuckDB's buffer cache, the
  `head_reach` memo and the views. One long-lived service serves many gateways from one warm
  state (the memo lives in `Engine` per process).
- A bigger machine: the service can sit on the host with the RAM and the lake disk while
  gateways run on small ones. The demo caps DuckDB at 4 GB of a 10 GB unit
  (`scripts/demo-server.sh`).
- Writers: one process owns each store file, so `serve`, the CLI and a timer job stop meeting
  "Conflicting lock". DuckDB documents one writer process per file and names Quack for more
  (duckdb.org/docs/2.0/connect/concurrency).

Slower for a remote service:
- Every statement pays a network round trip and Arrow serialization; in process pays neither.
  The `source_*` tools and the head index issue many small statements. A chatty path can
  lose more in round trips than a big machine gains. This is the main risk and the first
  thing the spike must measure.
- The lake files must be reachable by the service: a shared volume or the object store.
  The latter adds read latency that local NVMe does not have.
- Two processes to run, version and secure instead of one.

So "faster" may hold for start-up, size, cross-compiling and many gateways sharing a lake
(to be measured by #578 chunk 1 and the #701 spike), and may not hold for a single user on one laptop. Ship ahto-light as an option, never the default,
and let the benchmark decide the wording (the stability rule: bench against main, numbers in
the PR).

## Recommendation

Option C, with the service built from this repository, in two steps:

1. Step one, client SQL only. Add the service (`ahto query-service`, a subcommand of the full
   binary, so it reuses every line of `src/query`) and make the isolate worker pluggable: the
   in-process pipe today, a Flight SQL stream tomorrow. This is the seam that already exists
   (`source.RunQuery`, `StreamQuery`, the Arrow query route). The light gateway can then answer
   `ahto query` and `/arrow/v1/`.
2. Step two, the engine. Extract an interface from `query.Engine` (its 29 exported methods;
   `SQL`, `Each`, `Explain`, `Export` first) that `src/source` depends on, with the current
   `Engine` as one implementation and a remote one that calls typed Flight actions. The
   logic that sits between statements (heads, memo) stays inside the service. The three
   stores (`task`, `runs`, `debug`) go behind the same service through `database/sql` over ADBC.

Build tag: a new tag `ahto_light` (no cgo) selects the remote implementations and leaves out
`src/adapters/duckdb`; `go list -deps` must show no duckdb-go in the light binary (acceptance).

Watch Quack: when its protocol is declared stable and a non-DuckDB client or a published
format appears, it could replace the Flight transport behind the same interface. Reconsider
GizmoSQL only if it leaves maintenance mode.

Open questions for the spike: round-trip cost of the `source_search` and `source_get_file`
paths against a local service; which crawl and parse code (`src/parse/run.go`) needs DuckDB in
the client; lake access (shared volume first, object store later).

## Each statement in a worker (2026-12-04, #771)

Asked: the query service ran `engine.SelectArrow` in its own process, with no operating-system
cap, so one runaway statement could take the service down. Found: `src/source/isolate.go`
already did this for the gateway (a child of the same binary, `RLIMIT_CPU` and, on Linux,
`RLIMIT_AS` and an RSS watch, a slot per worker, two spare workers, rows back as an Arrow
IPC stream). Its pool state lived on `source.Server`, so the service could not use it
without a second copy.

Decided and built: the pool moved to an exported `source.Workers` (`NewWorkers`,
`SelectArrow`, `Close`) that `Server` and `queryservice.Service` both hold; `takePlace`
became a free function used by the worker pool and the workbench. No isolation code was
added: the service calls the same `selectArrow` as the gateway's Arrow route, so a public
program that cannot start a worker still refuses client SQL (`errNoWorker`). The service
program must call `source.RunQueryWorker` first in `main` (it already does) and so must the
test program of `cli`.

Measured on the Linux server (load average 8 to 13 on 16 cores, `uptime` in the pull
request), `AHTO_SPIKE=1 go test -tags=duckdb_arrow -run QueryServiceSpike ./cli`, two
runs each: a one-row statement over Flight SQL went from 15 to 16 ms (main) to 107 to
110 ms; the 100000-row statement from 81 to 87 ms to 211 to 216 ms. That is the price of the
process (start, opening the lake, the Arrow stream through a pipe), paid by the gateway too;
what it buys is shown by `TestQueryServiceIsolation`: a statement past a 2 s timeout answers
`DEADLINE_EXCEEDED`, one past `query_memory` answers `RESOURCE_EXHAUSTED`, and the next
statement is answered. A worker that stays warm between statements removes most of the
cost (below, #840).

## A warm worker between statements (2026-12-05, #840)

Asked: since #771 every statement paid the process (start, opening the lake): a one-row
statement about 108 ms against 16 ms in process. Keep a worker warm between statements and
keep what the worker buys (memory and time caps, a crash ends only its own process). One
implementation: the gateway and the query service share `source.Workers`, so the pool there
was extended and no second one added.

Found: the pool already held two spare workers, each started ahead of its statement, but a
worker answered one request and exited (stdin closed after the request, one gob stream per
process). Nothing else in the repository started workers.

Decided and built (`src/source/isolate.go`, `isolate_unix.go`):

- The request and answer gob streams persist, and the worker loops over requests. The last
  frame of a statement carries `End`; a worker that will exit says `Retire`. The parent puts a
  worker back in the pool only when the answer ended, it did not retire and the wall kill did
  not fire. A consumer that releases a result before its end kills the worker (it may be
  mid-statement).
- Caps hold per statement. The kernel `RLIMIT_CPU` is now a lifetime of four statement caps
  (`caps.Life`); a watch inside the worker compares the CPU time since the statement began
  with the statement cap and kills at it, as before. Memory is checked against the cap as a
  high-water mark. After a statement the worker retires when it has answered 256 statements,
  or used half its lifetime CPU or half its memory cap, so a cap never ends a worker between
  statements. A cap, an out-of-memory, a context error or an open failure retires it at once.
  A warm worker that waits exits after five minutes (the pool drops it a little earlier).
- Freshness: the engine key is `Engine.Snapshot()` (the lake positions, `lake.Position`, the
  same string `OpenChanged` compares), or `runs` for views of runs only. A worker holds one
  engine and reopens it when the key of the next statement differs, so a worker never answers
  from a lake older than the one the gateway's engine reads. After a crawl publishes, the
  gateway's engine refreshes and its snapshot changes; the next statement reopens the lake
  in the warm worker. The pool prefers a warm worker with the same key, then a fresh one.
- Arrow consumers that read to the end settle the frame after the IPC end marker, so the
  worker can be reused.

Tests (`isolate_warm_test.go`, `isolate_test.go`): the same warm pid answers the next
statement; a warm worker killed from outside is replaced and the next statement works; a warm
worker past its CPU cap ends, does not return to the pool, and the next statement works; after
a new commit, crawl and `refresh` the warm worker's answer holds the new row.

Measured on a Linux test host (Go 1.27.4, 48 cores), `AHTO_TIMINGS=15 go test
-tags=duckdb_arrow -run TestQueryWorkerTimings ./src/source`, `f.srv.workers.SelectArrow`
read to the end, 15 calls after the first:

| Case | Before: first | Before: later (min / median / max) | After: first | After: later (min / median / max) |
|---|---|---|---|---|
| One row | 143 ms | 83 / 88 / 98 ms | 125 ms | 2 / 2 / 5 ms |
| 100000 rows | 114 ms | 104 / 108 / 121 ms | 23 ms | 18 / 21 / 23 ms |

Load average was 10.6 to 12.3 before and 8.4 to 13.9 after. These timings are at the pool (no network in between); the Flight SQL figures of #771 above
were taken over loopback with a different harness and are not comparable digit for digit.

Found in CI on PR #873 (run 47446558313, 2026-12-04): `TestQueryServiceMetadata` failed with
DeadlineExceeded in the Flight SQL `GetTables` with include_schema. That call reads the schema
of every table, one statement each, under one 10 s timeout. It released each reader unread, and
a reader released before its end kills its worker, so every table paid a process start and a
kill: the warm worker was never reused there. On an idle build host the test took 4.7 s on main
and on the branch (6 of 6 runs passed on each, `-count=1`); under CI load it passed 10 s. Fix:
`Workers.Schema` reads the one row to the end before it releases, so the worker stays warm;
`DoGetTables` uses it. The same test then takes 1.5 s (6 of 6). New test
`TestQueryWorkerSchemaKeepsWorkerWarm` fails before (no warm worker waits) and passes after.
Rule: a consumer that only wants the schema still reads the answer to its end.

Known gap: a warm worker that dies after the pool handed it out and after its request was
written (not before) surfaces as the error of a worker that ended with no answer; the next
statement works. A worker killed while it waits is found when the request is written and
replaced without an error.

## Result of step one (2026-12-04, #701)

Option C was built as recommended: `ahto query-service` (`src/queryservice`) is a Flight SQL
server on arrow-go v18.9.0 (`flightsql.BaseServer`, `GetFlightInfoStatement` plus
`DoGetStatement`). A statement runs when it is planned, so the answer's schema is known and
the reader waits (at most a minute, at most 64) for the client's DoGet, whose ticket is
good once. It calls `engine.SelectArrow`, the call of the gateway's HTTP Arrow route, so the
statement rules and the email hiding are the same. A Go Flight SQL client returns the same
rows as `ahto query sql -o csv` for the fixed statements of `cli/queryservice_test.go`.

Round trip, small and large result, in process against over Flight SQL on loopback
(`AHTO_SPIKE=1 go test -tags=duckdb_arrow -run QueryServiceSpike ./cli`, the history fixture
lake, 100000 rows of three columns for the large one) are in the pull request of #701. The
transport adds little next to the query on loopback; the open risk named above, the
chatty `source_*` paths over a real network, is step two and is not measured here.

Not done in step one (done in #771, below): the per-query worker process with operating-system caps
(`source/isolate.go`) is not applied to the service; the engine runs in the service process
with its own limits, the row cap, the timeout and the slot count.

## Browsing the lake: the metadata calls (2026-12-04, #775)

Question: a generic Flight SQL tool (a JDBC or ADBC client, a BI tool) lists catalogs,
schemas and tables before it runs a statement. Step one answered `Unimplemented` to all of
them, so such a tool could connect and not browse.

Found: arrow-go's `flightsql.BaseServer` has an `Unimplemented` default for each metadata
call and a reference schema for each answer (`schema_ref`, v18.9.0). The lake already
has one list of tables: `lake.Tables` plus `query.Engine.Derived()`, which
`source.Server.GetSchema` shows to the workbench. DuckDB's own catalog is not the list, as
the shadow views it holds are the lake tables and a client must see only what `SELECT` may
read.

Decided: `src/queryservice/metadata.go` overrides `GetCatalogs`, `GetDbSchemas`,
`GetTableTypes` and `GetTables` and builds each answer from that one list, with one catalog
(`ahto`), one schema (`main`) and one table type (`TABLE`). The calls are stateless: the
ticket of the answer is the command, and `DoGet` builds the rows again, so nothing waits
in the pending map and no slot is held. The one exception is `include_schema`, which plans
`SELECT * FROM <table>` through `Engine.SelectArrow`, reads the Arrow schema of the plan
and takes one query slot, so it is bound like a statement. Filter patterns follow SQL
`LIKE`.

Added in the same PR (#837): `SqlInfo` already named the server and its read-only flag;
it now also reports the server version (the CLI's version, passed in `Options.Version`). The
primary, exported, imported and cross-reference key calls answer an empty set with their
`schema_ref` schema, through the same `metaInfo` and `oneBatch`, because the lake declares
no keys. XDBC type info answered an empty list at first; a real list followed (#839, below).

Built and proven: `TestQueryServiceMetadata` drives the arrow-go flightsql client against
a crawled lake: the four calls, SqlInfo (name, version), the key calls and XDBC types (empty), the catalog filter, a `LIKE` pattern, the table type filter
and `include_schema` for every table.

## One table walk and a real XDBC type list (2026-12-04, #849, #839)

Asked: the `include_schema` walk of `GetTables` (#838) and the workbench's `GetSchema`
listed the lake's tables twice, so a change to one (filter, order, hidden table) could make
the two answers disagree; and XDBC type info (#837) answered an empty set.

Found: `queryservice.DoGetTables` sorted `lake.Tables` and `Derived()` together and read
each Arrow schema with `engine.SelectArrow` in process, while #841 runs every statement of
the service through `Workers.SelectArrow`, a capped worker process. `source.GetSchema` listed
`lake.Tables` in code order and then the derived tables. `lake.Columns` gives only seven
SQL types to the lake tables: VARCHAR, BLOB, BIGINT, INTEGER, SMALLINT, BOOLEAN, DOUBLE.

Decided and built:

- `src/source/tables.go`: `ListTables` (the lake's tables in `lake.Tables` order, then the
  derived ones) and `WalkTables` (read each table in order, stop at the first error). Both
  callers use them; each keeps its own reader, the workbench's columns as text, the service's
  as an Arrow schema. The service's order is now the workbench's (lake order, not sorted).
- The service reads each schema with `Workers.SelectArrow`, under the statement timeout and
  one query slot, so the include_schema reads obey the same worker caps as a statement.
  Errors go through `fail`, the public status path. The workbench's `GetSchema` still
  reads derived columns in process with `DESCRIBE` (a worker runs a SELECT only); it is a
  short metadata read and was not changed.
- `GetXdbcTypeInfo` lists the seven lake types and TIMESTAMP (derived tables of functions)
  with JDBC type codes, and filters by `data_type`. An unknown code answers an empty set.

Proof: `TestGetTablesSchemaMatchesWorkbench` (same tables, order and column names as the
workbench view for one lake) and `TestGetXdbcTypeInfo` (the types, the filter, an unknown code).

## Follow-ups of step one: parked statements, errors, folds (2026-12-04, #809 to #812)

Asked: the gate review of #770 left four non-blocking items.

- Parked statements (#809). Found by test, 2026-12-04: releasing the query slot once the
  answer is parked does not help. A parked reader holds one connection of the engine's pool
  (10 by default, `adapters.Pool`), so ten planned and never fetched statements made the
  eleventh call wait on the pool, with all slots free. Decided: keep the slot with the
  statement and cap what one peer may leave parked at one slot fewer than the service has
  (`parkCap`, 3 of 4 by default), counted per host. Another host always has a slot; the
  64 and one minute bounds stay. A client behind one NAT shares its cap, which is the
  price of a cap without sign-in identities. Not chosen: plan with a schema-only query and
  run at DoGet, which holds nothing but runs the planner twice; it is the way to go if a
  peer cap proves too coarse.
- Token in clear text (#810): `ahto query-service` logs a warning at startup when a token
  is set, the listener is not loopback and TLS is off (`queryservice.ClearToken`).
- Error text (#811): `source.PublicStatusOf` is `source.StatusOf` with a fixed message for
  an Internal status, so a lake path in an engine error never reaches a Flight SQL client;
  the service logs the cause. The gateway keeps `StatusOf` and its text.
- Folds (#812): `grpcError` is now `source.StatusOf` and the one-line wrapper is gone;
  `lake.OpenChanged` is the one manifest poll (lake ids and sequences) behind
  `source.Server.open` and `queryservice.Service.refresh`; `protocol.TLS.Validate` is the
  "cert and key go together" rule of `protocol.tls` and of `--tls-cert`/`--tls-key`.
  Found: `ahto serve` has no token flag and no TLS flag parsing of its own (its TLS is
  `protocol.tls` in settings, its guard the write token), so the token parsing stays in
  `cli/queryservice.go`; only the TLS rule was shared.

## Result of step two (2026-12-04, #702)

The light build is option C's client. Design choices and what they cost:

- The engine cannot be stubbed behind a build tag: its methods return driver types, and the
  default `cli` package imports DuckDB in many places. So the light build is a separate
  entrypoint (`entrypoint/main_light.go`, tag `ahto_light`) over the small package
  `src/light`, not a flag inside `cli`. The default build is unchanged.
- The narrowest interface is one method, `SelectEach` (head once, then each row), plus
  `SelectArrow` for the Arrow route. `*query.Engine` and the Flight SQL `light.Client`
  both satisfy them, so the SourceService of the light build (`RunQuery`, `StreamQuery`) is
  written once over the interface.
- The service's wire API is read-only SELECT. That covers `query sql|file`, the MCP tool
  `source_run_query` and the Arrow route. It does not cover the typed rpcs (blame, holders,
  heads, the stores), which run engine code that calls many statements. Serving them from a
  light build means either typed Flight actions on the service or the full build; both are
  follow-ups. The gateway of the light build says so by allowing only the two rpcs.
- The honest line on speed: each statement is now a network round trip. One
  `source_run_query` costs the same query plus the transport; a path that runs many
  statements (the chatty `source_*` paths) would pay the round trip per statement. That is
  why the light build is an option for advanced users and never the default.

Measured (a Linux test host, 2026-12-04): no duckdb module in the binary; the static light
binary is a fraction of the full one and starts in about 10 ms against about 150 ms for the
full binary (sizes and the run are in the PR). Numbers of the default build against main
(`mise run bench:mcp`) are in the PR: the default build changed only in the build tag of
the entrypoint and in where the row limits live.

## Measured on a Linux test host and in a cluster (2026-12-04, #773 and #774)

Asked: record the spike's small and large round trips on a Linux test host (#773), and install the
Helm chart with `queryService.enabled` in a throwaway cluster and run a Flight SQL query against
the Service (#774). Both follow #701 (PR #770).

### The round trip (#773)

`AHTO_SPIKE=1 go test -tags=duckdb_arrow -run QueryServiceSpike ./cli`, as a compiled test
binary, run six times in a row on a Linux test host (48 cores, Linux, Go 1.27.4, a private build
cache, deleted after), main at a7f36378. The script waited up to 10 minutes for a 1-minute load
under 4 and did not get it: the machine was never quiet, so every number below was taken under
load. Small is `SELECT count(*) FROM commits` (1 row); large is 100000 rows of three columns.
In process is `engine.SelectArrow`; flight is the same statement through the service on
loopback with a Go Flight SQL client (plan, then DoGet, all batches read).

| Run | Load 1/5/15 min before | small in-process ms | small flight ms | large in-process ms | large flight ms |
|---|---|---|---|---|---|
| 1 | 30.9 / 21.2 / 18.4 | 15.13 | 16.96 | 71.14 | 85.26 |
| 2 | 32.4 / 21.6 / 18.6 | 14.43 | 17.19 | 79.78 | 99.51 |
| 3 | 30.0 / 21.3 / 18.5 | 15.64 | 18.18 | 71.80 | 91.00 |
| 4 | 27.9 / 21.1 / 18.5 | 16.38 | 16.14 | 76.17 | 79.43 |
| 5 | 26.3 / 20.9 / 18.4 | 16.07 | 16.69 | 73.60 | 86.54 |
| 6 | 26.3 / 21.0 / 18.4 | 14.24 | 15.33 | 70.77 | 81.23 |
| median | 27 to 32 (1 min), 21 (5 min), 18 (15 min) | 15.4 | 16.8 | 72.7 | 85.9 |

The load after each run was within 3 of the load before it (24.5 to 32.4 at 1 minute).
Reading: the service adds about 1.4 ms to a small query (9 percent) and about 13 ms to a
100000-row Arrow result (18 percent) on loopback, with the spread between runs (10 to 20 ms
on large) as large as that gap. DuckDB's own time dominates both. This is loopback: it prices
the Flight SQL framing and the gRPC copy, not a network. A cross-host or cross-cluster number is
still open (the chatty `source_*` paths, below), and a quiet machine would tighten the spread
but is not expected to change the order.

### The Helm install (#774)

`scripts/deploy-check.sh helm-kind` (the existing kind smoke, `mise run helm:kind`) gained two
switches: `AHTO_IMAGE` runs it with an image built from the tree (the latest release, v0.1.8,
has no `query-service`), and `AHTO_QUERY_SMOKE=1` adds a step after the crawl. The step makes
the token Secret, upgrades the release with `queryService.enabled=true`, waits for the second
Deployment, port-forwards the Service, and runs `TestQueryServiceRemote` (cli/queryservice_test.go,
skipped without `AHTO_QUERY_ADDR`; it reuses `flightRows` of the unit tests): count the commits
of the lake the gateway crawled, and a call without the token is `Unauthenticated`.

Run on a Linux test host (kind v0.33.0, kubectl v1.37.3, helm v4.3.2, all already installed there; the
image built there with the repository's Dockerfile `source` target, 5.5 minutes under load
about 25): the release installed, `helm test` passed, an in-pod crawl of a public repository
wrote 36 commits to `/data/lake`, the query service answered a Flight SQL
`count(*)` through the Service with 36, the unauthenticated call was refused, the upgrade
and the second `helm test` passed, uninstall left the data claim, and the cluster was deleted by
the script. The chart needed no fix: the pod's read-only data mount, the token Secret, the
exec health check and the selector labels (the gateway Service never reaches the query pods)
all worked as written. Not covered: TLS (`tlsSecretName`), a second node (the claim is
ReadWriteOnce), and a Service of another type.

## Folds and checks after the review of #833 (2026-12-04, #845)

Asked: the review of #833 found duplicates and gaps in the light build, none blocking.
Found (searched 2026-12-04 on origin/main 64a21917): `intParam` and the 1 MiB query body
limit were in `src/light/service.go` and `src/source/arrow.go`, and the `timeout=` parse
was in both too; the light text table printed NULL as `-` and printed times and bytes as
the driver's text, where `ahto query` prints NULL, RFC 3339 times and quoted bytes
(`cli/query.go` `cell`); the light `--limit` went unchecked to the service; the light
client sent the token in plain text to any address; the light build had no health check;
the env names of the client repeated literals of `cli/queryservice.go`.

Decided and built:

- `src/internal/selectlimits` (stdlib only) holds `IntParam`, `DurationParam` and
  `MaxQueryBytes`; both Arrow routes use them. The graph of `./src/source` is unchanged.
- One cell formatter, `records.Cell` (stdlib only, so both builds share it). The light
  `Cell` now gives times as `time.Time` (UTC) and bytes as `[]byte`, and the null type as
  nil, so the text is the same in both builds and JSON times match too.
- `ahto query --limit` of the light build goes through `selectlimits.Check` before any
  call.
- `light.WarnPlainToken` writes a stderr warning when a token goes without TLS to a
  non-loopback address (`loopback.Addr`).
- `Health` moved from `src/queryservice` to `src/light` (it needs only gRPC), so
  `ahto health` of the light build and `ahto query-service --check` of the full build are
  one function. It checks TLS and the CA like a query; only the container check of a
  service on this host (`--check`) skips verification (`Options.SkipVerify`, no flag sets
  it), so a man in the middle cannot answer `ahto health --tls` for a remote service.
- Review fix (HOLD at 9b2aea03): the light `listValue` used `structpb.NewValue`, which
  rejects `time.Time` and sends bytes as base64 text only by accident. `jsonValue` moved
  from `src/source/workbench.go` to `jsonval.Value` (already in the graph of
  `./src/source`), and both builds use it: time in RFC 3339 UTC, bytes in base64, NULL as
  null. Folds `jsonValue` vs `listValue` of #856.
- The client env names are pinned by a test against `EnvPrefix`; `--token-file` of the
  full build now reads the constant of `light`.

## CI guard, release archives, size and start-up (2026-12-04, #829 and #831)

Asked: a CI guard for the light build (#829), light archives in `scripts/build.sh` (#831), and
the size and start-up numbers #702 asks for.

Found: #702 is met for `query sql`, `query file`, `serve`, the no-duckdb dependency proof and
the docs section (`docs/gateway.md`, "ahto-light"). Not met, and not buildable without a
workflow change: the release job shipping the light archive and the service image (`.github/`),
and the benchmark against main of the typed `source_*` paths (the light build has none; only
`source_run_query` exists, so there is nothing to compare yet). #702 stays open for those.

Decided: no new CI job. CI runs `mise run ci`, so the guard is a mise task, `build:light`, in
`ci`'s `depends` (`check` stays the developer gate). It builds with `CGO_ENABLED=0 go build -tags
ahto_light ./entrypoint`, fails when `go list -deps` or `go version -m` of the result names a
duckdb module, and removes its output. `scripts/build.sh` takes `AHTO_LIGHT=1`: the same
target arguments, archives `ahto-light-<os>-<arch>.tar.gz` (`.zip` and `ahto-light-windows-amd64.exe`
inside for Windows), no raw binary (that exists for the full build's transition only), and
`dist/SHA256SUMS-light` so a light run never overwrites the full run's sums. It needs no `CC`:
`CGO_ENABLED=0` makes every target static and buildable on any host. `scripts/assets.txt` is
unchanged (get.sh keeps a verbatim copy of it); the light prefix is `asset_prefix` plus `-light`.

Measured (2026-12-04, Apple M-series Mac, darwin/arm64, Go 1.27.4, version stamped, `-s -w`):

| Build | Raw binary | Archive | `ahto version`, median of 30 |
|---|---|---|---|
| light darwin/arm64 | 27 MB | 9.4 MB | 8.3 ms |
| full darwin/arm64 (the installed 2026-12-04 build, cgo, duckdb) | 153 MB | not packed | 52.9 ms |

Other light targets (raw / archive): darwin/amd64 29 / 10 MB, linux/amd64 28 / 10 MB, linux/arm64 26 / 9.0 MB,
windows/amd64 29 / 10 MB. `file` shows linux/amd64 as statically linked. The light build is about 5.6 times
smaller and starts about 6 times faster; both are the cost of not linking DuckDB, not a query speed claim: every
statement of the light build is still a network round trip to the service.

Not built here (needs `.github/` and a workflow audit): the release job calling `AHTO_LIGHT=1
scripts/build.sh` and uploading the archives and `SHA256SUMS-light`, and the service image. Follow-up
issue, `Refs #831`.

## One Arrow route handler and one row converter (2026-12-04, #856)

Asked: the Arrow query route existed twice (`arrowQuery` in `src/source/arrow.go`,
`serveArrow` in `src/light/service.go`), and `listValue` existed twice.

Found (code read 2026-12-04, main at 6d010666): `jsonValue` was already folded into
`jsonval.Value` by #851, so both `listValue` copies were one-line loops over it. The two
route handlers differed only in the selector (admission, state, repository check and the
worker in the full build; a context with the timeout in the light build) and in how the
limit error was wrapped. `query.SelectArgs` already calls `selectlimits.Check` and only
wraps its error as an invalid argument, which is the status the light route sent, so the
route needs no second check.

Decided: the handler goes in `src/protocol` (`ServeArrowQuery`, `ArrowHeaders`), which
both builds already import and which already sits in the graphs of both `./src/source` and
the light entrypoint, so the light graph gains no package. It takes an `ArrowSelect`: the
checked SQL, rows and timeout in, a reader and a `done` out. The row converter is
`jsonval.List`. `query.SelectArgs` stays for the rpcs (it names the errors of the engine).

Built: `protocol.ServeArrowQuery` used by both `arrowQuery` and `serveArrow`;
`jsonval.List` used by both services; `source.arrowHeaders` is `protocol.ArrowHeaders`.
Tests: the route checks (SQL from the query or the body, limit, timeout, the 1 MiB cap)
before the selector runs; one timestamp, blob and NULL row gives equal protobuf rows from
the full and the light RunQuery (`TestWorkbenchMatchGit`). `go list -deps` of the light
entrypoint is 500 packages before and after, and of `./src/source` 712 before and after,
with identical lists.

## Warm worker follow-ups: fresh lake and one retry (2026-12-05, #880, #881)

Asked: two follow-ups the gate of #873 found. (#880) right after a crawl one `source_run_query`
statement could still read the previous snapshot, until the gateway refreshed its lake position
(about 0.4 s, 1 of 8 smoke runs); the one-shot worker always opened the newest lake. (#881) a
reused warm worker that died before its first frame (a life cap, a crash) gave the caller a "no
answer" error with the context still live.

Found: the worker key was `Engine.Snapshot()`, the position of the gateway's engine, which
the poll (`source.PollInterval`, 1 s) refreshes. A warm worker keyed on it reopens the lake only
after that refresh. Reading the lake's own position needs no manifest parse: the position is
`<lake id>:<manifest sequence>` per lake, and the id is in the `LAKE` marker and the sequence
in the name `manifest/current` holds.

Decided and built:

- #880, code fix, not docs. `lake.CurrentPosition(settings)` reads those two small files for
  each lake (the same dirs and order as `OpenAll`, now one `lakeDirs` helper) and gives the
  string `lake.Position` would give; when it cannot tell it says so and the engine's position
  is used. `Workers.snapshot` is the key of both the rows path (`streamIsolated`) and the
  Arrow path (`arrowIsolated`, which `Schema` and `SelectArrow` use). The statement can now read
  a newer manifest than the gateway's own tools; that is the freshness the one-shot worker had.
- #881. `workerProc` records that its worker was reused (warm) and whether any frame came.
  When a reused worker ends with no frame and the context is live, the statement is started
  again once with `workerRequest.fresh`, which skips the pool and uses a new process. Never
  retried: a worker that sent a frame (so a result is never run twice or mixed), a worker that
  was new, a worker that sent its own cap or error status (that is a frame), a cancelled
  context. A cap the new process hits is the answer. A kernel kill of a warm worker by its
  lifetime CPU limit sends no frame; it is told apart by its exit and not retried (#888).
  The Arrow path retries the same way before it returns the reader.

Tests (`isolate_warm_test.go`, `src/lake/locations_test.go`): a query after a crawl and with no
`refresh` sees the new commit; a warm worker that is stopped, handed a statement and killed
answers it from the retry; a warm worker killed after its first frame returns the error and the
statement ran once; `CurrentPosition` equals `Position(OpenAll)` before a first publish, after
each publish and over two lakes.

### Bench (2026-12-05, shared build host under load average 77 to 96)

`TestQueryWorkerTimings`, `AHTO_TIMINGS=15`, 3 rounds each, main versus this branch. Medians of 15 warm calls:

| statement | main (ms) | branch (ms) |
|---|---|---|
| one row | 7, 5, 4 | 5, 5, 4 |
| 100000 rows | 37, 27, 25 | 27, 28, 27 |

No measurable per-statement cost: the two small file reads are inside the noise of a loaded host. On main the new snapshot test and the warm-death test fail; the after-first-frame test passes on both, as it should.

### Life-cap kills are not retried (#888)

A kernel life-cap kill sends no frame, so it looked like an early death. `workerProc.retryable` now also checks `exitMessage`: when the death reads as the CPU cap, the statement is not retried. A runaway statement runs once. Test: `TestWorkerRetryableSkipsLifeCapKill`.

## Typed actions on the query service (2026-12-05, #830)

Asked: let the light gateway offer `source_*` tools that run engine code (blame, holders,
heads, the stores). The light build sent only read-only SELECT over the service.

Measured (a shared build host, loopback, load average about 85, `AHTO_SPIKE=1 go test -run
TestLightRoundTrips ./cli/`): one `SelectEach` of `SELECT 1` 6.4 ms, of `count(*)` over
commits 28 ms (each statement is planned and run in a worker, see #771 and #840); a typed call
`ListRepositories` 0.24 ms, `GetSchema` 0.27 ms. The earlier spike numbers on the same host
are 20 ms (small) and 177 ms (100000 rows) over Flight. The chatty tools are therefore one
SQL round trip per statement; a typed call is one round trip and runs in the warm service.
Over a real network each adds the link latency once.

Decided: Flight `DoAction`, type `ahto.source.v1.<Rpc>`, body the proto request, one result
holding the proto response. The ticket route was rejected: a ticket carries a statement and
returns Arrow rows, and these answers are messages. The service holds a `source.Server`
started with `StartReader` (engine, warm heads, manifest poll, no syncer, so it never
crawls) and dispatches through `SourceService_ServiceDesc`, so there is no second copy of
blame or the schema. The allow list is `light.Typed`; an rpc outside it answers
Unimplemented, so writes stay out. Auth is the service's existing token check. A new tool
is one name in `light.Typed` and one forwarding method in `src/light/actions.go`.

Built: `src/light/actions.go` (`Client.Call`, the forwarding methods, the policy),
`src/queryservice/actions.go` (the `DoAction` wrapper), `source.Server.StartReader`.
Five rpcs: GetBlame, GetSchema, ListRepositories, ListRefs, Resolve.

Not done, left as follow-ups: holders, heads and the store tools (the rpc names are not yet
in `light.Typed`); one lake engine per service (the service now holds its SQL engine and the
`source.Server` engine, twice the memory and manifest polling); `light.Rpcs`, `light.Typed`
and the proto rpc list repeat each other.


## Sources

- duckdb/duckdb v2.0.1, 2026-11-20; duckdb/duckdb-go v2.20001.0, 2026-11-23 (GitHub releases API).
- duckdb.org/2026/05/12/quack-remote-protocol, duckdb.org/docs/2.0/quack/overview, duckdb.org/quack/faq,
  duckdb.org/docs/2.0/connect/concurrency, github.com/duckdb/duckdb-quack (read 2026-12-04).
- github.com/gizmodata/gizmosql README and v1.42.5 (2026-12-01).
- github.com/apache/arrow-go v18.9.0 (2026-11-16), `arrow/flight/flightsql`.
- github.com/Query-farm/httpserver v0.1.9 (2025-08-12); Query-farm/airport; PostHog/duckgres README
  (discontinued 2026-10-08); Snowflake-Labs/pg_lake v3.7.4; duckdb/pg_duckdb v1.2.2.
- In this repository: `src/query/query.go`, `src/source/isolate.go`, `src/adapters/duckdb/`,
  `src/adapters/arrow/arrow.go`, `scripts/build.sh`, #578, #289.

## Audit of #702 and #831 on main (2026-12-05)

Found (main 7bb7b9d1): both issues are met in code. The facts are in
`atlas/prd/0011-devops-helpers-docker-background-and-ahto-light.md` (item 7 row, the #831 log
entry, the #702 entry); the query-service Dockerfile came with #770 (0d2ca41d).

Decided: no new code. #702 closed as done (rest: #830 typed actions, #861 publishing). #831 closed
as not planned, its rest is #861. #772 (publish the query-service image) is folded into #861 and
closed.

## One table list for four callers (#870, 2026-12-05)

Asked: `query.Tables` (stats) and `ahto query schema` still built their own table lists after
#865, and `ahto query schema` (`lake.Schema`) left out the derived fn_ tables the workbench
and the query service show.

Found (main c252ad02): `source` imports `query`, so `query.Tables` could not call
`source.ListTables`. `query.Engine.Derived` and `query.Tables` each did the same union, sort
and compact of the derived tables of the lakes. `lake.Schema` was used only by the CLI.
`go list -deps ./src/source` is the same before and after (diff in the PR).

Decided and built: the list moves down to `lake` and every caller uses it.

- `lake.TableNames(derived)`: the one order, the lake's tables in `lake.Tables` order, then
  the derived tables sorted. Used by the workbench `GetSchema`, the query service
  `DoGetTables`, `query.Tables` and `ahto query schema`. `source.ListTables` is gone.
- `lake.DerivedOf(manifests...)`: the one union of derived tables (sorted, once each);
  `Engine.Derived` and `query.Tables` call it.
- `Engine.DerivedColumns`: the one `DESCRIBE` of a derived table, used by the workbench and
  the CLI. The CLI has no function manifests, so a derived column there carries the generic
  description.
- `ahto query schema` walks the list with `source.WalkTables`, so it now lists derived
  tables, and a table name that is not in the list is an error that names the list.
  `lake.Schema` (the fourth walk) is removed. `ahto query schema` now opens the lakes, as
  `query tables` does.

Proof: `TestTableNamesOrder`, `TestTablesOrderAndDerived`, `TestQuerySchemaListsDerivedTables`
(schema and tables list the same names in the same order), and the existing workbench and
Flight SQL order tests.

### Derived column docs and a lake-free schema (#877 and #878, 2026-12-05)

Asked: `ahto query schema` showed the generic description "written by a function of the lake"
on derived columns (#877), and it needed a lake since #870 moved it into `withEngine` (#878).

Found (main 1d0d010): the workbench gets the descriptions from `function.Server.ColumnDocs`,
which reads the manifests of the loaded functions. The CLI never started the function service.
Before #870 the schema was the code's and needed no lake; the workbench `GetSchema` still
answers the lake's own tables with no lake.

Decided and built:

- `function.ColumnDocsDir(dir)` reads the manifests of a functions folder without compiling
  anything. It and `Server.ColumnDocs` share `columnDocsOf`, so the workbench and the CLI
  describe a column from one function. The CLI passes the folder of `lake.dir`, as the
  gateway does.
- `ahto query schema` tries to open the lakes. With none (`lake.ErrNoLake`) it prints the
  lake's tables and opens nothing; a derived table named then is "no table". With a lake it
  adds the derived tables with their manifest descriptions. One `printSchema` serves both.

Proof: `TestQuerySchemaListsDerivedTables` (the CLI docs equal `ColumnDocs` of a started
function server) and `TestQuerySchemaWithoutLake`. No query hot path is touched.

### Release upload and image (2026-12-05, #861)

The release workflow now builds the light archives in their own `light` job (so a light failure cannot cancel the full release; windows/amd64 on the Linux amd64 runner), writes `SHA256SUMS-light` in `publish` beside `SHA256SUMS` (full assets only; light assets only when the job succeeded), probes the published light linux/amd64 archive in `light-gate`, pulls the query-service image back by digest, and publishes the query-service image from the `image` job as `ghcr.io/<owner>/ahto-query-service`, built on the ahto image by digest for both architectures. Installers and `ahto upgrade` stay on the full names. See atlas/prd/0011, log 2026-12-05.

### Release names in one place, package visibility (2026-12-05, #883 and #884)

The names of the light archives, the full sums file and the light sums file are now lines of `scripts/assets.txt`, copied into `scripts/get.sh` and checked by `src/upgrade/assets_test.go`. `scripts/build.sh`, `scripts/verify-release.sh`, the `light` and `light-gate` jobs and the new `scripts/release-sums.sh` (run by `publish`) read them. The replay in `scripts/release-sums-test.sh` shows the same `SHA256SUMS` and `SHA256SUMS-light` as the old inline step.

For ghcr.io (GitHub docs on container registry visibility, read 2026-12-05): a package made by a push is private, the workflow token cannot change visibility, and the link to the repository comes from the `org.opencontainers.image.source` label. The label is set in `deploy/docker/Dockerfile`, so only visibility needs a person, once per package. The `image-probe` job pulls both images anonymously by digest and checks the label after every release. See atlas/prd/0011, log 2026-12-05.

### Query service benchmarks for benchstat (2026-12-05, #905)

Asked: the round trips of the query service were `TestQueryServiceSpike` and `TestLightRoundTrips`, gated on `AHTO_SPIKE=1`, logging ms/op with two decimals. benchstat could not compare them, and the typed calls (about 0.11 ms) were below the print resolution.

Decided: one `BenchmarkQueryService` in `cli/queryservice_bench_test.go` with sub-benchmarks `Arrow/{small,large}/{in-process,flight}`, `Light/SelectEach/*`, `Light/Call/*` and `Light/Slots/p{1,4}` (a statement refused for want of a slot is retried and counted as `rejected/op`; the service refuses at once, it has no queue), all with `b.ReportAllocs`. The two Test funcs are removed (the benchmarks hold the same measurements, so two versions would drift). The setup (crawl of the history fixture, service on a free port) is `benchQueryService`, which uses `lakeCLI` and `startQueryService`; those helpers now take `testing.TB` so a benchmark can call them. The `AHTO_SPIKE` gate is gone: the crawl is the small fixture and benchmarks run only under `-bench`.

Run on the build host: `taskset -c 8-11 go test -tags=duckdb_arrow -run '^$' -bench QueryService -count=10 ./cli | benchstat -`. `Slots` measures what main does today: SQL statements compete for `lake.limits.query_running` slots. When typed actions take a query slot (#906), the typed path joins that queue; add a typed sub-benchmark there to compare.

### One reader for the lake marker and the current manifest (2026-12-05, #898)

The gate for #889 found two readers of the same two lake files: `filelist.CurrentStamp` had its own parse of `LAKE`, and `lake.CurrentPosition` had its own `ReadDir(manifest/)` for the empty-lake check, a copy of `manifestSeqs`. Found by grep on main e0530365; the other readers are `Open` (`readMarker`, which also writes the marker and checks `format`) and `loadCurrent` (which parses the manifest).

Decided: `lake.ReadHead(dir)` returns the lake id, the current sequence and the file name for one lake dir. `CurrentPosition` and `CurrentStamp` both call it. `parseMarker` is the one parse of the `LAKE` bytes, also used by `Open`. `manifestSeqs` now takes an `fs.FS` and is the one empty-lake check (`loadCurrent` and `ReadHead`). Behaviour is the same: a missing marker wraps `fs.ErrNotExist` and `CurrentPosition` skips the lake; a missing `current` is sequence 0 only with no manifest files; an unreadable or unnamed `current` is an error (ok=false, or a stamp error). One small tightening: the empty check counts regular manifest files only, as `loadCurrent` already did.

Bench (a Linux test host, 8 alternating runs, 20000 iterations): `CurrentPosition` 18.36us vs 18.41us (no change), `CurrentStamp` 17.31us vs 17.65us (+2%, microseconds). Tests: `TestReadHead`, the existing `TestCurrentPosition` and `filelist` stamp tests, and the lake, filelist and source packages.

### One lake engine, one rpc list, slots for typed actions (2026-12-05, #901, #902, #903)

Asked: after #891 the query service ran two lake engines (the SQL one behind `RunQuery`, and the one `source.New` builds for the typed actions, each with its own `StartReader` poll), three lists of source rpcs (`light.Rpcs`, `light.Typed`, the proto `SourceService_ServiceDesc.Methods`), and typed actions that skipped the query slots and the per-peer cap.

Found (code read 2026-12-05): `source.Server` already owns the lake state, the engine, `Workers`, `acquire` and the refresh poll, so the service's own copy of the state, position, lock, poll goroutine and `NewWorkers` was a parallel version. The typed handler lookup in `queryservice/actions.go` walked the proto list on every call. `s.slots` and `parked` were taken only by statements and `DoGetTables`.

Decided and built:

- One engine. `queryservice.New` makes one `source.Server`, starts its one reader, and uses `Server.Workers()` for SQL and `Server.Engine(ctx)` for planning and metadata. The service lost `state`, `cur`, `mu`, `load`, `lastErr`, `refresh` and its poll. An open failure still answers Unavailable with the fixed text "the lake is not open".
- One rpc list. `src/light/rpcs.go`: the proto descriptor is the list of rpcs that exist; the only hand-written names are the two allow lists (`sqlAllowed`, `typedAllowed`). `Rpcs`, `Typed` and the handler lookup (`light.Handler`) derive from the descriptor filtered by those lists, so a name that is not in the proto is dropped, and any other rpc answers Unimplemented. Which rpcs each surface allows does not change. `TestAllowListsAreProtoSubsets` proves it.
- Slots for typed actions. `Service.admit` takes a query slot and counts the call toward the peer cap, with the same refusal codes and texts as a statement (shared `takeSlot` and `errPeerFull`). `TestTypedTakesSlotAndPeerShare` fills the slots and compares the typed refusal with the statement refusal.

Proof and speed numbers are in the PR.

### The read rpcs as typed calls (2026-12-05, #830)

Asked: finish #830. The five typed calls of #891 left the rest of the engine-code rpcs (the issue calls them holders, heads and the stores) off the light gateway.

Found (proto and code read 2026-12-05): no rpc of SourceService is named holders, heads or store. What those tools run is the read rpcs of the source service: the tree, file, syntax, history, commit, review, find, activity, file stats, file summary, authors, upkeep and search rpcs, which resolve the holders of a path and the warm heads in the engine. All thirteen are unary, read-only and need no syncer (`ListRepositories` already reads the sync jobs without one running). After #902 the allow list is the one place a rpc is added.

Decided and built: the thirteen names join `typedAllowed` (src/light/rpcs.go) and `light.Service` gets one forwarding method each (src/light/actions.go). Nothing else changes: the service dispatches through the proto descriptor, takes a slot per call (#903), masks errors through `Service.fail`, and answers Unimplemented for the writes (AddRepository, SyncRepository and the other sync rpcs), `ListFolders` (it reads the server's file system), and every stream. `TestLightTypedReadRpcs` calls each rpc through the light service on a real lake and checks an unknown repository is refused with a status and no lake path in the message.

Bench and merge (2026-12-05, #907): ten kept interleaved rounds of `BenchmarkQueryService`, main against the head merged with main, pinned to 4 cores under a bench lock on a shared build host (rounds at load 8 or more dropped). Geomean +0.79% sec/op; worst row Arrow large flight +2.63% (p=0.023), under the 3% line, on a path this PR does not touch. Pass. After #906 was squash-merged, main was merged into this branch (no rebase); the only conflicts were the study doc and the `typedAllowed` list in `src/light/rpcs.go`, resolved by keeping this PR's 18-name list and main's #905 section. No 907 code changed by the merge.
