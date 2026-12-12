---
kind: rfc
number: 53
title: An Inspector history kept locally, private to its owner, off by default, in one store
status: proposed
date: 2026-12-12
public: false
summary: "A local ahto can keep the session history of a desktop agent Inspector, private to the member who wrote it: rows (kind, source, times, sizes, tokens, ids, links, a short masked line) and masked body parts, each part stored once per owner by sha256 and compressed with zstd. Off by default; loopback only; 30 days or 2 GB per owner, the oldest conversation dropped first; forget one and forget all (the owner's); never in ahto's own logs, backups, bundles or peer sync. Every session has an owner taken from the sign-in and a visibility (private by default); only the owner reads a private session, on every path, admins and MCP tools included; sharing is the owner's explicit per-session call and can be undone; no admin override in v1. One new service (InspectService, package ahto.inspect.v1), one new DuckDB file (inspect.duckdb) that reuses the store opener, the migration set, tick.Every, the loopback check, redact and zstd, with no second request record and no parallel run table. Ingest is zero-copy up to the one hash and the one compress. Numbers are targets with named benches; none was run. Docs only; no code in this PR."
---

# An Inspector history kept locally, private to its owner, off by default, in one store

PRD 0014. ADR 0078 (no request record) and ADR 0079 (private to the owner, no admin override)
come with it. Extends RFC 0045 (the agent tap, whose persistence chunk was planned and never
built), RFC 0049 and ADR 0074 (the request record: not copied), RFC 0035 (the write token) and
RFC 0047 (grants). Status: proposed. Nothing is built.

Input read: the client's RFC 0007 (what it writes and reads, ids and idempotency, parts once by
hash, the size estimate, and its last section with the owner's privacy decision), read-only,
2026-12-12. Its estimates are reused where marked; this RFC does not repeat its reasoning for
why the store is ahto's.

## Questions for the owner (answer first; each has a one-line recommendation)

1. **Identity off (the single-user default): is it private?** With sign-in off nobody is a
   person, so there is no owner to read as. Recommend: the owner is the fixed name `local`;
   reads and writes both need the gateway's write token (RFC 0035), and the capability answer
   says `private_visibility: true` only then. With identity on the owner is the signed-in
   person and no token is needed.
2. **A grant for one's own history?** Recommend none: any signed-in person writes, reads,
   shares and forgets their own history (the existing `session` need, RFC 0047), because the
   store only serves them their own rows. The first draft said admin; that is withdrawn.
3. **Cap per owner or for the store?** Recommend 2 GB per owner (as asked) plus a store
   ceiling `inspect.max_total_bytes` (default 8 GB); at the ceiling the oldest conversation of
   the largest owner goes first.
4. **Dedupe across members?** Recommend no: a part is stored once per owner. A shared pool
   would tell one member that another holds the same text.
