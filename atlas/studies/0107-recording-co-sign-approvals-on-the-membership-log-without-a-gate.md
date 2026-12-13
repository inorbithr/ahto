---
kind: study
number: 107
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
