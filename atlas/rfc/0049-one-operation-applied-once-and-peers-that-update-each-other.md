---
kind: rfc
number: 49
title: One operation applied once, and peers that update each other
status: proposed
date: 2026-12-11
public: false
summary: "Today a retried write can be applied twice: the idempotency store of RFC 0032 is in memory, no client sends a key, a replay spends a rate-limit token, and two gateways of one network cannot exchange tasks. This RFC adds two ids (a caller's request key, meaningful only inside that caller on one gateway, and an operation id, the hash of the operation's content signed by its origin gateway, the only id peers trust), a stored request record with a crash rule, a replayed marker and snake-case reasons on every surface, free replays, limits per person, keys and bounded retries in every client, and then signed operation sync between peers, tasks first. Merge rule: last change wins per field by hybrid clock then peer id; a stale overwrite is applied and warned about, never refused. Peers never write each other's DuckDB or Parquet files: lane 1 is signed operations, lane 2 (later) is immutable files named by SHA-256 under a signed manifest, accepted from publishers only. The work is four phases; phase 1 is six PR-sized chunks, the CLI chunk first. It folds seven dedup mechanisms, four retry helpers, three limiters and the ReadOnly/ChangesNothing pair. Decisions by the owner, 2026-12-11. Docs only; no code in this PR."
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
| Rate limits (RFC 0032) | built | Per client address and global. No limit per person or per peer. A replay still spends a token and is journaled again. | `src/protocol/limit.go:200` |
| Task op log (RFC 0020, ADR 0014) | built | `op_id` is the hash of the op's content, with an ed25519 signature and a hybrid clock; import skips known ops; `expected_version` is optional. Transport between peers is a TODO. | `src/task/store.go:236`, `:299` (TODO chunk 4), `src/task/export.go:36` |
| P2P layer | built, membership only | No lake data and no tasks move between peers. RFC 0008 names "lake over P2P" as chunk 5, not built. | `src/p2p/members.go:539`, `docs/p2p.md` |
| Signed crawl bundles (RFC 0044) | built | Objects by SHA-256, signed manifest, atomic swap. One way, through an object store, not between peers. | `src/bundle`, `src/lake/manifest.go` |
| Lake files | gap | Parquet files are immutable but named by sequence and run id, not by content. The share list is enforced only for agent dispatch. | `src/lake/manifest.go:62` |
| Dedup, retry and limit code | duplicated | See "Duplicates to fold". | |

## Reuse and new, per section

| Section | Reused | New |
|---|---|---|
| A1 Two ids | RFC 0020 `op_id` (hash of content, signed); RFC 0032 key format (1 to 255 printable ASCII, `limit.go:300`) | the rule that a request key is never an operation's identity (ADR 0074) |
| A2 The request record | RFC 0032 fingerprint, TTL and size cap; the DuckDB adapter and goose migrations | a stored table, the crash rule, the key-used fact, retention settings, the size report |
| A3 Answers | RFC 0032 answers (`Idempotency-Replayed`, 409, 400) | one marker and one set of snake-case reasons on REST, gRPC, JSON-RPC, GraphQL, MCP, WebSocket, MQTT and the CLI; wait-then-`operation_in_progress` |
| A4 Free replays | the limiter and the journal | skip the token and the journal line when the answer is a replay |
| A5 Limits per person | `limiter` (token bucket per key) | person and peer keys on the one limiter |
| A6 Clients | `src/retry`, `protocol.Dial`, the proto `idempotency_level` | one key per change, bounded safe retries, `--idempotency-key`, `replayed` in every SDK answer |
| B1 Operation sync | the task op log, Import/Export, the membership sync shape, `KindGrant` roles | a stream, the per-peer cursor, signature and membership checks, apply order, the TLA+ model |
| B2 Merge and warning | ADR 0014 last-writer-wins per field on (hlc, peer id) | a warning on overwrite, an activity line after a sync, one action to put a value back |
| B3 Lane 2, files | RFC 0044 objects by SHA-256 and signed manifest; atomic swap; RFC 0008 chunk 5 | peer transport for files, publishers only (ADR 0075); later, its own RFC |
| Retention | RFC 0032 `protocol.limits.idempotency` (`ttl`, `max_bytes`) | a second period (7 days) for the used fact, "forever" for each |

## Decisions

All taken by the owner on 2026-12-11. Numbers are the order of the decision list.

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
   `operation_id_reused`. Reasons in lower snake case. A replay spends no rate-limit token
   and is not journaled as a second change.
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
| `scope` | client address, person and key, as RFC 0032 scopes them today |
| `method`, `fingerprint` | the rpc and the hash of the request, as `limit.go` computes them |
| `state` | `pending`, `done` |
| `answer` | the first answer (bytes), until its retention ends |
| `operation_id` | the operation the request made, when it made one |
| `created`, `settled` | times, for retention and for the restart rule |

