---
kind: rfc
number: 53
title: An Inspector history kept locally, private to its owner, off by default, in one store
status: proposed
date: 2026-12-12
public: false
summary: "Amended 2026-12-23 (last section): the whole history, sealed to Parquet by day and searchable, also by the owner's own agents through one read-only tool; design only. A local ahto can keep the session history of a desktop agent Inspector, private to the member who wrote it: rows (kind, source, times, sizes, tokens, ids, links, a short masked line) and masked body parts, each part stored once per owner by sha256 and compressed with zstd. Off by default; loopback only; 30 days or 2 GB per owner, the oldest conversation dropped first; forget one and forget all (the owner's); never in ahto's own logs, backups, bundles or peer sync. Every session has an owner taken from the sign-in and a visibility (private by default); only the owner reads a private session, on every path, admins and MCP tools included; sharing is the owner's explicit per-session call and can be undone; no admin override in v1. One new service (InspectService, package ahto.inspect.v1), one new DuckDB file (inspect.duckdb) that reuses the store opener, the migration set, tick.Every, the loopback check, redact and zstd, with no second request record and no parallel run table. Ingest is zero-copy up to the one hash and the one compress. Numbers are targets with named benches; none was run. Docs only; no code in this PR."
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
   person, so there is no owner to read as. Recommend: the owner is a reserved
   owner of kind `local` (not the string "local", which a member could be named); every call,
   reads included, needs the gateway's write token, checked by this service itself. Today the
   gateway asks for the token only on writes and only with `protocol.allow_remote` set
   (`WritesNeedToken`, `src/protocol/invoke.go`), so the existing rule is not enough (finding
   S1). With no token set ahto makes one when history is first turned on and keeps it in a 0600
   file in the 0700 `inspect/` folder; the capability answer says `private_visibility: true`
   only with a token in force. With identity on the owner is the signed-in person and no token
   is needed.
2. **A grant for one's own history?** Recommend none: any signed-in person writes, reads,
   shares and forgets their own history (the existing `session` need, RFC 0047), because the
   store only serves them their own rows. The first draft said admin; that is withdrawn.
3. **Cap per owner or for the store?** Recommend 2 GB per owner (as asked) plus a store
   ceiling `inspect.max_total_bytes` (default 8 GB); at the ceiling new
   writes are refused with `RESOURCE_EXHAUSTED` (`store_full`); no owner's data is ever evicted
   because of another owner (finding S9). Each owner's own 2 GB cap drops that owner's oldest.
4. **Dedupe across members?** Recommend no: a part is stored once per owner. A shared pool
   would tell one member that another holds the same text.
