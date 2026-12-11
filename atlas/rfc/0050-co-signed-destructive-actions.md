---
kind: rfc
number: 50
title: Co-signed destructive actions
status: proposed
date: 2026-12-11
public: false
summary: "A destructive rpc on a members network (nine today) runs only after k approvers, distinct persons from a named approver set, have signed the exact request. It is one more kind of the guardian quorum of RFC 0014: the same request, sign, expire and cancel, k Ed25519, P-256 or ML-DSA signatures counted by the membership log, one new method option (needs_cosign, 51003), single use through the request record of RFC 0049. No new crypto. A group key by DKG (FROST or threshold BLS) is a later phase with stated triggers. No code until the owner approves this RFC."
---

# Co-signed destructive actions

PRD 0001 (sign-in only on members networks), PRD 0012 (applied once). Extends RFC 0014 (identity, guardians, the quorum), RFC 0049 (operation id and request key; ADR 0074), RFC 0036 (formal specs). One binary, no cgo (ADR 0008). Study 0071 holds the facts and the comparison. Status: proposed; no code until the owner approves.

## Asked (owner, 2026-12-11)

A destructive action on an ahto network is carried out by a peer only after several approvers co-sign it, so one compromised machine or one person alone cannot push it through. Distributed key generation, a group key held in shares, is to be considered as the basis.

## What exists (read 2026-12-11, main at b7f5ef21)

| Piece | State | Where |
|---|---|---|
| k-of-n Ed25519 quorum: request, sign, expire, cancel | built, for guardian change, rehearsal, CA rekey | `src/p2p/quorum.go`, `src/identity/guardians.go`, `cli/p2p_guardian.go`, `QuorumRequest` and `SignQuorumRequest` in `identity.proto` |
| The model | built | `atlas/specs/GuardianQuorum.tla` |
| The one call gate | built | `src/identity/authorize.go:45` |
| Method options | `needs` 51001, `long_lived` 51002, `tool` 51000 (MCP hint) | `proto/ahto/options/v1/options.proto`, `proto/ahto/base/v1/options.proto` |
| Applied-once record | proposed (RFC 0049) | `atlas/rfc/0049-...md` |

## Decision

1. **Phase 1 is scheme A of Study 0071: a new quorum kind, no new crypto.** DKG is not the base. Reasons: no one holds a key whole in A either; A records who approved; A works with passkeys and ML-DSA keys; it needs no online quorum; B and C need a new key type, a new spec, an unaudited Go library and a ceremony per membership change. Triggers for phase 2 are in "Phases".
2. **One option marks the rpc:** `bool needs_cosign = 51003` in `ahto.options.v1`. The gate lives in `Service.Authorize`, so every transport (REST, gRPC, MCP, WebSocket) is covered at once.
3. **The approvers are a named set per network** in the log, shaped like the guardians (keys, labels, k), with `CheckGuardians` rules, k >= 2 and distinct persons.
4. **An approval is for one operation:** it binds the method and the SHA-256 of the request, the network, the executing peer, and an expiry (at most 24 h). It is used once, recorded in the RFC 0049 request record.
5. **Log-applied actions are enforced by every node** inside `apply`; actions on one gateway's own files are enforced by that gateway.

## Design

### The rpcs

Marked in phase 1 (nine, Study 0071 section 1): class D `SourceService.RemoveRepository`, `FunctionService.Remove`, `TaskService.RemoveTask`, `IdentityService.Revoke`, `IdentityService.RevokeRole`; class W `IdentityService.SetNetworkPolicy`, `IdentityService.GrantRole` (admin or whole-network grants), `P2PService.AdmitMember`, `SettingsService.UpdateSettings` (guard keys). The three rpcs of class Q (`SetGuardians`, `StartRecoveryRehearsal`, `RekeyCA`) move onto the same request type without a change in behaviour. `TestCosignMarked` (in the style of `TestLongLivedStreamsMarked`) fails when a `NEED_ADMIN` rpc named Remove, Revoke, Delete, Drop or Destroy is neither marked nor on a named exception list. A small predicate per rpc says whether this request needs co-signing (GrantRole, UpdateSettings only).

### The request kind

`KindAction` joins `KindGuardians`, `KindRehearsal`, `KindRekey` in `quorumKinds`. Payload, in the style of `Quorum.Payload`: tag `ahto-act`, version, request id (hash of the opening entry), expiry, network, executor (peer id or empty), u16 length and the method name, the 32-byte digest of the request message in deterministic encoding. A guardian-style signer reads the fields from the payload and signs the payload it builds itself, never a digest handed over (`Guardian.SignQuorum` pattern). `QuorumRequest.Kind` gains `KIND_ACTION = 4`, and its `payload` bytes carry the method and digest so a client can show what is being approved. `maxOpen` (8) is counted separately for actions, so a flood of action requests cannot starve a guardian recovery (proposed: 16).

Opening: the admin's call to a marked rpc without an approval does not run. The gateway answers `FAILED_PRECONDITION` with reason `needs_cosign` and opens the request (an entry `KindAction`, authored by the caller), returning its id and the k needed. The caller, or anyone, runs the rpc again with the approval id once complete, or the CLI waits (`--wait`).

