---
kind: rfc
number: 49
title: One operation applied once, and peers that update each other
status: proposed
date: 2026-12-11
public: false
summary: "Today a retried write can be applied twice: the idempotency store of RFC 0032 is in memory, no client sends a key, a replay spends a call token, and two gateways of one network cannot exchange tasks. This RFC adds two ids (a caller's request key, meaningful only inside that caller on one gateway, and an operation id, the hash of the operation's content signed by its origin gateway, the only id peers trust), a stored request record with a crash rule, a replayed marker and snake-case reasons on every surface, replays free of the call limit, limits per person, keys and bounded retries in every client, and then signed operation sync between peers, tasks first. Merge rule: last change wins per field by hybrid clock then peer id; a stale overwrite is applied and warned about, never refused. Peers never write each other's DuckDB or Parquet files: lane 1 is signed operations, lane 2 (later) is immutable files named by SHA-256 under a signed manifest, accepted from publishers only. The work is four phases; phase 1 is six PR-sized chunks, the CLI chunk first. It folds seven dedup mechanisms, four retry helpers, three limiters and the ReadOnly/ChangesNothing pair. Decisions by the owner, 2026-12-11. Docs only; no code in this PR."
---

# One operation applied once, and peers that update each other

PRD 0012. Extends RFC 0032 (idempotency keys and limits), RFC 0020 and ADR 0014 (the task op
log and its merge rule), RFC 0008 (chunk 5, the lake over P2P, never built) and RFC 0044
(signed bundles, objects by SHA-256). Two ADRs come with it: ADR 0074 (two ids) and ADR 0075
(publishers only for derived data). Status: proposed. The decisions below were taken on
2026-12-11; the build is in phases, each reviewed before its code starts.

## Asked

1. A write that is retried (a timeout, a dropped connection, a double click, a restart of the
   gateway in between) is applied once, on one gateway or on ten.
2. Every ahto client sends the key itself: the CLI first, then each SDK (Go, TypeScript,
   Python, Rust) and the web app. A person never types one.
3. Peers of one network update each other: the task tree first, then more state. A peer that
   receives an operation it already holds does nothing.
4. Peers never write each other's DuckDB or Parquet files.
5. Fold the duplicates found on the way instead of adding an eighth mechanism.

The CLI part was queued on its own (a PR is being built) and the SDK part was queued behind it
with the requirement: one interceptor or middleware per language, using the proto's own
read-only mark so there is no second list, the same key on every retry, bounded retries for
safe failures only, `replayed` on the answer, and a way for the caller to pass its own key.

## What exists (read from main at 6066760a on 2026-12-11, checked again at a9542f9e)

| Piece | State | What limits it here | Where |
|---|---|---|---|
| Idempotency keys on writes (RFC 0032) | built | In memory, per process, 24 h. Lost on restart. Scope is client address + person + key; fingerprint of method and request. Only REST and gRPC mark a replay. | `src/protocol/limit.go:337`, `src/protocol/invoke.go` |
| A client that sends a key | none | Not the CLI, not an SDK, not the web app. The feature is unused in practice. | |
| Rate limits (RFC 0032) | built | Per client address and global. No limit per person or per peer. A replay still spends a call token and is journaled again. | `src/protocol/limit.go:200` |
| Task op log (RFC 0020, ADR 0014) | built | `op_id` is the hash of the op's content, with an ed25519 signature and a hybrid clock; import skips known ops; `expected_version` is optional. Transport between peers is a TODO. | `src/task/store.go:236`, `:299` (TODO chunk 4), `src/task/export.go:36` |
| P2P layer | built, membership only | No lake data and no tasks move between peers. RFC 0008 names "lake over P2P" as chunk 5, not built. | `src/p2p/members.go:539`, `docs/p2p.md` |
| Signed crawl bundles (RFC 0044) | built | Objects by SHA-256, signed manifest, atomic swap. One way, through an object store, not between peers. | `src/bundle`, `src/lake/manifest.go` |
| Lake files | gap | Parquet files are immutable but named by sequence and run id, not by content. The share list is enforced only for agent dispatch. | `src/lake/manifest.go:62` |
| Dedup, retry and limit code | duplicated | See "Duplicates to fold". | |

## Reuse and new, per section

| Section | Reused | New |
|---|---|---|
| A1 Two ids | RFC 0020 `op_id` (hash of content, signed); RFC 0032 key format (1 to 255 printable ASCII, `limit.go:300`) | the rule that a request key is never an operation's identity (ADR 0074), the token hash in the scope |
| A2 The request record | RFC 0032 fingerprint, TTL and size cap; the DuckDB adapter and goose migrations | a stored table, the crash rule, the key-used fact, retention settings, the size report |
| A3 Answers | RFC 0032 answers (`Idempotency-Replayed`, 409, 400) | one marker and one set of snake-case reasons on REST, gRPC, JSON-RPC, GraphQL, MCP, WebSocket, MQTT and the CLI; wait-then-`operation_in_progress` |
| A4 Free replays | the limiter and the journal | skip the call token and the journal line when (the per-request token stays) the answer is a replay |
| A5 Limits per person | `limiter` (token bucket per key) | person and peer keys on the one limiter |
| A6 Clients | `src/retry`, `protocol.Dial`, `protocol.ReadOnly` (as `protocol.KeyedMethod`) | one key per change, bounded safe retries, `--idempotency-key`, `replayed` in every SDK answer |
| B1 Operation sync | the task op log, Import/Export, the membership sync shape, `KindGrant` roles | a stream, the per-peer cursor, signature and membership checks, apply order, the TLA+ model |
| B2 Merge and warning | ADR 0014 last-writer-wins per field on (hlc, peer id) | a warning on overwrite, an activity line after a sync, one action to put a value back |
| B3 Lane 2, files | RFC 0044 objects by SHA-256 and signed manifest; atomic swap; RFC 0008 chunk 5 | peer transport for files, publishers only (ADR 0075); later, its own RFC |
| Retention | RFC 0032 `protocol.limits.idempotency` (`ttl`, `max_bytes`) | a second period (7 days) for the used fact, "forever" for each |

## Decisions

All taken by the owner on 2026-12-11. Numbers are the order of the decision list. The
details this RFC adds to make them buildable (names, numbers, defaults) are marked
"proposed" where the owner did not decide them; see "Proposed, not decided by the owner"
below.

1. **Two ids, not one.** The request key is chosen by the caller and means something only
   inside that caller's identity on that gateway. The operation id is the hash of the
   operation's content, signed by the origin gateway; it is the only id peers trust. A
   caller-chosen value is never the identity of a change across the network (ADR 0074).
2. **The request record is stored** and survives a restart. Where the service has its own
   store, the record is written with the change in one transaction. Where it has not, the
   record is written first as `pending` and settled on restart (the crash rule, A2).
3. **A repeat is answered, not rejected.** Same key, same request, finished: the first
   answer, marked replayed on every surface. In flight: wait briefly, then
   `operation_in_progress` with a retry hint. Same key, different request:
   `operation_id_reused`. Reasons in lower snake case. A replay spends no call token and is
   not journaled as a second change; the per-request token of the HTTP guard is still taken.
4. **No guessing.** The gateway never derives an id from a request's content. An operation
   with a natural identity (add this repository URL, create the forge issue for this task)
   answers a repeat in its own service. A caller without a key: each request is new. This
   replaces the "derived id" idea of the first draft.
5. **Keys and retries live in the clients**: the CLI first, then every SDK and the web app.
   One key per change, the same key on a retry, bounded retries for safe failures only, a
   replayed signal, and the caller may pass its own key.
6. **Retention.** The stored answer is kept 24 h and the key-used fact 7 days by default.
   Both are settings; each can be "forever". With forever the size cap still applies to
   stored answers (oldest answers first; the fact is kept), and the gateway reports how much
   the record holds.
7. **Logged changes never expire.** A state operation stays in the log under its content hash.
8. **Merge rule.** Last change wins, per field, by hybrid clock then peer id; history is
   kept. No mandatory version check; `expected_version` stays optional.
