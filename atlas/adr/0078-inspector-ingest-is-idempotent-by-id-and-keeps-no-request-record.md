---
kind: adr
number: 78
title: Inspector ingest is idempotent by id and keeps no request record
status: proposed
date: 2026-12-12
public: false
summary: "The Inspector history rpcs are made safe to retry by their own ids (primary keys, insert on conflict do nothing), not by the Idempotency-Key request record of RFC 0049. The store is one DuckDB file of its own that is never in backups, bundles, peer sync or logs."
---

## Context

- RFC 0049 and ADR 0074 keep one answer per `Idempotency-Key` in `request_records` (migration
  00017). It fingerprints the rpc and the request, which for an Inspector batch means hashing up
  to 8 MiB of masked prompts a second time and keeping an answer for it, in a table that lives in the lake
  and in backups, so private text would sit outside the owner-only store (ADR 0079).
- Every object of the Inspector history already has an id the client made: a session id, an
  event id and position, a part's sha256. A repeat of any of them can be recognised by a key.

## Decision

1. Ingest is idempotent by those ids. A repeated session, event or part is counted as a
   duplicate and changes nothing.
2. Every inspect rpc carries the `(ahto.base.v1.tool) secret` hint, so `keyrule` never keys it,
   no replay store keeps an answer and the call log keeps no argument or result (read
   2026-12-12: without the hint a batch would be keyed by rule). A key sent anyway stores nothing.
3. The store is its own file, `inspect/inspect.duckdb`, 0600 in a 0700 folder; it is not in the
   backup bundle, not synced to a peer, not exported, and the service writes no id, line, title,
   digest or body to ahto's logs.

## Alternatives rejected

- Use the request record: a second copy of a large body and a second hash, for a result the
  primary keys already give.
- Put the rows in `run_events`: a run has a lifecycle, a retention and an owner that an
  Inspector session does not (RFC 0053).
- Keep parts as `cas` files: a cache that may drop any blob, and one file per small part.

## Consequences

- A client that wants a stored answer to a retry does not get one; it re-sends and reads the
  duplicate counts.
- A migration adds the `inspect_` tables to every store file (an empty table costs nothing, as
  for the request record); the data lives only in the inspect file.
