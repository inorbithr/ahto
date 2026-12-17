---
kind: adr
number: 88
title: A removal is cut on every node at the publish of the snapshot, and its receipt is kept in memory
status: accepted
date: 2026-12-16
public: false
summary: "A hook on the membership log wakes one goroutine per node, which reads the new entries and ends the removed person's sessions and open streams. The authority keeps the receipt in memory and the peers confirm over a signed stream that writes nothing to the log."
---

## Context

RFC 0059 (accepted by the owner, 2026-12-16) wants a removal to end a person's sessions and streams in about
a second. Found in the code on 2026-12-16: a session ended at its next call, an open stream at its next
message or the idle recheck (`DefaultRecheckEvery`, 30 s), and `LogV2.OnChange` held one hook, which the node
already used for its connection cut (study 0049).

## Decision

1. **`OnChange` is a list.** `OnChange(f)` adds a hook and returns the func that removes it. A node that follows
   another log removes its earlier hook. The publish loads one pointer to an immutable slice: no lock and no
   allocation on the publish.
2. **The hook only signals.** Each identity service wakes one goroutine, which reads the entries since its last
   pass with the existing `walkLog` and, for `KindSuspend` and `KindRevokePerson`, ends the person's sessions in one
   write (`store.endWhere`), calls the gateway's `Kick(person)` and the node's `Enforce`. A start reads from the log's end,
   so a restart cuts nothing twice. `KindRevokeCredential` ends the sessions of that credential and kicks its person.
3. **`Gateway.Kick(person)` is the recheck, run now.** Open rechecked streams register by person (one lock a
   stream, none a call); `Kick` runs the stream's own recheck and cancels the ones it refuses. No second check is
   written. Runs a caller dispatched are server streams, so the same call cuts them; there is no run registry.
4. **The receipt is in memory** (256 per node, the oldest dropped). `GetRemoval` answers an older removal from
   the log alone (who, why, when, no peer steps). A receipt in the log or on disk would be one entry or file per
   removal for a fact that is only a receipt.
5. **The ack is a stream, not an entry.** `Proto(network, "removal")` carries 88 signed bytes (domain
   `ahto/removal-ack/v1\n`, the node key) from a peer the log names live; the authority keeps it for the receipt. It
   is on the relay's limited list. Today the identity services of the authority voters send and wait for acks;
   other peers cut on their own and are not waited for (follow-up).
6. **`DONE` is never said while a waited peer is silent.** The cap is 10 s; then `DONE_PARTIAL` lists the peers.
   Offline voters are listed and not waited for.
7. **`Revoke` answers instead of failing** over the hour's limit or for a final removal without approvals:
   `NEEDS_APPROVAL` with a holder set, `WAIT` without (retry_after is the full hour, an upper bound: the log keeps
   no per-entry ageing the service can read). `LiftSuspension` has a draft step (no signature returns the payload
   to sign) because the lift entry carries the holder's own signature, as `CheckpointLog` has a draft.
8. **A revoke of an already suspended person writes the final `KindRevokePerson`.** The first version wrote a second
   `KindSuspend`, which apply refused, so an admin could never finish a removal.

9. **A revoke that names a replaced admission cuts nothing (review of #1748, 2026-12-17).** `apply` takes such a
   revoke and leaves the new admission standing, so `cutNew` cuts for a `KindRevokePerson` only when
   `Snapshot.RevokeStands` says the person is gone or the named admission is the held one and no longer live. A
   stale revoke after a re-admission used to end a live person's sessions and streams (`TestStaleRevokeCutsNothing`).
   Known edge: a removal read only after the same person was admitted again cuts nothing, because the sessions of
   the old and the new admission are both keyed by the person.
10. **A receipt of a removal this node did not write ends with the node's own result.** Only the writing node
    claims the receipt (`Revoke` holds `Service.writing` until it has), so on another node `WatchRemoval` waited for
    the caller to leave. The cut now claims it with no peers to wait for and appends `DONE`. A foreign removal that
    lands while this node writes one of its own is left open until that write is done (not ended later).
11. **`Stream` state that `Close` reads is written under a lock.** `Recv` wrote `err`, `ownErr` and `items` and
    `Close` read them from another goroutine (a data race, `TestRemovalEndsSessionsAndStreamsAtOnce` under `-race`,
    2026-12-17). A mutex (`Stream.mu`) guards the three; `done` and `unsent` are read by one goroutine each.

## Consequences

Measured on one machine and one clock (tests `TestRemovalCutBound`, `TestRemovalAck`): commit to the stream cut on the
authority and the ack send are in the PR's Proof. A peer that is offline or cut off still serves the person on its old
snapshot until it syncs; the receipt lists it. Real hosts are part of the rehearsal, not of this change.
