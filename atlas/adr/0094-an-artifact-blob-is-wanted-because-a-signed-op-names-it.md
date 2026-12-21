---
kind: adr
number: 94
title: An artifact blob is wanted because a signed op names it; the op is its manifest
status: accepted
date: 2026-12-20
public: true
summary: "Lane 2 carries artifact blobs (images, recordings, large pictures) that people create, unlike the derived lake files ADR 0075 limits to publishers. A blob is named by its SHA-256, and the signed artifact.version op that names it, with its size and media type, is its only manifest. Any member whose op is accepted under the project's share rule makes the blob wanted. A blob is never decoded or run by ahto, is bounded at 32 MiB each and 1 GiB per project (owner, 2026-12-20), and stays off the network when its artifact is private."
---

## Context

RFC 0066 puts Ahto Term's artifacts on ahto's signed log. Text, comments and inline pictures are lane 1 ops. Images, screen recordings and pictures too big to inline need lane 2. Lane 2 today (RFC 0049, ADR 0075) carries only derived data, under a signed manifest that only publishers may write. Artifact blobs are different: a person creates them, and they exist nowhere else. The owner chose on 2026-12-20 that `tasks.write` writes artifacts, that the project is the sharing unit with a per-artifact `private` switch, and that a blob may be 32 MiB, with 1 GiB per project.

## Decision

1. **The op is the manifest.** An `artifact.version` op carries `{sha256, bytes, media_type}`. Its signature covers the name and the size, so a peer that serves other bytes, or more bytes, is refused and cut off. Lane 2 adds no second manifest for blobs.
2. **Wanted by lane 1's rule.** A blob is fetched when an accepted op names it and the op's project is shared with the node (RFC 0056's share rule and the never-share check). Any member with `tasks.write` may make a blob wanted. Publishers stay the only writers of derived data (ADR 0075 unchanged).
3. **Bounded and inert.** The limits are 32 MiB per blob and 1 GiB per project, both settings. The media types are on an allowlist: `image/png`, `image/jpeg`, `image/webp`, `image/gif`, `video/mp4` and `application/json`, and, for code and sites (RFC 0066 revision 1, 2026-12-20), `application/wasm`, `text/javascript`, `text/html` and `text/css`; there is no SVG. ahto never decodes, transcodes, runs or renders a blob. It serves the stored type with `nosniff`, always as `Content-Disposition: attachment`; code and site blobs are never served inline or same-origin as a page, and no route renders a site manifest. The viewer (Ahto Term) bounds playback and runs code in its own sandbox.
4. **Private stays home.** The ops and blobs of a private artifact never leave the node. A blob that only a private artifact names is never offered to a peer.
5. **Ranges over relays.** A 32 MiB blob is half of a relay circuit's 64 MiB limit (`relayCircuitBytes`), so a fetch runs in ranges. It resumes a cut range, prefers a direct connection, and asks the next peer before it would pass a circuit's limit.

## Alternatives

- **A publisher-signed blob manifest, as for lake files.** Rejected: the person who made the image is the only source, and a publisher round trip would add a role without adding trust that the signed op does not already give.
- **Inline blobs in lane 1 ops.** Rejected: a 32 MiB op would stall every peer's op stream, and the bytes would stay in the log forever.
- **Allow SVG.** Rejected: it can carry script. A diagram is an RFC 0060 picture that the viewer draws.
