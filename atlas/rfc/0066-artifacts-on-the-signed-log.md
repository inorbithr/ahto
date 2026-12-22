---
kind: rfc
number: 66
title: Artifacts on ahto's signed log, for Ahto Term's phase 2
status: accepted
date: 2026-12-20
public: true
summary: "Ahto Term keeps artifacts (pictures and diagrams, their comments and versions) on one Mac, in ahto's op format. Its phase 2 needs ahto to carry them between devices and people. This RFC adds no second log: artifact operations are more kinds on the one signed op log (lane 1, RFC 0049 and RFC 0056), the op hash scope widens from a task tree to a scope that is a task tree (unchanged bytes), a project or an artifact, and images and other large payloads are immutable blobs named by SHA-256 on lane 2. A new ArtifactService (gRPC, with REST and MCP from the existing gateway generation) writes and reads them, and WatchArtifacts streams them as WatchTasks does. Reading needs the existing `read` grant and writing the existing `tasks.write` grant (a new grant is an open question). Sharing follows the project's `shared_with` marking and the never-share list; public and demo gateways refuse every artifact call. The work is eight PR-sized phases of about 30 working days for one worker (revision 1, 2026-12-20), and the sync phases wait for RFC 0056's sync. Revision 1 adds code and site artifacts, a shared state log and Term's phase-2 kinds (approve, role, cosign, migrate floor); ahto stores and moves code and never runs it. Version approval, shadow replay, roles and two heads stay on Term's side. Design only; no code in this PR."
---

# Artifacts on ahto's signed log, for Ahto Term's phase 2

PRD 0001 (what ahto is for; no PRD of its own yet). Extends RFC 0049 (one operation applied once; lanes) and
RFC 0056 (tasks and subagents as runs on one signed log; op hash v3). Reuses RFC 0020 (the task op log), RFC 0047
(grants), RFC 0058 (grants scoped to a task root), RFC 0060 (the picture format), RFC 0061 (the never-share
list), RFC 0052 (the phone comments on an artifact picture element) and ADR 0075 (publishers only for derived
data). ADR 0094 records the lane 2 rule after the owner's choices of 2026-12-20. Planning only; no code in this PR.

## Asked

2026-12-15 (owner): artifacts phase 2 for Ahto Term is approved: ahto carries Term's artifacts between devices
and people. Ahto Term asked ahto for four things:

1. An `ArtifactService` (gRPC, plus REST and MCP through the existing gateway generation).
2. Artifact ops on lane 1, with the op hash scope widened from a task tree to a project or an artifact.
3. Blobs (images, large payloads) on lane 2.
4. `WatchArtifacts`, a stream like the existing watch calls.

Term's side then builds version approval with shadow replay, roles and two heads on top. Those are not in this
RFC.

## What exists, and what this reuses

Read 2026-12-20 on main.

| Existing | Where | Used for |
|---|---|---|
| The task op log: ops with id, peer, seq, HLC, target, kind, body, sig | `src/task/store.go` (`op.hash`, line 231: sha256 of `peer\nseq\nhlc\ntask\nkind\nbody`, v1) | artifact ops are more `kind`s of the same log, not a second table or a second hash |
| Op hash v3 (adds network, tree, prev_hash; per-author chain) | RFC 0056 section 2.1, proposed, not built (nothing of v3 in `src`) | the hash this RFC widens: `tree` becomes `scope` |
| Op sync, receipt checks, limits, the clock bound | RFC 0049 B1 and RFC 0056 phase 10 (sync, shared trees), written, not built | artifact ops ride the same transport, cursor and checks |
| Lane 2 (files by SHA-256 under a signed manifest) | RFC 0049 B3, RFC 0044 objects, `src/internal/digest` | blobs; see "Blobs" for how they differ from lake files |
| Publishers only for derived data | ADR 0075 | does not apply: blobs are state people create, named by a signed op; ADR 0075 point 4 keeps lane 1 open to every member |
| `WatchTasks`: server stream, `long_lived`, `NEED_READ`, `after_hlc`, subtree filter, REST `GET /v1/tasks/watch` | `proto/ahto/task/v1/task.proto:181` | `WatchArtifacts` copies its shape; one more stream, no new streaming mechanism |
| Other streams | `proto/ahto/base/v1/base.proto` (`Watch`, `WatchStatus`), `proto/ahto/debug/v1/debug.proto:199` | same options and the same REST generation |
| Grants: `read`, `tasks.write`, `source.write`, `runs.dispatch`, `network.read`, `phone.link`; bits 7 to 15 reserved | `src/internal/grants`, `src/identity/grants.go` | `read` for reads, `tasks.write` for writes (question 1) |
| Grants scoped to a task root | RFC 0058 | a grant holder may be limited to one project, so artifact writes inherit that scope |
| `shared_with` on a root task | RFC 0056 "Sharing" | the project is the sharing unit |
| Never-share list (`p2p.Shares.Barred`) | RFC 0061, `src/p2p/shares.go` | asked before any artifact op or blob leaves the node |
| The picture format and strict checker | RFC 0060, `src/picture` (`MaxBytes`, `MaxUnits`, `MaxID`) | a version's picture is checked by the one checker before an op is written |
| The phone comments on an artifact element | RFC 0052, section "The phone comments on an artifact picture element" (`artifact_comment`, `artifact`, `version`, `element`, text up to 1024 bytes) | an accepted phone comment becomes an `artifact.comment` op with the same fields |
| Task comments as ops | RFC 0056 "Folded" (one op log for comments) | comment ops follow that shape |
| Idempotency, limiter | RFC 0049 part A, `src/protocol/limit.go` | writes carry a request key; per-person and per-peer limits come from the one limiter |

No artifact code or proto exists in ahto: a grep of `src`, `proto` and `atlas` for "artifact" finds only the
RFC 0052 phone request and the picture detail fields `artifact` and `version` (`src/picture/detail.go`). Term's
own artifact store is in Term's repository.

Duplicates found while writing:

- RFC 0061 and RFC 0062 both carry `number: 61` in their front matter (the file 0062 says 61). Not changed here;
  worth a one-line fix by whoever owns the numbering.
- Nothing parallel to fold for artifacts. The one thing this RFC must avoid is a second op log next to
  `src/task`: phase 1 moves the op log, its hash and its receipt checks into one shared place that tasks and
  artifacts both use.