Signing: the existing `SignQuorumRequest` and `KindQuorumSign` entry, with the signer chosen from the approver set. Cancel: `CancelQuorumRequest`, by the requester, an admin or any approver (not for a guardian-opened rekey, as today).

### The approver set

Stored in the log beside `Guardians`: keys (Ed25519, P-256, ML-DSA-65 via `KeyType`), labels, k. Rules of `CheckGuardians` (1 to 32 keys, n/2 < k <= n) plus k >= 2 and a person check: the log maps each key to a person; two keys of one person count once; a revoked key counts for nothing. The first set is written by one admin at enabling (`ahto p2p approvers set`); every later change, including lowering k, adding or removing a key and turning the gate off, is itself an action request signed by k of the set in force, and each new key signs once to prove it holds its key (the guardian-change rule). Until a set exists the gate is off, and `GetNetworkPolicy` says so; the UI shows "no approvers: destructive actions run on one admin" until enabled. The guardians may be named as the approvers (a convenience, one set used twice) but are not by default: they are cold keys for recovery.

### Verification by a peer

1. Digest the request received. Find a completed approval for (method, digest, executor in {this peer, any}) in the snapshot.
2. Check k signers in force, distinct persons, not revoked at this snapshot, before expiry on the peer's clock (`WallSkew` as in `SignQuorum`).
3. Insert the approval id into the RFC 0049 request record as the key of this operation before acting; a second use is `operation_id_reused`. The record outlives the expiry (7 days against 24 h), also across a restart.
4. Act; the request record settles.

Offline: the log is replicated and hash-chained; a peer with the entries needs no one else. Restart: the snapshot is rebuilt from the log; the used-key record is stored. Fail closed: a peer that cannot show a log head at least as new as the approval's entry, or a valid lease where the call requires it (`Authorize`), refuses. For log-applied actions (Revoke, RevokeRole, SetNetworkPolicy, GrantRole, AdmitMember) the check is in `apply`: the entry names the approval, `apply` finds the signatures in the same log, and marks it used in the same entry (single use is a log fact). The log's minimum reader rises with the first marked entry, so a node too old to enforce it stops authorizing (the RFC 0047 rule).

### Surface

