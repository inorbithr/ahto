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
- DuckDB's Go driver needs cgo. The release build of the `ahto` command is static
  (`CGO_ENABLED=0`).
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
   them into the gateway waits for a feature that stores something.
9. **`.gitleaks.toml` exempts the path `.env` from the working-tree scan.** The file holds
   the random local passwords and is gitignored; the scan of the git history is unchanged.

## What was built

- `src/adapters/{adapters,secret,sql}.go` and `postgres/`, `clickhouse/`, `duckdb/`, `parquet/`.
- `compose.yaml`, `.env.example`, `scripts/compose-env.sh`, `.gitleaks.toml`.
- mise tasks `compose:up`, `compose:down`, `compose:reset`, `compose:logs`, `test:adapters`.
- README section "Adapters".

## Proof (2026-11-23)

- `mise run ci` exits 0: format, tidy, vet, lint with 0 issues, tests with the race
  detector, vulnerability and secret scans, and the static build.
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
  UDFs, replacement scans, profiling or log storage.
- No persistent secrets, by design.
- DuckDB 2.0.1: waits for a stable driver release.
- The `ahto` command still does not import the adapter, so its build stays static.