## The design

```mermaid
flowchart LR
  T[Ahto Term, device A] -->|ArtifactService write| GA[ahto gateway A]
  GA -->|lane 1: signed ops, scope artifact| GB[ahto gateway B]
  GA -->|lane 2: blob by SHA-256, on demand| GB
  GB -->|WatchArtifacts| TB[Ahto Term, device B]
  GB -->|phone request artifact_comment, RFC 0052| P[phone]
```

### Op kinds (lane 1)

Artifact ops are ops of the one log, with `kind` in a closed list prefixed `artifact.`. The `task` column of an op
holds the artifact id (as it holds a task id for tasks). The body is JSON, at most 64 KiB (setting, see limits).

| Kind | Body (fields) | Meaning |
|---|---|---|
| `artifact.create` | `project`, `title` (at most 200 bytes), `kind` (`picture`, `image` or `code`), `private` (bool, default false) | a new artifact in a project (`code` added in revision 1) |
| `artifact.version` | `n` (author's next number for this artifact), `parents` (version ids, 0 to 2), exactly one body: `picture` (inline, RFC 0060 JSON), `blob` (`sha256`, `bytes`, `media_type`) or `code` (revision 1, see "Revision 1"), `note` | one immutable version. A version names its parents, so two writers produce two heads; ahto stores both and states the heads (versions no other version names as parent). Which head is "approved" is Term's rule |
| `artifact.comment` | `version`, `element` (`kind` `node` or `edge`, `id`; absent for the whole picture), `text` (1 to 1024 bytes), `reply_to`, `via` (absent or `phone`, with `device_id`) | a comment, same limits as RFC 0052 |
| `artifact.resolve` | `comment` (op id), `resolved` (bool) | set or clear a comment's resolved flag; last change wins per field (ADR 0014) |
| `artifact.retitle` | `title` | rename |
| `artifact.private` | `private` (bool) | stop (true) or resume (false) sharing this artifact's later ops; what a peer holds stays |
| `artifact.remove` | none | a tombstone; versions and comments stay in the log, the view hides them |
| `artifact.state` (revision 1) | `version`, `ops` (at most 256: `path` dotted, at most 256 bytes, with `set` (JSON) or `delete` (true)), body at most 64 KiB | the shared state log of a code artifact; last change wins per field |
| `artifact.approve` (revision 1) | `version`, `verdict` (`run`, `canary` or `refuse`), `shadow` (`events` u32, `digest` sha256 hex, `changed` bool), `budget` (integer at least 0, optional) | a Mac's decision to run a teammate's version; ahto checks schema, bounds and signer only |
| `artifact.role` (revision 1) | `member` (peer or person id, at most 128 bytes), `role` (`owner`, `editor`, `runner`, `viewer` or `none`) | roles, last change wins per member; ahto never interprets them |
| `artifact.cosign` (revision 1) | `version` | a person vouches for an agent-signed version; ahto holds the version until it exists (see "Who enforces") |
| `artifact.migrate_floor` (revision 1) | `contract` (u32), `override_reason` (at most 512 bytes, optional) | the reader floor for a contract migration; ahto checks schema, bounds and signer only |
| `artifact.effect`, `artifact.lease` | reserved (phase 3 of Term's design) | named only; refused with `reserved_kind` if seen, never stored or sent |

Term's approval, roles and head choice are ops too. Revision 1 (2026-12-20) adds the kinds Term's phase 2 named
(`approve`, `role`, `cosign`, `migrate_floor`, plus `state` and the code body) and reserves two for its phase 3.
The table is closed: any other kind is refused as `unknown_op_kind`, and a reserved one as `reserved_kind`. A
later kind is added by a small PR to this list. Ahto does not interpret approval, roles or head choice.
(Alternative rejected: an open-ended `artifact.x-*` namespace. An unknown kind would pass the receipt checks
unread, and the kind list is what the checks key on.)

State is derived, as for tasks: the artifact, version and comment tables are rebuilt from ops, and peers never
write each other's DuckDB (RFC 0049 decision 10).

### The hash scope change

RFC 0056 proposes op hash v3 with a `tree` field: the id of the root task of the tree the op was written in, so an
op is valid in one tree only. This RFC renames that field `scope` and widens what it may hold. The hash input
keeps its shape and field order:

```
op_id = sha256( "ahto-op-v3" \n network \n scope \n peer \n seq \n prev_hash \n hlc \n target \n kind \n body )
```

| Scope text | When | Bytes compared with RFC 0056 |
|---|---|---|
| `<root task id>` | every task, role and run op | identical: a task op's v3 id does not change |
| `artifact:<artifact id>` | every `artifact.*` op | new |
| `project:<project id>` | ops about a project as a whole (reserved; none is defined by this RFC) | new |

- A task id never contains `:`: task ids are ULIDs (`src/task/write.go`, `ulid.New`), Crockford base32 with no
  `:`. Phase 1 adds a test that fails the build if that ever changes, so the three spellings cannot collide.
- The scope is checked against the kind: an `artifact.*` op in a task scope, or a task op in `artifact:`, is
  refused (`bad_scope`). The receiver recomputes the id from its own view of the scope.
- The `prev_hash` chain stays per author across all scopes of the network (RFC 0056 2.1), so a dropped op in any
  artifact breaks the author's next op, as it does for tasks.
- A private artifact's ops are outside that chain. They are signed into a chain local to the node, as a v1 op is,
  and never enter the author's network chain; otherwise peers would see a gap where a private op was held back and
  refuse the author's next shared op. Once `artifact.private` sets `private: true`, every later op of that artifact
  goes to the local chain. Ops already shared stay where they are.
- The sharing unit is the project. An artifact's `artifact.create` names its project in the body, and the share
  rule of RFC 0056 (the project's `shared_with`) decides whether ops of that artifact travel. The artifact scope
  exists so an op is valid for one artifact only and so a per-artifact check and cursor are cheap, not to share
  one artifact alone.

Compatibility with old logs:

- v1 ops (today's hash, no network) keep their hash, are never rewritten, never travel, and stay local
  (RFC 0049 B1, RFC 0056 2.1). Term's artifacts on one Mac today are v1 ops. v3 has not shipped, so there is no
  v3 log to be compatible with; this RFC changes only a proposal.
- The first time a project is shared, a one-time import (phase 7) re-issues each artifact's current state as v3
  ops signed by the importing node: one `artifact.create`, its versions in order and its comments, each body
  carrying `imported_from` (the v1 op id) and `at` (the original time), so the original is traceable and the
  import is idempotent (a second run finds the `imported_from` ids and writes nothing).
- A gateway that does not know the `artifact.` kinds refuses them as `unknown_op_kind` (RFC 0049's unknown
  version rule); sync with an older peer therefore skips artifact ops instead of corrupting them, and a version
  mismatch is shown by `ahto doctor`.
- If RFC 0056 changes the `tree` field before it is built, this RFC follows it; the only requirement is that the
  field is a string whose spelling can carry a prefix.

### Blobs (lane 2)

Pictures are small JSON and travel inline in the op (up to the picture limit). Images and anything larger are
blobs.

- **Address.** A blob is named by the lower-case hex SHA-256 of its bytes (`src/internal/digest`). It is
  immutable: a changed image is a new blob and a new `artifact.version`.
- **Reference.** A signed `artifact.version` op carries `{sha256, bytes, media_type}`. The signature covers the
  name and size, so a blob cannot be swapped for another and cannot be bigger than the op said.
- **Not a lake file.** RFC 0049 lane 2 is derived data under a signed manifest accepted from publishers
  (ADR 0075). A blob is state people create and exists nowhere else, so it follows lane 1's trust rule: any
  member's signed op that names the hash and is accepted under the share rule makes the blob wanted. There is
  no manifest; the op is the manifest. This is the one new rule of lane 2, recorded in ADR 0094.
- **Store.** Files under the gateway's data directory, `artifacts/blobs/<first two hex>/<sha256>`, written to a
  temporary name, checked and renamed. Never in DuckDB, never in the lake. Existing check: `internal/digest`.
- **Fetch.** A peer that holds an accepted op and lacks the blob asks a peer that announced the op's origin or
  any peer that has the blob, in ranges of 256 KiB, and verifies size and SHA-256 over the whole stream before the
  rename. A failed check deletes the partial file and counts against that peer. Fetch is lazy: ops sync first
  and the blob arrives when a version is opened or a watcher asks, with a setting to prefetch a project.
- **Bounds (proposed settings under `artifacts.limits`, each with its line in `.env.example`).**

| Limit | Default | Refusal |
|---|---|---|
| blob size | 32 MiB (owner, 2026-12-20) | `too_large` |
| `media_type` allowlist | `image/png`, `image/jpeg`, `image/webp`, `image/gif`, `video/mp4` (a screen recording; never decoded by ahto, the viewer bounds playback), `application/json` (a picture too big to inline); for code and sites (revision 1) `application/wasm`, `text/javascript`, `text/html`, `text/css` | `bad_media_type` |
| blobs per artifact | 200 | `too_many_blobs` |
| blob bytes per project | 1 GiB (owner, 2026-12-20) | `project_full` |
| op body | 64 KiB | `too_large` |
| inline picture | the picture checker's `MaxBytes` | `bad_picture` |
| live state per artifact (revision 1) | 4 MiB | `state_full` |
| versions per artifact | 1000 | `too_many_versions` |
| comments per artifact | 5000 | `too_many_comments` |
| artifacts per project | 500 | `too_many_artifacts` |
| blob fetch rate per peer | on the one limiter (RFC 0049 A5), default 16 MiB/s | `rate_limited` |

- **No SVG, no script served.** SVG is left out of the allowlist because it can carry script; a diagram is a RFC 0060
  picture, drawn by the viewer. A blob is served with its stored `media_type`, `X-Content-Type-Options: nosniff`
  and `Content-Disposition: attachment` on REST, and ahto never decodes an image (decoding is the viewer's job,
  so an image bomb is Term's to bound, not the gateway's). Revision 1 makes this absolute for code and site
  blobs: `application/wasm`, `text/javascript`, `text/html` and `text/css` are only ever served as
  `attachment` with `nosniff`, never inline and never same-origin as a page, whatever the route or caller. Every
  blob answer also carries `Content-Security-Policy: sandbox`, a second guard should a browser ever render one. No
  gateway route renders a site manifest or assembles its files into a page. ahto stores and moves code and
  never runs, decodes or renders it; running and showing it is Term's job, in its own sandbox.
- **Retention.** A blob stays while any non-removed version refers to it. `artifact.remove` makes its blobs
  collectable after a grace period (default 30 days, setting); a blob an op names but that was never fetched is
  simply never stored.

### ArtifactService and the surfaces

One proto file, `proto/ahto/artifact/v1/artifact.proto`, in the pattern of `task.proto`: every rpc carries
`ahto.options.v1.needs`, the HTTP annotation and the `ahto.base.v1.tool` option, so REST, MCP, GraphQL and the
SDKs come from the existing generation, with no hand-written surface (`mise run proto`, `proto:sdk`,
`proto:check`).

| Rpc | Needs | REST | Notes |
|---|---|---|---|
| `CreateArtifact` | `tasks.write` | `POST /v1/artifacts` | project, title, kind; returns the artifact |
| `AddVersion` | `tasks.write` | `POST /v1/artifacts/{id}/versions` | picture inline or a blob ref; parents checked to exist |
| `AddComment` | `tasks.write` | `POST /v1/artifacts/{id}/comments` | element and version checked against the stored picture |
| `ResolveComment` | `tasks.write` | `POST /v1/artifacts/{id}/comments/{comment}/resolve` | |
| `RemoveArtifact`, `RetitleArtifact` | `tasks.write` | `DELETE` / `PATCH /v1/artifacts/{id}` | |
| `PutBlob` | `tasks.write` | `PUT /v1/artifacts/blobs` (client stream in gRPC) | stores after the size and hash check; answers the `sha256` |
| `GetArtifact`, `ListArtifacts`, `ListVersions`, `ListComments` | `read` | `GET /v1/artifacts...` | pages, newest first; heads stated per artifact |
| `GetBlob` | `read` | `GET /v1/artifacts/blobs/{sha256}` (ranges) | server stream in gRPC; a missing blob that an op names is fetched from a peer first, or `not_here` |
| `WatchArtifacts` | `read` | `GET /v1/artifacts/watch` | below |

Every write takes the idempotency key (RFC 0049) and returns `replayed` on a repeat; a write that conflicts under
the merge rule is applied and warned about, never refused (RFC 0049). Each write is journaled with the grant used.
MCP: the writes and reads are tools; `GetBlob` returns the reference and size, not the bytes, except a raster image
(`image/png`, `image/jpeg`, `image/webp`, `image/gif`) up to 1 MiB, which MCP may return as image content (phase 7,
optional). Code, site and video blobs are never returned as content.

### WatchArtifacts

`WatchArtifactsRequest { project, artifact, after_hlc, kinds[] }`; the response is one frame per op:
`{op_id, hlc, scope, artifact, kind, peer, person, body, blob refs}`, never blob bytes. `long_lived`,
`NEED_READ`, `NO_SIDE_EFFECTS`, REST `GET /v1/artifacts/watch` on the same transport as `WatchTasks`. With no
`after_hlc` it streams from now on; with one, from after it, then live. With `project` or `artifact`, only that
subset. It also emits ops that arrive from peers (that is the point of the RFC), after the receipt checks and
the apply, so a watcher never sees an op that was refused. The same bounded per-stream buffer and drop-oldest
rule as `WatchTasks` applies (read from `WatchTasks` in phase 3 and stated in its PR; if it has none, the stream
closes with `resource_exhausted` and the client resumes from its last `hlc`, which is the rule in every case).
A watcher sees only artifacts its grant scope (RFC 0058) covers.

### Grants

- **Reads** use `read` (`NEED_READ`): the same grant that reads tasks. No new grant.
- **Writes** use `tasks.write` (`NEED_TASKS_WRITE`), scoped to a project root by RFC 0058, because an artifact is
  project state next to tasks, the people and agents that write one write the other, and the table's `Write`
  rows already journal an allowed call. A new `artifacts.write` grant (bit 7) is cleaner for a network that
  wants a reviewer who comments but does not edit tasks; that is question 1.
- Commenting versus editing is one more split Term may want (a commenter who cannot add a version). It is not a
  grant here: Term's roles, built on Term's side, decide who may do what, and ahto records who signed. If Term
  needs ahto to enforce it, that is the same question 1 with a second grant.
- Agent credentials get artifacts through the presets they already have (`member` reads; a preset with
  `tasks.write` writes).
- Admin may call everything (RFC 0014), as for every service.

### What the phone sees

The phone does not get an artifact feed. It keeps what RFC 0052 gives it: a picture item whose detail carries
`artifact` and `version`, and the `artifact_comment` request (switch off by default, `bad_artifact`,
`bad_version`, `bad_element`, text up to 1024 bytes). What changes: when the app on the paired Mac accepts a
phone comment, it writes an `artifact.comment` op with `via: phone` and the request's `device_id`, so the comment
reaches every device and person that shares the project through lane 1. The phone's signature over the request
stays the proof the person asked for it (RFC 0052 signed bytes); the op is signed by the node that wrote it. The
phone gets no blobs and no version list from ahto; a picture it shows is the RFC 0060 picture JSON the app sent
as an item, unchanged by this RFC.

## Security and privacy

- **Who can read an artifact.** On the writing gateway: any caller with `read` within the grant's project scope.
  On another gateway: only a member of a network the project is shared with (`shared_with`, RFC 0056), only after
  the op passed the receipt checks, and only for callers whose grant covers the project there. Nothing about an
  artifact is readable by a stranger, a peer that was removed (their later ops are refused as RFC 0059 removal
  does for every op), or a public visitor.
- **`private`.** `artifact.create` may set `private: true`. A private artifact's ops and blobs never leave the
  node, the same way a v1 op never does; setting it later is an `artifact.private` op that stops future
  sync but cannot recall what a peer already holds, and the UI says so. (A recall is not promised.)
- **`never_share` (RFC 0061).** The check is asked before any artifact op or blob leaves the node, with the one
  share rule of RFC 0056 step 10: an artifact whose project's root task is linked to a barred repository is not
  offered, not announced, and its blob requests are answered `not_here` (no hint that it exists). On receipt a
  barred artifact is refused as for tasks. A picture's text cannot be searched for repository names (it is free
  text), so the project link is the rule, and the open edge is stated: a person can type a private name into a
  comment; the share list stops projects, not words. Barred names are never put in a refusal or a log line.
- **Public and demo gateways refuse artifacts.** A gateway that is `public` or has `protocol.allow_remote` with
  sign-in off joins neither lane (RFC 0049 B4) and does not list `ArtifactService` in its visitor path: every
  `artifact.*` rpc is added to `barredCall` for anonymous callers (RFC 0061's visitor path), so a visitor gets
  `permission_denied` for each, and the demo has no artifact data to show (it holds none, and the blob store is
  not mounted there). A test enumerates the service's rpcs and fails if one is reachable without sign-in.
- **Hostile peers.** A member can sign anything the checks allow. The limits above bound ops, blobs, count and
  bytes per project; a blob is verified by hash before it is stored; a peer that serves a wrong blob is counted
  and cut off by the per-peer limiter; no blob is ever executed, decoded or rendered by ahto (code and site blobs included); its `media_type` is the
  signed one, not sniffed. A comment's text is data and is never rendered as markup by ahto.
- **Secrets.** Blobs and comments are user content and may hold secrets by accident. They are not logged, not
  put in the audit journal beyond the op id and size, and not part of any snapshot ahto shares with an agent
  (the MCP tools return text up to a bound, never the blob bytes by default).
- **Removing a person.** A removed member's earlier ops stay in the log (history is not rewritten); their later
  ops are refused. A project may be unshared; peers keep what they hold, as for tasks.

## Phases

Each phase is one PR, reviewed before the next starts, with the benchmarks and profiles the repository's worker
rules ask for. Hot paths: the op log append and the receipt check (phase 1, 5), the blob write and the
range read (phase 4, 6). Estimates are for one worker, with tests and docs included; "lines" are hand-written,
not generated code.

| Phase | PR | Files | Lines | Tests | Days |
|---|---|---|---|---|---|
| 1 | **Shared op log and the scope field.** Move the op log, hash and receipt checks that tasks use into one shared piece; op hash v3 with `scope` (follows RFC 0056's phase that builds v3; if that has not landed, this builds v3 for both). Task ids unchanged. | 8 | 600 | 12 | 3 |
| 2 | **Local ArtifactService.** Op kinds (revision 1: all kinds of the closed list, with the code and site bodies, schema and bound checks for approve, role, cosign, migrate floor, and the reserved-kind refusal), view tables, `artifact.proto`, create, version, comment, resolve, remove, retitle, get, list; limits; the grant; the public refusal; generated REST, MCP and SDK | 15 | 1,500 | 30 | 6 |
| 3 | **WatchArtifacts.** The stream, filters, resume, buffer rule | 5 | 350 | 8 | 1.5 |
| 4 | **Local blobs.** Blob store, `PutBlob`, `GetBlob`, media allowlist (revision 1: code and site types, always served as attachment), bounds, retention sweep | 9 | 800 | 18 | 3.5 |
| 5 | **Lane 1 sync of artifact ops.** Artifact scopes in the cursor and heads exchange, share rule, never-share, unknown-kind skip, the cosign hold (revision 1); needs RFC 0056's sync | 7 | 650 | 17 | 3.5 |
| 6 | **Lane 2 blob fetch between peers.** Ranges, verify, per-peer limit, lazy and prefetch, soak under `-race` | 8 | 800 | 14 | 4 |
| 7 | **Import and polish.** One-time import of v1 artifacts, `ahto doctor` check, MCP image content, docs, `.env.example` | 7 | 400 | 8 | 2 |
| 8 | **Shared state (revision 1).** `artifact.state` fold (path ops, last change wins per field), the 4 MiB live-state cap, state in `WatchArtifacts`; builds after phase 3 | 5 | 450 | 12 | 2 |
| | **Total** | about 64 | about 5,550 | about 119 | about 25.5 (30 with review rounds) |

Phases 1 to 4 and 8 make a single gateway useful and need no peer. Phases 5 and 6 are blocked until RFC 0056's sync
phase has merged; the order lets Term start against phase 2 and 3 while sync is built.

```mermaid
flowchart LR
  P1[1 op log + scope] --> P2[2 service]
  P2 --> P3[3 watch]
  P2 --> P4[4 local blobs]
  P4 --> P6[6 blob fetch]
  P1 --> P5[5 op sync]
  R56[RFC 0056 sync] --> P5
  P5 --> P6
  P3 --> P8[8 shared state]
  P3 --> P7[7 import]
  P6 --> P7
```

## Tests

Grouped, per phase, on the build host when heavy; the Mac runs only quick `-run` tests.

- **Hash and scope (1).** A task op's v3 id is byte-identical to RFC 0056's test vector; an `artifact:` op's id
  differs when the artifact id, the network or the author changes; a v1 op is refused on import into a network;
  `bad_scope` for a kind in the wrong scope; a task id with `:` fails the build test.
- **Service (2).** Create, two concurrent versions give two heads, a `code` body with a bad `lang`, more than 16 `asks`, a
  64 KiB-plus inline source or a 65th site file is refused, an unknown kind is `unknown_op_kind` and `artifact.effect` and
  `artifact.lease` are `reserved_kind` (never stored, never sent), approve, role, cosign and migrate_floor bodies are
  checked for schema, bounds and signer only (a role op with an out-of-list role is refused; ahto does not fold roles), a comment on a missing element is refused,
  resolve is last-write-wins, remove hides but keeps; every limit refusal; a repeat with the same key says
  `replayed`; a caller without `tasks.write` is denied and a `read` caller reads; the visitor test over every
  rpc; an RFC 0060 picture with a bad checker result is refused.
- **Watch (3).** From-now, from `after_hlc`, filters, a peer's op appears after apply and a refused op does not,
  a slow reader is cut and resumes with no gap and no repeat, goroutines return to baseline.
- **Blobs (4).** A `code` or site blob (wasm, javascript, html, css) is served only with `Content-Disposition: attachment`
  and `nosniff` on every route, and no route renders a site manifest; `image/svg+xml` is still refused. Hash mismatch and size mismatch refused and cleaned up, partial write on crash leaves nothing
  named, allowlist, per-project cap, retention sweep removes only the unreferenced after the grace period.
- **Cosign hold (5).** An agent-signed `artifact.version` is not sent to another peer until an `artifact.cosign`
  for it, signed by a person's key, exists; a cosign signed by an agent credential does not release it; a
  person-signed version needs no cosign; the version and its cosign then travel and converge.
- **State (8).** Last change wins per field in any arrival order; a state op over 256 path ops or 64 KiB is refused;
  past 4 MiB of live state a growing op is refused `state_full` while a `delete` still passes; the cap is counted
  from the folded state, not the log.
- **Sync (5).** Two gateways in a test network converge on the same heads in any arrival order; a replay changes
  nothing; a private artifact and a barred project never leave (the peer receives nothing and learns nothing); an author
  who writes a private artifact op between two shared ops still has the second shared op accepted (no chain gap);
  an older peer skips the unknown kinds; a removed member's op is refused.
- **Blob fetch (6).** Fetch from the origin and from a third peer; a peer serving wrong bytes is cut off; a soak
  of 1,000 blobs under `-race` shows goroutines back to baseline and a flat heap after GC; pprof heap and CPU
  before and after in the PR.
- **Import (7).** Importing twice writes once; a v1 artifact becomes one create, its versions and comments in
  order; the original ids are traceable.
- Benchmarks (existing op-append and receipt benches, ns/op, B/op, allocs/op against main) in phases 1 and 5;
  blob throughput (MiB/s) in 4 and 6. No `[]byte` to string copy on the blob path: bytes are streamed from the
  request to the temporary file through one reused buffer, and hashed on the way.

## Term's side

Not decided here; Term's own design owns it. What ahto assumes Term does:

- Writes through `ArtifactService` instead of its local store once the gateway holds the log, and keeps its
  local store as a cache rebuilt from `WatchArtifacts` (resume with the last `hlc`).
- Chooses which head is approved, and records approval, roles and shadow replay as ops (`artifact.approve`,
  `artifact.role`, since revision 1). When it needs another op kind, it asks for it to be added to the closed list
  above (a one-line PR with its body schema and tests).
- Runs code and sites in its own sandbox; folds `artifact.role` ops; runs a version only if its co-signer holds Edit.
- Decodes and renders images (ahto does not), bounds image dimensions and memory, and shows "unavailable here"
  for a blob that is `not_here`.
- Runs the one-time import on first share, and offers the `private` switch.
- Maps its comment feature to `artifact.comment`, including a phone comment it accepted (`via: phone`).
- Hosts no second copy of the sharing rules: the project's `shared_with` and the never-share list are ahto's.

## Not decided here

- Approval, two heads' semantics, roles and shadow replay (Term). Ahto carries their ops and checks only schema, bounds and signer.
- Live collaborative editing of a picture inside one version (versions are immutable here).
- A browser or phone peer that holds the log. A public artifact page.
- Search over comments and picture text (the source index does not include artifacts).

## Open questions for the owner (answered 2026-12-20; see "Decided" below)

1. **Which grant writes an artifact?**
   (a) Reuse `tasks.write`: no new bit, a project's writers are the same people. (b) A new `artifacts.write` (bit
   7): a reviewer can comment without editing tasks, one more grant to explain. (c) Two new grants,
   `artifacts.write` and `artifacts.comment`. **Recommend (a)** now; revisit if Term's roles need ahto to
   enforce the split, because a grant added later is additive (bit 7 stays reserved).
2. **What is the sharing unit?**
   (a) The project: all its artifacts share when the project does, with a per-artifact `private` switch. (b) The
   artifact: each is shared on its own. (c) Both, with a project default. **Recommend (a)**: one rule that matches
   tasks and the never-share link check, and `private` covers the exception.
3. **How big may blobs be?**
   (a) 8 MiB per blob and 256 MiB per project, as above. (b) 32 MiB and 1 GiB, for screenshots and recordings.
   (c) Only inline pictures, no images, in the first release. **Recommend (a)**: it covers a screenshot or
   photograph, keeps a mobile-data peer fetch short, and is a setting that can be raised later.
4. **Build order against RFC 0056.**
   (a) Build phases 1 to 4 now (one gateway, Term on one Mac gets the service and the stream), then sync after
   RFC 0056's sync merges. (b) Wait for RFC 0056's sync and build all seven in one run. (c) Build artifacts' own
   sync first and let tasks follow. **Recommend (a)**: it unblocks Term's design immediately and the scope field
   is shared code either way; (c) would build RFC 0056's transport twice.

## Decided (2026-12-20, owner)

The owner answered the four questions in one Ahto Term ask on 2026-12-20:

1. **Grant:** `tasks.write` writes artifacts and `read` reads them, as recommended. No new grant bit; bit 7 stays
   reserved in case Term's roles later need ahto to enforce a comment-only role.
2. **Sharing unit:** the project, with a per-artifact `private` switch (`artifact.create`'s `private` and the
   `artifact.private` kind), as recommended.
3. **Blob size:** 32 MiB per blob and 1 GiB per project, not the 8 MiB and 256 MiB first recommended, to fit
   screen recordings. Both stay settings. The table under "Blobs (lane 2)" now reads these values. A 32 MiB blob
   on a relayed link is half of a circuit's 64 MiB data limit, so phase 6 fetches a blob in ranges, resumes a
   cut range from where it stopped, and prefers a direct connection. A fetch over a relay that would pass the
   circuit's limit asks the next peer instead. Phase 6's tests add a 32 MiB fetch over a relay circuit.
4. **Build order:** phases 1 to 4 now, for one gateway, so Term on one Mac gets the service, the stream and
   images. Phases 5 and 6 follow RFC 0056's sync.

Next: phase 1 (the shared op log and the scope field) as the first code PR.

## Revision 1 (2026-12-20): Ahto Term's code artifacts, shared state and phase-2 kinds

Asked 2026-12-20, after the decisions above: Ahto Term's artifact design (its RFC 0021) has code artifacts, site
artifacts and a shared state log, and its phase 2 needs a few more op kinds. The first version of this RFC allowed
only picture and image artifacts and left the rest to "a small PR". This revision folds Term's list in. The kind
table, limits, media types, phases and tests above are edited in place and marked "revision 1". Design only.

### What is added

| Kind | Body and bounds | Built in phase |
|---|---|---|
| `artifact.create` | `kind` is `picture`, `image` or `code`; `title` at most 200 bytes | 2 |
| `artifact.version`, `code` body | `lang` (`wasm` or `js`); the module as a blob (`sha256`, `bytes`, `media_type`) or the script `source` inline (UTF-8, up to 64 KiB, otherwise a blob); `contract` (u32) it implements; `asks` (grant names it requests, at most 16, each at most 64 bytes); `view_kind` (`document`, `table`, `chart`, `controls`, `layout`, `canvas` or `site`) | 2 (blobs in 4) |
| `artifact.version`, `site` body | `site`: `entry` (path) and `files`, at most 64 of `{path (at most 256 bytes, checked), blob {sha256, bytes, media_type}}` | 2 (blobs in 4) |
| `artifact.state` | `version` (the head it was written against), `ops` at most 256, each `{path, set or delete}`, path at most 256 bytes, body at most 64 KiB | 8 |
| `artifact.approve`, `artifact.role`, `artifact.cosign`, `artifact.migrate_floor` | as in the kind table | 2 (cosign hold in 5) |
| `artifact.effect`, `artifact.lease` | reserved, refused | 2 (the refusal) |

Rules for the code body:

- A code version has exactly one of `source` or a blob for its module; both or neither is `bad_code`. The inline
  source counts toward the 64 KiB op body, so in practice an inline script over about 60 KiB is `too_large`: use a
  blob.
- Site files are all blobs. They count against the blobs-per-artifact and per-project limits.
- `path` in a site is checked as a relative path: no empty part, no `.` or `..`, no leading `/`, no NUL or
  backslash, at most 256 bytes, no duplicates in one manifest. `entry` must be one of the files.
- `view_kind` and `lang` are closed lists. `asks` and `contract` are stored and shown, never acted on: ahto grants
  nothing from them.

### Shared state

`artifact.state` is a log of field changes for a code artifact. Each op carries up to 256 path operations and at
most 64 KiB. A path is a dotted name of at most 256 bytes. Last change wins per field (ADR 0014, ordered by HLC
then op id, as `artifact.resolve`). The folded state is a view, rebuilt from ops. Deleting a path deletes the
subtree below it for readers; a later set under it recreates it.

**Cap (proposed): 4 MiB of live state per artifact.** Live state is the sum of each live path's bytes plus its JSON
value's bytes in the folded view, not the log size. An op that would take the folded state past 4 MiB is refused
whole with `state_full`; nothing of it is applied. Ops that only delete or shrink are always accepted, so a
full artifact can be freed. The cap is the setting `artifacts.limits.state_bytes`, with its line in `.env.example`.
Why 4 MiB: it is 64 full ops, enough for documents and tables Term keeps as state, and small enough to send to a
joining peer in one pass; the log itself is bounded by the project's retention, not by this cap.

### Media types and serving

- Code blobs: `application/wasm` (a module) and `text/javascript` (a script).
- Site files keep their own type: `text/html`, `text/css`, `text/javascript` and the image types already on the
  list (`image/png`, `image/jpeg`, `image/webp`, `image/gif`). `image/svg+xml` stays refused because it can carry
  script; Term's `image/*` is therefore read as the raster list.
- Code and site blobs are only served as `Content-Disposition: attachment` with `X-Content-Type-Options:
  nosniff` and `Content-Security-Policy: sandbox`, never inline, never as text/javascript or text/html from the gateway's origin. No gateway route
  renders a site manifest, stitches its files together or serves them under one path. Term fetches the blobs and
  shows the site in its own sandbox.
- ahto stores and moves code. It does not run it, decode a module, parse a script or render HTML. ADR 0094's
  allowlist text is updated to match (same PR).

### Who enforces co-signing and approval

Both sides, with different jobs.

- **ahto, as the transport.** It does not send an agent-signed `artifact.version` to another peer (offer,
  announce, sync or blob request) until an `artifact.cosign` for that version exists whose signer is a person's key.
  It tells an agent credential from a person by the signer's registered kind (RFC 0014 identity, RFC 0047 grants),
  with no role logic: any person's key releases the version. The version stays local and readable on its own
  gateway; its blobs are not wanted by peers until it is released. A person-signed version needs no cosign.
- **Term.** It owns roles. It folds `artifact.role` ops and runs a version only if its co-signer holds Edit.
  A cosign by a person without Edit travels (ahto cannot tell) and Term ignores it.
- **`approve`, `role`, `migrate_floor`.** ahto checks only the body schema, the bounds and that the signer is a
  member allowed to write (`tasks.write`, scoped by RFC 0058). It does not read a verdict, fold a role or compare a
  contract floor. Their meaning is Term's, and ahto says so plainly in the tool descriptions.
- Receiving side: a receiving gateway applies a received agent-signed version as it does any op; whether to run it
  is Term's decision, on the cosign. Holding it on receipt as well is left as an open follow-up.

### Sizes and phases

Most of the work lands in phase 2 (kinds and bodies), phase 4 (code and site types and the serving rule), phase 5
(the cosign hold) and a new phase 8 (shared state). Estimates change from about 21 days (25 with review) to about
25.5 days (30 with review): phase 2 from 5 to 6 days, phase 4 from 3 to 3.5, phase 5 from 2.5 to 3.5, and phase 8
adds 2. Totals are in the phase table above. Phases 1 to 4 and 8 still need no peer.

### Tests added

In the Tests section above: an agent-signed version held until a person's cosign (Cosign hold, 5); code and site
blobs served as attachment with `nosniff` (Blobs, 4); the state cap (State, 8); unknown and reserved kinds
refused (Service, 2).

### Not decided here

- Receive-side holding of an agent-signed version without a cosign.
- A `code` kind in the phone's view: the phone still gets no artifact feed.
- Term's phase 3 kinds (`effect`, `lease`): named and refused until Term's design is accepted and a later revision
  adds their bodies.

## Phase 2 built in part (2026-12-21): the store

Diagram: art-42f55aa060d7b23481b5

Built: every kind of the closed list as one `Store.WriteArtifactOp` on the task op log (migration 00023 drops the
CHECK on `task_ops.kind` and adds the artifact views), the body schemas and bounds, the limits with their stable
codes, the private chain, the check of a received op (`checkArtifactOp`), reads, and a rebuild from the log.
Deferred to the next PR: `artifact.proto` with REST and MCP, the grants (`tasks.write` writes, `read` reads) and
the public and demo refusal, the `artifacts.limits` settings with their `.env.example` lines, and the SDKs.
`artifact.state` stays phase 8 and is refused `not_built`; `effect` and `lease` are refused `reserved_kind`.

Two limits of this PR, both for phase 5 to close. Shared ops are signed with the network "local" because
`Options.Network` is not wired to a real network yet, so they cannot travel; phase 5 sets the real network and
re-issues the "local" ops under it. An artifact switched from private to shared has its switch on the local chain,
so peers never see that switch or the artifact's `create`; phase 5 must re-issue the artifact's state (create,
versions, comments) when it is shared.

## Phase 2 built, second half (2026-12-21): the API

Diagram: art-42f55aa060d7b23481b5

Built: `proto/ahto/artifact/v1/artifact.proto` with `ArtifactService`: one rpc per op kind (create, retitle,
private, remove, add version, add comment, resolve, approve, cosign, role, migrate floor) and the reads (list and
get artifacts, list versions, comments and ops), each with its `needs` option, its REST route and paging by ADR
0004. Writes need `tasks.write` and reads `read`; a test walks every rpc of the service for both, and one more
for the refusal of a public gateway. REST, MCP (`artifact_*` tools, text only) and the SDKs come from the one
generation. Decided here: the first PR of phase 2 named a response per rpc, so each write answers its own
`<Rpc>Response` holding the op; `AddVersion` takes the picture as a JSON object and the checker of RFC 0060 runs on it.
Not done: `PutBlob`, `GetBlob` and the MCP image content wait for phase 4 (there is no blob store, so no bytes to
return); `WatchArtifacts` is phase 3; the `artifacts.limits` settings stay at the defaults; a grant scoped to a
repository never covers artifacts (`scopedForTask` returns nothing for the `ahto.artifact.v1` package, so a task id
put in `id` does not pass), so only a network-wide `tasks.write` writes; a gateway that allows remote callers with sign-in off keeps the write-token rule of every
other write and has no artifact refusal of its own, which phase 7 may add.

## Phase 3 built (2026-12-21): WatchArtifacts

Diagram: art-42f55aa060d7b23481b5

Built: `WatchArtifacts` (`project`, `artifact`, `after_hlc`, `kinds`; read grant; REST `GET /v1/artifacts/watch`, MCP
`artifact_watch_artifacts`, SDKs from the one generation; refused on a public gateway). Read from `WatchTasks`, as
the RFC asked: it has no buffer and no cut, it follows `task_ops` by rowid after one `changed` signal, so there
was nothing to copy. Decided: one fan-out, not two (`Store.follow`, which `Watch` now calls too); the stream keeps
no per-watcher buffer, so a slow client costs the writers nothing, and two bounds with stable codes close it:
`cursor_too_old` (`FAILED_PRECONDITION`, more than 10,000 ops past the cursor; the log is not pruned, so this
bound is the "kept" window) and `watch_lagged` (`RESOURCE_EXHAUSTED`, more than 4,096 ops behind), the second
matching the RFC's `resource_exhausted` rule. Private artifacts: ops on the node-local chain go only to a caller
with an unscoped `tasks.write` (the role view of `WatchTasks`); other readers get the network chain. `WatchTasks`
no longer sends artifact ops (it sent every kind, so a private artifact's ops reached any task reader). Not done:
peer-received ops are streamed when phase 5 lands them (they are rows of the same log, so no change is expected);
state frames wait for phase 8.

Task history, export and `WatchTasks` carry task ops only (one shared condition, `taskOps` in `src/task/oplog.go`):
an artifact op, private or shared, is read through the artifact service, and an export of a node with artifacts
imports cleanly into a fresh store.

## Phase 4 built (2026-12-21): local blobs

Diagram: art-42f55aa060d7b23481b5

Built: `PutBlob` and `GetBlob` on `ArtifactService` (REST `POST /v1/artifacts/blobs`, `GET /v1/artifacts/blobs/{sha256}`,
MCP `artifact_put_blob` and `artifact_get_blob`, SDKs from the one generation); the blob store; the 32 MiB and 1 GiB
limits with their codes; the retention sweep; the MCP image part. Decided here:

- **One content-addressed store, reused.** The blobs are held in `src/cas` (write to a temporary name, hash on the way,
  `ErrMismatch` keeps nothing, rename into place), opened with no byte cap so it never evicts; it gained one method,
  `Remove`, for the sweep. The layout is `artifacts/cas/<xx>/<sha256>` beside the task store file, not the
  `artifacts/blobs/<xx>/<sha256>` this RFC sketched: that is the cas's own layout, and a second one would have
  been a second implementation of the same thing.
- **A chunked unary upload, not a stream.** The gateway has no client streaming on REST or MCP. `PutBlob` carries
  one chunk of at most 2 MiB (a base64 JSON body stays under the 4 MiB request limit) with the whole blob's hash
  and size; chunks append to a staging file at the offset the last answer gave, a repeated chunk answers where the
  upload stands, and the last chunk is hashed through the cas into place. A blob of one chunk goes straight from
  the request bytes to the cas with no staging file. A half upload is removed after a day or at a restart.
- **Per-project accounting needs a table.** Migration 00024 adds `artifact_blob_files` (project, sha256, bytes,
  media type, stored and idle times). It is not a view of the op log, so a rebuild leaves it alone. A project's
  bytes are the distinct hashes in it and in `artifact_blobs` (the version references #1929 counts); #1929's check
  at `AddVersion` is unchanged.
- **Half uploads count.** A staging file is named by project and hash, and the project's room check adds the bytes
  its other half uploads hold, so open uploads cannot pass the 1 GiB cap while they wait up to a day.
- **Retention.** A stored blob is live while a version of an artifact that is not removed names it. The sweep (at
  start and hourly, under the store's write lock so no version names a blob between the check and the delete) marks
  a blob idle, clears the mark when a version names it again, and drops it after 30 days; the file goes when no
  project holds the hash; the check and the remove run under the hash's upload lock, so a concurrent upload that found the file present is never left without it. For a removed artifact the grace is counted from the first sweep that saw it idle.
- **Media type and attachment.** `GetBlob` answers the signed media type (else the uploaded one), never sniffed. The
  REST answer carries `Content-Disposition: attachment`, `nosniff` and `Content-Security-Policy: sandbox` for every
  type, and the message says `disposition: "attachment"`; the answer is JSON, so a code or site blob is never a page.
- **MCP.** `artifact_get_artifact` of an image artifact adds the newest version's image as image content (raster
  only, at most 1 MiB); `artifact_get_blob` never sends bytes in text. The hook is one new gateway option,
  `MCPResult`.
- **Never logged.** `PutBlob` and `GetBlob` are `secret` tools (no replay store keeps an answer, the call log keeps no
  arguments or result) and the call log keeps nothing of `AddComment`, which stays replayable.

Not done: the `artifacts.limits` settings (the grace period among them) stay at the defaults; a version may still name
a blob the node does not hold (phase 5 and 6 fetch it); a blob a version names but no upload gave a row is not served;
sync, blob fetch between peers and their per-peer limit are phases 5 and 6.

## Private artifacts follow the same reader rule on every read (2026-12-21)

Diagram: art-4a28465cea049839260d

Every artifact read now applies the rule `WatchArtifacts` has: a caller outside the role view (no unscoped
`tasks.write`) sees what a peer would receive, so "private never leaves the node" holds for reads too. The store reads
take the caller's right to see private artifacts, set from the one role-view check the watch uses
(`Server.fullRoles`). For such a caller: `GetArtifact`, `ListVersions` and `ListComments` answer `NOT_FOUND` for a
private artifact; `ListArtifacts` omits it; `ListArtifactOps` lists the ops on the network chain only, the rule the
watch matches (the ops from before an artifact was made private, up to the one that made it private, stay; one with
none is `NOT_FOUND`), and so do `ListVersions`, `ListComments` and the counts and heads of `GetArtifact` and `ListArtifacts` (setting an artifact shared again does not put what it got while private on the chain, so those rows stay hidden); `GetBlob` answers `NOT_FOUND` unless a network-chain version of a non-private artifact names the blob (an upload no version names yet does not count; an index on `artifact_blobs.sha256`, migration 00025, keeps the check a seek). Study 0142.

A limited reader sees the title a peer holds: the title of the last create or retitle op on the network chain, since a title set while the artifact was private never left the node. Two things stay visible to that reader and are acceptable: the version number `n`, which counts the private-era versions by the author, and a parent id that names a version the reader cannot list. A network peer receives the same `n` and parents on the network chain, so the reader learns only that private-era versions exist, never their content.
