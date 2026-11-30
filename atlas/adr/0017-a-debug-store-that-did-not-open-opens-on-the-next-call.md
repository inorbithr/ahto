---
kind: adr
number: 17
title: A debug store that did not open opens on the next call
status: accepted
date: 2026-11-30
public: false
summary: "Only one process at a time can open a DuckDB file, so a second `ahto serve` on the same data dir started with its Debugger closed until it was restarted. The debug service now tries to open the store again on the next call (at most once a second) and heals without a restart once the other process stops, and the error now says another process holds the file and how to give this gateway its own file."
---

## Context

- `ahto serve` opens the debug store, a DuckDB file at `debug.path`. The default is
  `debug/debug.duckdb` in the data dir: `$XDG_DATA_HOME/ahto`, else `~/.local/share/ahto`.
- DuckDB lets one process at a time open a file for writing. A second process gets an
  error whose text contains "Conflicting lock".
- Before this change (RFC 0021 as first built), a store that did not open stayed closed for
  the life of the process. Every Debugger call answered UNAVAILABLE with
  "the debug store is not open", and only a restart fixed it.
- Found on 2026-11-30: a test gateway started on a developer machine held the default
  `debug.duckdb`. The developer's own `mise run dev:all -- --listen 127.0.0.1:9090` then
  served a Debugger that said "the debug store is not open", with no hint why. Stopping the
  other process was not enough; the gateway on 9090 had to be restarted too.

## Decision

- **Try again on the next call.** When the first open fails, `serve` keeps the debug service
  up and registers a reopen function (`debug.Server.Reopen`). Each call to a closed store
  tries to open it again, at most once a second (`reopenEvery`), so a burst of calls does
  not hammer the file. The first open that works becomes the store; nothing is opened again
  after that. Calls that arrive while one call is opening wait for it, then use its result.
- **Start what an open store needs when it opens.** A reopened store gets the same hourly
  prune and the OTLP/HTTP receiver as one that opened at start. A receiver that cannot bind
  on reopen is logged and left off; the store still serves. At start, a receiver that cannot
  bind stays fatal, as before.
- **Say who holds the file and the way out.** On "Conflicting lock" the open error now reads:
  "debug store PATH: another process holds it (often another `ahto serve`); stop it, or give
  this gateway its own file with debug.path or its own XDG_DATA_HOME". The UNAVAILABLE
  message adds "the next call tries again".
- **Stopping wins.** A store that opens after the gateway began to stop is closed at once
  and not used.
- Public mode and `protocol.allow_remote` are unchanged: they never open the store.

## Consequences

- A second gateway on one data dir heals by itself once the first stops; no restart.
- Two gateways still cannot share one debug store at the same time. Each one that should
  have its own Debugger needs its own `debug.path` or `XDG_DATA_HOME`. Test and scratch
  gateways should always use their own data dir.
- A closed store costs one open attempt per second of Debugger traffic at most.
- Tests: `TestReopen` in `src/debug` (closed, throttled, opens when free, then reads and
  writes and is not opened again) and the existing `TestPolicy`.
- Proof, 2026-11-30: two `ahto serve` processes on one scratch `XDG_DATA_HOME`. The second
  answered `GET /v1/debug/targets` with UNAVAILABLE and the new message while the first ran,
  then 200 for `/v1/debug/targets` and `/v1/debug/crashes` after the first stopped, with no
  restart. Its log shows the warning, then "the debug store is open".

## Status log

- 2026-11-30: accepted and built on the debugger backend branch.