5. **Encryption at rest.** The API keeps members apart; whoever runs the machine, or root, can
   still read the file. Recommend: say so in the capability text now; per-owner encryption (a
   key from the member's own key) is a later RFC, not v1.
6. **Parts inside the one DuckDB file or as files beside it?** Recommend inside: one
   transaction, no orphan files.
7. **Refuse a part the secret scanner flags, or store it?** Recommend refuse (a part is never
   rewritten, its hash must stay exact), keep the event with that slot marked withheld, and
   report which row lost it (shape settled in the amendment 2026-12-12). The scanner is the existing `src/secscan` (`Scan(path, data)`).
8. **May zero-copy ingest alias the request buffer?** Recommend yes: the protobuf alias-buffer
   unmarshal for this one rpc, with a test that no slice outlives the call.
9. **Keyframe every 64th request** for the part-list delta. Recommend 64 until the read bench
   says otherwise.
10. **Does forget promise secure erase?** Recommend no: remove, compact, and say that SSD,
    APFS snapshots and Time Machine are out of reach.
11. **Name.** "history" is already git history in ahto (`ListHistory`, `src/bench/history`).
    Recommend `inspect` in every name.

12. **Identity turned on after `local` history exists: who gets it?** Recommend nobody: it is
    sealed (no rpc reads it), counted for the admin as bytes, and removed by `ahto inspect
    forget --local` with the token, or by retention.
13. **A removed or revoked member's history.** Recommend no one inherits and no one reads it; it
    ages out at 30 days; an admin may delete it earlier (delete only, never read).
14. **Which credentials count as the person?** Recommend an interactive sign-in session only;
    a scoped or tool credential of that person is refused on every inspect rpc.
15. **Forget one: compaction at once or within a minute?** Recommend within 60 s, coalesced,
    with `purge: true` meaning at once; the response says which.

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
gateway keys every unary write by rule (`keyrule.Rpc`: not read-only, not secret), so
`PutInspectBatch` would be keyed unless it is marked. Every `InspectService` rpc therefore
carries the `(ahto.base.v1.tool) secret` hint: `keyrule.Secret` keeps it out of the keyed
table, no replay store keeps its answer, and the call log keeps none of its arguments or
result. `HasInspectParts` (a POST that changes nothing) is marked `NO_SIDE_EFFECTS`. Step 1
test: `KeyedMethods()` holds no inspect rpc, and a key sent anyway stores no record (finding S2). This also keeps private bodies out of a table that the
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
Like the tap it refuses on a non-loopback gateway and is not offered to MCP, GraphQL or `Call`
(a code rule, not the config policy; see the read paths table). "Need" is the existing need of RFC 0047: `session` (any signed-in
person; with identity off the write token, question 1) or `admin`. Every rpc below except the
admin ones runs as the owner and sees only the owner's sessions plus sessions shared with them.

| Rpc | HTTP | Need | Request fields | Response fields |
|---|---|---|---|---|
| `GetInspectCapabilities` | `GET /v1/inspect/capabilities` | session | | `enabled`, `private_visibility`, `identity_on`, `sharing`, `bodies`, `keep_days`, `max_bytes`, `max_batch_bytes`, `max_batch_events`, `max_batch_parts`, `max_part_bytes`, `contract` (integer, bumped on a breaking change) |
| `HasInspectParts` | `POST /v1/inspect/parts:has` | session | `repeated bytes digests` (max 1,024) | `repeated bytes missing` (the caller's own parts only) |
| `PutInspectBatch` | `POST /v1/inspect/batch` | session | `repeated InspectSession sessions`, `repeated InspectEvent events`, `repeated InspectPart parts` | `accepted_events`, `duplicate_events`, `stored_parts`, `duplicate_parts`, `repeated InspectRejection rejected` |
| `ListInspectSessions` | `GET /v1/inspect/sessions` | session | `page_size`, `page_token`, `client`, `since`, `scope` (`mine` default, `shared_with_me`) | `sessions` (with `owner`, `visibility`, `mine`), `next_page_token`, `total_size` |
| `ListInspectEvents` | `GET /v1/inspect/sessions/{session_id}/events` | session | `session_id`, `owner` (empty = mine), `after_position`, `page_size`, `page_token`, `kinds` | `events` (parts as delta; a withheld slot is an empty entry named in `withheld_slots`), `next_page_token` |
| `GetInspectEvent` | `GET /v1/inspect/sessions/{session_id}/events/{position}` | session | `session_id`, `owner`, `position` | `event` with the resolved full `digests` (empty entry at each withheld slot, plus `withheld_slots` and `withheld_reasons`) |
| `GetInspectPart` | `GET /v1/inspect/sessions/{session_id}/parts/{digest_hex}` | session | `session_id`, `owner`, `digest_hex`, `encoding` (`identity`, `zstd`) | `bytes data`, `raw_size`; a withheld digest answers `FAILED_PRECONDITION`, ErrorInfo reason `part_withheld` |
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
new_slots`, `repeated uint32 withheld_slots`, `repeated string withheld_reasons` (amendment 2026-12-12). `InspectPart`: `digest` (32 B, the client's claim), `bytes data`. `InspectRejection`:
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
at most 4 MiB raw (`max_part_bytes`; a part larger than the batch cap could never arrive; the client splits it into independent parts, see the amendment 2026-12-12);
`title` at most 256 B and `client` at most 64 B, both masked like `line`; `line` at most 256 B (cut after masking); one writer goroutine; the queue is fair per owner (one batch waiting per owner, 4 in all), so
one member cannot fill it and starve the rest; at most 4 request bodies are read at once, which
fixes the 8 MiB buffers in the memory figure; at most 4 part reads decompress at once. A full queue answers `RESOURCE_EXHAUSTED` with `retry_after_ms`; ahto buffers
nothing beyond it, and the client writes its own gap row (RFC 0007).

### Ingest path (zero copy, hash once, compress once)

1. The rpc decodes with the protobuf alias-buffer option, so `InspectPart.data` is a slice of the
   request body already read; nothing is copied to a string or re-encoded.
2. `HasInspectParts` first, so a known part is never sent. On `PutInspectBatch` a digest already
   in the owner's `inspect_parts` is skipped without reading `data`: a duplicate costs one probe.
3. A new part is hashed once (sha256 over the slice) and compared with `digest`; mismatch is
   rejected. Then once through the secret scanner (read-only, same slice, no allocation), then
   compressed once into a pooled buffer (parts over 1 MiB are scanned in windows; the scan cost at 4 MiB is a bench, unproven) (zstd level 3, `EncodeAll`, checksum on). No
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
- Memory: DuckDB `memory_limit` 256 MiB, queue 4 x 8 MiB = 32 MiB, pooled encoder buffers 2 x 4
  MiB, request bodies 4 x 8 MiB, a part index of 400,000 parts about 40 MB. About 400 MiB, set by config, not by the number
  of sessions or owners.
- Retention sweeper. Every 10 minutes (`tick.Every`) and after an ingest that moved an owner's
  live bytes past 95% of the cap: one `DELETE` of sessions whose `last_event` is older than 30
  days, then, while an owner's `bytes_live` exceeds the cap, that owner's oldest session, then one
  orphan anti-join per owner touched. `bytes_live` per owner (parts plus an estimate of 550 B per event row, so a session of tiny
  rows still counts) is an in-memory counter (one aggregate per owner at open), so the common sweep is two indexed range probes.
  Worst case (10 sessions, 400,000 parts): tens of milliseconds, in one transaction on the writer
  goroutine, so ingest waits and never fails. Target: a sweep under 200 ms at 2 GB.

### Compaction and forget

- `ForgetInspectSession`: delete the session's events, event-part rows, shares and session in one
  transaction, then the owner's orphan anti-join, then `CHECKPOINT`. DuckDB reuses freed blocks
  but does not shrink the file, so the bytes stay on disk until overwritten. Hence a compaction
  runs within 60 s of a forget (coalesced), when free space passes 25% of the file, or at once
  when `purge` is true (question 15): `ATTACH` a new 0600 file, `COPY
  FROM DATABASE`, fsync, rename over the old, delete the old file and WAL. O(live bytes) I/O
  (about 10 to 20 s at 2 GB on an SSD); writes get `UNAVAILABLE` with `retry_after_ms`, reads are
  served from the old file until the rename.
- Forget one while the client still sends: a tombstone `(owner_no, id, forgotten_at)` with no
  content is kept for 24 hours and a batch event of that session with `at` before it is rejected,
  so a client replay does not bring the session back (finding S7).
- A part is forgotten with the last session of the same owner that references it; one still
  referenced by another live session stays, and the response counts only what was freed.
- DuckDB's spill folder (`temp_directory`) is set inside the 0700 `inspect/` folder and emptied at
  open and close, since a spill holds plaintext parts; a half-written compaction file is deleted
  at open (finding S7).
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
  | MCP tools, GraphQL, WebSocket, the generic `Call` | MCP is allow-all by default (`buildMCP` reads `protocol.mcp` policy) and GraphQL is built from the same table, and `denied_rpcs` (`protocol.rpcs`) removes an rpc from every surface, REST included, so it cannot serve here. Instead a code rule skips the inspect service in `buildMCP`, `buildGraphQL`, the direct entries and `Call`, whatever the config says; a catalog test fails if any inspect rpc has an MCP tool, a GraphQL field or a `Call` route (finding S3) |
  | `GetInspectPart` by a sharee | the digest must be referenced by the named, shared session; a digest the owner holds elsewhere answers `NOT_FOUND` (finding S6) |
  | `src/debug/agent.go` agent session views, `agenttap` ring | no code path reads the inspect store; a test greps the package imports (finding S3) |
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
- Capability honesty. `private_visibility` is true only when all hold: the owner check is live;
  identity is on with a person on the call, or off with the token required on every call; the
  folder is 0700 and the file 0600 as read back at open; the gateway is loopback. Otherwise
  false, so the client keeps history off. The same call, made by a client that sent no token with
  identity off, answers `write_token_required` and nothing else.
- The empty person. `Authorize` returns "" for identity off and for a public visitor; the store
  refuses an empty person when identity is on, and `local` is a kind, not a name (finding S4).
- Never in ahto's logs. The service logs, at debug, only the rpc name, status, counts and
  durations. Decode errors map to fixed text. OTLP spans carry no request attributes for these
  rpcs. A panic is recovered with the value only. A test greps the full log of a run for a
  canary planted in a line, a title, a session id and a part (step 1).
- File permissions: folder 0700, file and WAL 0600 through `OpenStore(Private: true)`
  (`chmodPrivate` runs once at open, so a WAL made later follows the umask and the 0700 folder is
  the guard; a test reads the modes after a write and after a compaction); the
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

## Security and privacy read 2026-12-12

A fresh read of this RFC against the code on origin/main, trying to break it. Severity is of the
flaw if the original text were built as written. All are resolved in text above or put to the
owner.

| # | Finding | Sev | Resolution |
|---|---|---|---|
| S1 | The "write token for reads" rule does not exist: the token is checked only on writes and only when `allow_remote` is on (`WritesNeedToken`, `src/protocol/invoke.go`). With identity off any local process or OS user reached the whole history over 127.0.0.1. | High | The service checks a token itself on every call, reads too (constant time, `writeTokenOK`); generated and kept 0600 if none; `private_visibility` false without it. Question 1. Residual: same OS user or root, stated. |
| S2 | "A key sent anyway is ignored" was not true: `keyrule.Rpc` keys every unary write, so a batch would have stored a fingerprint and answer in `request_records`. | High | `(ahto.base.v1.tool) secret` on every inspect rpc; `NO_SIDE_EFFECTS` on `HasInspectParts`; test on `KeyedMethods`. |
| S3 | "Not offered to MCP" and `denied_rpcs` were the wrong mechanism: MCP and GraphQL are built from the same table by config (default allow), and `protocol.rpcs` denial removes the rpc from REST too. | High | A code rule skips the service in MCP, GraphQL, direct entries and `Call`; catalog test over every surface. |
| S4 | Owner `local` could equal a member named "local"; turning identity on later left history with no defined reader; an empty person could be an owner. | High | `local` is an owner kind; empty person refused with identity on; question 12. |
| S5 | A removed or revoked member's rows had no rule; a scoped or tool credential of a person would read their history. | Medium | Questions 13 and 14. |
| S6 | `GetInspectPart` by a sharee could fetch any part of the owner by digest; unshare while a page token is live; removed sharee; share to an unknown name. | Medium | Digest must belong to the shared session; every page and part re-checks current shares and current membership in the read's own transaction; share and forget run on the single writer so a read sees before or after, never between; unknown names accepted without error (no membership oracle); `MEMBERS` means current members at read time. Timing: lookup keyed by the caller's own `owner_no` first, same work for absent and not allowed (low). |
| S7 | Forget: a replay after forget brought the session back; DuckDB spill files held plaintext; a half-written compaction file could outlive the forget; bytes stayed on disk until compaction. | Medium | Tombstone, spill folder, startup cleanup, compaction within 60 s (question 15). Parts shared by hash are per owner, so another owner's copy is never involved. |
| S8 | Masking: `title` and `client` were unmasked and unbounded; a flagged part left an event pointing at nothing; the scanner was unnamed. | Medium | Masked and capped; withheld slot; reuse `src/secscan`. Question 7. |
| S9 | Ceiling: evicting "the largest owner" let one member's writes delete another's history. | Medium | Refuse writes at the ceiling; evict only within an owner's own cap. Question 3. |
| S10 | DoS: one global queue let one member starve others; 16 MiB part exceeded the 8 MiB batch; row bytes were outside the cap; unbounded concurrent bodies broke the memory figure. | Medium | Fair per-owner queue, 4 MiB part, rows counted, 4 bodies and 4 part reads at once; memory restated at about 400 MiB. |
| S11 | WAL mode: `chmodPrivate` runs once at open. | Low | The 0700 folder is the guard; mode test after write and compaction. |
| S12 | Dedupe oracle, id collision, `HasInspectParts`, error text: checked. Keys are `(owner, id)` and `(owner, digest)`, counts are the caller's own, not-found equals not-allowed. | None | No change. |

Not checked in this read: whether `RunQuery` or the function host can `ATTACH` a file outside the
lake (the RFC's test lists attached databases, not the SQL guard); where the lake's own backups
are taken (no backup code was located, only the crawl bundle publisher in `src/bundle`, which
writes crawl results); real timing differences.

## Not proven

No bench or soak was run; every number is an estimate or a target. Unproven: the container peer
rule; the alias-buffer behaviour through the REST route; DuckDB's `COPY FROM DATABASE` time at 2
GB; the real compression ratio on real bodies; that `Invoke` can hand the person to the handler
with no extra allocation; that the REST call log never records the path. A migration number
below 00020 may be taken by an open PR; rechecked at step 1.

## Amendment 2026-12-12: split parts and the withheld slot

Settled with the Inspector client's author and the supervisor on 2026-12-12, after the client
read this RFC. Two wire gaps closed, two answers recorded. Nothing is built; PRD 0014 and
ADR 0078 are unchanged. The names table above carries the changed rows.

### 1. Split parts: no new fields

A part larger than `max_part_bytes` (4 MiB raw) is sent by the client as independent parts, each
at most `max_part_bytes`, each with its own sha256 digest, listed in order in
`InspectEvent.digests`. For ahto there is no such thing as a split part: every piece is an
ordinary part. Dedupe, `HasInspectParts`, the per-part scan and the per-part
`part_too_large` check all work per piece. There is no whole-part hash and no piece-count or
piece fields on the wire; ahto does not reassemble, and a reader concatenates the pieces in
the order of `digests`. The client first built `piece`/`pieces` fields with a whole-part hash and
has changed to this. Why: a whole-part hash would be a second digest ahto cannot verify without
reading every piece again (a re-hash of verified data), and the pieces would need their own
dedupe rules.

### 2. The withheld slot

When the secret scanner (`src/secscan`) flags a part (question 7), the part is refused and
never stored, and the event is stored anyway:

- `InspectEvent.digests` holds an EMPTY `bytes` entry at that position.
- A new `repeated uint32 withheld_slots` names those positions (indexes into the full
  `digests` list). `withheld_slots` is the SINGLE source of truth: an empty digest alone never
  means withheld, and a reader trusts only this field.
- An optional reason per slot goes in a parallel `repeated string withheld_reasons`: empty, or
  the same length as `withheld_slots` and in the same order. Today the only value is
  `secret_found`. Chosen over `repeated WithheldSlot {uint32 slot; string reason}` because the
  slot list stays one packed `uint32` field exactly as the client already reads it, it matches
  the existing `new_digests`/`new_slots` pairing in this message, and a reason is optional so a
  reader that ignores it loses nothing. The cost is the same-length rule, checked at ingest.
- `ListInspectEvents` and `GetInspectEvent` return the event with the empty entry and the
  withheld fields. In the list delta (`new_digests`/`new_slots`) the empty entry is a new
  slot like any other; `withheld_slots` always counts positions in the full list.
- `GetInspectPart` for a withheld digest answers `FAILED_PRECONDITION` with `ErrorInfo` reason
  `part_withheld`. A withheld part has no stored digest of its own, so the client reaches this
  answer only by asking for a slot it already knows is withheld; ahto never answers
  `NOT_FOUND` for it, and the answer is the same for the owner and a sharee.
- A withheld part does NOT count toward the event's size fields (`bytes` and the session and
  owner totals): they count stored bytes only.
- Client behaviour, recorded: it shows a quiet "withheld by ahto" row and does not retry (a
  retry would be flagged again).

### 3. Two clarifications from answering the client

- There is no `store_full` capability field. A full store refuses writes with
  `RESOURCE_EXHAUSTED`, `ErrorInfo` reason `store_full` (question 3); a full queue answers
  `RESOURCE_EXHAUSTED` with `retry_after_ms`.
- Over REST ahto maps `RESOURCE_EXHAUSTED` to HTTP 429 (`src/protocol/problem.go:84`, read
  2026-12-12), so a client reads the reason, not the status. The client had guessed 507.

### Not proven (amendment)

No code, test or bench. The same-length rule, the empty-entry reads and the `part_withheld`
answer need tests at step 1 (ingest) and step 2 (reads); the REST mapping was read, not run.

## Amendment 2026-12-12 (C9): encrypted kept history, so admins and the host cannot read it

Status of this amendment: Proposed. Design only; nothing is built. It answers question 5 above
("encryption at rest ... a later RFC") by extending this RFC rather than adding a parallel one:
the store, the owner rule and the wire stay as written, and this section adds a client-side
encryption layer on top. Asked by the terminal app (its RFC 0011, phase 4, change request C9),
read-only, 2026-12-12. Study 0093 holds the findings.

### Dependency: fix the ownership check first

Encryption stops the host and an admin who reads the disk. It does not replace the owner check
of the sections above, and it is worth little before it: until `InspectService` exists with the
check inside the store (ADR 0079), there is nothing to encrypt for. Order: (1) build the owner
check and its admin-refusal test (steps 1 and 2 above); (2) only then this layer. Ciphertext
behind a missing owner check would still leak sizes, times and links to any caller.

### What exists today (read 2026-12-12)

The gateway keeps no per-person session or chat transcript on main. What it keeps: runs and run
events (`src/runs`, with `StartedBy` the signing-in person, `src/runs/store.go:178`), the node's
call journal and session records (`src/identity`), debug and agent-tap views (`src/debug`,
`src/agenttap`, ahto's own traffic, no owner). The only per-person transcript store is the one
this RFC specifies, and it is not built. So there is no plaintext history to migrate on main
today; the migration section below covers a store built before this layer and a client that
already sent plaintext.

### Scope: what is encrypted

Encrypted by the client before it is sent, with a key the gateway never holds: the part bodies
(`InspectPart.data`: prompts, answers, tool output, terminal content), the `line` of each event
and the session `title`. Not encrypted: everything the server needs to run retention, paging,
quotas and the owner check, listed under "What the server still sees". Runs and the call journal
are out of scope: they are ahto's own records, not a person's transcript, and an admin may read
them by design.

### Key hierarchy

- **History key (HK).** A random 256-bit key per person, made on the first device that turns
  history on. It never leaves a device unwrapped.
- **Session key.** HKDF over HK with the context `owner, session id`. One per session. It seals
  the session's title and line, and it is the root of that session's part keys. It is the only
  key a share hands over (see Sharing below).
- **Part keys.** Each part is sealed with AEAD (XChaCha20-Poly1305) under a key derived from the
  session key with HKDF over the part's digest. So the hierarchy has two levels, HK, then
  session key, then part key, and whoever holds a session key can open every part of that
  session and nothing outside it.
- **Digest.** The stored digest is keyed: HMAC-SHA256, with a digest key derived from HK (HKDF,
  context `owner, digest`), over the masked plaintext. It is not the plain sha256, because a
  plain hash lets the server confirm a guess (hash a known file or secret, compare it to the
  stored digests). The client's id rules and idempotency are unchanged, since the digest is
  still a stable 32 byte value per part. Per owner dedupe still works (same plaintext, same
  digest, same ciphertext slot), which means the server can tell that two parts of one owner are
  equal; that is accepted and stated below. A recipient of a share cannot recompute digests
  (it has no digest key), and does not need to: it reads the stored digest and derives the part
  key from it. Without HK the server cannot test a guessed plaintext against a digest.
- **Device wrapping.** HK is stored as a set of wrapped copies, one per device: wrapped to the
  device's non-exportable key (a Secure Enclave P-256 key agreement key in the terminal app) or,
  for the web, to a key derived from the passkey PRF extension output. The gateway stores the
  wrapped copies as opaque blobs in a new table beside the owner table, keyed by owner and
  device credential id, readable only by the owner.
- **New device.** An already enrolled device approves it: the new device shows its public key
  and a short code, the old device checks the code, wraps HK to the new public key and uploads
  the copy. The gateway only relays an opaque blob; it cannot add a device by itself, because it
  cannot unwrap HK to wrap it again. A passkey with PRF can unwrap its own copy on any browser
  that holds it, so a synced passkey is a second route.
- **All devices lost.** HK is gone unless the person made a recovery copy: HK wrapped to a
  recovery secret the person keeps (a printed code, or a key in their own manager). Without it
  the history is unreadable by anyone, including the owner and the host; the person starts a new
  HK and the old ciphertext ages out by retention or is forgotten. This is the price of "the
  host cannot read it" and the capability text says it.

### What the server can still see

Counts, times, ids, kinds, sources, durations, token counts, the sizes of ciphertext parts (a
few bytes more than plaintext), the keyed digest of each part (equality only, no confirmation of a guess without HK), the position and link graph, the owner,
the visibility, who shared with whom, and which parts of one owner repeat. It cannot see
content, title or line. Sizes and times reveal activity patterns (when someone works, how long a
turn was); that is stated to the person, not hidden.

### Search and indexing trade-offs

The server cannot search content: no full-text, no handoff, no Improver, no eval read of kept
history, which already follows the rule "not ahto's own features". Search runs in the terminal
app over a local index it builds from what it decrypts; it is rebuilt per device. A server side
search over blind or tokenized indexes is rejected for v1: it leaks term equality and costs
index size. Filtering by metadata (client, time, kind, tokens) still works on the server.

### Sharing with an admin when the person chooses

Sharing a session wraps that session's session key, not HK, to the recipient's published public key
(each person publishes one history-sharing public key; a changed key is shown to the owner
before the next share). The session key opens that session's title, line and every part key under it (the recipient
derives each part key from the session key and the stored digest), so a share gives that session
only, nothing before or after outside it. The recipient never gets HK or the digest key. The wrapped copy is a new share row the
owner can delete; unsharing removes the copy, but a recipient who already decrypted keeps what
they read, which the share dialog says. An admin is treated exactly like any member: no special
path, no override (ADR 0079).

### Revocation and rotation

- Unshare and forget work as before and also delete the wrapped session keys.
- Removing a device deletes its wrapped HK copy. That does not un-know HK on a stolen device
  that already unwrapped it, so removing a device that may be compromised triggers rotation.
- Rotation makes HK2, re-wraps it to the remaining devices, and seals new parts under HK2. A new
  HK gives new session keys, so a share of a session whose parts are re-sealed is re-wrapped
  with the new session key (the owner's device does it with the re-seal); a share of a session
  left under HK1 keeps working with its old session key. Old parts are re-sealed in the background by a device (read, decrypt, seal, put, delete) or simply
  left under HK1 until retention drops them; the person chooses. A removed person's wrapped
  copies are deleted with their history (question 13).

### Backups

The `inspect/` folder is already excluded from backups, bundles and peer sync. If a person's own
disk backup holds it, it holds ciphertext and the wrapped HK blobs: useless without a device or
the recovery secret. Nothing in a backup lets the host read history.

### What this does NOT protect against

- A compromised client or device that holds HK: it reads everything. Malware on the Mac, or a
  tab process of the same user that can reach the Secure Enclave prompt, is out of scope.
- A malicious or compromised gateway binary: ahto serves the web UI and the SDK. A gateway that
  serves modified script to a browser, or a modified API that asks a client to wrap HK to the
  gateway's key, defeats client side encryption for the web. The terminal app, whose code is
  not served by the gateway, is stronger. A pinned, signed web build would narrow this; it is
  not in v1 and the web path is labelled weaker.
- Metadata (see above), equal-part detection, and traffic analysis.
- A recipient who was shared a session and kept a copy.
- Weak client masking: what is sent is masked best effort; encryption does not change that.
- The ahto scanner: the server-side secret scan (question 7) cannot read ciphertext, so the
  scan moves to the client before sealing and the withheld slot (amendment above) is decided
  there. The `line` mask (`redact`) likewise runs on the client.

### Migration of existing plaintext history

No plaintext history exists on main. For a store that was built and filled before this layer:
a client with the new key re-sends each part sealed under the new scheme, the server accepts the
sealed copy beside the old one (flag `sealed` on the part row), the client then asks the server
to delete the old digest, and a sweep removes unsealed parts after a cutoff. Until the cutoff
the capability answer says `encrypted_history: partial`. Plaintext parts and sealed parts are
never mixed in one event after the cutoff.

### Wire sketch (no field numbers; settled at build)

`GetInspectCapabilities` adds `encrypted_history` (`none`, `partial`, `full`) and `key_slots`.
`InspectPart` adds `sealed` (bool, default false for compatibility) and `key_id`. New rpcs for
the wrapped-key blobs: put, list and delete a wrapped HK copy for a device; put and delete a
wrapped session key for a share. All need `session`, owner only, secret-hinted like the rest.

### Performance numbers to measure later (none was run)

Per part: seal and open ns/op, B/op and allocs/op for 1 KiB, 64 KiB and 4 MiB; ingest throughput
(events and MB/s) sealed versus the plaintext path of step 1, zstd before seal (ciphertext does
not compress); extra bytes per part (nonce, tag, key id); first-read latency on a new device
including unwrap; local index build time per 100,000 events; wrap and unwrap time per device.
Reuse the benches named under Measurement; add no parallel harness. Zero copy: seal in place
into the request buffer where the AEAD allows it, one copy named if not.

### Open owner questions (C9)

16. Is "the host cannot read it" worth "if all devices and the recovery secret are lost, the history is gone"? Recommend yes.
17. Recovery secret required at first turn-on, or offered? Recommend required, printable.
18. Web on the gateway's own script: allow with the weaker-protection label, or terminal app only? Recommend allow, labelled.
19. Keep per-owner dedupe (server sees equal parts) or random nonce per part? Recommend dedupe off for the terminal app, on only if the saving is measured.
20. Rotate on every device removal, or ask? Recommend ask, default rotate.
21. Does an admin share use the same public key as a member share? Recommend yes, no special key.
22. Ship the ownership check (steps 1 and 2) before any of this? Recommend yes.

### Not proven (C9)

Design only. No key, wrap, seal or bench exists. Unproven: that the passkey PRF output is
available on the browsers in use; that Secure Enclave key agreement wraps to a second device as
sketched; the size of the metadata leak; the cost numbers above.

## Amendment 2026-12-23: the whole history, searchable, also by the owner's agents

Status of this amendment: proposed. Design only; nothing here is built in ahto. It changes the
decisions named below and leaves the rest of this RFC as it is. The client builds a search over
the files that agent programs already keep, first and without this store (the owner's yes,
2026-12-23); the store follows after release 0.2.11.

Diagram: art-d92adccd02a2779757b2 (artifacts/diagrams/agent-history-store-and-search.json)

### Asked

The owner, 2026-12-23: "this should all be stored and whole history all the handoffs everything
agents do should be accessible through parquet and searchable", "so yeah duckdb and parquet", and
"Agents should be able to search whole history and learn from it and be smarter".

### What stays

- An owner on every row, taken from the sign-in, never sent by the client. Private by default, no
  admin override (ADR 0079, except the "never on MCP" part of its decision 6, amended with this
  text for the one tool below).
- Masked by the client and scanned again here; a text with a secret is refused.
- Loopback only. No content in ahto's logs, request record, backups, bundles or peer sync.
- No answer to a stranger that differs from "not found". Forget one, forget all.
- Repeatable by id, with no request record (ADR 0078).
- Not in the lake: every member can query the lake, anyone can on a public gateway, and gc works on
  it. Not in `runs.duckdb`: another lifecycle, and for admins only. Not in the task or role log:
  those are shared between nodes, so they get ids and links only.

### What changes

| Before | Now | Why |
|---|---|---|
| 30 days or 2 GB for each owner | No end by default for the owner of this machine, chosen once. For everyone else off until asked, with 30 days offered | "whole history"; the measured size below. **Needs the owner's yes before it is switched on** |
| Never offered to MCP | One MCP tool, `history_search`, read only | the owner's words |
| No content search | Search is a call of the store | the owner's words |
| An Inspector's rows | Events of every agent program, messages between agents, handoffs, asks | the owner's words |
| One DuckDB file | DuckDB for open days, one Parquet file for each owner and finished day, one view | the owner's words |
| `<session>:<seq>` as the event id | A stable id from the program, the session, the record's own id and the part of it. Where a program gives no record id, the generation of its file and the line's place in it stand in ("Files without record ids") | a live reading and a later import must be the same row |
| `inspect` in every name (question 11) | One name everywhere: `history_` for the tables, `History` in the calls, `history.` for settings and the right | nothing on main uses these names for this; two names for one store would confuse |
| Bodies from the start | Not in the first part | size is no obstacle, unmeasured masking is |
| Encryption: none, or by the client | A third form between them, see below | measured |

Withdrawn from version 1: `HasInspectParts`, `GetInspectPart`, the part delta and keyframes, and
sharing. They come back with bodies, or when somebody asks for sharing.

**An id is never built from the text.** Not from its words, and not from a hash of them: an id
stays in `forgotten` after the text is gone, and a hash of a short text can be guessed back.

### The first part

**Tables**

    history_events(owner_no, id, happened TIMESTAMPTZ, day DATE, program, model, session, thread, parent,
      project, kind, who, whom, tool, file, command, text, bytes, error, call,
      tokens_in, tokens_out, tokens_cached, cost, ref, body, source, held_back, PRIMARY KEY (owner_no, id))
    history_sealed_files(owner_no, day, name, rows, ids_sha256, sealed_at)
    history_sources(owner_no, source, generation, bytes, newest, forgot)   -- how far each file was taken
    history_forgotten(owner_no, what, id, at_time, done_at)     -- ids only, no words

`at` is a reserved word in DuckDB 2 and is not used as a column name.

Lessons have no table here (changed 2026-12-23, RFC 0068): they are entries of the role record, which can be
shared, and their proof points to a row of this store. `ForgetHistory` asks the role record to forget the
lessons whose proof it removed.

**Calls**

- `PutHistoryBatch`: rows, and for each source file the bytes the batch covers, without a gap. It
  answers after the batch is on disk. A refused row is kept without its words, with the reason in
  `held_back`, so the client's bookmark can move on. From then on its id is known, so sending it
  again with words is refused. That is intended: a retry is no way around the scan. Filling such
  rows in after the masking got better is a later step with its own rule; `held_back` says which
  rows they are. **It is the only way in.** An import of old
  files uses the same call, so it is masked, scanned, checked against `history_forgotten` and
  counted like a live row; nothing copies Parquet files into the folder.
- `SearchHistory`: words, time range, projects, person or agent, kinds, limit. Order: the owner's
  words and lessons first, then ranked by rare words, then newest. At most 12 lines of 160
  characters with ids, the total, and how far it has looked.
- `OpenHistory`: one id with what stands around it, cut at a size.
- `ForgetHistory`: a row, a session, a project, everything (order below).
- `GetHistoryStatus`: capability and counts, no content.

**One lock for each owner.** Sealing, joining and steps 2 to 5 of forgetting hold it from start to
end, so no two of them ever work on the same day. Two short things do not wait for it: a batch, and
step 1 of forgetting. These two take the store's write lock, and a batch checks
`history_forgotten` and writes its rows under that one lock, so no row slips in between.

**Sealing a day**

1. In DuckDB, take the exact ids of a finished day.
2. Write the Parquet file with `src/adapters/parquet` (zstd, sorted by kind and time) under a
   temporary name in the private folder, flush file and folder, read it back, and compare the set
   of ids by hash.
3. Rename. Then in one transaction: a row in `history_sealed_files`, and delete exactly those ids.
4. The view reads the open rows and only the files named in `history_sealed_files`. A file without
   a row there is removed at start.
5. Late rows of a sealed day stay in DuckDB and go into a second file. Days with several files are
   joined when idle, by the same steps.

**Forgetting**

1. Write `history_forgotten` first, in its own transaction, with `done_at` empty. From that moment
   the view, search and `PutHistoryBatch` leave the rows out, whatever happens next.
2. Take the owner's lock. Only now look up which days are concerned. A day that was being sealed
   during step 1 is finished by then, so its new file is on the list and is rewritten like any
   other. Then delete the open rows, and the lessons whose proof is gone.
3. Write a new file for each day concerned, by the sealing steps.
4. In one transaction, name the new file in `history_sealed_files` and take the old name out. Only
   then remove the old file and flush the folder. A stop at any point leaves either the old file,
   with the rows left out by step 1, or the new one; never neither.
5. `CHECKPOINT`, then the compaction from "Compaction and forget": within 60 seconds, several
   forgets together, at once with `purge` or when everything is forgotten. **Every forget ends with
   it, also one that concerns sealed days only:** the rows of a sealed day were once in DuckDB, and
   deleting them there left their bytes in free blocks. Only then set `done_at`.

At start, every forget without `done_at` runs again from step 2. The answer to `ForgetHistory` says
"left out now" and, once `done_at` is set, "removed from the files".

**What a forget refuses later**

- A row: its id, for good.
- A session, a project, everything: only rows whose `happened` is not after `at_time`. New work in
  the same project is accepted. `at_time` is the store's own time in step 1.
- A row without a time of its own takes the time of the line before it in the file. If there is
  none, it is refused once something from its file was forgotten, because nothing tells an old line
  from a new one.
- A time later than the store's clock when the row arrives comes from a wrong clock. It counts as no
  time of its own, so the rule above decides. No stored `happened` is therefore later than the
  store's clock, so neither `at_time` nor `newest` can lie in the future and refuse new work. The row
  does not get its arrival time instead: a later import would give it a newer one and bring a
  forgotten row back.

**Files without record ids**

Some programs give their records no id, and some of those rewrite or shorten their file. The place
of a line alone would then bring a forgotten row back under a new id, or put a new row on a
forgotten one. So:

- The client gives each file a generation, a random number. It starts a new one when the file is
  shorter than its bookmark, or when the last bytes before the bookmark are no longer the same. The
  client compares those bytes itself; neither they nor a hash of them is sent.
- The id is the program, the file, the generation, the place and the part. A new row can never land
  on an id of an earlier generation.
- `history_sources` keeps, for each file, how far it was taken and the newest `happened` taken from
  it. In a new generation, rows not after that time are refused as known: the earlier generation
  gave them, or they were forgotten. This is forgetting by file and range, and it holds without
  knowing where a line moved to.
- The cost: a line that a program adds later with an older time is not taken. It is counted in
  `GetHistoryStatus`, not dropped silently.

**Known ids.** A row whose id is in a sealed file already is refused as known. Asking the files of
that day for each batch is the cheap design, but its cost is not known. It is measured before the
file format is fixed: one batch of 1,000 rows against a day of 33,000 rows and against 365 sealed
days, first with the ids sorted in their own column, then with a small id file beside each day if
that is too slow. Sealing is measured with the store's real memory limit and the largest day,
because a sort of large texts ran out of memory at 1 GB.

**Access**

- The view is bound with the owner's context, as RFC 0033 does for runs. No SQL over these tables
  for anybody else, and none for agents.
- The client asks as the owner with one read-only right, `history.read`, that the owner gives once.
  It stands before its own agents: it knows which agent asks, keeps projects marked "only here"
  apart, and records the search. The agents never hold the credential.
- An agent outside the client needs a credential made for it, with `history.read`, a list of
  projects or all, and an end. This replaces question 14 for this one right; writing and forgetting
  still need the person's own session.
- Every search is recorded: credential, time, number of results, projects. Never the words.
- The code rule that keeps this service out of MCP, GraphQL and `Call` (finding S3) stays for all
  its calls. `history_search` is one tool added by name, and the catalog test expects exactly it.
- The tool's answer is data in fixed fields: who, when, project, quote. Old text comes from many
  sources, so it is never handed over as instructions. `who` is `owner` only when the client could
  verify it, else `unknown`.

**Where the files lie**

The store refuses a folder on a volume that it cannot confirm as encrypted, and says so. Inside a
container it cannot see that; the setting that turns history on then has to say who confirmed it.
A gateway in a container also sees every caller at the container network's address, so the
"container peer" rule of this RFC (loopback, layer 3) is the first thing to prove. Without it the
store cannot be switched on in a container at all, and nothing after it is worth building.

### Encryption: three forms, not two

| Form | ahto can search | For |
|---|---|---|
| Plain, on an encrypted disk | yes | now, the owner's own machine |
| Files encrypted with a key ahto holds outside the folder | yes: 174 ms instead of 170 in the test | before the store lies on another disk or in a backup |
| Sealed by the client (C9 above) | no | before anything is kept on a host somebody else runs |

So "encrypted" and "searchable" exclude each other only in the third form. parquet-go v0.33.1
contains encryption code. Whether ahto's adapter can use it, and whether DuckDB reads what it
writes, was not tried; the test used DuckDB for both.

### Measured by the client's lane (2026-12-23, Python with DuckDB 2.0.1, a Mac with M4 Pro under load; not ahto's code)

| | |
|---|---|
| One real median day | 571 MB of transcripts, 185 threads, 33,250 rows |
| That day in Parquet | 3.6 MB; tool outputs 11.7 MB more |
| The same rows in DuckDB | 13.1 MB |
| All transcripts, projected | 1.25 million rows, about 145 MB, or 550 MB with tool outputs |
| A year at this pace | about 12 million rows, 1.4 to 1.5 GB, or 5.6 GB with tool outputs |
| A word, a file, a command, who told whom, cost per day: all of today | 265, 84, 124, 90, 77 ms |
| The same over a full year | 1,908, 51, 430, 82, 123 ms |
| Three words ranked over everything said in a year | 7.7 to 9.9 s |
| Memory | search at most 330 MB; making the files at most 620 MB |

This replaces the estimates under "Bytes per row". The 256 MB limit named there is not enough for
ranking a year. The word index is therefore not optional: it is built before the store holds a full
year, not after somebody finds the search slow.

### Steps in ahto (one PR each, off by default)

1. The container rule, proven with a gateway in a container: a caller on the same machine is
   served, one from outside is refused.
2. The bench for known ids and for sealing, with `src/adapters/parquet`. Its result fixes the file
   format.
3. Tables, `PutHistoryBatch`, `history_forgotten`, an owner on every row.
4. `SearchHistory`, `OpenHistory`, the view, `history.read`, the one MCP tool, the record of
   searches.
5. Sealing and joining, with ahto killed at every step while rows arrive, and with a forget between
   sealing steps 1 and 3: the text is in no file afterwards.
6. `ForgetHistory` over DuckDB, files and lessons, then a complete import: nothing comes back. Also:
   a file without record ids that was shortened, reordered and written again brings nothing back,
   and its new lines are taken; new work after forgetting a session, a project and everything is
   accepted; a row dated years ahead is forgotten with its project, new work there is accepted at
   once, and a complete import does not bring the row back; ahto killed at every step finishes the
   forget at its next start; and a search for the
   forgotten words in the raw bytes of every file in the folder finds nothing after `done_at`, for an
   open and for a sealed day.
7. Lessons: built in the role record (RFC 0068). Here only: a proof that names a row is checked, and a
   forgotten proof takes its lesson along.
8. The word index, before the first full year.
9. Later: bodies, encrypted files.

### Not proven (this amendment)

None of ahto's own code was run. Not measured: Parquet written by `src/adapters/parquet`, the
alias-buffer path, sealing under load, the refusal of a known id against sealed files, and a
volume's encryption seen from inside a container.

## Amendment 2026-12-23 (second): the first slice, with an end

Asked 2026-12-23: a restart two seconds after a model's answer was stopped lost the request and
the answer for good. History must be kept on this machine, compressed well, for a time that can
be set. This section changes the amendment above where they differ; history stays off until it is
switched on.

Diagram: art-251c8fb90e5ced10204f (artifacts/diagrams/history-store-first-slice.json)

### There is an end

- `history.keep_days`, first value 30. A day past its end is removed whole (the UTC day of
  `happened`) and counted in the status. A row that arrives later for such a day is refused
  (`PAST_END`).
- `history.max_bytes`, first value 2 GB, for each owner. At the limit new rows are still taken
  and the owner's oldest go first: whole finished days, then whole sessions, oldest first. The
  newest session is never removed, so one session larger than the limit stays and the status
  shows more than 100 percent.
- Rows are not refused at the limit, and "nobody's data is evicted" does not hold for an owner's
  own limit: the newest rows are what the owner looks for, and a store that refuses them loses
  exactly those. Between owners it still holds: only the owner's own rows are removed for the
  owner's own limit (question 3, finding S9). A store-wide ceiling is not in this slice.
- Nothing is dropped silently. `GetHistoryStatus` says the first day kept, how many events and
  bytes left because of the size and when, how many because of age, and how full the store is, so
  a client can warn at 80 percent before anything goes.
- `store_full` means only that the disk itself is full.
- A part goes when no kept event names it (a part that waits for its event: see below).
- The limit counts the bytes of kept rows and compressed parts, not the size of the file: a
  DuckDB file does not shrink until it is rewritten.
- Parts that wait for their event are counted apart (2026-12-24): at most 64 MiB for each owner,
  compressed, and past that the ones put first go. So parts whose event never comes push no kept
  history out. A part counts as any other once an event that is kept names it, not when it comes
  with an event the store has already or refuses. Before the size takes anything, parts that no
  event names any more, because a new version dropped them, are counted as waiting too.
- What left stays readable in the file until the file is written anew. When rows left, by age, by
  size or as parts nobody named, the store writes the file anew, at most once a day, at its next
  turn (at start, then every 15 minutes). So a text past its end can be in the file for up to a day
  more, or longer while ahto does not run. The rewrite needs disk space for a second file. With less
  than that and 1 GiB free it is left for the next day, or the next start, and the log says so; a
  forget still tries. Other calls wait while it runs.

### Bodies come first, as parts

The request and the answer are masked by the client and scanned again here. A request repeats the
whole conversation, so a body is a list of parts (the split parts of 2026-12-12). A part is named
by the sha256 of its bytes, kept once for each owner, and an event lists its parts in order.
Inside the store an event holds small part numbers, not digests, so a long conversation costs
little for each event. `HasHistoryParts` and `GetHistoryPart` are back. `GetHistoryParts`
(2026-12-23) answers many digests in one call: one query for the sizes, one for the bytes, up to
4 MiB of data, the digests that did not fit named to be asked again. A client that opens an event
uses it instead of one call a part. Measured 2026-12-23 on a shared Linux host (16 threads, three
runs, event of 300 parts): 316 to 389 ms one call a part, 19 to 25 ms in one call, 7,900
allocations against 17,100. The same day `PutBatch` of 100 events took 121 ms (about 800 rows a
second); a CPU profile puts about 60% of it in the secret scan, about 30% in the one transaction.

A part with a secret is not kept: its slot in the event is emptied with `SECRET_FOUND`. An event
whose text fields hold a secret is kept without them and marked held back.

### Names and limits

`ahto.history.v1`, `HistoryService`, `/v1/history/...`, tables `history_`, settings `history.`.
The proto is `proto/ahto/history/v1/history.proto`: `GetHistoryStatus`, `HasHistoryParts`,
`PutHistoryBatch`, `ListHistorySessions`, `ListHistoryEvents`, `GetHistoryPart`, `GetHistoryParts`,
`ForgetHistory` (a session, or everything with `confirm`). A batch is at most 4 MiB encoded (the gateway's
request limit), 512 events and 256 parts; a part at most 2 MiB; `HasHistoryParts` at most 4096
digests. A batch may carry session records (title, program, project); an event naming an unknown
session creates it.

Every method needs a sign-in, answers only its caller's own rows (another owner's session is
`NOT_FOUND`, for an admin too) and is in no MCP tool, not in GraphQL and not in `Call`.

### Measured on this slice (2026-12-23, a busy arm64 Mac)

`PutBatch` with 100 events and their new parts takes about 121 ms; 60% of it is the secret scan. 300
parts take 19 to 25 ms with `GetHistoryParts` and took 316 to 389 ms with one `GetHistoryPart` each.

Measured 2026-12-24 on the same Mac: the separate count of waiting parts leaves `PutBatch` where it was (median of three
runs in turns 48 ms before and after, 32 allocations more of 32,000). Writing a file of 256 MB anew took 1.4 s, so one of
2 GB takes about 12 s if it grows in line; other calls wait that long, once a day.
A batch sent again after a lost answer (100 events, 300 parts, all kept already) takes 102 to 103 ms, 100 to 101 ms before.

### A large row, and a row that grows

- A row larger than one batch comes as several batches, its parts before its event. A part that no
  kept event names waits at least 15 minutes; then it may go. Sending a part again that no event
  names starts its wait again. `HasHistoryParts` does not, so an event can still meet a part that
  was removed: it is refused as `BAD_REFERENCE`, and the client sends the part again. A forget
  removes every part that no kept event names, the waiting ones too.
- A request's row is sent at its start and again at its end. `HistoryEvent.version` orders the two:
  for one id a higher version replaces the row whole, the same or a lower one counts as known.
  "A kept event never changes" therefore reads "only a higher version replaces it". Lists and counts
  show rows, never versions.
- A day that is sealed already (not built yet) takes a higher version into its later file, and for
  one id the later file wins, by version. Joining the files of a day drops the older row.
- A forgotten id stays refused, whatever its version. For that a forget keeps the ids of the rows it
  removed, and nothing else of them.

### Field limits

`tool`, `model` and `source` are at most 256 bytes; `file` and `error` at most 4096, like `text`;
ids 128, `kind` 32, `program` 64, a session's title 256. A row over a limit is refused and the
reason says so. A longer title, project or program of a session record is cut; it is scanned for
secrets whole, before the cut.

### Which callers are this machine

The history service is for this machine only, on every call, reads too.

- With sign-in on, the grants decide, as for every other service, and the caller must also be this
  machine.
- With sign-in off, a call needs the write token, as a write does. A loopback address alone proves
  nothing: a proxy on the same host, or a container's published port, makes a stranger look local.
  The rows then belong to one owner, `local`.
- With no write token to check against, every call is refused. A caller that is not this machine is
  refused with `not_this_machine`, also with `protocol.allow_remote` on and the right token.

### The container rule and its method

In a container every request arrives from the bridge, not from loopback. `history.container_peer`
names the one address the published port arrives from. A request counts as this machine when its
socket peer is that address, its `Host` and `Origin` are this machine's, no proxy marked it and it
is not gRPC. A range is refused, because it would admit every container in it. So the rule covers
the REST paths only.

The written method is `scripts/history-container-rule.sh`: it runs a gateway in a container with the
port published on loopback, calls it from the host (served), from another container and with a
foreign `Host` (refused). ahto cannot see from inside how the port was published, so publishing it
on `127.0.0.1` only is the operator's part, and the write token is still asked for.

The address does not tell this machine from a container that calls the machine's own published port
(`host.docker.internal` on Docker Desktop): both arrive from the bridge. The write token does, so it
must not be given to a container. The script does not cover this way in.

Result, 2026-12-23: the script ran at commit 98d69e240 on Docker Desktop (bridge gateway
172.17.0.1) and its six checks passed. This machine with the write token was served; without the
token, with another `Host`, through a proxy and from another container it was refused. Not covered:
Docker Engine on Linux, Podman and rootless setups.

### A clock that is ahead

A container's clock drifts from its host's. A time up to a minute after the store's clock is taken
as the store's time; a later one counts as none, as above. An event without a time is refused when
everything or its own session was forgotten, not because another session was.

### Not yet: agent credentials

With sign-in on, every history call needs `session`. An agent credential of the same person is a
session like any other, so it reaches that person's history over REST and gRPC. "The agents never
hold the credential" is therefore not enforced by this slice; it needs a way for the node to tell
the two apart. A client must not switch the store on for its user before that is there.

### Forgetting in this slice

A forget writes `history_forgotten` first, deletes, rewrites the file and only then records that it
is done; it answers after that. At start every forget without that record runs again.

### Three findings of the first review (2026-12-23)

- A caller that gave up during a forget could leave the store closed for everybody: the rewrite
  closes the file and opened it again under that caller's context, and the closed handle stayed, so
  every later call of every owner failed until a restart. Now, once the mark is written, the erase
  and the rewrite run without the caller's cancel, at start too; and a file that could not be opened
  again is opened by the next call.
- A page of events could be larger than one gRPC message (500 rows with three long fields made
  6.2 MB). A page now ends before 4 MiB, counted from each row's stored size, and still holds at
  least one row; the next page continues from there.
- Open removed the files of an unfinished rewrite before it held the lock on the file, so a second
  server on the same data folder could remove the first one's. They are removed once the lock is
  held.

Not in this slice: forgetting one row, sealing finished days into Parquet, search and the MCP
tool.
