---
kind: study
number: 49
title: Check p2p access per sync stream and on voter changes
status: done
date: 2026-12-03
public: false
summary: "A sync stream is now checked against the node's allow rule when it opens, and an authority stream is checked against the voter set on every read and write, so neither waits for the next enforce or lease cut."
---

## What was asked

Two windows found by the DataOut TLA+ spec configurations (draft PR 430) were to be
tightened: when a peer's access is checked on a sync stream, and when an authority stream
ends after its peer leaves the voter set.

## What was found (2026-12-03)

- `handleSync` in `src/p2p/node.go` answered any stream from a connected peer. The allow
  rule lives in `cutIfDenied`, which `enforce` and the connect event call; a peer the log
  had just revoked kept getting the members log until `enforce` closed its connection.
- An authority stream was checked once, in `Layer.Accept` and `Layer.Dial`. `Layer.cut`
  ends streams of peers that are not voters, but its only caller is the lease loop, so a
  stream opened before a certificate removed its peer stayed open until the next cut.
- `LogV2.OnChange` holds one hook and the node already uses it, so the layer cannot add a
  second hook for the voter change without editing `src/p2p/snapshot.go`.

## What was decided and why

- `handleSync` calls `cutIfDenied` first and resets the stream when it returns true. No
  second allow check was written.
- The authority layer wraps each stream in a checked conn that asks `Layer.voter` before
  every read and write and after every read, and resets the stream when the peer is not a
  voter. This reuses the one voter check; `Layer.cut` stays as the sweep.
- Review follow-up (2026-12-03): the open-time check in `handleSync` left an exchange that
  was already running to finish after a revoke. The wrapper moved out of the authority
  package into `src/internal/peerconn`, one type taking a check function, and both streams
  use it: the authority layer with `Layer.voter`, `handleSync` with the policy allow rule.
  On the first denial the sync check runs `cutIfDenied` once (a `sync.Once`), so the peer
  is closed once, not on every write; the stream is reset by the wrapper.
- The DataOut model checks access per stream write and voters per use, as the code now
  does. `DataOut.revoke` and `DataOut.voter` expect to hold; against the earlier model both
  fail with `NoLogAfterRevoke` and `NoAuthAfterRemoval` violated.

## What was built

- `src/internal/peerconn/peerconn.go`: the shared checked stream.
- `src/p2p/node.go`: the open-time check and the wrapped stream in `handleSync`.
- `src/p2p/authority/transport.go`: the wrapper, used by `Accept` and `Dial`.
- `atlas/specs/DataOut.tla` and its configs, `docs/specs.md`, RFC 0036: the two windows are
  now kept properties.
- Tests: `TestSyncChecksAccessPerStream` (`src/p2p/members_test.go`) and
  `TestStreamEndsWithVoter` (`src/p2p/authority/transport_test.go`), each failing on the
  unfixed code, and `TestSyncStopsWhenRevokedMidExchange`, which revokes after the stream is
  open and fails with "a sent revoked b ... in the middle of a sync" without the wrapper.