- **Proto:** `needs_cosign` option; `QuorumRequest.Kind = KIND_ACTION`; fields `method` and `request_digest` on `QuorumRequest` (output); `approval_id` on the marked requests as an optional header or field set by the SDK; `GetApprovers`, `SetApprovers` (itself an action request). REST under `/v1/identity/approvers` and `/v1/identity/approvals`. No parallel `Approve` rpc: `SignQuorumRequest` is the one signing call.
- **CLI:** `ahto approvals list`, `ahto approvals show <id>` (prints method, the request in plain words, the digest, who signed), `ahto approvals sign <id>` (reuses `p2pGuardianSign`'s signing code, `--print` and `--signature` for offline keys), `ahto approvals cancel <id>`; a marked command prints "needs 2 of 3 approvers: id ..." and with `--wait` runs when complete. `ahto p2p approvers list|set`.
- **UI:** an Approvals page: pending requests with the action in words, the target, who asked, who signed, time left; Approve (a passkey touch) and Decline. Built in the UI task, not by hand here; the design is the owner's to review before it.
- **Phone:** there is no separate mobile app in the repository; the phone is the web app signed in with a passkey (RFC 0047, "Phone sign-in"). The approval signature is a WebAuthn assertion whose challenge is the payload digest; the log verifies it as a P-256 signature, as sign-in is verified. Push notification of a pending approval is a follow-up (needs a channel the repo does not have). The phone holds a key, not a share, which is why A suits it.
- **SDK, MCP:** the idempotency interceptor of RFC 0049 carries the `approval_id`; an agent over MCP gets `needs_cosign` as the error reason and the request id, and may never sign (an MCP client holds no approver key).

### Sequence

```mermaid
sequenceDiagram
    participant R as Requester (admin)
    participant G as Gateway (peer)
    participant L as Membership log (Raft)
    participant A1 as Approver 1
    participant A2 as Approver 2
    R->>G: RemoveRepository(repo)
    G->>G: Authorize: NEED_ADMIN ok, needs_cosign, no approval
    G->>L: KindAction (method, request digest, executor, expiry)
    G-->>R: FAILED_PRECONDITION needs_cosign, request id, k = 2
    A1->>G: ahto approvals show id
    G-->>A1: the action in words, digest
    A1->>L: SignQuorumRequest (signature over payload)
    A2->>L: SignQuorumRequest (signature over payload)
    L->>L: k distinct persons signed: request complete
    R->>G: RemoveRepository(repo) with approval id
    G->>G: digest matches, k signers in force, not expired
    G->>G: request record: approval id used once
    G->>G: act (repository removed)
    G-->>R: ok
    R->>G: same call again (replay)
    G-->>R: operation_id_reused, nothing runs
```

## Threat model

| Threat | What stops it | What does not |
|---|---|---|
| A compromised admin session or caller | the action needs k approvers' signatures over the exact request; a different request has a different digest | an approver who signs without reading: the UI and CLI show the action in words and the digest; a person can still approve badly |
| A compromised approver (one key) | k >= 2 and distinct persons; its key is replaced by a set change; it can sign only requests that exist, and only before they expire | a request the attacker opens and a second compromised approver signs |
| k-1 colluding or compromised | `n/2 < k` (any two quorums share a member); k-1 cannot complete; two attackers in a k = 2 set can: choose k by the damage | k colluding approvers: no scheme prevents it; the log keeps every signature, so it is attributable |
| Compromised target machine | for log-applied actions every node refuses an entry without the approvals; the machine cannot make others accept it | root on the machine that owns the files: it can delete its own lake without asking anyone. Out of scope, said in the docs |
| Replay | the payload binds method, digest, network, executor and expiry; single use in the request record (and in the log for log-applied actions); the record outlives the expiry; a key from another network is refused by the network field | a clock far off: `WallSkew` bounds it; expiry is checked on the peer's clock |
| Downgrade to a non-co-signed path | the gate is in `Authorize`, one call path for every transport; `TestCosignMarked` lists the rpcs; turning the gate off or lowering k is itself an action request; the minimum reader rises so old nodes stop authorizing | the CLI-only commands of Study 0071 1.5 (`storage gc`, local file edits) until each gets an rpc; a node on an old binary is refused by the reader rule; a loopback gateway with sign-in off has no gate at all (PRD 0001) |
| Offline approvers | the request stays open to the expiry; signatures arrive when people do; cold keys sign with `--print` | an emergency that cannot wait: a break-glass path is not in phase 1 (open question); the guardian recovery stays |
| Lost key | a set change signed by k others replaces it; the lost key's signatures on open requests still count until the set changes, and a set change voids every open request (as `signQuorum` does today) | below k keys left: the guardians' recovery (RFC 0014) is the way back |
| Approver set captured by an admin | the first set is an admin act; every later change needs the set in force | an admin who can enable before any set exists: they pick the first set; the set is announced in the audit log and the UI |
| Approver and requester are the same person | distinct persons rule; the requester's own signature counts once | one person with two persons' accounts: an identity matter outside this RFC |

## Phases

1. **Phase 1, the user-visible gate (this RFC):** the option, the set, `KindAction`, the gate, the CLI, the Approvals page, phone approval by passkey; `GuardianQuorum.tla` extended with `ActionApproval` (a kind, the single-use and distinct-person properties, a cfg that expects a replayed approval refused, and a cfg of the downgrade, per RFC 0036); docs. Chunks, each with grouped tests: (a) option, test and set in the log; (b) kind and verification; (c) gate in `Authorize`, single use through RFC 0049's record (depends on its build; until then a local used-set file under `atomicfile`); (d) CLI; (e) UI and phone; (f) spec.
2. **Phase 2, only on a trigger, a spike first:** a trigger is one of: a verifier outside the log needs one public key; more than 32 approvers; a decision to hide who approved; a public audit of a Go FROST or BLS library. Then FROST on Ed25519 (RFC 9591) if the key must stay Ed25519, threshold BLS if asynchronous signing matters more; the DKG messages go in signed log entries, not over an open transport. The request, payload and single-use rule stay; only the signature check changes. For C the owner's own Pedersen DKG code, licensed to ahto under Apache-2.0, is the starting point; it needs tests, signed messages and a pinned kyber tag before use.
3. **Why DKG is not first:** it changes the key and the ceremony, and the user sees nothing new; A gives the safety and the screen now.

## Open questions for the owner

1. Who approves by default: a new approver set (recommended) or the guardians?
2. k floor 2 and default 2 of 3, and an expiry of 24 h: right numbers?
3. Is hiding who approved ever wanted? If yes, B or C moves up.
4. Break-glass: is there a case where one admin may act alone after a delay (a time lock) while the approvers are away? Not in this RFC.
5. `storage gc` and the other CLI-only commands: give each an rpc, or leave them single-admin?
6. Phone push notification of a pending approval: wanted in phase 1, or later?
7. Local gateways with sign-in off have no gate: acceptable (PRD 0001)?

## Not proven

- No code, no build, no spec ran. The TLA+ model is described, not written.
- Passkey assertions as approval signatures and kyber in a `CGO_ENABLED=0` build are expected, not tried.
- A security read of this RFC by a second reader has not been done; the threat table is the author's.
- The 24 h expiry, the k floor and the open-request cap are proposals.

## Reuse and duplicates

Reuses: `Quorum`, `Payload`/`ParseQuorum` style, `signQuorum`, `cancelQuorum`, `Guardian.SignQuorum`, `SignQuorumRequest`, `p2pGuardianSign`, `CheckGuardians`, the `needs` and `long_lived` option pattern, `TestLongLivedStreamsMarked`, the RFC 0049 request record. Duplicates found are listed in Study 0071 section 6; phase 1 must call one signature-check helper instead of adding a fourth.