5. **Encryption at rest.** The API keeps members apart; whoever runs the machine, or root, can
   still read the file. Recommend: say so in the capability text now; per-owner encryption (a
   key from the member's own key) is a later RFC, not v1.
6. **Parts inside the one DuckDB file or as files beside it?** Recommend inside: one
   transaction, no orphan files.
7. **Refuse a part the secret scanner flags, or store it?** Recommend refuse (a part is never
   rewritten, its hash must stay exact) and report which row lost it.
8. **May zero-copy ingest alias the request buffer?** Recommend yes: the protobuf alias-buffer
   unmarshal for this one rpc, with a test that no slice outlives the call.
9. **Keyframe every 64th request** for the part-list delta. Recommend 64 until the read bench
   says otherwise.
10. **Does forget promise secure erase?** Recommend no: remove, compact, and say that SSD,
    APFS snapshots and Time Machine are out of reach.
11. **Name.** "history" is already git history in ahto (`ListHistory`, `src/bench/history`).
    Recommend `inspect` in every name.

Decided by the owner, not asked again: private by default, per-session sharing, no admin
override in v1 (a break-glass path with notice to the person and an audit record is designed
only after a legal review).

## Asked (owner order, 2026-12-12)

The Inspector's history kept in ahto: off by default; rows and masked bodies; 30 days or 2 GB,
whichever first, the oldest conversation dropped first; local only (loopback); an ingest API
for sessions, events and parts (idempotent by id, each part stored once by content hash,
compressed); a read API (list, page, fetch a part); forget one and forget all; never written to
ahto's own logs.

Added the same day (relayed from the client's session): the history is private to the member
who wrote it. Every session carries a visibility (private by default) and an owner taken from
the sign-in; the read API serves a private session only to its owner (not other members, not
admins by default, not MCP tools, not ahto's own handoff, Improver, evals or search); sharing is
per session by the owner's explicit call (everyone on this ahto, or a member list) and can be
undone; forget one and forget all are the owner's; the capability answer states
`private_visibility: true` (the client keeps history off for a store that cannot promise it).
Decision: no admin override in v1; an admin may see that history is on, storage use, retention
and which sessions members shared, never the content of a private session.

## What exists (read on origin/main, 2026-12-12) and what is reused

| Need | Existing piece | Decision |
|---|---|---|
| A private DuckDB file | `duckdb.OpenStore(StoreFile{Private: true, Limits})` (`src/adapters/duckdb/store.go`): folder 0700, file and WAL 0600, thread and memory limits | Reuse. One new file `inspect/inspect.duckdb` beside the lake. |
| Migrations | one set, `migrations/duckdb/` (last is 00019); every store file carries every table | Reuse: one new migration, next free number at build time (00020 today; recheck against open PRs). The tables stay empty in every file but the inspect one; nothing writes them elsewhere (a test). |
| A retry-safe write | RFC 0049's `request_records` (migration 00017, `src/protocol/record/duck`): a stored answer per `Idempotency-Key` | NOT used. See "Why no request record" below and ADR 0078. |
| Who is calling | `identity.Service.Authorize` returns the person (`g.Person`) the call ran as, "" with identity off; the `session` need passes any signed-in person (`authorize.go`); `Caller.WriteToken` for identity off | Reuse. The person is passed to the handler as the owner (one context value set where `Invoke` already holds it, `src/protocol/invoke.go`). |
| Run rows | `runs`, `run_events` (RFC 0024, 0033) | Not reused: a run is ahto's own, with a lifecycle and `runs.keep`; a session has none of it, has an owner, and is forgotten by hand. Nearest duplicate, reported; the shared parts are the opener, the prune ticker and `redact`. |
| Agent packets | `src/agenttap` ring (4,096 in memory); `agent_packets` table planned in RFC 0045 ("migration 00014") and never built (00014 is `task_issue`) | Not extended: the tap is ahto's own traffic view with no owner. Step 1 adds a note to RFC 0045 so no one builds both. |
| Content-addressed blobs | `src/cas` (sha256 names, LRU eviction, 20 GiB cap, re-hash on read) | Not used for bytes (a cache may drop any blob; one file per part wastes a 4 KiB block; a global namespace breaks per-owner privacy). Its `digest` helper is reused. |
| Compression | `github.com/klauspost/compress/zstd`, direct (`src/protocol/encode.go`) | Reuse. No new module. |
| Retention loop | `runs.Store.PruneEvery` over `tick.Every`; `debug.Store.PruneEvery` | Reuse `tick.Every`. Step 4 folds the "prune now, then every interval, report only when it did something" wrapper into `src/internal/tick` for runs and inspect (debug differs; reported). |
| Loopback | `src/internal/loopback`; `Caller.Loopback` | Reuse. |
| Masking | `src/internal/redact` (`Text`, `TextCut`, `Values`) | Reuse for the line. |
| Paging | ADR 0004, `src/internal/paging` | Reuse. |
| Not-offered-to-MCP list, `GetInfo.denied_rpcs` | the tap (RFC 0045) | Reuse the same mechanism. |

Duplicates found (reported, not folded here): two prune wrappers (runs, debug); `agent_packets`
in RFC 0045 and this store would overlap if both were built; the name "history" for git history.

### Why no request record

Checked in `src/protocol/record/duck/duck.go` and ADR 0074: the record keeps one answer per
`Idempotency-Key`, fingerprinting the rpc and the request. For an ingest batch (up to 8 MiB of
masked prompts) that is a second hash and a second stored copy of private text, in a table that
is in the lake and in backups, for a result that ids already give. Every object has a client id
(session id, event id and position, part sha256), so primary keys make a replay a no-op. The
gateway fingerprints only when a key is present; the ingest rpcs are sent without one and a key
sent anyway is ignored (step 1 test). This also keeps private bodies out of a table that the
privacy rules would otherwise have to cover.

## Design

### One store, one file, owner on every row

`inspect.duckdb`, opened with `OpenStore(Private: true)`, `threads 1`, `memory_limit 256MiB`
(config `inspect.memory`, 64 MiB to 1 GiB). Only `ahto serve` opens it; the light build links no
DuckDB and answers `FAILED_PRECONDITION`. Owners and sessions get small integers so no row
repeats a string id:

```
inspect_owners(owner_no UINTEGER PK, person VARCHAR UNIQUE)            -- person from the sign-in, or 'local'
inspect_sessions(session_no UBIGINT PK, owner_no, id VARCHAR, client, title, started,
                 last_event, events, visibility UTINYINT,              -- 0 private, 1 members, 2 listed
                 shared_at TIMESTAMPTZ, UNIQUE (owner_no, id))         -- ~150 B
inspect_shares(session_no, person VARCHAR, PRIMARY KEY (session_no, person))   -- visibility 2 only
inspect_events(session_no, position BIGINT, id VARCHAR, at TIMESTAMPTZ, kind UTINYINT,
               source UTINYINT, dur_ms UINTEGER, in_tokens UINTEGER, out_tokens UINTEGER,
               bytes UINTEGER, link_position BIGINT, line VARCHAR,      -- masked, at most 256 B
               base_position BIGINT, base_count UINTEGER,
               PRIMARY KEY (session_no, position), UNIQUE (session_no, id))
inspect_event_parts(session_no, position, ordinal USMALLINT, slot UTINYINT, digest BLOB)
inspect_parts(owner_no, digest BLOB, raw_size UINTEGER, stored_size UINTEGER, body BLOB,
              first_seen TIMESTAMPTZ, PRIMARY KEY (owner_no, digest))
```

A client session id is only unique inside its owner: `(owner_no, id)` is the key, so two members
using the same id never collide and one cannot learn that another uses an id. A part is keyed by
`(owner_no, digest)`: dedupe stays inside one person. `digest` is the 32 raw bytes of the
sha256 of the already-masked part, the key the client sends; hex is only on the wire.
`body` is a zstd frame with its content checksum on.

Row reference delta. A request lists hundreds of parts (the client measured 540 messages and
about 17 KB of references per request, 3 new per turn). `inspect_events` stores only the new
ones in `inspect_event_parts` plus `base_position` and `base_count`: "the first `base_count`
parts of the event at `base_position`, then these". Every 64th request of a session is a
keyframe (`base_count = 0`, full list). Stored per request: about 3 x 37 B plus the row, not
17 KB; a read walks at most 64 rows.

Orphans. A part is live when an `inspect_event_parts` row of one of the owner's sessions has its
digest. No refcount on the write path; the sweeper finds orphans with one anti-join per owner
after it drops or forgets a session.

### Service, methods, messages, fields (ADR 0004 conventions)

New `proto/ahto/inspect/v1/inspect.proto`, `package ahto.inspect.v1`, `service InspectService`.
Like the tap it refuses on a non-loopback gateway, is not offered to MCP, and is listed in
`GetInfo.denied_rpcs` there. "Need" is the existing need of RFC 0047: `session` (any signed-in
person; with identity off the write token, question 1) or `admin`. Every rpc below except the
admin ones runs as the owner and sees only the owner's sessions plus sessions shared with them.

| Rpc | HTTP | Need | Request fields | Response fields |
|---|---|---|---|---|
| `GetInspectCapabilities` | `GET /v1/inspect/capabilities` | session | | `enabled`, `private_visibility`, `identity_on`, `sharing`, `bodies`, `keep_days`, `max_bytes`, `max_batch_bytes`, `max_batch_events`, `max_batch_parts`, `max_part_bytes`, `contract` (integer, bumped on a breaking change) |
| `HasInspectParts` | `POST /v1/inspect/parts:has` | session | `repeated bytes digests` (max 1,024) | `repeated bytes missing` (the caller's own parts only) |
| `PutInspectBatch` | `POST /v1/inspect/batch` | session | `repeated InspectSession sessions`, `repeated InspectEvent events`, `repeated InspectPart parts` | `accepted_events`, `duplicate_events`, `stored_parts`, `duplicate_parts`, `repeated InspectRejection rejected` |
| `ListInspectSessions` | `GET /v1/inspect/sessions` | session | `page_size`, `page_token`, `client`, `since`, `scope` (`mine` default, `shared_with_me`) | `sessions` (with `owner`, `visibility`, `mine`), `next_page_token`, `total_size` |
| `ListInspectEvents` | `GET /v1/inspect/sessions/{session_id}/events` | session | `session_id`, `owner` (empty = mine), `after_position`, `page_size`, `page_token`, `kinds` | `events` (parts as delta), `next_page_token` |
| `GetInspectEvent` | `GET /v1/inspect/sessions/{session_id}/events/{position}` | session | `session_id`, `owner`, `position` | `event` with the resolved full `digests` |
| `GetInspectPart` | `GET /v1/inspect/sessions/{session_id}/parts/{digest_hex}` | session | `session_id`, `owner`, `digest_hex`, `encoding` (`identity`, `zstd`) | `bytes data`, `raw_size` |
| `ShareInspectSession` | `POST /v1/inspect/sessions/{session_id}:share` | session, owner only | `session_id`, `audience` (`MEMBERS` = everyone on this ahto, or `LISTED`), `repeated string members` | `visibility`, `shared_at` |
| `UnshareInspectSession` | `POST /v1/inspect/sessions/{session_id}:unshare` | session, owner only | `session_id`, `repeated string members` (empty = all) | `visibility` |
| `ForgetInspectSession` | `DELETE /v1/inspect/sessions/{session_id}` | session, owner only | `session_id`, `purge` | `events_removed`, `parts_removed`, `bytes_freed` |
| `ForgetInspectAll` | `POST /v1/inspect:forgetAll` | session, owner's own history only | `confirm` (the literal `forget-all`), `purge` | `sessions_removed`, `bytes_freed` |
| `GetInspectStatus` | `GET /v1/inspect/status` | admin | | `enabled`, `owners`, `sessions`, `events`, `parts`, `bytes_live`, `bytes_file`, `keep_days`, `max_bytes`, `max_total_bytes`, `last_sweep`, `last_compact`, `repeated InspectSharedSession shared` |

Messages. `InspectSession`: `id` (client id, max 64 B), `client`, `title`, `started`; the owner
and the visibility are never fields the client sets: the owner is the signed-in person and a new
session is private. `InspectEvent`: `id`, `position`, `session_id`, `at`, `kind` (the client's
ten kinds), `source`, `duration_ms`, `input_tokens`, `output_tokens`, `bytes`, `link_position`,
`line`, `base_position`, `base_count`, `repeated bytes new_digests`, `repeated uint32
new_slots`. `InspectPart`: `digest` (32 B, the client's claim), `bytes data`. `InspectRejection`:
`event_id` or `digest`, `reason` (`secret_found`, `digest_mismatch`, `part_too_large`,
`batch_full`, `unknown_session`, `bad_reference`). `InspectSharedSession` (admin view, metadata
only): `owner`, `session_id`, `visibility`, `shared_at`, `events`, `bytes`; no title, no line.

Server-set, client-read fields on every session: `owner`, `visibility`, `shared_at`.
Not-found and not-allowed answer the same `NOT_FOUND` with the same text, so no one learns
whether another person's session exists. A sharee reads rows and parts (read-only), cannot
reshare, share, forget or write to it.

Idempotency. A session is upserted by `(owner, id)`; an event is inserted `ON CONFLICT DO
NOTHING` on `(session_no, position)` and `(session_no, id)`; a part on `(owner_no, digest)`. A
batch sent twice, in any split, leaves the same store (ADR 0078). Sharing and unsharing are
idempotent by value.

Limits (memory stays flat): a batch is at most 8 MiB on the wire, 512 events, 256 parts; a part
at most 16 MiB raw; `line` at most 256 B (cut after masking); one writer goroutine with a queue
of 4 batches. A full queue answers `RESOURCE_EXHAUSTED` with `retry_after_ms`; ahto buffers
nothing beyond it, and the client writes its own gap row (RFC 0007).

### Ingest path (zero copy, hash once, compress once)

1. The rpc decodes with the protobuf alias-buffer option, so `InspectPart.data` is a slice of the
   request body already read; nothing is copied to a string or re-encoded.
2. `HasInspectParts` first, so a known part is never sent. On `PutInspectBatch` a digest already
   in the owner's `inspect_parts` is skipped without reading `data`: a duplicate costs one probe.
3. A new part is hashed once (sha256 over the slice) and compared with `digest`; mismatch is
   rejected. Then once through the secret scanner (read-only, same slice, no allocation), then
   compressed once into a pooled buffer (zstd level 3, `EncodeAll`, checksum on). No
   decode-then-encode.
4. The writer appends rows and parts in one transaction through the DuckDB appender; a batch is
   one transaction, so a crash leaves a whole batch or none.

Copies left, with reasons: the compress output (a transform); the appender's copy into DuckDB's
vector (the engine owns the bytes); the request body read once by the gateway (bounded 8 MiB).
Reads: `GetInspectPart` with `encoding: zstd` hands the stored frame back untouched; `identity`
decompresses once into a pooled buffer. Reads do not re-hash: the frame checksum is the
integrity check (unlike `cas`; the sha256 was proven at write).

The privacy check costs one indexed probe per rpc (session by `(owner_no, id)` and, for a
sharee, one `inspect_shares` probe), no allocation on a pass, and no lock beyond the reader's.

### Bytes per row, throughput, memory (estimates and targets; nothing was run)

- Event row: about 90 B of fixed columns (the integer `session_no` replaces a repeated string),
  about 80 B average `line`, about 110 B of new references, keyframe share about 270 B.
  Estimate 400 to 550 B per row before DuckDB's column compression. Measured by the bench below.
- Parts dominate. Client figures (its RFC 0007, estimates there): a long session 10 to 15 MB, a
  working day 50 to 75 MB, thirty days 1.5 to 2.3 GB, so 2 GB binds on heavy use.
- Write targets (pass or fail in the bench): at least 50,000 event rows/s on one core at batch
  512; at least 150 MB/s of new part bytes compressed on one core; a duplicate part at least 1
  million probes/s. Steady load is tens of rows per second; the targets protect the gateway
  from a burst.
- Memory: DuckDB `memory_limit` 256 MiB, queue 4 x 8 MiB = 32 MiB, pooled encoder buffers 2 x 16
  MiB, a part index of 400,000 parts about 40 MB. About 350 MiB, set by config, not by the number
  of sessions or owners.
- Retention sweeper. Every 10 minutes (`tick.Every`) and after an ingest that moved an owner's
  live bytes past 95% of the cap: one `DELETE` of sessions whose `last_event` is older than 30
  days, then, while an owner's `bytes_live` exceeds the cap, that owner's oldest session, then one
  orphan anti-join per owner touched. `bytes_live` per owner is an in-memory counter (one
  `SUM(stored_size) GROUP BY owner_no` at open), so the common sweep is two indexed range probes.
  Worst case (10 sessions, 400,000 parts): tens of milliseconds, in one transaction on the writer
  goroutine, so ingest waits and never fails. Target: a sweep under 200 ms at 2 GB.

### Compaction and forget

- `ForgetInspectSession`: delete the session's events, event-part rows, shares and session in one
  transaction, then the owner's orphan anti-join, then `CHECKPOINT`. DuckDB reuses freed blocks
  but does not shrink the file, so the bytes stay on disk until overwritten. Hence a compaction
  runs when free space passes 25% of the file or `purge` is true: `ATTACH` a new 0600 file, `COPY
  FROM DATABASE`, fsync, rename over the old, delete the old file and WAL. O(live bytes) I/O
  (about 10 to 20 s at 2 GB on an SSD); writes get `UNAVAILABLE` with `retry_after_ms`, reads are
  served from the old file until the rename.
- `ForgetInspectAll`: removes every row of the caller's owner (sessions, shares, events,
  event-parts, parts), then compacts as above (`purge` implied). When the caller is the only
  owner in the file (the identity-off case, or a one-person ahto) it closes the handle, deletes
  `inspect.duckdb`, its WAL and compaction leftovers, fsyncs the folder and reopens empty: one
  file removal. Another owner's rows are never touched by it.
- Indexes and caches: the ART indexes and the digest index live in that file or in memory and
  go with the rows; no other index of bodies exists (below).
- Not reachable, and the text says so: copies the person made (a backup program, Time Machine,
  volume snapshots), a container's disk image, freed SSD cells, what a sharee already read or
  copied before the unshare, and what the client kept.

### Privacy and security

- Off by default: `inspect.enabled: false`. Off means the file is never opened or created and the
  rpcs answer `FAILED_PRECONDITION: inspect history is off`.
- Masked by whom. First by the client, before it hashes: the hash is of the masked text. Then by
  ahto: the `line` goes through `redact` and is cut at 256 B (it may change the line, never the id
  or position); a part is scanned read-only and refused if the scanner finds a secret shape,
  never rewritten (its hash stays the client's). Both are best effort: a password in prose or a
  name is not found, and a detector added later does not clean what is stored; forget does.
- Owner and visibility. The owner is the person `Authorize` returned, never a field the client
  sends; with identity off it is `local`. A session is created private. Visibility changes only
  through `ShareInspectSession` and `UnshareInspectSession`, by the owner. No rpc, flag, config
  or role lets a non-owner read a private session in v1 (ADR 0079).
- Read paths and how each is closed (every one goes through `src/inspect`, whose exported methods
  all take the acting person as a required first argument; a test walks the package's exported
  methods by reflection and fails on one without it):

  | Path | Closed by |
  |---|---|
  | RPC and REST (`InspectService`) | owner check in the store on every method; `NOT_FOUND` for others; admin passes the gateway's check but not the store's |
  | MCP tools | the service is not offered to MCP and is in `denied_rpcs`; a catalog test fails if any `inspect` rpc has an MCP tool |
  | ahto's own handoff, Improver, evals, search | they have no access: the store's API has no call without a person, and no internal consumer is written in v1 (their later use is by the owner's own session only, a separate RFC) |
  | Search and indexes (`src/query`, parsers, source search) | the file is never attached to the lake or the query service; a test lists the attached databases; the source indexes read git, never this folder |
  | Call log, tap, OTLP, debug store, `GetNodeStats` | no ids, lines, titles, digests or bytes; counts only; the REST path (which holds a session id) is logged as the rpc name, a test plants a canary in the id |
  | Exports and `ahto` CLI | `ahto inspect` is a client of the rpcs as the caller; nothing exports the file |
  | Backups, bundles (`src/bundle`), peer sync (`src/p2p`) | the `inspect/` folder is excluded and a test proves it, as ADR 0074 does for the record |
  | Lake tables | the `inspect_` tables exist in every store file by the shared migration, and stay empty there (a test that nothing writes them) |
  | Admin | sees `GetInspectStatus`: counts, bytes, retention and `shared` metadata; no title, line or body; no session content unless shared with them |

- Loopback only, three layers: (1) `ahto serve` refuses to open the store when the listen address
  is not loopback (`loopback.Addr`) or `protocol.allow_remote` is on, and the service is denied
  as the tap is; (2) every call checks the socket peer is loopback with `Host` and `Origin`
  passing the gateway's check and no forwarding header (`Caller.Loopback`); (3) a container sees
  the host's bridge address as peer, so inside one the store is allowed only when the published
  port is bound to the host's loopback and `inspect.container_peer` names the bridge subnet;
  otherwise it refuses. This container rule is unproven (step 2).
- Capability honesty. `private_visibility` is true only when the owner check is live: identity on
  with a person on the call, or identity off and the write token required for reads. Otherwise
  false, so the client keeps history off.
- Never in ahto's logs. The service logs, at debug, only the rpc name, status, counts and
  durations. Decode errors map to fixed text. OTLP spans carry no request attributes for these
  rpcs. A panic is recovered with the value only. A test greps the full log of a run for a
  canary planted in a line, a title, a session id and a part (step 1).
- File permissions: folder 0700, file and WAL 0600 through `OpenStore(Private: true)`; the
  compaction file is 0600 before any byte is written. Not encrypted (question 5).
- What local access gets. The same OS user or root: the whole file, every owner, readable (bodies
  are masked but compressed, not encrypted). Another OS user: nothing. Another program of the
  same user through the gateway: with identity on it needs a member's session; with it off it
  needs the write token for reads and writes alike. A web page: nothing (Host and Origin). A
  remote caller: nothing, the service is not served. A thief of the disk: everything unless the
  disk is encrypted; the text says to use full-disk encryption. So "private" means private from
  other members through ahto, not from the person who runs the machine.

## Measurement (reuse first; the benches to add)

| What | Existing | Add |
|---|---|---|
| zstd and hash cost per part | `src/cas` `BenchmarkPut`, `BenchmarkPutDup`, `BenchmarkGet` | a compress-and-hash sub-bench in the same file, same helpers |
| ns, B and allocs per batch | `src/agenttap` `BenchmarkDecoder` style (`b.ReportAllocs`) | `BenchmarkIngestBatch` in `src/inspect` (512 rows, 64 parts of 4 KB, 5 duplicates): ns/op, B/op, allocs/op, rows/s, MB/s |
| Owner check cost | | `BenchmarkListEvents` with and without the check, same file |
| Row bytes | | a test that ingests a synthetic 600-request session (3 new parts per request, 540-part lists) and reports `bytes_file / events` and `bytes_live` |
| Sweeper | `runs` prune test shape | `BenchmarkSweep` at 2 GB of synthetic live bytes, and a soak under `-race` (goroutines back to baseline, flat heap after GC) |
| Heap and CPU | | `pprof` heap (`inuse_space`, `alloc_space`) and CPU of the ingest bench, top entries in each PR's Proof |

Each code PR carries the numbers against main with the existing benches, the profiles, goroutine
count and RSS, and the soak.

## Steps (one PR each, tests and a security read, off by default)

1. Proto, migration, store (`src/inspect`): tables with owner, `PutInspectBatch` core (single
   writer, queue, delta refs, hash-once and zstd), `inspect.enabled: false`, the owner-first
   method rule and its reflection test. Tests: idempotent replay in any split, crash mid-batch,
   canary in logs, no fingerprint without a key, two owners with equal ids never collide.
2. Service and gateway: the rpcs, the person passed as owner, `NOT_FOUND` for others, loopback
   layers, denied on remote and on MCP, the capability answer, docker-peer proof. Security read.
   Generated SDKs through `mise run proto:sdk`.
3. Reads: list, page, get event (resolve the delta), get part (`zstd` passthrough), with the
   cross-owner matrix test (every read rpc as owner, other member, admin, sharee, anonymous).
4. Retention: sweeper, per-owner caps and the store ceiling, shared prune wrapper in
   `src/internal/tick`, `GetInspectStatus`.
5. Share and unshare: visibility, `inspect_shares`, the admin `shared` list, tests that unshare
   closes the next read.
6. Forget one, forget all, compaction, bundle exclusion test, the file removal proof, the
   other-owner-untouched test.
7. Docs (`docs/inspect.md`, `docs/configuration.md`), the `ahto inspect` CLI (`status`, `forget`),
   the client contract fixture.

## Not proven

No bench or soak was run; every number is an estimate or a target. Unproven: the container peer
rule; the alias-buffer behaviour through the REST route; DuckDB's `COPY FROM DATABASE` time at 2
GB; the real compression ratio on real bodies; that `Invoke` can hand the person to the handler
with no extra allocation; that the REST call log never records the path. A migration number
below 00020 may be taken by an open PR; rechecked at step 1.
