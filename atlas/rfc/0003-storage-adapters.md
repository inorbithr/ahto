---
kind: rfc
number: 3
title: Storage adapters
status: draft
date: 2026-11-23
public: false
summary: "src/adapters holds reusable adapters for PostgreSQL, ClickHouse, DuckDB and Parquet, a config section of named adapters that services extend, and a compose file with the two servers."
---

# Storage adapters

## What was asked

Owner, 2026-11-23: "let's go with src/adapters/ and inside I want duckdb, clickhouse,
postgresql and parquet support write the adapters that can be reused, config properly
extendable and as well create docker compose".

## What was found (2026-11-23)

- ahto had no storage code. `src/config` already loads settings in layers with strict keys
  (`config.Load[T]`, `SetDefaults`, `Validate`), so the adapters reuse it and add no loader.
- Latest module versions on proxy.golang.org, checked 2026-11-23:
  `github.com/jackc/pgx/v5` v5.13.0, `github.com/ClickHouse/clickhouse-go/v2` v2.51.0,
  `github.com/duckdb/duckdb-go/v2` v2.20000.0, `github.com/parquet-go/parquet-go` v0.32.1.
- DuckDB's Go driver needs cgo. The release build of the `ahto` command was static
  (`CGO_ENABLED=0`) until 2026-11-23; it uses cgo since then (ADR 0003, Addition below).
- Image tags on Docker Hub, checked 2026-11-23: `postgres:19.0-alpine`,
  `clickhouse/clickhouse-server:26.9.36.3-alpine`. The PostgreSQL image from 18 on keeps its
  data under `/var/lib/postgresql`.

## What was decided, and why

1. **One package per kind, one small shared core.** `src/adapters` has the `Adapter`
   interface (`Kind`, `Ping`, `Close`), the shared `Pool` and `Secret` settings and `OpenSQL`,
   the one place that sets a pool and pings. A service imports only the kinds it uses, so a
   program without DuckDB stays free of cgo.
2. **A registry, like `database/sql` drivers.** A kind package calls `adapters.Register` in
   `init`. A service adds its own kind with the same call; nothing in ahto changes.
3. **Two ways to configure.** A typed field (`Postgres postgres.Settings`) for a service with a
   fixed set, or `adapters.Settings`, a section of named entries where `kind` picks the
   settings type. Layers merge by name and key; a new `kind` under a name replaces the entry;
   unknown keys and kinds fail the load.
4. **No password in config.** `Secret` names an environment variable or a file. Errors never
   hold the value, and the PostgreSQL connection string is built without credentials.
5. **PostgreSQL, ClickHouse and DuckDB are `*sql.DB`.** One API for callers and one pool
   setting. The native pgx pool and the native ClickHouse batch API are not exposed; add them
   when a service needs them.
6. **Parquet is a directory store.** Typed `Write` (temporary file, then rename) and `Read`,
   on `os.Root`, so a name cannot leave the directory. Object storage is not built.
7. **Compose has PostgreSQL and ClickHouse only.** DuckDB and Parquet are files. Tags are
   pinned, ports bind to 127.0.0.1, both have health checks and named volumes. Passwords come
   from a gitignored `.env` that `scripts/compose-env.sh` fills with random values.
8. **The `ahto` command does not import the adapters**, which keeps its static build. Wiring
   them into the gateway waits for a feature that stores something. Superseded on
   2026-11-23: the command imports every kind for `ahto migrate` and builds with cgo
   (ADR 0003, Addition below).
9. **`.gitleaks.toml` exempts the path `.env` from the working-tree scan.** The file holds
   the random local passwords and is gitignored; the scan of the git history is unchanged.

## What was built

- `src/adapters/{adapters,secret,sql}.go` and `postgres/`, `clickhouse/`, `duckdb/`, `parquet/`.
- `compose.yaml`, `.env.example`, `scripts/compose-env.sh`, `.gitleaks.toml`.
- mise tasks `compose:up`, `compose:down`, `compose:reset`, `compose:logs`, `test:adapters`.
- README section "Adapters".