9. **Warn on overwrite, never refuse.** Our clients send the version they were showing. The
   gateway always applies, and says when the field had changed in between: who, when, the
   replaced value, and one action to put it back. After a sync between gateways that were
   apart, both people get an activity line. Same field only.
10. **Two lanes, no shared files.** Peers never write each other's DuckDB or Parquet files.
    Lane 1: signed operations for state people create (tasks first; later decisions, the
    function catalogue, run summaries). Lane 2: immutable lake files named by SHA-256 with a
    manifest signed by its producer. Fetching is an optimisation, never a dependency.
11. **Trust for derived data: publishers only**, nodes the network marks as publishers.
    Sampling and re-deriving may come later (ADR 0075).
12. **Between peers**: every operation signed by its origin gateway and accepted only from a
    member; the person's passkey signature added when signed in; limits per peer and per
    person; a formal model (TLA+, beside the existing specs) checking at-most-once apply and
    convergence.
13. **What does not travel**: secrets, tokens, settings, sign-in state, the audit journal,
    debug telemetry, anything the share list does not name. A public gateway joins neither
    lane.
14. **Order.** Phase 1, then phase 2. Phases 3 and 4 later, each its own RFC and PRs.

## Part A. One operation, applied once (phase 1)

### A1. Two ids

```mermaid
flowchart LR
  subgraph caller[Caller identity on one gateway]
    K[request key<br/>chosen by the caller]
  end
  subgraph net[The network]
    O[operation id<br/>hash of content,<br/>signed by origin gateway]
  end
  K -- "scope: client + person + key" --> R[request record]
  R -- "applies once" --> S[service]
  S -- "state change" --> O
  O -- "travels to peers" --> P[peer gateways]
  K -. "never travels, never an id of a change" .-> P
```

The request key answers "did this caller already ask for this on this gateway". The operation
id answers "is this the same change". A key is cheap to choose and can collide, repeat or be
chosen by a hostile caller; so peers never see it as an identity. The operation id is made by
the gateway that applied the change, from the content, and signed. Two callers who send the
same key get two records (the scope has the client and the person). One caller who sends one
key twice gets one operation. ADR 0074 records the rule.

### A2. The request record and its crash rule

A table `request_records` in the gateway's DuckDB store (a goose migration; the adapter
exists):

| Column | Meaning |
|---|---|
| `scope` | client address, person, a keyed hash of the presented write token, and the key (RFC 0032 scopes by the first, second and last; the token hash is new, see "Scope") |
| `method`, `fingerprint` | the rpc and the hash of the request, as `limit.go` computes them |
| `state` | `pending`, `done` (see "States") |
| `answer` | the first answer (bytes), until its retention ends |
| `operation_id` | the operation the request made, when it made one |
| `boot_epoch` | the random id of the gateway process that wrote the row as `pending` |
| `created`, `settled` | times, for retention and for the restart rule |
| `replays`, `last_replay` | how many times, and when last, the stored answer was replayed (A4) |

The key-used fact is the row without `answer`: scope, method and fingerprint stay for the
longer period, so a repeat after the answer is gone is still `operation_id_reused` if the
request differs, and is answered as "applied, the first answer is no longer kept" if it does
not (a reason of its own, `answer_expired` (proposed), never a second apply).

#### States

The crash rule has two halves: where the service writes through the same DuckDB handle, the
record and the change are one transaction (both exist after a restart, or neither); where it
does not, the record is written first as `pending` and settled after the call. A row is in one
of five states (`absent` is the row not existing). The table says what a retry with the same key and the same request gets in
each.

| State | How a row gets there | How it leaves | A retry gets |
|---|---|---|---|
| absent | never claimed, or `key_ttl` passed, or the call was refused before it acted and the claim was dropped (see "When a failed call frees its key"), or a stale `pending` row was found not applied | claim | the call runs as new |
| `pending` | the claim, written before the service runs | `done` when the call succeeded and its change is committed; dropped when the service refused it before acting; kept, and answered `operation_outcome_unknown`, when it ended any other way; found stale after a restart (below) | wait up to the short window, then `operation_in_progress` with a retry hint |
| `done` | settle: the answer is written, with the change in one transaction where the handle is shared | `expired` when `ttl` passes or `max_bytes` evicts the answer | the first answer, `replayed` |
| `stale` | a `pending` row whose boot epoch is not the current one (the restart rule, below) | `done` when the service says the change happened; `absent` when it says it did not; stays `stale` when it cannot tell | inside the settle window, `operation_in_progress` with a retry hint; after it, the service is asked; if it cannot tell, `operation_outcome_unknown` (proposed) |
| `expired` | the answer is gone, the row stays (the key-used fact) | absent, when `key_ttl` passes | `answer_expired` (proposed); never a second apply; a different request is `operation_id_reused` |

```mermaid
stateDiagram-v2
  [*] --> absent
  absent --> pending: claim
  pending --> done: settled, change committed
  pending --> absent: refused before acting, claim dropped
  pending --> pending: ended with an unknown outcome, kept (outcome_unknown)
  pending --> stale: restart (boot epoch differs)
  stale --> done: service says it happened
  stale --> absent: service says it did not happen
  stale --> stale: service cannot tell (operation_outcome_unknown)
  done --> expired: ttl or max_bytes
  expired --> absent: key_ttl
```

The invariant: **a row is `done` only if the change committed.** Where the handle is shared
the row and the change are one transaction, so the invariant is the database's. Where it is
not, the row becomes `done` only after the service returned success, and never before.
`pending` is the only state that can be true while the change is not known; it never
expires on time alone, only through the call's end or the restart rule.

#### The restart rule

- **Boot epoch.** At start the gateway makes a random 128-bit id and keeps it in memory only.
  A `pending` row carries the epoch of the process that wrote it. A `pending` row whose epoch
  is not the current one is *stale*: its call died with the process that ran it. A `pending`
  row with the current epoch is simply running (A3).
