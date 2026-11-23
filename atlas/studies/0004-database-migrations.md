---
kind: study
number: 4
title: Database migrations
status: done
date: 2026-11-23
public: false
summary: "Which open source tool runs ahto's schema migrations for PostgreSQL, ClickHouse and DuckDB, read on 2026-11-23: goose v3.30.1, with dbmate v2.38.2 as the runner-up; ahto embeds migrations/<kind>/*.sql and runs them through one shared API and `ahto migrate`."
---

## What was asked

Owner, 2026-11-23: "ok we should most likely now for all adapters build a migration for
databases, in /migrations/ i guess and we should USE existing system so research for the
best open source db migration solution on today's date 23-11-2026".

Later the same day the owner chose cgo for the release build (DuckDB now, eBPF later), so
the `ahto` command may import the DuckDB adapter. That is ADR 0003.

## What was read (2026-11-23)

Versions are the `@latest` of each module on proxy.golang.org; dates are the release dates on
the project's GitHub releases page.

| Tool | Version | Released | PostgreSQL | ClickHouse | DuckDB | Lock across processes | Notes |
|---|---|---|---|---|---|---|---|
| goose (`pressly/goose/v3`) | v3.30.1 | 2026-11-12 | yes | yes | no dialect | Postgres advisory lock | MIT. `Provider` API, `fs.FS` source, custom `Querier` for a missing dialect |
| dbmate (`amacneil/dbmate/v2`) | v2.38.2 | 2026-11-19 | yes | yes, `on_cluster` | no | Postgres advisory lock | MIT. Opens its own connection from a URL that holds the password; lib/pq |
| golang-migrate (`golang-migrate/migrate/v4`) | v4.20.1 | 2026-09-09 | yes | yes, on clickhouse-go v1.4.3 | no | in process for ClickHouse | MIT. Pulls the old v1 ClickHouse driver next to our v2 |
| Atlas (`ariga.io/atlas`) | v1.4.0 | 2026-11-17 | yes | Pro plan only | no | yes | Apache 2.0 core; ClickHouse is not in the open source build |
| sql-migrate (`rubenv/sql-migrate`) | v1.8.1 | | yes | no | no | no | |
| tern (`jackc/tern/v2`) | v2.4.3 | | yes | no | no | yes | PostgreSQL only |
| pgmigrate (`peterldowns/pgmigrate`) | v0.4.0 | | yes | no | no | yes | PostgreSQL only |
| bun migrate (`uptrace/bun`) | v1.3.0 | | yes | through bun's dialect | no | no | Needs the bun ORM |
| gormigrate (`go-gormigrate/gormigrate/v2`) | v2.1.7 | | through GORM | through GORM | no | no | Needs GORM |
| migrator (`lopezator/migrator`) | v0.3.1 | | yes | no | no | no | Go functions only |

Sources: github.com/pressly/goose (README, releases, issues 696 and 742),
pkg.go.dev/github.com/pressly/goose/v3 and its `database` and `lock` packages,
github.com/amacneil/dbmate, github.com/golang-migrate/migrate, atlasgo.io/guides/clickhouse,
github.com/rubenv/sql-migrate, github.com/jackc/tern, github.com/peterldowns/pgmigrate,
github.com/uptrace/bun, github.com/go-gormigrate/gormigrate.

Facts about goose that shaped the code, checked in its v3.30.1 source and in our tests:

- goose had a DuckDB dialect until v3.19.2 and removed it because it pulled cgo into every
  user; pull request 696 to bring it back is not merged. `database.NewStoreFromQuerier` takes a
  custom `Querier`, so DuckDB gets one in `src/adapters/duckdb/migrate.go`.
- `Provider.Close` closes the `*sql.DB`, so ahto never calls it: the adapter owns the pool.
- `Down` with nothing applied returns `ErrNoNextVersion`; `Status` does not take the lock.
- `WithSessionLocker` and `WithLocker` cannot be used together.
- `CreateWithTemplate` logs through goose's global logger; ahto sets the no-op logger.
- goose reads comment lines before `-- +goose Up`, so a migration can start with a comment.

## What was decided and why

- **goose.** It is the one tool that covers PostgreSQL and ClickHouse in the open source
  build, works on the `*sql.DB` each adapter already has (so no second connection and no
  password in a URL), reads migrations from an embedded `fs.FS`, and lets a kind bring its own
  record-table SQL, which DuckDB needs.
- **Runner-up: dbmate.** It has ClickHouse cluster support goose lacks, but it opens its own
  connection from a URL with the password in it and brings lib/pq next to pgx.
- Atlas was not chosen because ClickHouse needs the Pro plan; golang-migrate because of the
  v1 ClickHouse driver and no lock across processes for ClickHouse.
- Locks: PostgreSQL uses goose's session advisory lock with an id per record table
  (`adapters.LockID`). ClickHouse has no lock goose can take, so it uses a lock in the process
  and one deploy step runs its migrations. DuckDB allows one writing process per file, so the
  lock in the process is enough.

## What was built

See the Addition of 2026-11-23 in `atlas/rfc/0003-storage-adapters.md` for the list of files,
the proof and what was not built.

## Not verified

- A ClickHouse cluster (`ON CLUSTER`, replicated record table).
- Two processes migrating one ClickHouse database at once; only the lock in one process is
  tested.
- Builds for other targets with a C cross-compiler in `CC`.
