---
kind: study
number: 108
title: Recording co-sign approvals on the membership log without a gate
status: built
date: 2026-12-14
public: true
summary: "RFC 0050 step 2 records k-of-n holder approvals on the v2 log as three entry kinds (holder set, action, approve), each rule checked in apply. The guardian quorum count and majority rule become one shared helper. Nothing is blocked yet. The apply cost of an approval is the signature check, a refused one is free, and the existing apply, load and restore benchmarks did not move."
---

Links: PRD 0013, RFC 0050 (design, step 2), RFC 0014 (guardian quorum), RFC 0036 (specs), ADR 0008 (one binary), Study 0071.

# What was asked

Owner, 2026-12-12 and 2026-12-14: build step 2 of RFC 0050 only, record approvals by k of n holders' own signatures on the membership log, with no enforcement.

# What was found (origin/main bbd4dd46, 2026-12-14)

- No co-sign kind, option or reader existed. Kinds ended at 26 (`KindRekeyProof`); `ReaderVersion` was 8.
- The guardian quorum counted signers in `Quorum.complete` with a private loop, and its majority rule sat inline in `CheckGuardians`. Both are now `countIn` and `majority`, used by the holders too.
- `VerifyDomain` and `SignDomain` already check all three credential key types, so no new crypto.
- Duplicates left in place, not needed here: three more `ed25519.Verify` calls on guardian payloads (`signQuorum`, `signRekey`, `identity.Service.RekeyCA`) and `VerifyCert`'s bitmap check. `DomainDigest` allocates a hasher per call (existing).
- `state.live` was a list filter for quorums only; it is now the generic `liveAt` for both.

# What was decided

Three kinds behind reader 9, the rules in `apply`, a separate `Action` list with its own caps, the payload built once at open, a checkpoint trailer only when a holder set exists (so the pinned checkpoint bytes hold), no `KindApprovalUsed` (the gate's), no production writer (`maxReader` stays 7). The holder approval is carried by an admin-signed entry, like a guardian's signature.

# What was built

`src/p2p/cosign.go`, kinds in `logv2.go`, shared helpers in `quorum.go`, the checkpoint trailer, audit names, `atlas/specs/CoSign.tla`, tests in `src/p2p/cosign_test.go` and `BenchmarkApplyApproveV2`.

# Proof

Tests: approvals apply and count for Ed25519, P-256 and ML-DSA-65 holders; a non-holder, the requester, a duplicate person, a forged, wrong-domain, altered-payload, revoked, expired and old-set approval are refused; replay on a replica and a decoded checkpoint give identical state; the guardian count and majority rule are pinned through the shared helpers. The spec passes and each of three dropped rules breaks an invariant. Benchmark numbers are in the PR body.

# G3 rules added (2026-12-14)

Owner, 2026-12-14: apply study 0107's G3 rules to step 2 now, inside its kinds, no new field, with D = 60 s (class D) and 15 min (class W), floor 30 s, fail closed.

**Found (origin/main 91d2dc7d).** Step 2 already voided every open action on a new holder set, refused an approval after expiry or for a closed action, and counted distinct persons in any order. It had no way to cancel an action (`cancelQuorum` knew guardian requests and the rekey only) and a revoke of an approver did not touch an open action.

**Decided.** An action is complete at its k-th approval (`Times[k-1]`) and void means it leaves the open list. A cancel by an admin, a new holder set, or a revoke of a counted approver's credential or person within the window after completion voids it. Step 2 cannot tell class D from W, so apply uses the longest window (15 min), which only voids more. `KindApprovalUsed` is still step 3: the used-time window, per-class D, the executor wait, a liveness re-check of approvers at use, and a holder's or requester's cancel wait for it (RFC 0050, "Step 2, G3 rules added").

**Built.** `src/p2p/cosign.go` (constants, `Action.done`, `voidActions`, `cancelAction`), the `KindQuorumCancel` fallback in `quorum.go`, a call after each successful credential or person revoke in `snapshot.go`; `CoSign.tla` with `Cancel`, the void-on-revoke step and invariants `VoidedWithinWindow` and `CountIsOrderFree`.

**Proof.** Tests `TestCosignCancelIsFinal` and `TestCosignRevokeVoidsWithinWindow` fail on the head before this change (cancel refused as unknown id; a revoke left the action open) and pass after; `TestCosignHolderChangeVoids` and `TestCosignApproveOrderFree` pin properties that already held. Spec: `CoSign` 4,579,697 states and `CoSign.requesterholder` 2,664,395 states pass; with the void disabled `VoidedWithinWindow` is violated, so the invariant is not vacuous. Benchmarks (Apple M4 Pro, count 3, 0 B and 0 allocs where listed): `AuthorizeV2` main 47.7 to 48.8 ns, before 45.6 to 48.4 ns, after 46.9 to 48.1 ns, all 0 allocs; `ApplyApproveV2` ed25519 28.3 to 34.4 us before, 27.4 to 27.9 us after (320 B, 6 allocs both); p256 39 to 49 us before, 38.1 to 38.7 us after (1872 B, 33 allocs both); refused non-holder 92 ns before, 91.6 ns after, 0 allocs. Hot paths touched: the apply of cancel and revoke entries only (cold); `authorize` is not touched.

**Not proven.** No used entry exists, so "the use is void" is shown as "the action is gone"; the window end is tested on the state, since an entry's time may be at most 5 minutes ahead of the clock.
