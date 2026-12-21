# Artifacts

Artifacts (pictures, images, code and sites, with their versions and comments) are kept on the same signed
op log as tasks ([RFC 0066](../atlas/rfc/0066-artifacts-on-the-signed-log.md), [ADR 0094](../atlas/adr/0094-an-artifact-blob-is-wanted-because-a-signed-op-names-it.md)). There is no second store: an artifact op is a row of the task op log whose kind starts with `artifact.`
and whose scope is `artifact:<id>`.

**Status.** The store and the API are built: the op kinds, their checks and limits, the views, the private
chain, and `ArtifactService` over gRPC, REST and MCP. `WatchArtifacts` streams the applied ops (below). The blob store,
sync and the `artifacts.limits` settings come in the next changes (the limits are RFC 0066's defaults until then).

## The API

`ArtifactService` (`proto/ahto/artifact/v1/artifact.proto`, backend `artifact`) has one rpc per op kind, the same
over gRPC, REST (the route is in the table) and MCP (the tool is `artifact_` and the rpc in snake case, in the
`artifact` group: `/mcp?tools=artifact`). A write answers the op it wrote; for `AddVersion` and `AddComment` the
op's id is the id of the new version or comment. A write takes an `Idempotency-Key` like every other write.

| Rpc | Needs | REST |
|---|---|---|
| `CreateArtifact` | `tasks.write` | `POST /v1/artifacts` |
| `RetitleArtifact` | `tasks.write` | `PATCH /v1/artifacts/{id}` |
| `SetArtifactPrivate` | `tasks.write` | `POST /v1/artifacts/{id}/private` |
| `RemoveArtifact` | `tasks.write` | `DELETE /v1/artifacts/{id}` |
| `AddVersion` | `tasks.write` | `POST /v1/artifacts/{id}/versions` |
| `AddComment`, `ResolveComment` | `tasks.write` | `POST /v1/artifacts/{id}/comments`, `.../comments/{comment_id}/resolve` |
| `ApproveVersion`, `CosignVersion` | `tasks.write` | `POST /v1/artifacts/{id}/approvals`, `.../cosigns` |
| `SetArtifactRole`, `SetMigrateFloor` | `tasks.write` | `POST /v1/artifacts/{id}/roles`, `.../migrate-floor` |
| `ListArtifacts`, `GetArtifact` | `read` | `GET /v1/artifacts`, `GET /v1/artifacts/{id}` |
| `ListVersions`, `ListComments`, `ListArtifactOps` | `read` | `GET /v1/artifacts/{id}/versions`, `.../comments`, `.../ops` |
| `WatchArtifacts` | `read` | `GET /v1/artifacts/watch` (server-sent events) |

Reads that list are paged with `page_size` and `page_token` ([ADR 0004](../atlas/adr/0004-one-paging-rule-for-every-list-rpc.md));
artifacts come oldest first with their heads, versions and comments newest first, ops in log order (the only
place an approval, a role, a cosign or a floor can be read: ahto does not fold them). A write needs the
`tasks.write` grant and a read needs `read` (a write grant does not imply read); `docs/grants.md` lists both. A
grant scoped to a repository never covers artifacts (the check refuses them by package, whatever id the request holds): only a network-wide `tasks.write` writes. A public
gateway answers every artifact rpc `permission_denied` ("artifacts are the owner's own; this gateway is public").
There is no CLI command yet. The MCP tools return text only; the version of an image or a recording names its
blob by hash, and a tool returns a raster image as image content only once the blob store holds the bytes.

## Watching

`WatchArtifacts` (`project`, `artifact`, `after_hlc`, `kinds`) streams each artifact op as it is applied, one frame
per op (`{op}`, the same `ArtifactOp` the writes answer; never blob bytes). It is the fan-out of `WatchTasks`, not a
second one: both follow the op log by row, woken by the one change signal a write already sends, so a writer pays
nothing per watcher and nothing at all with no watcher. With no `after_hlc` it streams from now on; with one, the
ops after it first (log order), then the live ones, with no gap and no duplicate. `project` (a root task) or
`artifact` narrow it; `kinds` filters by kind. It needs `read`, and a public gateway refuses it like every artifact
rpc. `WatchTasks` no longer carries artifact ops.

Private artifacts: an op on the node-local chain is sent only to a caller with an unscoped `tasks.write` grant (the
owner's view, as for a role in the task watch); any other reader is sent what a peer would receive, which ends with
the op that made the artifact private.

Two stable refusals, both closing the stream: `cursor_too_old` (`FAILED_PRECONDITION`: more than 10,000 ops lie
after the cursor, so list again and watch from the newest hlc) and `watch_lagged` (`RESOURCE_EXHAUSTED`: the client
was more than 4,096 ops behind; resume from the last hlc it saw). A slow client holds its own stream only: the
backlog stays in the log, not in memory. The task watch has no buffer and no cut of its own; the bounds are
`WatchArtifacts`'s. MCP has the tool `artifact_watch_artifacts` like `task_watch_tasks`.

## Op kinds

| Kind | Body | Notes |
|---|---|---|
| `artifact.create` | `project` (a root task), `title` (at most 200 bytes), `kind` (`picture`, `image`, `code`), `private` | at most 500 artifacts per project |
| `artifact.version` | exactly one of `picture`, `blob`, `code`, `site`; `parents` (0 to 2 versions of the artifact); `note` | `n` is the author's next number, set by ahto; at most 1000 per artifact |
| `artifact.comment` | `version`, `element` (`node` or `edge`; an edge is `<from>-><to>`), `text` (1 to 1024 bytes), `reply_to`, `via` (`phone` with a `device_id`) | the element is checked against the stored picture; at most 5000 per artifact |
| `artifact.resolve` | `comment`, `resolved` | last change wins by clock reading |
| `artifact.retitle`, `artifact.private`, `artifact.remove` | `title`; `private`; none | remove is a tombstone: versions and comments stay |
| `artifact.approve`, `.role`, `.cosign`, `.migrate_floor` | as in the RFC | ahto checks schema and bounds and stores the op; it never folds a role or reads a verdict |
| `artifact.state` | | refused `not_built` until phase 8 |
| `artifact.effect`, `artifact.lease` | | refused `reserved_kind` |

Any other kind is refused `unknown_op_kind`.

## Limits and refusals

A refusal is a gRPC status whose message starts with a stable code: `too_large` (op body over 64 KiB, a title,
a comment, a blob over 32 MiB, inline source over 64 KiB), `bad_picture` (the one picture checker refused it),
`bad_media_type`, `bad_code`, `bad_site`, `bad_body`, `bad_version`, `bad_element`, `too_many_blobs` (200 per
artifact), `project_full` (1 GiB of blobs per project), `too_many_versions`, `too_many_comments`,
`too_many_artifacts`, `unknown_op_kind`, `reserved_kind`, `not_built`. The limit codes are `RESOURCE_EXHAUSTED`,
the others `INVALID_ARGUMENT`. A write that is refused leaves no op behind.

Media types allowed for a blob: `image/png`, `image/jpeg`, `image/webp`, `image/gif`, `video/mp4`,
`application/json`, and for code and sites `application/wasm`, `text/javascript`, `text/html`, `text/css`.
`image/svg+xml` is refused, because it can carry script. ahto stores references only (a hash, a size, a type);
it never decodes, runs or renders a blob or a script.

## Private artifacts

An artifact created with `private`, or after an `artifact.private` op, has its ops signed into a chain local to
the node (no network, its own `prev_hash` chain). They never enter the network chain, so the author's shared ops
chain to each other with no gap. The op that sets `private: true` is the last one on the network chain; what a
peer already holds stays.

## Not built yet

The blob store (`PutBlob`, `GetBlob`, the MCP image content), sync, `artifacts.limits`
settings, per-repository scoped grants for artifacts, and the check of the op body on import.