## Proof (2026-11-23)

- `mise run ci` exits 0: format, tidy, vet, lint with 0 issues, tests with the race
  detector, vulnerability and secret scans, and the build (static at the time).
- Unit tests cover the layer merge through `config.Load`, the marshal round trip, six
  section errors, secrets, open and close order, DuckDB in memory, on a file and read only,
  Parquet with all five codecs and the refusal of names outside the directory, and DuckDB
  reading a file the Parquet adapter wrote.
- `mise run test:adapters` passes against the compose servers: PostgreSQL 19.0 (transaction,
  insert, wrong password refused without the password in the error) and ClickHouse 26.9.36.3
  over the native and the HTTP protocol (batch insert of 100 rows, count and sum).

## Not built

- The gateway and the `ahto` command do not use an adapter.
- No migrations, no query helpers, no native pgx pool, no ClickHouse native batch API.
- Parquet on object storage (S3 and the like), appends and streaming of files larger than
  memory.
- No per-entry environment variables for the `adapters` section.
- The server tests do not run in the CI workflow; they need the compose servers.
- TLS settings beyond `sslmode` (PostgreSQL) and `tls: true` (ClickHouse), such as custom
  certificate authorities.

## DuckDB adapter, second pass (2026-11-23)

### What was asked

Owner, 2026-11-23: first "DuckDB needs cgo, duckdb now has 2.0 did you check it out?", then
"fully finish duckdb implementation". The first pass gave only a `*sql.DB`.

### What was found (2026-11-23)

- `github.com/duckdb/duckdb-go/v2` v2.20000.0 is the only stable release of the 2.0 line on
  proxy.golang.org and runs DuckDB v2.0.0 (`SELECT version()`). DuckDB 2.0.1 came out on
  2026-11-20 and has no stable Go driver yet.
- cgo is still needed: `CGO_ENABLED=0 go build ./src/adapters/duckdb` fails with "build
  constraints exclude all Go files". No pure Go driver exists. The driver links pre-built
  static libraries, so no DuckDB install is needed, only a C toolchain.
- Extensions, secrets and attached databases belong to the database instance; `SET`, `USE`
  and variables belong to one connection. The driver's connector takes one function that
  runs on every new connection.
- The static library has `parquet` and `json` built in (they load with no network).
  `httpfs` is downloaded by `INSTALL`.
- DuckDB error text can repeat the statement, so the error of a refused `CREATE SECRET`
  can hold the secret values.

### What was decided

1. **Settings set the database up at Open**, in this order: `extensions` (optional
   `install`, optional `repository`), `secrets`, `attach`, then `init` statements on every
   pooled connection. A failed step fails Open and closes the database.
2. **Secret values come only through `adapters.Secret`** (`secret_params`), are created as
   `TEMPORARY` (memory only), and a refused secret is reported by name and error type,
   without DuckDB's error text.
3. **Names are checked, text is quoted.** Extension, type, parameter and option names must
   be plain names (`[A-Za-z_][A-Za-z0-9_]*`); paths and values go in as quoted literals.
4. **`duckdb.DB` is a struct that embeds `*adapters.SQL`**, so every `*sql.DB` call still
   works and the helpers have a home: `Appender`, `Append`, `AppendRows`, `ExportParquet`,
   `ImportParquet`, `Attach`, `Detach`, `LoadExtension`, `CreateSecret`, `Extensions`,
   `Databases`, `Version`, `Checkpoint`.
5. **`temp_directory` is a setting**; every other DuckDB option stays under `options`.
6. **UDFs, replacement scans and profiling are not wrapped.** The driver's functions take a
   `*sql.Conn`, which `DB.Conn` gives.

### What was built

- `src/adapters/duckdb/duckdb.go` (settings, Open), `setup.go` (extensions, secrets,
  attach, small helpers), `bulk.go` (appender, Parquet export and import), tests.
