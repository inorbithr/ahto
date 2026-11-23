---
kind: adr
number: 3
title: Schema migrations with goose, and release builds with cgo
status: accepted
date: 2026-11-23
public: false
summary: "Adapters run their schema migrations with goose v3 from SQL files embedded from migrations/<kind>/, and from 2026-11-23 the release build of the ahto command uses cgo, for DuckDB now and eBPF later."
---

## Context

- The owner asked on 2026-11-23 for migrations for every adapter in `/migrations/`, run by an
  existing open source tool. Study 0004 compared ten tools on that date.
- The adapters (RFC 0003) give PostgreSQL, ClickHouse and DuckDB as `*sql.DB`; Parquet is a
  directory of files and has no schema to migrate.
- Until 2026-11-23 the `ahto` command was a static build (`CGO_ENABLED=0`) and did not import
  the adapters (RFC 0003, decision 8). DuckDB's Go driver needs cgo, so `ahto migrate` could
  not reach a DuckDB adapter. The owner overruled the static build the same day: native code
  is part of the plan, DuckDB now and eBPF later, so staying pure Go is no longer a goal.

## Decision

1. Schema migrations are goose v3 SQL files in `migrations/<kind>/`, embedded in the binary
   and run through one API in `src/adapters` (`Migrator`, `NewMigrator`, `Set.Migrator`,
   `CreateMigration`) and the `ahto migrate up|down|status|create` command. Each kind says how
   it records and locks a run (`Schema()`); a kind with no migrations returns cleanly.
2. From 2026-11-23 release builds of `ahto` use cgo (`CGO_ENABLED=1`), and the command imports
   every adapter kind, DuckDB included.

## Consequences

- Easier: one migration tool for three databases, no second connection and no password in a
  URL; DuckDB works in `ahto migrate`; later native code (eBPF) needs no new build decision.
- Harder: every build target needs a C toolchain. A build for another target needs a C
  cross-compiler in `CC` (for example `zig cc`); `scripts/build.sh` stops with a hint without
  one. The binary links the C library, so a Linux binary depends on the glibc it was built
  against.
- ClickHouse and DuckDB lock a run only inside one process, so their migrations run from one
  deploy step. A ClickHouse cluster is not handled.
- A new migration needs a rebuild, since the binary carries the files it was built with.
- A release to Homebrew is a planned last step before production, as was done for iohr; with
  cgo it needs a build per target on a runner of that target or with `CC` set. Not built yet.

## Status log

- 2026-11-23: accepted. Goose chosen (study 0004); the static build replaced by cgo at the
  owner's word.
