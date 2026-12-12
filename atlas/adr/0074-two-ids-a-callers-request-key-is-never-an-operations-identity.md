---
kind: adr
number: 74
title: "Two ids: a caller's request key is never an operation's identity"
status: accepted
date: 2026-12-11
public: false
summary: "A request key is chosen by the caller and means something only inside that caller's identity on one gateway. An operation id is the hash of the operation's content, signed by the gateway that applied it, and is the only id peers trust. The gateway never derives an id from a request's content."
---

## Context

- RFC 0032 built `Idempotency-Key` on the gateway: scope is client address, person and key, kept
  in memory (`src/protocol/limit.go:337`). The task op log (RFC 0020, ADR 0014) already names an
  operation by the hash of its content, signed (`src/task/store.go:236`).
- The first draft of RFC 0049 made the key the operation's id so one rule would cover one
  gateway and the whole network. A key is cheap to choose, repeats between callers, and can be
  chosen by a hostile one; a peer that trusted it would let one caller replace or suppress
  another's change.
- A gateway that guessed an id from a request's content would also be wrong: two real, separate
  changes with equal content would become one.

## Decision

1. Two ids. The request key is chosen by the caller and means something only inside that
   caller's identity on that gateway. The operation id is the hash of the operation's content,
   made and signed by the gateway that applied the change. Only the operation id travels to
   peers and only it is trusted there.
   The content that is hashed includes the network id (RFC 0049, B1; proposed, not decided by
   the owner), so the same content in two networks has two ids.
2. A caller-chosen value is never the identity of a change across the network.
3. The gateway never derives an id from a request's content. An operation with a natural
   identity (add this repository URL, create the forge issue for this task) answers a repeat in
   its own service. A caller without a key: each request is new.

## Alternatives rejected

- One id, the key, for everything: lets one caller collide with or replace another's change on
  a peer.
- A gateway-derived id when no key is sent: merges separate changes with equal content.

## Consequences

- The request record (RFC 0049, A2) is local to a gateway and never synced; the operation log is.
- Clients choose keys freely (a UUIDv7 or 128 random bits); the gateway validates only the format
  of RFC 0032.
- With sign-in off the scope also holds a keyed hash of the presented write token, so two callers
  behind one address with different tokens do not share keys (RFC 0049, A2). The record is never
  exported or synced.
- Tests: a forged operation id is refused by a peer; one key sent twice by one caller is applied
  once; the same key from two callers makes two records.

## Status log

- 2026-12-11: accepted, with RFC 0049 (decision 1 and 4 of its list).
- 2026-12-11: built in RFC 0049 chunk 2: the request record is a local table (`request_records`), never exported or synced, scoped by client, person, keyed token hash and key. A key stays used unless the service refused the call before acting; no row inside `key_ttl` is evicted, and a full record refuses new keys.
- 2026-12-11 (re-read): the row cap is a setting, `protocol.limits.idempotency.max_keys` (default 1,000,000, about 340 MB), with a share per caller (`max_keys_per_caller`, the person or else the client) so one caller cannot fill the record; the table keeps a keyed hash of the caller. Still no eviction inside `key_ttl`. RFC 0049, "The row cap".