- README: the `duckdb.DB` helpers and the longer YAML example.

### Proof (2026-11-23)

- Unit tests, with the race detector: setup at Open with two extensions, a read-only
  attachment and init statements checked on 3 connections held at once; three failing
  setups (a refused secret whose value is not in the error, a missing attachment, a bad
  init statement); 10,001 rows through the appender, a refused row of the wrong type, the
  pool empty afterwards; Parquet export (zstd, and partitioned twice with overwrite) and
  import into a new and an existing table; statement building and 9 validation errors.
- `AHTO_TEST_NETWORK=1 go test -run TestInstallAndSecret ./src/adapters/duckdb` passed on
  this machine: it downloaded `httpfs` and made an S3 secret from an environment variable.
  It did not contact S3. It is skipped without the variable.
- `mise run ci` exits 0.

### Not built

- No query against real S3, GCS or Azure storage, and no attach of a real PostgreSQL
  server through the `postgres` extension. The settings make the statements; only the
  `httpfs` install and an S3 secret were run.
- No Arrow interface (it needs the driver's `duckdb_arrow` build tag), no wrappers for
  UDFs, replacement scans, profiling or log storage. The third pass below built all of
  these except log storage.
- No persistent secrets, by design.
- DuckDB 2.0.1: waits for a stable driver release.
- The `ahto` command still does not import the adapter, so its build stays static.
  Superseded on 2026-11-23 (Addition below).

## DuckDB adapter, third pass: Arrow and functions (2026-11-23)

### What was asked

Owner, 2026-11-23: the DuckDB adapter has "No Arrow interface and no wrappers for
user-defined functions ... we should have something implemented about this really for arrow
like we did in protocols". A plan came first and the owner approved it on 2026-11-23.
"Like we did in protocols" was read as the pattern of `src/protocol/surface.go`: a small
interface, built-in implementations, and an options field through which a program adds its
own. It was not read as a gateway surface that serves Arrow, since the gateway has no path
to an adapter yet.

### What was found (module source of duckdb-go v2.20000.0 and tests, 2026-11-23)

- The driver's Arrow code exists only with the build tag `duckdb_arrow`:
  `NewArrowFromConn`, `QueryContext` (returns an `array.RecordReader`) and
  `RegisterView(reader, name)`. The driver's `Arrow` type has no `Close`. `RegisterView`
  makes a temporary view on that one connection, and the view must be dropped.
- A batch that DuckDB returns is valid until the next `Next`. Its strings point into
  memory that the next `Next` frees: a test read garbage until the strings were copied.
- The driver requires arrow-go v18.5.1. v18.9.0 is the latest on proxy.golang.org; the
  driver builds and all tests pass with it.
- Functions belong to the database, not to one connection. The test registered a function
  while two connections of a pool of 3 were open. It then called the function on both of
  them and on a third new one, and all three saw it. So registration stays on the setup
  connection at open; the connector's init function is not needed for it.
- `RegisterReplacementScan` registers on the database through the connector.
- A table source gets no call when DuckDB is done with it, and a row table function runs on
  one thread.
- At v2.20000.0 the driver fails a table function call that leaves out a named argument.
  The missing value comes through with type INVALID, and the error is "unsupported data
  type: INVALID".
- DuckDB accepts a second scalar function with a name that already exists.
- With `enable_profiling = 'no_output'`, the root of the profile has no metrics. The tree
  of a `sum` over `range` had 12 nodes and 91 metrics.
- `sql.DB.Close` also closes its connector when the connector has `Close`.

### What was decided

1. **The Arrow contract is shared and pure Go**, so other kinds can implement it. It lives
   in `src/adapters/arrow` and has no build tag:
   - the `Querier` and `Importer` interfaces;
   - `WriteIPC` and `ReadIPC`, for the Arrow IPC stream;
   - `ContentType`.
2. **The tag stays opt-in.** `arrow.go` is built with `duckdb_arrow`. `arrow_off.go` is
   built without it: its methods return `ErrArrowNotBuilt`, and `ArrowBuilt` says which
   build is running. `ErrArrowNotBuilt` is defined once, in `duckdb.go`, for both builds.
   Tests that need Arrow skip through one helper, `duckdbtest.NeedArrow` (`src/adapters/duckdb/duckdbtest`; issues 636 and 639, 2026-12-03); `mise run test` sets the tag, so CI runs them. Tests that check both builds branch on `ArrowBuilt` themselves.
3. **`QueryArrow` holds its connection** until the last `Release` of the reader. `Retain`
   counts references, and a `Release` past zero does nothing.
4. **`ImportArrow` runs in one transaction**:
   - it registers the reader as a view on a held connection;
   - it makes the table when it is missing (`CREATE TABLE AS`), or inserts by column name
     when it exists;
   - it drops the view in every case.
5. **`db.Arrow` gives the driver's Arrow interface on one held connection.** `Conn()` gives
   that connection, so a view made with it can be queried. `Close` gives the connection back.
6. **Functions are Go values behind one `Function` interface**:
   - typed scalars `Scalar0` to `Scalar3`, with the `Volatile()` and `NullsIn()` options;
   - `ScalarRaw`, a set of the driver's scalar functions;
   - `Table`, a table function from an `iter.Seq2`;
   - `TableRaw`, any table function of the driver.

   Go types are mapped to DuckDB types. A type with no mapping fails at registration. A
   function's error reaches SQL after its name.
7. **Functions are given at open (`OpenWith` with `Options.Functions`) or later (`db.Register`).**
   - At open they are registered on the setup connection, after extensions, secrets and
     attachments and before `init`, so `init` statements can use them.
   - The setup connection comes from a temporary pool over the connector. A wrapper hides
     the connector's `Close`, so that closing the temporary pool leaves the database open.
   - `Open` is `OpenWith` with no options.
   - `Options.ReplacementScan` and `db.ReplacementScan` set a replacement scan.
8. **`db.Profile` profiles one query on one connection.** It turns profiling on, runs the
   query to its end, reads the tree and turns profiling off again, even when the context is
   done.

Where the code differs from the approved plan:
- `Table` takes a `TableSpec` (columns, arguments, named arguments, rows) instead of
  positional arguments, so that named arguments have a place. Arguments are `Column`
  values, so a type made with `NewDecimalInfo` and the like fits too.
- The `Arrow` handle's `Close` only gives the connection back, since the driver's type has
  no `Close`.
- Named arguments are documented as required, because of the driver behaviour above. A
  test pins that behaviour, so a driver that lifts it makes the test fail.

Duplicates folded:
- the code in `Appender` and `Arrow` that takes a pooled connection and reaches the driver
  connection, now `hold`;
- the quoting of `schema.table`, now `tableName`;
- the raw execer path in setup, which now goes through the existing `run` helper.

### What was built

- New: `src/adapters/arrow/arrow.go` and its tests.
- New in `src/adapters/duckdb`:
  - `arrow.go` (tag `duckdb_arrow`) and `arrow_off.go`, with a test file for each build;
  - `functions.go` and `profile.go`, with `functions_test.go`.
- Changed in `src/adapters/duckdb`:
  - `duckdb.go`: `Options`, `OpenWith`, `ErrArrowNotBuilt`, the package doc;
  - `setup.go`: registers the functions, `keepOpen`, `tableName`;
  - `bulk.go`: `hold`.
- `mise.toml`: `vet:arrow`, `lint:arrow` and `test:arrow`, all part of `check`.
  `lint:arrow` waits for `lint` (`wait_for`): the first gate run failed with "parallel
  golangci-lint is running", since golangci-lint allows one run at a time.
- README: the functions, profiling and Arrow.
- `go.mod`: arrow-go v18.9.0 is now a direct requirement. go-json moved to v0.12.0 and
  cpuid to v2.4.2. On 2026-11-23 every direct module was at the latest version on the Go
  proxy (`go list -m -u all`).

### Proof (2026-11-23)

- `go test -race -count=1 -shuffle=on ./src/adapters/...` passed, with and without
  `-tags=duckdb_arrow`. The tests cover:
  - Arrow:
    - 3000 rows from `QueryArrow` through IPC and back;
    - the connection given back after the last `Release`, after an extra `Release` and
      after a failed query, on a pool of 1;
    - an import into a new table (5 rows) and into an existing one by column name (3 rows);
    - a failed import that leaves the 8 rows and no view. With the `DROP VIEW` turned off,
      that test failed with "3 import views left";
    - a view made through `db.Arrow`;
    - `ErrArrowNotBuilt` in the untagged build.
  - Functions:
    - the visibility test above;
    - typed scalars with NULL in and out, int and uint arguments, a BLOB and a returned
      error;
    - a raw scalar set of two overloads;
    - a table function of 5000 rows (more than one chunk of 2048) with a NULL, `WHERE`,
      a named argument, an error mid-stream and one at bind;
    - functions given to `OpenWith` and used in `init`;
    - a replacement scan set at open and after it;
    - a profile tree.
- `CGO_ENABLED=0 go build ./entrypoint` builds. `cli` and `entrypoint` import neither the
  DuckDB adapter nor `src/adapters/arrow`. True on the day of this pass; since the
  migrations Addition the command imports the DuckDB adapter and needs cgo.
- `mise run ci` exits 0.

### Not built

- No gateway surface that serves Arrow. `WriteIPC` and `ContentType` are the parts such a
  surface would use.
- No Arrow for PostgreSQL or ClickHouse. The interfaces are ready for them.
- No aggregate functions, since the driver has none.
- No Arrow in `scripts/build.sh` or in the `ahto` binary (the binary uses cgo since the
  migrations Addition, but not the `duckdb_arrow` tag).

## Addition: schema migrations, and the build with cgo (2026-11-23)

### What was asked

Owner, 2026-11-23: "ok we should most likely now for all adapters build a migration for
databases, in /migrations/ i guess and we should USE existing system so research for the
best open source db migration solution on today's date 23-11-2026". An `ahto migrate`
command was asked for as part of it. The same day the owner overruled the static build:
release builds use cgo, since native code is part of the plan (DuckDB now, eBPF later).

### What was found (2026-11-23)

- Study 0004 compared ten tools. goose v3.30.1 (released 2026-11-12, MIT) is the one that
  covers PostgreSQL and ClickHouse in its open source build and runs on an existing `*sql.DB`.
  Runner-up: dbmate v2.38.2 (2026-11-19).
- goose has no DuckDB dialect since v3.19.2; a custom `Querier` fills the gap.
- ahto had no migration code before, so nothing was replaced. Two pieces of test code were
  repeated: the `AHTO_TEST_ADAPTERS` skip in the PostgreSQL and ClickHouse tests.
- `.github/workflows/ci.yml` runs `mise run ci` on `ubuntu-latest`, which has gcc, so the
  build with cgo needs no change to the workflow.
- New modules, the latest on proxy.golang.org on 2026-11-23: `github.com/pressly/goose/v3`
  v3.30.1 and its dependencies `github.com/mfridman/interpolate` v0.2.0,
  `github.com/sethvargo/go-retry` v0.5.0 and `go.uber.org/multierr` v1.11.0. Every direct
  module of `go.mod` is at its latest version on that date.

### What was decided

1. goose, through one API in `src/adapters/migrate.go`: `Migrator` (`Up`, `Down`, `Status`,
   `Version`, `Has`), `NewMigrator` for a database opened with a typed field,
   `Set.Migrator(name)`, and `CreateMigration`. Each kind's settings give `Schema()`: its
   `migrations` options and a `Dialect` (record table store, optional session lock, and
   `NoTransactions`).
2. Files live in `migrations/<kind>/`, embedded by `migrations/migrations.go`. A kind with no
   directory (Parquet) has nothing to migrate and every call returns cleanly.
3. Options per adapter: `migrations.auto` (run up at open, default false) and
   `migrations.table` (default `ahto_schema_migrations`, a plain SQL name). Unknown keys still
   fail the load.
4. Locks: PostgreSQL takes a session advisory lock with an id per table; ClickHouse and DuckDB
   lock inside the process. ClickHouse runs each file without a transaction.
5. `ahto migrate up|down|status|create`. The command opens only the named adapters.
6. Decision 8 above is superseded: the `ahto` command imports every kind and builds with cgo
   (ADR 0003). `scripts/build.sh` sets `CGO_ENABLED=1` and keeps `-trimpath`,
   `-buildvcs=false` and the ldflags; a target other than this machine needs `CC`, and the
   script stops with a hint without it.

### What was built

- `migrations/migrations.go` and `migrations/{postgres,clickhouse,duckdb}/00001_schema_info.sql`
  (a `schema_info` key and value table with the row `owner = ahto`).
- `src/adapters/migrate.go`; `Schema()` in `postgres`, `clickhouse` and `duckdb`, with the
  DuckDB record table in `src/adapters/duckdb/migrate.go`; `adapters.Set` runs auto
  migrations at open and gives `Migrator`.
- `src/adapters/adapterstest`: the shared `Live` skip, the full migration cycle, `Reset` and
  the two-runner check, used by the DuckDB, PostgreSQL and ClickHouse tests. This folds the
  repeated skip of the two live tests.
- `cli/migrate.go`, the `adapters` section in `cli/settings.go`, the command in `cli/cli.go`.
- `scripts/build.sh` with cgo; build task descriptions in `mise.toml`.
- README sections "Migrations" and the build note under "Development".
- Lines that said the build is static, now marked as superseded or rewritten:
  `mise.toml` (build task), `atlas/rfc/0001-how-ahto-is-built.md` (build script),
  this RFC (found, decision 8, proof, second and third pass). No lint rule or test asserted
  the static build.

### Proof (2026-11-23)

- DuckDB, in process, with the race detector: all pending, up, status, a second up applies
  nothing, down to version 0 and a further down does nothing, up again, `schema_info` gone
  after down, two runners at once apply version 1 once, auto at open with its own table, a
  bad table name refused, Parquet returns cleanly.
- `mise run test:adapters` against the compose servers: the same cycle on PostgreSQL 19.0,
  with two runners on two pools under the advisory lock, and on ClickHouse 26.9.36.3 over
  both the native and the HTTP protocol.
- `cli` tests: `migrate status`, `up`, `down` twice, the errors for no name and an unknown
  adapter, `create` for duckdb and clickhouse (the next number, `NO TRANSACTION` only for
  ClickHouse), `create` for parquet refused, and an unknown key under `migrations` refused.
- `scripts/build.sh linux/amd64` on darwin/arm64 without `CC` stops with the hint and exit
  code 1.
- `mise run ci` exits 0 (lint 0 issues, tests with the race detector, the build with cgo).
- `dist/ahto -c <test config> migrate status|up|status|down local|status local` against a
  DuckDB file and a Parquet directory: pending, applied in 2 ms, applied with its time,
  rolled back in 1 ms, pending again; Parquet listed as "no migrations"; every exit code 0.

### Not built

- ClickHouse clusters (`ON CLUSTER`, a replicated record table).
- A lock across processes for ClickHouse and DuckDB.
- Migrations written in Go; only SQL files.
- Cross-builds with a C cross-compiler in `CC` were not run.
- A release to Homebrew, planned as one of the last steps before production, as was done for
  iohr. With cgo it needs one build per target.
- A remote read path to the DuckDB lake: `ahto query-service` (#701, 2026-12-04) serves the lake over Arrow Flight SQL, read-only, from a mounted path; see atlas/studies/0052. It reads the lake files and adds no writer, so the storage rules here are unchanged.