The key-used fact is the row without `answer`: scope, method and fingerprint stay for the
longer period, so a repeat after the answer is gone is still `operation_id_reused` if the
request differs, and is answered as "applied, the first answer is no longer kept" if it does
not (a reason of its own, `answer_expired`, never a second apply).

Crash rule, the one thing that must hold when the gateway dies at any point:

- **Service with its own store** (tasks, settings, identity): the record is written in the
  same transaction as the change. Either both exist after a restart or neither does. A retry
  then applies once or replays.
- **Service without a store the gateway can join** (a call that changes a forge, a file, a
  process): the record is written first as `pending`. The call runs. The record is settled to
  `done` with the answer. If the gateway dies in between, the record stays `pending` on
  restart. A `pending` record older than the restart is not replayed and not re-run
  silently: a retry with its key gets `operation_in_progress` for a short settle window, then
  the service's own natural identity (decision 4) decides whether the change happened; if the
  service cannot tell, the answer is `operation_outcome_unknown` with the reason and what to
  check. It never guesses and never applies a second time on its own.

Retention: two settings under `protocol.limits.idempotency` (RFC 0032): the existing `ttl`
(answers, default 24 h) and a new `key_ttl` (the fact, default 7 days); each accepts
`forever`. `max_bytes` keeps applying to answers, oldest first, even with `forever`; the fact
rows are small and are kept. The gateway reports the size of the record (rows, bytes of
answers, oldest age) in `GetInfo` and in the metrics it has, so "forever" can be watched.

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
| same key, same request, answer gone | refused, nothing applied again | `answer_expired` |
| same key, crashed mid-way, outcome unknown | refused, with what to check | `operation_outcome_unknown` |
| key not valid | refused before any work | `idempotency_key_invalid` |

The marker is one field: `Idempotency-Replayed: true` on REST and gRPC trailers today
(`limit.go:415`), and the same fact on JSON-RPC, GraphQL, MCP, WebSocket and MQTT frames and
in the CLI's `--json`. Today the three idempotency
refusals are plain statuses (`limit.go:404`, `:407`) with no reason; other refusals carry one
through `ReasonStatus` (`src/protocol/invoke.go:109`). The new reasons use that helper. One
table in `src/protocol` names them; docs and the CLI read it.

### A4. Replays are free

A replay spends no token from the request or call buckets and writes no second journal line
in `src/identity/journal.go`. The claim happens before the call bucket is charged; a replay
leaves the claim stage with the stored answer. A hostile repeat storm is still bounded by the
per-request bucket (a request is a request) and by the per-person limit (A5).

### A5. Limits per person and per peer

The limiter keeps its one shape (a token bucket per key). It gains two key kinds beside the
client address: the signed-in person, and, from phase 2, the peer. The sandbox host's second
limiter and the audit journal's fixed-window counter fold into it where they fit (see the
duplicates). Limits are settings under `protocol.limits`; defaults leave today's behaviour for
a gateway without sign-in.

### A6. Clients

One design, written once here, then one PR per client:

1. Every call whose rpc is not `idempotency_level = NO_SIDE_EFFECTS` gets an
   `Idempotency-Key` (a UUIDv7 or 128 random bits; never derived from content). The proto's
   own mark is the only list; no second list in any client.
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

`ReadOnly` is wider than the proto mark (a GET binding or a tool hint also make an rpc
read-only, `src/protocol/mcp.go:384`). The rule for clients is the proto mark; the gateway
ignores a key on a read, so the difference costs nothing. A test lists every rpc that
`ReadOnly` accepts and the proto does not mark, and fails when one is a write.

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
  kind, body), as `op.hash` does (`src/task/store.go:236`), and it is signed by the origin
  gateway's key. Phase 2 does not change that hash; it adds the transport and the checks.
- Sync is symmetric: each side says "from peer X I have up to sequence N" and sends what the
  other lacks. This is the shape of the membership log sync (`src/p2p`).
- Accepted only from a member, signature checked; when the change came from a signed-in
  person, the person's passkey signature is carried and checked as well.
- Receiving is idempotent by construction: the id is the primary key; a known id is skipped.
  A sync that stops half-way and starts again repeats nothing.
- Order does not depend on arrival. Operations apply in hybrid clock order, then peer id. A
  peer whose clock is far ahead is refused; the clock never goes backward (ADR 0014).
- Limits per peer and a size cap per operation (A5).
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

- Our clients send the version of the task they were showing. This is the optional
  `expected_version` that exists; the gateway never makes it mandatory and never refuses.
