---
kind: prd
number: 12
title: A retried write is applied once, and peers of a network share state
status: draft
date: 2026-12-11
public: false
summary: "A person or a script that retries a write, because of a timeout, a dropped connection or a restart, gets the first result and the change is applied once. Every ahto client sends the key itself. Later, the peers of one network update each other's tasks, then more state, without ever writing each other's files."
---

# PRD 0012: A retried write is applied once, and peers of a network share state

No existing PRD covers this (searched `atlas/prd` for idempotency, retry and peers on
2026-12-11; PRD 0004 is the task tree on one node). Design: RFC 0049.

## Asked (2026-12-11)

Make one operation apply once, on one gateway or many. Make every ahto client send keys and
retry safely. Let peers of one network update each other, tasks first.

## Who and what for

- A person on the CLI or in the web app whose connection drops mid-write: the retry shows the
  first result and says so.
- A script author who needs retries to be safe across process restarts: passes a key.
- Two people on two gateways of one network: see the same task tree, and are told when one
  overwrote the other's change to the same field.

## How we tell it is solved

1. A write sent twice with one key is applied once, and the second answer says it was replayed.
2. A gateway killed between "applied" and "recorded" applies a retried write once.
3. A retry after a dropped connection applies once, through the CLI and each SDK.
4. A replay spends no call token and is not journaled. The per-request token of the HTTP guard is taken for every request before it is read, so a replay storm stays bounded by it.
5. Two gateways of a network that were apart show the same tasks after a sync, whatever the
   delivery order, and an operation delivered twice changes nothing.
6. Peers never write each other's DuckDB or Parquet files; secrets, tokens, settings, sign-in
   state and the audit journal never travel.

## Not in this PRD

Lake files between peers and more state beyond tasks (their own RFCs).

## Status log

- 2026-12-11: draft, with RFC 0049.
- 2026-12-11: chunk 2 of RFC 0049 built (stored request record, crash rule, restart rule); success criterion 2 holds for a gateway that is restarted, proven by tests in `src/protocol/records_test.go`. Not yet live-proven.
