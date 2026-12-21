# Artifacts

Artifacts (pictures, images, code and sites, with their versions and comments) are kept on the same signed
op log as tasks ([RFC 0066](../atlas/rfc/0066-artifacts-on-the-signed-log.md), [ADR 0094](../atlas/adr/0094-an-artifact-blob-is-wanted-because-a-signed-op-names-it.md)). There is no second store: an artifact op is a row of the task op log whose kind starts with `artifact.`
and whose scope is `artifact:<id>`.

**Status.** The store is built: the op kinds, their checks and limits, the views, and the private chain. The RPCs,
REST and MCP tools, the `tasks.write` and `read` grant checks, `WatchArtifacts` and the blob store come in the
next changes, so today there is no API or CLI for artifacts. This page grows with them.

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

Proto, REST and MCP surfaces and their grants, `WatchArtifacts`, the blob store, sync, `artifacts.limits`
settings, and the check of the op body on import.