- If the field changed since that version, the gateway applies the change and the answer
  says so: who changed it, when, the value that was replaced, and one action that puts it
  back (a single call that writes the old value as a new operation).
- After a sync between gateways that were apart, if two operations changed the same field,
  both people get an activity line. Different fields never warn.

### B3. Lane 2: lake files (phase 3, its own RFC)

Recorded here only so the boundaries are clear; nothing in it is built in phases 1 or 2.
Files are named by SHA-256 (RFC 0044's object layout), a manifest is signed by the node that
produced it and lists repository, commits, schema and parser version and files. A peer
announces what it has and fetches what it lacks, checks each hash, and adopts the manifest
with the lake's atomic swap. Fetching is an optimisation: with no peer, or a failed check,
the gateway crawls from git as today. A manifest is accepted only from a publisher (ADR 0075).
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
| 1 | request key store (in memory) | `src/protocol/limit.go:337` | the stored record (chunk 2) |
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
call `ChangesNothing`, so a key on a built-in function read is ignored like any read, and the
test of A6 compares both against the proto mark. RFC 0047's option, when built, replaces both
guesses.

## Phases and chunks

```mermaid
flowchart LR
  P1[Phase 1<br/>stored record, clients,<br/>same answers, free replays,<br/>limits per person] --> P2[Phase 2<br/>operation sync between peers,<br/>tasks first]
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
   section to RFC 0032.
2. **The stored record with its crash rule.** `request_records` table and migration, the
   claim, settle and restart rule of A2, retention settings (`ttl`, `key_ttl`, `forever`),
   the size report. Folds mechanism 1 of the dedup list. Tests: kill the gateway between
   applied and recorded; one key twice applied once.
3. **The replay marker and reasons on every surface.** One table of reasons, the marker on
   JSON-RPC, GraphQL, MCP, WebSocket, MQTT and the CLI JSON, wait-then-`operation_in_progress`,
   `operation_id_reused`, `answer_expired`, `operation_outcome_unknown`. `keyed` calls
   `ChangesNothing`. Tests: the same case table on every surface.
4. **Replays free of rate limit and journal.** The claim before the call bucket; no token and
   no second journal line on a replay. Tests: a replay does not move either counter.
5. **Limits per person.** Person key on the one limiter; fold the journal counter (and the
   sandbox host's limiter where it fits). Tests: two people behind one address.
6. **SDKs, one language each.** Go first, sharing the CLI's interceptor; then TypeScript,
   Python, Rust. Each: one hand-written interceptor or middleware file outside the generated
   paths (`sdk/go`, `sdk/ts`, `sdk/python`, `sdk/rust` are generated from the protos), keyed
   on the proto's `idempotency_level = NO_SIDE_EFFECTS`, a test against a real gateway: a
   write twice applied once, a retry after a dropped connection applied once, a read sends
   no key. One PR per language, in that order. The web app is the UI's own work.

### Phase 2 (reviewed before code)

Operation sync between peers, tasks first: stream and cursor, member and signature checks,
the apply order, per-peer limits, the warning of B2, the TLA+ model, the two-gateway tests.
Finishes the open part of RFC 0020 (chunk 4). Cut into chunks in its own review.

### Phases 3 and 4 (later)

Phase 3 (lake files by hash between peers, signed manifests, the open part of RFC 0008) and
phase 4 (more state on lane 1: decisions, function catalogue, run summaries) each get their
own RFC and PRs.

## Tests promised

Kill the gateway between applied and recorded. Deliver every operation twice and out of
order. Forged ids. One key twice applied once. A retry after a dropped connection applied
once. Chunks 2, 3 and 6 carry the first, fourth and fifth; phase 2 carries the second and
third, in the TLA+ model and in a two-gateway test.

## Risks

| Risk | Answer |
|---|---|
| A stored record grows without end | answers capped by `max_bytes`, oldest first, even with forever; the fact is a small row; the size is reported |
| A crash between the change and the record | the crash rule (A2): same transaction, or pending then settle; never a silent second apply |
| A hostile caller reuses another's key | the scope has client and person; a different request under a key is refused |
| A peer floods operations | membership, signature, per-peer limit, size cap per operation |
| A peer sends wrong derived data | publishers only (ADR 0075); a hash proves the file is the one the manifest names, not that the manifest is true |
| Clocks disagree | the hybrid clock never goes backward; a peer far in the future is refused |
| New attack surface on the peer layer | each stream protocol gets its own security review and its model before code |

## Not in scope

Lake files between peers and more state on lane 1 (phases 3 and 4). Browser peers. A public
network. Sampling or re-deriving derived data. A mandatory version check. The web app's own
client work.

## Status log

- 2026-12-11: proposed. Decisions of the owner recorded. Docs only.