- **Settle window.** From start, for `protocol.limits.idempotency.settle_window` (default
  30 s, proposed), the gateway is still finishing its own recovery (for example the task
  store's rebuild after an interrupted import, `src/task/store.go:96`). A retry that meets a
  stale row inside the window gets `operation_in_progress` with a retry hint. After the
  window the gateway asks the service whether the change happened, through the service's
  natural identity (decision 4; for example `FindIssue` for "create the issue for this task",
  `src/forge/issue.go:217`).
- **The answer is one of three.** The service says the change happened: the row becomes
  `done` and the retry gets the service's own answer, replayed. The service says it did not:
  the row is dropped and the retry runs as new. The service cannot tell (no natural identity,
  which is most calls that change a file or start a process): the row stays stale and the
  retry gets `operation_outcome_unknown` (proposed). Nothing is guessed and nothing is
  applied a second time on its own.
- **What the caller does after `operation_outcome_unknown`.** The answer names the call and
  what to read to find out (for example "list the tasks of this repository" or "check the
  file"). The caller reads, then either stops, or repeats the change with a **new** key. The
  same key keeps answering `operation_outcome_unknown` until `key_ttl`; this is on purpose, so
  a blind retry cannot apply twice.
- **Services whose store is not the same DuckDB handle.** The test of "own store" is the
  handle, not the service: a service that writes through the same DuckDB handle as
  `request_records` joins the transaction. A service that writes anywhere else (another
  database file, a file, a process, a remote system such as the forge) uses
  pending-then-settle, even if it has a store of its own. Chunk 2 lists the rpcs of each kind
  in one table, and a test fails when a new write rpc is in neither.

#### Scope

Today the scope is the client address, the person and the key (`src/protocol/limit.go:384`).
With sign-in off the person is empty (`s.person` is set only when an authorizer exists,
`src/protocol/invoke.go:149`), so the scope is the client address and the key: two callers
behind one address (a proxy, a shared host) who both hold the write token share their keys,
and the second can be handed the first's stored answer by sending the same key and request.
Fix: the scope also holds a keyed hash (HMAC-SHA256 with a random value kept in the store)
of the write token the call presented (`Caller.WriteToken`, `invoke.go:75`). Callers who
present different tokens no longer share keys. What remains shared: callers behind one
address who present the same token (a gateway has one configured `protocol.write_token`,
`src/protocol/config.go:79`) still share keys; the answer for that case is sign-in, which
adds the person to the scope. A rotated token is a new scope (a key sent again with the new
token runs as new). Callers that send no token (loopback, sign-in off) share one scope. The
HMAC value sits in the same database file as the scope hashes (`request_meta`), so a reader of
the file can test guessed tokens against the scopes: a configured token must be long and
random (128 bits or more). This is stated in docs/gateway.md.

#### Reclaiming a stale row

When the service says a stale row's change did not happen, the retry reclaims the row: one
conditional write (`Table.Reclaim`: pending and `boot_epoch` not this epoch) that reports
whether it won. Of two retries that reclaim at once, exactly one wins and runs the write;
the other gets `Aborted` ("the same request is still running"). A row this process already
reclaimed cannot be reclaimed again, so a retry that arrives while the reclaimed call runs
is `Aborted` too. The memory table applies the same rule under its lock. Tests:
`TestRecordReclaimOnce` (both tables).

#### When a failed call frees its key

A key is freed (the row dropped) only by a code that proves the service changed nothing:
`InvalidArgument`, `NotFound`, `PermissionDenied`, `FailedPrecondition`, `Unauthenticated`,
`ResourceExhausted`, and any answer that carries a RetryInfo. Every other ending (a deadline,
a caller who left, `Unavailable`, `Internal`, `Unknown`, a call never read to the end, a
recheck that cut the call) may have applied the change: the row stays `pending` and a repeat
is `operation_outcome_unknown` until `key_ttl`, never a second apply, and not "in progress"
(the call is over). The mark lives in memory; after a restart the row is stale and the
restart rule gives the same answer. Test: `TestRecordKeepsKeyOfCallWithUnknownOutcome`.

Two cases sit beside the codes. A call that failed before anything reached the backend
(`NewStream` or `SendMsg` returned an error) frees its key whatever the error code, because
the backend never saw it (`TestRecordUnsentCallFreesKey`). A call that went well but whose
row could not be settled (a table error, or the gateway's context ended right after the row
was written) keeps the key as lost: the change is there, so a repeat is
`operation_outcome_unknown`, never `Aborted` for ever (`TestRecordFinishLosesRowOnSettleError`).

#### The row cap

The cap is a setting, `protocol.limits.idempotency.max_keys`, default 1,000,000 rows. A first
cap of 100,000 was a constant and was wrong: the CLI sends a key on every write, so with
`key_ttl` forever the gateway would refuse every keyed write for good after 100,000 writes, and
with 7 days a busy CI (10 writes a minute) or one caller could lock every CLI write out for
days. The default is sized from the row's measured disk cost: 341 bytes a row at 50,000 rows
(17 MB file, 2026-12-11, `TestRowDiskCost` in `src/protocol/record/duck`), so about 340 MB a
million keys, plus up to `max_bytes` (64 MiB) of kept answers. That is 1,000,000 keys for about
340 MB; raise it to 10,000,000 for about 3.4 GB.

A row inside `key_ttl` is never evicted for a newcomer: it is the fact that stops a second
apply, and one writer must not be able to flush another caller's keys. At the cap the record
first removes rows past `key_ttl` (the hourly prune's rule), and if it is still full a call
with a NEW key is refused with `ResourceExhausted`; keys it already knows keep replaying.
With `key_ttl` forever no row ever passes it, so at the cap new keyed writes are refused
until the cap is raised (`max_keys`) or `key_ttl` is set to a duration; the refusal says the
record never clears and names `max_keys`, and the gateway logs a warning at start for
`key_ttl` forever (the cap is always finite). The prune a full record runs to make room
(two deletes and two counts under the record's lock) runs at most once a minute while the
record stays full, so a burst of refused calls does not repeat it (`TestRecordFullPrunesOncePerMinute`,
`TestRecordFullForever`).

One caller cannot fill the record. Each row carries its caller: the signed-in person, else
the client address, as a keyed hash (the table holds neither). A caller may hold at most
`protocol.limits.idempotency.max_keys_per_caller` rows, default a quarter of `max_keys`
(never above it); a caller over it is refused with `ResourceExhausted` and others are not
touched. Keys it already holds keep replaying.

The record logs one warning when its rows pass 80 percent of `max_keys` (again only after it
fell under and passed again), and `Gateway.RecordStats` carries `MaxKeys` and `NearFull`.

`ttl` must not exceed `key_ttl` (checked at load); `max_keys` must be above 0 and
`max_keys_per_caller` between 1 and `max_keys`. Tests: `TestRecordFullRefusesNewKeys`,
`TestRecordCallerShare`, `TestRecordNearFullWarns`, `TestIdempotencyKeyTTLAtLeastTTL`.

The lost set (`recordStore.lost`, the calls of this process that ended with an unknown
outcome) is bounded: the table's prune keeps every pending row of the running process, so
`prune` also deletes the lost rows past `key_ttl` and forgets their scopes
(`TestRecordPrunesLostRows`; before 2026-12-11 they were never pruned). After a restart a lost
row is a pending row of an older epoch, so a repeat is `operation_outcome_unknown` after the
settle window (`TestRecordLostRowSurvivesRestart`).

#### Known limits

Written down, not fixed in chunk 2:

- The scope holds the client address. A signed-in person who retries from another address
  (a phone moving between networks) has a new scope, so the retry runs as new. The person
  alone cannot replace the address in the scope without letting two sessions of one person
  share keys; that is a decision for a later chunk.
- `refusedBeforeEffect` trusts a backend that answers `FailedPrecondition` or
  `ResourceExhausted` to mean it changed nothing. A backend that answers one of them after it
  acted frees the key and a retry runs twice. Every service in this repository follows the
  rule; a service from outside must too.
- The key that hashes the write token and the caller sits in the same database file as the
  rows (`request_meta`), so a reader of the file can test guessed tokens against the scopes.
- Callers on loopback without a signed-in person all have the client address `127.0.0.1`, so
  they share one caller bucket (`max_keys_per_caller`) and one scope per key.

#### What the table holds

- Only answers of keyed calls. `keyed()`'s exclusions (streams, the identity/session
  service, rpcs that carry a secret, `src/protocol/limit.go:331`) are an invariant of the
  table, not only of the claim: the one function that writes a row refuses an excluded rpc, and
  a test lists every rpc and fails if a row could be written for an excluded one.
- The record is local. It is never exported (`Export` does not include it), never synced to a
  peer and never part of a backup bundle (the rule of ADR 0074, repeated here so the RFC
  stands alone).
- With `forever` the size cap still applies to answers (oldest first); the key-used rows are
  kept, and a full record refuses new keys.

#### Order of checks, and what a replay costs

Authentication and authorization come first, then the key lookup. On main this is already the
order: the write gate (`invoke.go:134`) and the authorizer (`invoke.go:149`) run before the
claim (`invoke.go:156`), so a caller who may not make the call never reaches a stored answer.
A replay is counted and visible, not journaled as a second change: the answer carries
`replayed`, the row's `replays` and `last_replay` move, and a counter in the gateway's metrics
counts replays. A replay costs the cheap request token (the per-request bucket) and **not**
the call token. Today the call token is spent before the claim (`admitCall`,
`src/protocol/limit.go:281`, called at `invoke.go:131`), so chunk 4 moves that spend after the
claim, or gives the token back when the claim is a replay.

#### One store

The in-memory map (`idempotency.entries`, `src/protocol/limit.go:337` to `341`) is replaced
by the table in chunk 2. The table is the only truth. There is no cache in front of it in
this plan; if one is ever added after a measurement, it reads through to the table and the
table still decides.

Retention: two settings under `protocol.limits.idempotency` (RFC 0032): the existing `ttl`
(answers, default 24 h) and a new `key_ttl` (the fact, default 7 days; the name is proposed); each accepts
`forever`. `max_bytes` keeps applying to answers, oldest first, even with `forever`; the fact
rows are small and are kept. The gateway reports the size of the record (rows, bytes of
answers, oldest age) in `GetInfo` (proposed) and in the metrics it has, so "forever" can be watched.

### A3. Answers on every surface

```mermaid
sequenceDiagram
  participant C as Client
  participant G as Gateway
  participant R as Request record
  participant S as Service
  C->>G: write, key K
  G->>R: claim (scope, K, fingerprint)
  alt new
    R-->>G: claimed
    G->>S: apply
    S-->>G: answer
    G->>R: settle (with the change when the service has a store)
    G-->>C: answer
  else known, finished, same request
    R-->>G: first answer
    G-->>C: first answer, replayed
  else known, running
    R-->>G: pending
    G-->>C: wait briefly, then operation_in_progress and a retry hint
  else known, different request
    G-->>C: operation_id_reused
  end
```

| Situation | Answer | Reason (lower snake case) |
|---|---|---|
| same key, same request, finished | the first answer, marked replayed | none; `replayed: true` |
| same key, running | wait up to a short window, then refuse with a retry hint | `operation_in_progress` |
| same key, different request | refused, nothing applied | `operation_id_reused` |
| same key, same request, answer gone | refused, nothing applied again | `answer_expired` (proposed) |
| same key, crashed mid-way, outcome unknown | refused, with what to check | `operation_outcome_unknown` (proposed) |
| key not valid | refused before any work | `idempotency_key_invalid` |

A `pending` row left by a process that died is the restart rule of A2, not the "running"
branch of the diagram.

The marker is one field: `Idempotency-Replayed: true` on REST and gRPC trailers today
(`limit.go:415`), and the same fact on JSON-RPC, GraphQL, MCP, WebSocket and MQTT frames and
in the CLI's `--json`. Today the three idempotency
refusals are plain statuses (`limit.go:404`, `:407`) with no reason; other refusals carry one
through `ReasonStatus` (`src/protocol/invoke.go:109`). The new reasons use that helper. One
table in `src/protocol` names them; docs and the CLI read it.

### A4. Replays are free

A replay is free of the call limit: it spends no call token and is not journaled (no second journal line in `src/identity/journal.go`).
The per-request token of the HTTP guard is taken for every request before it is read (`admitRequest`, `src/protocol/http.go:108`, defined at `src/protocol/limit.go:267`), so a replay still spends that token (A2, "Order of checks"). The claim happens before the
call bucket is charged; a replay leaves the claim stage with the stored answer. A hostile repeat storm is still bounded by the
per-request bucket (a request is a request) and by the per-person limit (A5).

### A5. Limits per person and per peer

The limiter keeps its one shape (a token bucket per key). It gains two key kinds beside the
client address: the signed-in person, and, from phase 2, the peer. The sandbox host's second
limiter and the audit journal's fixed-window counter fold into it where they fit (see the
duplicates). Limits are settings under `protocol.limits`; defaults leave today's behaviour for
a gateway without sign-in.

### A6. Clients

One design, written once here, then one PR per client:

1. Every call the gateway would key gets an `Idempotency-Key` (a UUIDv7 or 128 random bits;
   never derived from content). The rule is `protocol.KeyedMethod(rpc)`: not
   `protocol.ReadOnly` (the tool `read_only` hint when set, else a GET binding, else
   `idempotency_level = NO_SIDE_EFFECTS`, `src/protocol/mcp.go:384`), and none of the
   exclusions `keyed()` has today (`src/protocol/limit.go:331`): streams, the identity/session
   service, and rpcs that carry a Secret. It is implemented once, in Go, as
   `protocol.KeyedMethod` (the gateway's `keyed()` calls it), and generated for TypeScript,
   Python and Rust from the same descriptors. Never four hand lists.
2. The same key on every retry of that call.
3. Bounded retries (through `src/retry` in Go) for safe failures only: connection reset,
   `Unavailable` with `Retry-After`, HTTP 502, 503 and 504. Never a refusal. Never a stream
   after a message arrived.
4. `replayed` is on the answer (a field or a header accessor, in the language's way).
5. The caller may pass its own key (`--idempotency-key`, `AHTO_IDEMPOTENCY_KEY` in the CLI; an
   option in the SDKs), checked against the gateway's rule before any call.

The CLI sets the key in the one shared call path, not in each command. The Go SDK shares that
code: one interceptor that the CLI and the SDK both use. TypeScript, Python and Rust each get
one hand-written interceptor or middleware file outside the generated paths, with a test
against a real gateway. The web app follows in the UI's own work.

The generated table is a build artifact like the other generated SDK files. A test in Go
compares it, rpc by rpc, with `protocol.KeyedMethod`, and fails when a new rpc differs or when
a write rpc is not keyed. `KeyedMethod` looks at the method only. The gateway may still ignore
a key on one call whose request makes it read-only (a built-in function read, A6 and
"ReadOnly and ChangesNothing"); a client cannot see that, and a key sent there costs nothing.

## Part B. Peers that update each other (phase 2, and later)

Two kinds of data need two treatments.

| Kind | Where it lives | Moves as |
|---|---|---|
| State people create (tasks, their links and comments; later decisions, the function catalogue, run summaries) | DuckDB tables, nowhere else | signed operations (lane 1) |
| Data derived from git (the lake) | immutable Parquet files; any gateway can recompute them | files named by content, under a signed manifest (lane 2) |

```mermaid
flowchart LR
  subgraph A[Gateway A]
    AL[operation log<br/>signed, id = content hash] --> AT[(DuckDB tables)]
    AM[signed manifest] --> AF[Parquet files by SHA-256]
  end
  subgraph B[Gateway B]
    BL[operation log<br/>known id: skipped] --> BT[(DuckDB tables)]
    BM[manifest checked, adopted] --> BF[Parquet files, hash checked]
  end
  AL <-- "lane 1: operations the other lacks" --> BL
  AM -- "lane 2 (later): announce" --> BM
  BF -- "fetch by hash" --> AF
```

No arrow crosses into the other side's tables or files. Each gateway writes its own.

### B1. Lane 1: operations (phase 2)

- An operation's id is the hash of its content (origin peer, sequence, clock time, target,
  kind, body), as `op.hash` does today (`src/task/store.go:236`: sha256 of
  `peer\nseq\nhlc\ntask\nkind\nbody`, read on main on 2026-12-11), and it is signed by the
  origin gateway's key. That hash names no network, so an operation signed for network A by a
  node that is also in network B would verify if it were offered in B. Phase 2 therefore adds
  a versioned hash (v2, below) as well as the transport and the checks. Proposed, not decided
  by the owner.
- Sync is symmetric: each side says "from peer X I have up to sequence N" and sends what the
  other lacks. This is the shape of the membership log sync (`src/p2p`).
- Receiving is idempotent by construction: the id is the primary key; a known id is skipped.
  A sync that stops half-way and starts again repeats nothing.
- Order does not depend on arrival. Operations apply in hybrid clock order, then peer id; the
  clock never goes backward (ADR 0014).
- Limits per peer and per operation, with numbers, below.

#### What is signed, who checks it, and the order of receipt

**The network is part of what is signed (proposed, not decided by the owner).**

- **Op hash v2**, for the synced log: sha256 of `ahto-op-v2`, the network id, and the six
  fields of v1 (peer, sequence, clock, target, kind, body), each separated by a newline. The
  network id is the id of the network whose log the operation belongs to (RFC 0014).
- **v1 ops already stored keep their hash.** Nothing is rewritten. A v1 operation is never
  imported into another network and never sent to a peer: it belongs to the local, unsynced
  log of the gateway that made it. Only v2 operations travel.
- The hash version is part of the stored operation, so a receiver knows which bytes to
  recompute; an unknown version is refused (`unknown_op_version`, proposed).
- A node that is in two networks makes two different ids for the same content, one per
  network. An operation signed for network A therefore cannot verify in network B, because
  the id the receiver recomputes differs.

- **Origin signature.** The origin gateway signs the operation id (the hash of the
  operation's content, which covers origin peer, sequence, clock, target, kind and body) with
  its ed25519 key. The field exists today (`task_ops.sig`), but `Import` checks only the hash
  and the shape (`checkOp`, `src/task/export.go:109`) and nothing in `src/task` verifies a
  signature: phase 2 adds the check.
- **Person signature**, when the change was made by a signed-in person. The signed bytes are
  `ahto-op-person-v2`, a newline, the operation id, a newline, the person id, a newline, the
  node id (the origin gateway's peer id), a newline, the network id (proposed, not decided by
  the owner; v1 of these bytes had no network id). Every gateway that receives the operation verifies
  it, not only the origin. The person's public key comes from the membership log v2 (RFC
  0014): the credential must be active in the log the receiver holds, and bound to that
  person id. How a passkey makes this signature without a tap per operation (for example a
  key that the passkey vouched for at sign-in, RFC 0014) is settled in the phase 2 review;
  proposed, not decided by the owner.
- **Sign-in off.** There is no person. The operation carries the origin signature only, which
  proves that a member gateway made it and not which person asked. This is weaker, and the
  docs say so. The activity line names a gateway, not a person.
- **What the person signs, and what the signer checks (proposed, not decided by the owner).**
  The person's signature binds the operation, so two points are fixed here.
  - Expiry is inside the signed operation, as a field of its body, or the operation states
    `none, valid until the item closes`. A signature with neither is refused. A receiver
    refuses an operation whose expiry has passed at receive time, unless the operation was
    already held in the log before it passed.
  - The signer recomputes the operation id itself, from the operation it is about to sign,
    and never signs an id that the gateway returns. A client that signs a returned id could
    be made to sign a different operation than the one shown. The gateway checks that the id
    in the signed bytes equals the id it computes; a mismatch is refused (`op_id_mismatch`,
    proposed).
- **Order of receipt**, each step before the next, all before any state change and before
  `clock.observe` (the whole list is proposed, not decided by the owner; steps 1, 2 and 12 are
  the earlier text of this RFC, the rest are written out here so none is implied):
  1. The size caps.
  2. The hash equals the id (v2 hash for a v2 operation) and the shape (`checkOp`). A known id
     stops here and is skipped.
  3. **Network.** The operation's network equals this network. If not, refuse with the plain
     reason `wrong_network` (proposed), right after the size caps and the shape, before any
     signature work. An operation the receiver holds as v1 is never taken from a peer.
  4. **Live admission of the origin node:** it is a member now, with the sync role
     (`KindGrant`), and not revoked, in the membership log the receiver holds today. A key
     that was valid once is not enough.
  5. **Live admission of the sending peer**, the same test, for the node that sent this
     stream. The sender and the origin may be different nodes.
  6. **The origin signature**, by strict verification (below).
  7. **A live, unrevoked credential of the person**, if the operation names a person: the
     credential is active in the log the receiver holds and is bound to this person id.
  8. **The person's grant permits this kind of change on this target.** Being a member is not
     enough: the grant must allow this operation kind (create, edit, comment, close) on this
     task, not only membership of the network.
  9. **The person signature**, by strict verification, over the v2 bytes above.
  10. The share list names this data.
  11. The clock bound (below).
  12. Only then the operation is stored, the clock observes it, and the tables apply it.
- **Strict signature verification (proposed, not decided by the owner).** The code must check
  that:
  - an ed25519 signature is refused when its scalar S is not below the group order L
    (non-canonical S), and when the public key is a small-order point. Go's
    `crypto/ed25519` already rejects S >= L; the code relies on it and does not replace it
    with a looser verifier. Small-order public keys are refused by a check of our own before
    verifying, because Go's verifier does not refuse them on its own;
  - if the person signature is a passkey signature (ECDSA P-256), only a low-s signature is
    accepted (s <= n/2), so one signature cannot be turned into a second valid one. A
    high-s signature is refused.
  - A test covers each: a signature with S >= L, one made with a small-order key, and a
    high-s ECDSA signature must each be refused, and the same operation with a valid
    signature must be accepted.

#### The clock bound

Today `Import` takes any well-formed clock reading and moves the local clock to the latest
one (`src/task/export.go:74` and `:88`, `clock.observe`, `src/task/ids.go:43`). One operation
dated far ahead would move a gateway's clock, and every later write there would sort after it.
This RFC changes that. A setting, `p2p.sync.max_clock_skew`, default 10 minutes (proposed),
is the farthest ahead of the receiver's own wall clock that an operation's clock may be. It is
checked at step 11, before the operation is stored or observed. An operation beyond the bound
is **not stored, not observed and not applied**; the sender is told with a reason
(`clock_too_far_ahead`, proposed) and keeps it, so it is accepted on a later sync when the
receiver's clock has caught up, and a peer that keeps sending such operations is counted and
limited like any other fault. There is no bound behind: an old operation held back for a week
is legitimate. The same check serves `Import` from a file.

#### Limits (proposed defaults, all settings under `p2p.sync`)

| Limit | Default |
|---|---|
| One operation, its body | 64 KiB |
| One batch | 500 operations and 4 MiB, whichever is first |
| One cursor message ("I have up to sequence N from peer X") | 256 entries |
| Batches in flight per peer and direction | 1 |
| Rate per peer | 10 batches a second, burst 20 (the one limiter, A5) |

#### A revoked member, and the share list

A member that is revoked in the membership log can no longer deliver anything: every check of
steps 4 to 8 is made at receive time against the log the receiver holds. Operations the receiver
already holds from that member **stay**: other operations and other people's tasks were built
on them, the log is append-only so that every gateway reaches the same state, and removing
history on one gateway would make it differ from the others. An operation from the revoked
origin that the receiver does not yet hold is refused, even if an honest third peer delivers
it (a simple rule; proposed, reviewed in phase 2). The share list applies to lane 1 as it does
to lane 2: an operation is sent only if the share list names its data, and a receiver refuses
one it does not name.

- A TLA+ model beside the others in `atlas/specs` checks at-most-once apply and convergence
  of two or three peers with duplicated, reordered and dropped deliveries and a crash between
  "applied" and "recorded". Its configuration files name the cases of "Tests promised".

```mermaid
sequenceDiagram
  participant A as Gateway A
  participant B as Gateway B
  Note over A,B: apart: A sets title "Fix login" (a1), B sets "Fix sign-in" (b1, later clock)
  A->>B: have: peer A up to seq 7, peer B up to seq 3
  B->>A: have: peer A up to seq 6, peer B up to seq 4
  A->>B: ops a7 (signed)
  B->>A: ops b4 (signed)
  Note over A,B: both hold a1 and b1; both show "Fix sign-in"
  B->>A: b4 again (redelivered)
  Note over A: id known, skipped
```

### B2. Conflicts, the warning and history

The merge rule is ADR 0014's, unchanged: last change wins per field by hybrid clock then peer
id, a tree move that would make a cycle is skipped, the losing value stays in the log and in
history. What is new is the warning:

- Today `expected_version` is a **check** that refuses: a write on a stale version gets
  `ABORTED` with the task as it is (`cas` and `conflict`, `src/task/guards.go:61` to `:76`),
  and the forge sync relies on it: it writes against the version it read, and treats the
  `ABORTED` as "left the task as it is, try the next pass" (`src/task/forge_sync.go:258`,
  `:277`). That stays exactly as it is. It is the optional check, and it stays optional.
- The warning uses a **separate** optional field that our clients send: the version they were
  showing (for example `seen_version`). It never refuses. The gateway applies the change, and
  the answer carries an overwrite notice when the same field changed since that version.
- "Same field" is worked out from the operation log: the row has one version per task (the
  hybrid clock of the last operation, `src/task/store.go:381`), so the version alone cannot
  say which field moved. The gateway looks in the log for the last operation that set that
  field after `seen_version`. If there is one, the notice names who changed it, when, the value
  that was replaced, and one action that puts it back (a single call that writes the old value
  as a new operation). If only other fields changed, there is no notice.
- After a sync between gateways that were apart, if two operations changed the same field,
  both people get an activity line. Different fields never warn.

### B3. Lane 2: lake files (phase 3, its own RFC)

Recorded here only so the boundaries are clear; nothing in it is built in phases 1 or 2.
Files are named by SHA-256 (RFC 0044's object layout), a manifest is signed by the node that
produced it and lists repository, commits, schema and parser version and files. A peer
announces what it has and fetches what it lacks, checks each hash, and adopts the manifest
with the lake's atomic swap. Fetching is an optimisation: with no peer, or a failed check,
the gateway crawls from git as today. A manifest is accepted only from a publisher (ADR 0075).
Two guard rails are required before any lane 2 code, so phase 3's own RFC starts from them:
a manifest carries a version that never goes back, and a gateway refuses a signed manifest
whose version is not above the one it holds (no rollback by replaying an old signed manifest);
and the RFC says what a revoked publisher's older manifests mean (adopted ones stay as data,
none is adopted from then on, and the files they name are rechecked against a current
publisher's manifest or recrawled).
The share list decides what leaves and is enforced for data. This finishes the open part of
RFC 0008 (chunk 5) and needs the lake's file names and the manifest checksum to change
(today files are named by sequence and run id, and the checksum is not signed).

### B4. What does not travel

Secrets, tokens, settings, sign-in state (it has its own log), the audit journal, debug
telemetry, and anything from a repository the share list does not name. A public gateway
joins neither lane.

## Duplicates to fold

Found by search on main at a9542f9e (2026-12-11). Each is folded in the chunk named; none
is extended.

### Seven dedup mechanisms

| # | Mechanism | Where on main | Folds into |
|---|---|---|---|
| 1 | request key store (in memory) | `src/protocol/limit.go:337` | replaced by the stored record (chunk 2); no second copy kept |
| 2 | task op id (hash of content) | `src/task/store.go:236`, insert `:309` | stays: the operation id of ADR 0074 |
| 3 | run dispatch hold by caller run id | `src/agent/dispatch.go:449` (`caller_run_id` checked `:400`) | an operation with a natural identity, answered in the service (decision 4); the hold stays |
| 4 | lake "seen" index per kind and format | `src/lake/manifest.go:62` | stays: it dedups git objects, not requests; named so nobody reuses it |
| 5 | forge issue marker in the issue body | `src/task/forge_sync.go:348` (`issueMarker`), `src/forge/issue.go:217` (`FindIssue`) | stays as the natural identity of "create the issue for task X" (decision 4) |
| 6 | membership log append (known entry returns false) | `src/p2p/members.go:539` (`Merge`) | the lane 1 receive rule follows its shape (chunk of phase 2) |
| 7 | audit journal line hash and sequence | `src/identity/journal.go:135`, `:186`, `:269` | stays: tamper evidence; not touched, but the replay line rule (A4) lands here |

Three of the seven are real duplicates of the request-key job (1, 3, 5 in part); the others
are the same word for a different job and are listed so a reader does not merge them by
mistake. The task op id and the membership append are the two models the peer lane reuses.

### Four retry helpers

| # | Helper | Where on main | Folds into |
|---|---|---|---|
| 1 | `retry.Policy.Do`, doubling pause, bounded tries (used by `src/bundle`, `src/objstore`, `Rename`) | `src/retry/retry.go:33` | the one helper; the CLI and the Go interceptor use it (chunk 1) |
| 2 | inline reopen loop for a failed blob stream | `src/source/raw.go:148` | `retry.Policy` with one retry |
| 3 | worker rerun when a warm worker died (`retryable`) | `src/source/isolate.go:594`, used at `:354` and `:468` | stays a predicate for `retry.Policy`; the loop moves into it |
| 4 | compaction backoff map, doubling per key | `src/syncer/syncer.go:432` | `retry` gains a per-key backoff, or this stays and is named as a different job (decided in the chunk) |

The CLI has no retry loop today (searched `cli/`), so chunk 1 adds none of its own: it calls
`retry.Policy`. `bundle/fetch.go:182` (`retryable`) and `retry/rename.go:20` use helper 1
already and are not duplicates.

### Three limiters (and a fourth to fold)

| # | Limiter | Where on main | Folds into |
|---|---|---|---|
| 1 | token bucket per key, requests and calls and global | `src/protocol/limit.go:200` | the one limiter; person and peer keys (chunk 5) |
| 2 | `x/time/rate` limiter for sandbox host creates | `src/sandbox/firecracker/host_linux.go:212` | the one limiter, if its package may import it; else named as a separate job |
| 3 | fixed-window events-per-second counter in the audit journal | `src/identity/journal.go:61` | the one limiter |
| (4) | log-line throttle with a dropped count | `src/vsock/throttle.go:19` | found beyond the three; kept unless the fold is free |

### ReadOnly and ChangesNothing

Two predicates for "this call changes nothing". `ReadOnly(rpc)` guesses from a tool hint, a
GET binding or `idempotency_level` (`src/protocol/mcp.go:384`). `ChangesNothing(rpc, req,
builtin)` is `ReadOnly` plus the built-in function call that reads the lake
(`src/protocol/mcpbuiltin.go:227`). The key rule (`keyed`, `limit.go:332`) uses `ReadOnly`,
the write token and the identity checks use `ChangesNothing` (`invoke.go:134`,
`src/identity/authorize.go:113`). RFC 0047 already plans one per-rpc option as the source for
authorization. This RFC does not add a third: chunk 3 (the marker and reasons) makes `keyed`
call `ChangesNothing` on top of `KeyedMethod`, so a key on a built-in function read is ignored
like any read. That changes which calls are keyed: the chunk's test lists every call that was
keyed before and is not after, and the list must be exactly the built-in function reads.
The test of A6 compares `KeyedMethod` with the generated tables. RFC 0047's option, when built, replaces both
guesses.

## Phases and chunks

```mermaid
flowchart LR
  P1[Phase 1<br/>stored record, clients,<br/>same answers, replays free<br/>of the call limit,<br/>limits per person] --> P2[Phase 2<br/>operation sync between peers,<br/>tasks first]
  P2 --> P3[Phase 3, own RFC<br/>lake files by hash<br/>between peers]
  P3 --> P4[Phase 4, own RFC<br/>more state on lane 1]
```

Phase 1 stands alone: it is useful with no peer. Each phase is its own set of PRs. No code
for phase 2 before its section is reviewed.

### Phase 1, cut into PR-sized chunks, in this order

Each chunk has grouped tests through a real gateway, a docs line, and does not wait for the
next one.

1. **The CLI sends keys and retries safely.** One key per write call in the shared call path,
   the same key on a retry, bounded retries through `src/retry`, `--idempotency-key` and
   `AHTO_IDEMPOTENCY_KEY`, a plain stderr line and a JSON field on a replay, plain messages
   for in-flight and key-reused, the marker on any surface the CLI uses that lacks it. A PR
   is already being built; this RFC does not re-specify it beyond A6. Adds an "Update"
   section to RFC 0032. Chunk 1 alone is safe only within one gateway process: the record
   is still in memory, so a restart loses the key and a retry across a restart can apply
   twice until chunk 2. The docs of the chunk say so. Test: a retry after a dropped
   connection applies once (the same test as chunk 6, for the CLI).
2. **The stored record with its crash rule.** `request_records` table and migration, the
   claim, settle and restart rule of A2, retention settings (`ttl`, `key_ttl`, `forever`),
   the size report. Folds mechanism 1 of the dedup list: the in-memory map is replaced. The
   token hash in the scope, the table of which rpcs join the transaction, and the invariant
   that no excluded rpc has a row. Tests: kill the gateway between applied and recorded; one
   key twice applied once; a stale `pending` row after a restart in each of its three
   outcomes; two token holders behind one address do not share keys.
3. **The replay marker and reasons on every surface.** One table of reasons, the marker on
   JSON-RPC, GraphQL, MCP, WebSocket, MQTT and the CLI JSON, wait-then-`operation_in_progress`,
   `operation_id_reused`, `answer_expired` (proposed), `operation_outcome_unknown` (proposed).
   `keyed` calls `ChangesNothing`, which changes which calls are keyed (see "ReadOnly and
   ChangesNothing"): the test lists the calls that stop being keyed and compares them with the
   expected set. Tests: the same case table on every surface.
4. **Replays free of rate limit and journal.** The claim before the call bucket; a replay
   spends no call token and is not journaled; it still spends the per-request token of the HTTP
   guard (`admitRequest`, `src/protocol/http.go:108`), taken before the request is read.
   Tests: a replay does not move the call counter or the journal.
5. **Limits per person.** Person key on the one limiter; fold the journal counter (and the
   sandbox host's limiter where it fits). Tests: two people behind one address.
6. **SDKs, one language each.** Go first, sharing the CLI's interceptor; then TypeScript,
   Python, Rust. Each: one hand-written interceptor or middleware file outside the generated
   paths (`sdk/go`, `sdk/ts`, `sdk/python`, `sdk/rust` are generated from the protos), keyed
   on the table generated from `protocol.KeyedMethod`, a test against a real gateway: a
   write twice applied once, a retry after a dropped connection applied once, a read sends
   no key. One PR per language, in that order. The web app is the UI's own work.

### Migration (phase 1)

- **Existing data folders.** Chunk 2's goose migration adds `request_records` and the
  boot-epoch value; it touches no existing table. A data folder with no record starts empty:
  the in-memory keys of the old process are lost at the upgrade, as they are on every restart
  today.
- **A downgraded binary.** The older binary does not know the table and ignores it (it is
  not read by anything else); its in-memory store applies again. A later upgrade finds the
  old rows: `pending` rows of the older epoch are stale and follow the restart rule, `done`
  rows replay until their `ttl`. No row is a source of truth for anything but retries.
- **Keys in flight at the upgrade.** A call whose first try ran on the old binary and whose
  retry arrives on the new one has no row, so it applies as new. Chunk 1's docs name this one
  window; it is the same as a restart today.

### Phase 2 (reviewed before code)

Operation sync between peers, tasks first: stream and cursor, member and signature checks,
the apply order, per-peer limits, the warning of B2, the TLA+ model, the two-gateway tests.
Finishes the open part of RFC 0020 (chunk 4). Cut into chunks in its own review.

**Amended by RFC 0056 (2026-12-14).** Phase 2 applies to task trees marked as shared with the network
and no others. B1's op hash v2 is replaced by v3 (adds `tree` and the author's `prev_hash` to
`network`); the order of receipt gains the chain check and "the signer's right at the op's time"; the
op's signature is checked on import as well as on sync. Phase 2 is cut into steps 9 to 12 of RFC 0056.

### Phases 3 and 4 (later)

Phase 3 (lake files by hash between peers, signed manifests, the open part of RFC 0008) and
phase 4 (more state on lane 1: decisions, function catalogue, run summaries) each get their
own RFC and PRs.

## Tests promised

Kill the gateway between applied and recorded. Deliver every operation twice and out of
order. Forged ids. One key twice applied once. A retry after a dropped connection applied
once. Chunks 2, 3 and 6 carry the first, fourth and fifth; phase 2 carries the second and
third, in the TLA+ model and in a two-gateway test.
Phase 2 also tests (proposed): an operation signed for network A refused in network B
(`wrong_network`); a revoked origin or sender refused; a person without the grant refused; S >= L,
a small-order key and a high-s ECDSA signature refused; an expired person signature refused.

## Risks

| Risk | Answer |
|---|---|
| A stored record grows without end | answers capped by `max_bytes`, oldest first, even with forever; the fact is a small row; the size is reported |
| A crash between the change and the record | the crash rule (A2): same transaction, or pending then settle; never a silent second apply |
| A hostile caller reuses another's key | the scope has client and person; a different request under a key is refused |
| A peer floods operations | membership, signature, per-peer limit, size cap per operation |
| A peer sends wrong derived data | publishers only (ADR 0075); a hash proves the file is the one the manifest names, not that the manifest is true |
| Clocks disagree | the hybrid clock never goes backward; an operation beyond `max_clock_skew` is refused before it is stored or observed |
| New attack surface on the peer layer | each stream protocol gets its own security review and its model before code |

## Proposed, not decided by the owner

The 14 decisions are the owner's. These details were added to make them buildable and are
proposed, not decided by the owner; the review of the phase that builds each can change them.

| Item | Where |
|---|---|
| the reason `answer_expired` | A2 states, A3 |
| the reason `operation_outcome_unknown` | A2 restart rule, A3 |
| the setting name `key_ttl` (the 7 days of decision 6 are the owner's) | A2 |
| the size report in `GetInfo` (that the gateway reports the size is decision 6) | A2 |
| the far-ahead refusal, its bound and reason | B1, the clock bound |
| the numbers of the limits, the settle window, the skew default | A2, B1 |
| a revoked origin's not-yet-held operations are refused | B1 |
| a replay still counts against the per-request limit | A2, A4 |
| op hash v2 with the network id, and the `ahto-op-v2` prefix; v1 ops keep their hash and never leave their gateway | B1, what is signed |
| the person's signed bytes `ahto-op-person-v2` with the network id | B1, what is signed |
| the `wrong_network`, `unknown_op_version` and `op_id_mismatch` reasons | B1, what is signed |
| the receipt order as twelve separate steps (live admission of origin and sender, live credential, grant for this kind of change, strict signatures) | B1, order of receipt |
| strict verification: S >= L, small-order keys, high-s ECDSA refused, with a test for each | B1, strict verification |
| the person signature carries an expiry (or `none, valid until the item closes`); the signer recomputes the operation id itself | B1, what the person signs |

## Not in scope

Lake files between peers and more state on lane 1 (phases 3 and 4). Browser peers. A public
network. Sampling or re-deriving derived data. A mandatory version check. The web app's own
client work.

## Status log

- 2026-12-11: proposed. Decisions of the owner recorded. Docs only.
- 2026-12-11: review edits. A2 gains the state table, the restart rule (boot epoch, settle
  window, `operation_outcome_unknown`), the scope with a write-token hash, the stored-answer
  invariant, the order of checks and one store. A6 states the keyed rule exactly
  (`protocol.KeyedMethod`). B1 defines what is signed, the order of receipt, the clock bound
  and the limits. B2 keeps the refusing check and adds a separate warning field. B3 gains
  two guard rails. Chunk notes and a Migration section added. Items not decided by the owner
  are listed in one table.
- 2026-12-11: chunk 2 built (PR for branch feat/idempotency-stored-record, a draft). The in-memory
  map `idempotency.entries` is gone; `request_records` (goose migration 00017, with `request_meta`
  for the token-hash key) is the only truth, with no cache in front of it. Code:
  `src/protocol/records.go` (claim, settle, restart rule, prune), settings in
  `src/protocol/limit.go`. Built as written: boot epoch (random 128 bits, in memory), settle window
  (30 s), `pending`/`done`/`stale`/`expired` read from one row, `operation_outcome_unknown` and
  `answer_expired` (both FailedPrecondition, reason in ErrorInfo), `ttl` and `key_ttl` (7 days) with
  `forever`, `max_bytes` evicting answers oldest first and keeping the key rows, a keyed HMAC of
  the write token in the scope when sign-in is off, `claim` refusing any rpc `keyed()` excludes,
  a row cap (`max_keys`) that refuses new keys (no row inside `key_ttl` is evicted), auth before the key lookup
  (unchanged order). Decided while building, and not in the text above: (1) the handle. The
  record is its own DuckDB file, `protocol/requests.duckdb` in the data folder, opened by
  `ahto serve` only (as the task store and run table are); every other gateway keeps it in an
  in-memory DuckDB, so there is one code path. No service writes through that handle, so every
  keyed rpc takes the pending-then-settle half of the crash rule and none joins a transaction.
  The "one transaction" half is not built, and the table of which rpcs join it is empty by
  construction; it needs a service to share the handle, which is a later change per service.
  (2) The service's word after a restart is a hook, `Options.Outcome`; no service registers one
  yet, so today every stale row after the settle window is `operation_outcome_unknown`. (3) An
  answer too large to keep now leaves the key used (a repeat is `answer_expired`) where the
  in-memory map forgot it and let the call run again. (4) Not built here: the size report in
  `GetInfo` (needs a proto change; `Gateway.RecordStats` and the open-time row count are the
  data for it) and the wait-then-in-progress of A3 (a running call still answers `aborted`
  at once; chunk 3). Migration as written: a data folder with no record starts empty; the table
  is added to every store file because the stores share one migration set, and only the
  gateway's file uses it.
- 2026-12-11 (security read, hold): fixed in the chunk 2 PR. (1) A call that ended with an
  unknown outcome keeps its row and a repeat is `operation_outcome_unknown`; only the codes in
  "When a failed call frees its key" free it. (2) `trimRows` and `TrimDone` are gone: no row is
  evicted inside `key_ttl`; a full record refuses new keys with `ResourceExhausted` (see "The row
  cap"). (3) `key_ttl >= ttl` is checked at load. (4, 5) docs: the HMAC key shares the database
  file, a rotated token is a new scope, token-less callers share one scope. (6) concurrent
  same-key test; `function.Test` is excluded because its proto says `NO_SIDE_EFFECTS`
  (`proto/ahto/function/v1/service.proto:107`), `ReadOnly` reads that (`mcp.go:384`), and
  `keyed` requires `!ReadOnly` (`limit.go`), so `claim` never writes a row for it
  (`TestFunctionTestIsNeverKeyed`). Migration 00017 was run on a populated database in
  `TestMigration00017OnPopulatedDatabase` (`src/runs/migrate_test.go`): down to version 16, a
  run inserted, up to 17, the run intact and the two tables empty, down with a row, up again.
- 2026-12-11 (re-read of fix 2): a constant cap of 100,000 opened a lockout (see "The row cap").
  Now `max_keys` (default 1,000,000, about 340 MB measured), a per-caller share
  (`max_keys_per_caller`), an 80 percent warning and `RecordStats.NearFull`, lost rows pruned
  past `key_ttl`, a restart test for a lost row. Migration 00017 gained the `caller` column
  (it had not shipped).
- 2026-12-11 (third independent read, hold): fixed in the chunk 2 PR. (1) Double apply: `Reclaim`
  is conditional on another epoch and reports whether it won; the loser is `Aborted`; the same
  rule in the memory table (see "Reclaiming a stale row"). (2) A full record prunes at most
  once a minute. (3) The full message with `key_ttl` forever says the record never clears and
  names `max_keys`; a start-up warning; the loopback bucket is documented. (4) A settle error
  loses the row. (5) A call that never reached the backend frees its key. (6) A test that
  `key_ttl` below `ttl` is refused at load. (7) Known limits written down.
- 2026-12-11 (later): CI of the chunk 2 PR failed: `src/protocol` imported `src/adapters/duckdb`,
  which pulled DuckDB into the light build (`mise run build:light` guard, atlas/studies/0052).
  Fix: `src/protocol` has no DuckDB. `src/protocol/record` holds the `Table` interface (rows
  only; the rules stay in `src/protocol/records.go`) and `record.NewMemory`; the stored table is
  `src/protocol/record/duck`, opened by `ahto serve` and injected as `Options.Records`. Light,
  and any gateway given none, keeps the record in memory: a restart loses it. The tests run the
  same rules over both tables.
- 2026-12-11: security read, docs only. B1 binds the network into the operation: hash v2 and
  the person's signed bytes v2 carry the network id, v1 operations are never imported into
  another network, and the receipt refuses `wrong_network` right after the size caps and the
  shape. The order of receipt is now twelve listed steps (live admission of the origin node and
  of the sending peer, a live unrevoked credential of the person, the person's grant for this
  kind of change on this target, strict signatures). Strict verification is stated (S >= L,
  small-order keys, low-s for a passkey signature) with a test promised. The person signature
  carries an expiry, and the signer recomputes the operation id itself. Every added behaviour
  is proposed, not decided by the owner, and is in that table. Source: `op.hash` at
  `src/task/store.go:236`, read on main on 2026-12-11.
- 2026-12-11: step 6, Go built (branch feat/sdk-go-idempotency, a draft). One interceptor,
  `src/protocol/clientidem`, serves the CLI and the Go SDK; the new hand-written package
  `sdk/go/client` (Dial, NewCall, Replayed) wraps it. The keyed rule moved out of the gateway
  into the light package `src/protocol/keyrule` (headers, `ValidKey`, `ReadOnly`, `Secret`,
  `Rpc`, `Method`, the option readers); `protocol.KeyedMethod`, `ReadOnly` and `Secret` are
  one-line names for it, so there is one rule and `go list -deps sdk/go/client` links no
  gateway, DuckDB, Arrow, GraphQL, MQTT or MCP server (a deps test). Built as written: key on
  keyed methods only, the same key on every retry, a call-level own key checked before the call,
  `replayed` readable on the call and from headers. Decided while building: with the record on
  disk (chunk 2) the retry widened from "the gateway's own RetryInfo" to every `Unavailable`
  (a reset included), so a write whose answer was lost is retried and answered `replayed`; the
  CLI changed with it (it used to stop with "may or may not have been applied", now only after
  the three tries). Tests against a real in-process gateway (`src/protocol/gatewaytest`, shared
  with the CLI tests): a write twice applied once, a retry after a dropped connection applied
  once, a read sends no key, `-race`. Not built: the generated table for TypeScript, Python and
  Rust (their steps).
- 2026-12-11 (review of the step 6 draft, same branch): the widened retry needed the gateway
  to say it keeps the record. Found: retrying every `Unavailable` applied a write twice (up to
  three times) against a gateway from before the record, one that keeps it in memory, or one
  that ignores the key, when a reset came with a restart. Decided: `GetInfo.keeps_request_record`
  (proto field 24, next to `writes_need_token`; true when `Options.Records` is a `record.Stored`
  table, which `ahto serve`'s DuckDB table is) is asked once at the first keyed write of a
  connection and cached; without it only the `RetryInfo` refusal is retried and the call ends
  with the "may or may not have been applied" error, as before. A header on every keyed answer
  was not chosen: it cannot be read before the first try, which is the one that gets lost, and
  needs a second mechanism on every surface. Also: the pause has jitter (`retry.Policy.Jitter`),
  the exhausted error keeps code `Unavailable` with an `ErrorInfo` detail carrying the key and no
  CLI flag in its words (the CLI adds its hint), `TestDepsStayLight` fails instead of skipping,
  and the retention window (answer 24 h, key 7 days, both settable) sits beside the replay
  promise in docs and the SDK README. Folded: `validKey`, `ValidKey` and `keyed()` of
  `src/protocol` were one-line wrappers of `keyrule` and are gone (`keyrule.ValidKey`,
  `keyrule.Rpc`); `KeyedMethod` stays, named in this RFC and the SDK README.
- 2026-12-11: step 6, TypeScript built (branch feat/sdk-ts-idempotency, a draft). One hand-written
  file, `sdk/ts/client/index.ts`: `idempotent(transport)` wraps any Connect transport with the
  rules of the Go client (key per keyed write, same key on each retry, 3 tries with jitter, the
  `RetryInfo` refusal always retried, any other `Unavailable` only when
  `GetInfo.keeps_request_record` says the record is on disk, asked once per transport; otherwise
  `Unavailable` with "may or may not have been applied" and `outcomeKey`). The keyed rule is not
  kept twice: `mise run proto` now also writes `sdk/ts/client/keyed.gen.ts` (the keyed method paths
  and the header names) from `keyrule.Rpc` over the descriptors (`src/protocol/keyedtable.go`,
  checked by `TestKeyedTable`), and the file sits outside `sdk/ts/src`, which `buf generate`
  cleans. Tests (`mise run sdk:ts:test`, an in-memory gateway stub): every write keyed and a read
  not; a drop retried with the same key only when the gateway keeps its record; an old gateway
  (field absent, false or GetInfo unimplemented) not retried and reported as may or may not have
  been applied; the `RetryInfo` refusal honoured. Differences from Go, decided: the exhausted-retry
  error keeps code `Unavailable` but carries the key in the error metadata, not an `ErrorInfo`
  detail (the TS SDK has no `google.rpc` schemas). Found: `keyrule.Method` reads the Go registry, and in the gateway's test binary the
  methods of the agent, debug, decide, deps, p2p and settings packages were not in it, so a Go
  client that links only some generated packages may treat their writes as unkeyed (not yet
  checked in `sdk/go/client`; a follow-up); the TS table is built from the full descriptor set. Not built: Python and
  Rust (their steps), a TS test against the real gateway.
