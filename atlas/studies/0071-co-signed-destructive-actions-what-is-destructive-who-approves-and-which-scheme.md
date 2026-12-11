---
kind: study
number: 71
title: Co-signed destructive actions, what is destructive, who approves and which scheme
status: proposed
date: 2026-12-11
public: true
summary: "A destructive action on an ahto network should run on a peer only after several approvers co-sign it. Eleven rpcs qualify today (five destroy data or identity, six weaken a guard) and three already ride the guardian quorum. The k-of-n quorum of RFC 0014 supplies the request, sign, expire and cancel shape, but it holds raw Ed25519 keys only and has no person field, so the approver set, person binding, mixed-key signatures, a WebAuthn approval challenge and a used-approval record in the log are new work with a spec impact. FROST threshold Ed25519 and Pedersen DKG with threshold BLS give one group key, which nothing in ahto needs yet, at the cost of an online quorum, a new key type, a new spec and a library nobody has audited for this use. A security read of 2026-12-11 corrected the first draft; its findings are in RFC 0050."
---

Links: PRD 0001 (scope: sign-in only on members networks), PRD 0012 (a retried write is applied once), RFC 0014 (identity and the guardian quorum), RFC 0036 (formal specs), RFC 0049 (operation id and request key), ADR 0008 (one binary), ADR 0074 (two ids), RFC 0050 (the design this study feeds).

- Read at: origin/main b7f5ef21 (2026-12-11); the code claims were checked again against origin/main 0cd79797 for the security read of 2026-12-11 (RFC 0050 lists the findings). Read-only: no code changed, nothing run.
- Web sources were read on 2026-12-11; each is named where used.

## What was asked

A destructive action on an ahto network is carried out by a peer only after several approvers co-sign it, so one compromised machine or one person alone cannot push it through ("safe decentralized reviews"). Distributed key generation (a group key held in shares, so no machine ever holds it whole) is to be considered as the basis. This study answers: (a) what is destructive today and how an rpc is marked; (b) who approves and how k and n are set; (c) how a peer verifies before it acts; (d) three schemes compared; (e) a phased plan. RFC 0050 takes the decision.

## Short answer

- The shape exists. RFC 0014 built request, sign, expire and cancel for guardians: `QuorumRequest`, `SignQuorumRequest`, `CancelQuorumRequest`, the log kinds `KindGuardians`, `KindRehearsal`, `KindRekey`, and the spec `atlas/specs/GuardianQuorum.tla`. It is k separate Ed25519 signatures counted by the membership log, over a set of raw 32-byte Ed25519 keys with no person field (`src/p2p/quorum.go:117`, `:420`; `identity.proto:1069` says "only Ed25519 for now"). It gates three actions and no ordinary one.
- Eleven rpcs are worth gating (section 1). Three more already are.
- Option A (a new quorum kind, "action approval") needs no new cryptographic primitive, but it is not "no new crypto": the log holds credential keys of three types (Ed25519, P-256 passkeys, ML-DSA-65) with a person each (`KindCredential`, `VerifyKey`), and the quorum does not use them yet, so the approver set, the person rule, the signature helper over all three types, a WebAuthn approval challenge and a used-approval entry are new code and a spec extension. It records who approved. Options B and C add one group key and hide who signed, and need an online quorum, a second key type and a new spec. Nothing in ahto asks for a single group key today.
- "No machine holds the key whole" is true of A already: each approver holds only its own key, and nothing is ever assembled. Hiding who approved is not a trigger for B or C; it is a question for the owner (RFC 0050, open question 3).
- Recommendation: ship A (RFC 0050, phase 1). Move to B or C only on a stated trigger (section 5).

## 1. What "destructive" means in ahto today

(Added after the security read of 2026-12-11: `CreateInvite` is class W, section 1.2; the nine of the first draft are eleven.)

Sources: `proto/` and `cli/` on b7f5ef21. Every write rpc below is `NEED_ADMIN` (`proto/ahto/options/v1/options.proto`, `Need`), checked in one function, `authorize` (`src/identity/authorize.go:59`, reached by `Service.Authorize` at `:45` and `Service.Reauthorize` at `:52`), which `Gateway.Invoke` calls (`src/protocol/invoke.go:189`) for every transport (REST, gRPC, WebSocket, JSON-RPC, GraphQL, MQTT, MCP: all end in `Gateway.Invoke` or `Gateway.Call`, read 2026-12-11). `authorize` returns early in six cases, listed in RFC 0050 ("The gate"). Identity is on only on a members network; a gateway with sign-in off, loopback or open to the network with a write token (`invoke.go:79-92`), has no admin and no gate (PRD 0001, RFC 0014 "Scope", ADR 0071).

### 1.1 Destroys data or identity (class D, five rpcs)

| rpc | What it does | Reversible? |
|---|---|---|
| `SourceService.RemoveRepository` (`source.proto:304`, CLI `ahto repo rm`) | drops a repository from the lake; rows stay until `ahto storage gc` | until gc |
| `FunctionService.Remove` (`service.proto:51`) | removes a function, its files and its runs | no |
| `TaskService.RemoveTask` (`task.proto:126`, already `destructive: true`) | tombstones a task and its subtree | history keeps it |
| `IdentityService.Revoke` (`identity.proto:226`, CLI `ahto p2p revoke` for a node) | revokes a person, credential, workload or invite; ends their sessions on every node | log keeps it, access does not return by itself |
| `IdentityService.RevokeRole` (`identity.proto:214`) | takes grants back; may raise the minimum reader | re-grant |

### 1.2 Weakens a guard (class W, six rpcs)

| rpc | Why it counts |
|---|---|
| `IdentityService.SetNetworkPolicy` (`:244`) | changes network-wide rules (sign-in methods, session limits) |
| `IdentityService.GrantRole` (`:198`) | a grant of `network.admin` or a wide resource glob widens who may do all of this; the rest of GrantRole is routine |
| `IdentityService.CreateInvite` (`identity.proto:167`) and `P2PService.CreateInvite` (`p2p.proto:45`) | an invite may carry the admin role (`grantSet`, `src/identity/invites.go:113`, `roles.go:36`), so it widens who may do all of this by a route that never calls `GrantRole`; the predicate is the same as GrantRole's |
| `P2PService.AdmitMember` (`p2p.proto:77`, CLI `ahto p2p admit`) | adds a peer to the log: more machines in the trust set |
| `SettingsService.UpdateSettings` (`settings.proto:34`) | only for the keys that weaken a guard (`allow_remote`, denied rpcs, local roots, the write-token rule, ADR 0027); other keys stay single-admin |

A rule marks the rpc and the request decides: the option says "may need co-signing", a small per-rpc predicate (for GrantRole and CreateInvite: the role is admin or the resource is empty; for UpdateSettings: the key is on a guard list) says whether this request does. This is the only place the design needs code that reads a request.

### 1.3 Already co-signed by guardians (class Q, three rpcs)

`SetGuardians` (`:261`), `StartRecoveryRehearsal` (`:271`) and `RekeyCA` (`:325`): a request that k guardians sign. They stay as they are and become the first three kinds of the one machinery.

### 1.4 Looked at and left out

- `RestartGateway` (`settings.proto:49`): availability, not data; admin alone. Listed so the choice is visible.
- `RevokeSession` for another person's session: reversible by signing in; admin alone. `SignOut` is the caller's own.
- `ApproveProbe` / `RemoveProbe` (`debug.proto`): a person in the browser already approves a probe.
- `task.Import`, `AddRepository`, `SyncRepository`: add or overwrite by field with history (ADR 0014); hint `destructive: false`.
- Agent runs: cancelling a run is in review (RFC 0030, not on main); it destroys a run, not shared state.

### 1.5 A gap: destructive CLI commands with no rpc

`ahto storage gc` and `ahto storage compact/repair` (`cli/storage.go:33-52`) act on the lake files directly, with no rpc and no `Authorize`. `ahto p2p revoke` and `ahto p2p admit` sign with the CA key on the node. `ahto upgrade` replaces the binary. These need the owner's decision: either each gets an rpc that carries the option (gc is the one that makes `RemoveRepository` final), or it stays a local, single-admin act and the RFC says so. `gc` is the one worth an rpc.

### 1.6 The existing marker, and why it is not the one

`(ahto.base.v1.tool) = {destructive: ...}` (`proto/ahto/base/v1/options.proto`, field 51000) is an MCP hint with a guess when unset ("a write is destructive unless its name starts with Add or Sync", `src/protocol/mcp.go:416`). A hint a client may ignore, with a default that errs towards true, is not a gate. The gate takes its own option, like `long_lived` (`options.proto`, field 51002, checked by `TestLongLivedStreamsMarked`):

```proto
extend google.protobuf.MethodOptions {
  // The rpc needs the network's approvers to co-sign the exact request before the gateway
  // acts (RFC 0050). Only a members network enforces it.
  bool needs_cosign = 51003;
}
```

A test in the style of `TestLongLivedStreamsMarked` makes the list complete: every `NEED_ADMIN` rpc whose name starts with Remove, Revoke, Delete, Drop or Destroy either sets `needs_cosign` or is on a named exception list in the test. A new destructive rpc cannot be added unmarked by accident. The `destructive` hint and the new option may disagree only in the exception list.

## 2. Who approves, and how k and n are set

Facts: the guardians are raw 32-byte Ed25519 keys of a set held in the log, with no person field; `CheckGuardians` demands 1 to 32 distinct keys and `n/2 < k <= n`, so two quorums always share a member; a change of set needs k of the set in force and a signature from each new key (`quorum.go:117`, `:460`). The log does map a credential key (device key or passkey) to a person (`KindCredential`, `src/p2p/logv2.go:44`; `Snapshot.Credential`, `snapshot.go:325`) and has a signature check for Ed25519, P-256 and ML-DSA-65 (`VerifyKey`, `logv2.go:413`); the quorum uses neither. Guardians are recovery keys, often kept offline; a request lives up to 7 days (`MaxQuorumAge`).

Options:

1. Guardians approve. No new set. But guardians are meant to be rare and cold; asking them to approve a repository removal wears out the recovery path (RFC 0014 rehearses it for that reason).
2. Admins approve. Admins are the people the gate is meant to check; a stolen admin session would approve itself. Rejected as the only source.
3. A named approver set per network, same shape as the guardians but made of credential keys that already have a person in the log, with a threshold, stored in the log. A person's device key, passkey (P-256) or an offline key can be an approver. Chosen.

k and n: the rule of `CheckGuardians` read over persons, a floor of k >= 2, and at least k + 1 distinct persons in the set, so one person alone cannot approve and any one requester leaves k others. The approvers must be distinct persons: the log maps each key to a person, and two keys of one person count once (the first draft let an admin put every key on one person's devices; the security read caught it). The requester's person never counts toward k. These limits are checked by the log on every node.

Changing the set: a request like a guardian change (k of the set in force sign, each new key proves itself), except that it voids only the requests signed by a removed key (a guardian change voids every open request, `quorum.go:437-449`). The first set is not written by a session: it needs the CA key or k guardians (the first draft let one admin do it; that was a downgrade path). Turning the gate off or lowering k afterwards needs the current set, or k guardians after a log-visible delay (RFC 0050).

## 3. How a peer verifies before it acts

Today a guardian request is checked when the log applies the entries: `signQuorum` (`quorum.go:399`) verifies each signature against `Quorum.Payload(network)` (`:226`), and the payload carries the request id (the hash of the opening entry), the expiry and the network. A request lives in `Snapshot.Recovery().Open`; an expired one is dropped on the next entry (`live`, `:368`).

For an action approval the payload binds, in one tagged, length-prefixed encoding like `Payload`:

- a new tag (`ahto-act`) and version, so no signature counts for another kind;
- the request id (hash of the opening entry);
- the network and the executing peer id, or "any peer" for a log-applied action;
- the rpc's full method name and the SHA-256 of the request message in deterministic encoding, so an approval is for one operation;
- the expiry, at most 24 hours (proposed), never more than `MaxQuorumAge`.

A peer that is asked to run the rpc:

1. Builds the payload from the request it received (the first draft hashed the request body only; the read added the caller's person, the RFC 0049 operation id and request key, the resolved target and a summary hash), finds the completed approval in its snapshot of the log, checks k distinct persons signed, none the requester's, none revoked, before the expiry on its own clock plus `WallSkew`.
2. Writes a used-approval entry to the membership log before it acts, for every action, also one on the gateway's own files. `apply` refuses a second entry with the same approval id, so single use is a fact of the replicated log and survives a lake wipe, a restore and a second gateway. The first draft relied on the RFC 0049 request record; on main that record is partly built (`src/protocol/records.go`), is keyed on the caller's optional `Idempotency-Key` (a call with no key is not recorded, `records.go:470`), lives in the gateway's own data (in memory in the light build), and the operation id and `operation_id_reused` are not in the code. So the record answers a same-key retry; it is not the single-use guarantee. A crash between the entry and the action spends the approval and does nothing (at most once; a new approval is needed). ADR 0074 keeps the two ids apart: the request key stays the caller's retry key; the approval is bound to the operation, the caller and the target, which the log signs.
3. For an action the log itself applies (revoke, role, invite, policy, admit), the check is in `apply`, on every node, and the signatures are in the same log. A peer applying an entry sees the entry, not the request, so for these the approval binds the ordered list of entries the rpc writes (log entries are signed by the node's own delegated admin key, with the caller only a field: `src/identity/invites.go:73-82`, `snapshot.go:670`). A compromised gateway cannot get the entry accepted without them. For an action on one gateway's own files (`RemoveRepository`, `Function.Remove`, `RemoveTask`) and for `UpdateSettings`, which writes the gateway's saved settings file (`src/settings/settings.go:192`), only that gateway enforces it, and the used-approval entry is the shared record. Said plainly: co-signing protects against a stolen admin session or a hostile caller; it cannot protect a machine from its own root user. The apply path of each rpc is in RFC 0050.

Offline: the log is replicated and hash-chained; a peer that has the entries needs no one else. After a restart the snapshot is rebuilt from the log (`snapshot.go`), which holds the used approvals. Fail closed: a peer that cannot show a log head newer than the approval's opening entry, or whose lease check fails, refuses.

Revocation between approval and use: an approver's key revoked after it signed. Rule (proposed): the approvals count at the time of the use, so a revoked key's signature is dropped when the snapshot shows the revocation; with a 24-hour life this window is small.

## 4. The three schemes

Scheme A: a new quorum kind on the existing k-of-n Ed25519 signatures. Scheme B: FROST threshold Ed25519 (RFC 9591) with a DKG. Scheme C: Pedersen DKG and threshold BLS on BLS12-381 with `go.dedis.ch/kyber/v4`.

### 4.1 Library facts (read 2026-12-11, GitHub API and READMEs)

| | Source | Licence | Latest tag / last push | Audit |
|---|---|---|---|---|
| A | ahto itself (`src/p2p/quorum.go`, `authority/guardian.go`) and `crypto/ed25519`, `crypto/ecdsa`, `crypto/mldsa` of the Go standard library | Apache-2.0 / BSD | n/a | standard library; RFC 0014 own review; TLC model `GuardianQuorum.tla` |
| B | `github.com/bytemare/frost` (RFC 9591, "FROST(Ed25519, SHA-512)" among suites) and `github.com/bytemare/dkg` (FROST DKG) | MIT | no release tag on either; pushed 2026-06-18 and 2026-10-16; 34 and 8 stars | none found in either README or repo |
| B | `github.com/taurushq-io/multi-party-sig` (FROST for Schnorr/Taproot, threshold ECDSA) | Apache-2.0 | no release; pushed 2025-09-10 | none found |
| B | `github.com/coinbase/kryptology` | Apache-2.0 | archived (last push 2022-09) | n/a, do not use |
| B | `github.com/ZcashFoundation/frost` (Rust, `frost-ed25519`) | MIT/Apache | frost-core v3.0.0, 2026-04-23 | NCC Group, "partially audited", 2023-10 report (`research.nccgroup.com/2023/10/23/public-report-zcash-frost-security-assessment/`). Rust: a cgo or FFI link, so no |
| C | `go.dedis.ch/kyber/v4` (`share/dkg/pedersen`, `share/dkg/rabin`, `sign/tbls`, `sign/bls`, `pairing/bls12381` with circl, gnark and kilic backends) | MPL-2.0 (file-level copyleft: fine as an unmodified dependency of an Apache-2.0 program, a modified kyber file must stay MPL) | v4.0.2, 2026-04-14; pushed 2026-06-22; 702 stars | its README says it needs "independent security review before it should be considered ready for use in security-critical applications ... YOUR RESPONSIBILITY to arrange for that audit" |

Standard: RFC 9591 (IETF, June 2024) defines the signing protocol; it does not standardise a DKG (it names a trusted dealer and refers to Pedersen-style DKGs). The Go DKG for FROST is therefore a library's own choice. kyber's `pedersen` package is a Pedersen DKG (deals, responses, justifications); its own docs describe resharing through the config of the old nodes. Both are libraries with a handful of users; none has a public audit of the Go code. Not verified here: constant-time behaviour of any of them.

### 4.1a Code the owner can license for C

An existing internal Pedersen DKG implementation, which the owner licenses to ahto under Apache-2.0 (decision of 2026-12-11), could be a starting point for option C instead of kyber's examples. It was read on 2026-12-11; nothing about it is described here beyond that. Whatever its state, it would need, before any use in ahto: its own tests, signed DKG messages (ahto would sign them with the node key and carry them in the log or over an authenticated stream), a pinned released kyber tag, and an independent review. It does not change the comparison below: the costs of C are in the protocol, not in the typing.

### 4.2 The comparison

| Question | A: new kind on k-of-n Ed25519 | B: FROST Ed25519 + DKG | C: Pedersen DKG + threshold BLS |
|---|---|---|---|
| New crypto | no new primitive; new verification code (approver set of credential keys, one helper over three key types, a WebAuthn approval challenge) | threshold Schnorr, DKG, nonce state | pairings, threshold BLS, DKG |
| Library | standard library, existing code | bytemare/frost + dkg, no tag, no audit | kyber v4.0.2, MPL-2.0, self-declared unaudited |
| cgo / one binary (ADR 0008) | none | none (pure Go); the audited Rust one would need cgo or FFI | none expected: kyber's bls12381 backends are Go (circl, gnark, kilic); to confirm with a build in `ahto_light` |
| What a verifier needs | the k signatures, the approver keys from the log | one 32-byte group key; the signature is a plain Ed25519 one, `crypto/ed25519` verifies it | a BLS12-381 group key (a new `KeyType`, a log reader bump) and a pairing verifier |
| Who approved | recorded: each signer is named | not recoverable: one signature | not recoverable: one aggregated signature (a bitmap can be added by hand) |
| Distinct persons | the log checks key to person | cannot be checked from the signature | cannot be checked from the signature |
| Signing rounds | one, any time, each approver on its own | two online rounds with k approvers at once, nonce commitments; a nonce reused leaks a share | one: each share signs alone, a collector aggregates; no nonce state |
| Approvers offline | the request stays open up to the expiry; signatures arrive when people do; a phone and a cold key both work | approvers must be online together; a missed round restarts | approvers need not be online together; a share must still be online for its partial signature |
| Resharing: member joins or leaves | a set-change quorum, as guardians (`signQuorum`) | re-run DKG or a proactive refresh; the group key may change, so the log's key changes | kyber's DKG can reshare; same refresh question; group key kept only if the protocol keeps it |
| Lost share | replace the key by a set change (k others sign); nothing else is affected | needs k shares to reshare; below k the group key is gone | same |
| Compromised share | one key of n; replace it | one share; collusion with k-1 others breaks it; rotation needs everyone online | same |
| Phone approval | a passkey or a device key signs the digest (P-256 is a log key type) | the share must live in the app's storage as software; no secure enclave does FROST arithmetic | same, plus BLS arithmetic in the app |
| Key types | any the log has: Ed25519, P-256, ML-DSA-65 | Ed25519 only; not post-quantum | BLS12-381 only; not post-quantum |
| Formal spec (RFC 0036) | extend `GuardianQuorum.tla` by one kind with its own invariants (persons, single use, a set change that keeps requests; `NoQuorumOutlivesSet` does not hold for it) | a new spec for DKG, rounds, nonces, complaints; TLC cannot check cryptography, so only the protocol around it | same |
| Failure when a share is lost and k are not left | the set is changed by guardians (recovery path, RFC 0014) | the group key is unrecoverable; the network must re-found trust | same |

### 4.3 What B and C buy that A does not

- One public key a third party can check without reading the log. ahto has no such third party today: peers read the log, and a signed bundle or release is verified against its own publisher key (`src/bundle/bundle.go`).
- A smaller object: one signature of 64 bytes (B) or 96 bytes (C) instead of k signatures. A request with k <= 32 is at most 2 KB.
- No approver list in the log. The log needs the list anyway, to say who may be an approver and to dedupe persons.

### 4.4 What they cost

- Accountability: a review should say who approved. A threshold signature does not.
- A DKG ceremony every time membership changes, with all participants online and an authenticated broadcast between them. ahto has a signed log, which could carry the broadcast, but a ceremony is a new protocol with new failure states.
- A new key class on every approver's machine, and a second secret store beside the node key.
- The libraries are unaudited, and the one with an audit report is not usable in one Go binary.

## 5. Phases

1. Phase 1 (RFC 0050): option A. The option `needs_cosign`, the spec, the approver set, the log kinds, the gate in `authorize` after the grant check on both call paths, the CLI, the web pages, phone approval by passkey. Visible to a user at once: "this needs 2 of 3 approvers".
2. Phase 2 only on a trigger, a spike first (no production use of the library): any of (a) a verifier outside the log needs one key, (b) more than 32 approvers, (c) an audit of a Go library exists. Hiding who approved is not a trigger: it conflicts with accountability and is a question for the owner (RFC 0050, open question 3). Then B first if the key must stay Ed25519, C if asynchronous signing matters more.
3. Why DKG need not come first: it solves "who holds the key", a question A does not ask; phase 1 adds no key class. A later DKG fits behind the same request and the same single-use rule: the payload stays, only the signature check changes from "k signatures" to "one group signature".

## 6. Duplicates found while reading (to fold, not copied)

1. Two threshold counts: `Quorum.complete` (`src/p2p/quorum.go:460`, list of signers) and `VerifyCert` (`src/p2p/epoch.go`, signer bitmap). RFC 0050 uses the first; folding the bitmap into the same helper is a follow-up.
2. `signQuorum` and `signRekey` (`quorum.go:420` and `:561`) check a signature against a payload in two places, and `Service.RekeyCA` (`src/identity/guardians.go:488`) checks it a third time before it writes the entry, all with `ed25519.Verify`; the log's own `VerifyKey` (`logv2.go:413`) already checks all three key types. The new kind must call one helper over `VerifyKey`.
3. Tagged payload encoders in several framings: `Quorum.Payload`, `NewCert` (`epoch.go`), the invite and grant messages (`cli/p2p_invite.go:405`, `cli/p2p_grant.go:182`), the bundle domain (`src/bundle/bundle.go:163`). A shared small encoder would remove the drift; not part of phase 1.
4. Two ways a guardian signs: `Guardian.SignQuorum` (`authority/guardian.go:89`, offline or by CLI, then `SignQuorumRequest` through a session) and the libp2p co-sign of `authority/cosign.go`, which signs only certificate renewals. No approval path over libp2p exists for quorum requests; RFC 0050 does not add one.
5. No second approval path exists for ordinary actions. `ApproveProbe` is a human click, not a signature; it stays.

## 7. Not proven

- No code ran. Nothing here was measured: signature sizes of B and C are from the schemes, not from a build.
- The security read of 2026-12-11 checked the first draft against origin/main; this revision was corrected by reading the code again, not by a second reader. The apply path of each rpc, gRPC and MCP routing, the in-process callers and the spec were read for the revision (RFC 0050, "Security read 2026-12-11"); nothing was run.
- That kyber builds in `ahto_light` with `CGO_ENABLED=0` is expected from its Go backends, not tried.
- That a passkey assertion can be verified as an approval signature over the digest is expected from the existing sign-in verification (`VerifySignIn`) and the log's P-256 key type, not tried.
- The internal DKG implementation of 4.1a was read, not built or run.
- No audit exists for the Go libraries; none was searched beyond their READMEs and repositories on 2026-12-11.
- The rpc list is from names, comments and the apply path of each (RFC 0050); `CreateInvite` was missing from the first list and was found in the read. A method that writes through a different path (the CLI-only commands of 1.5, the light CLI) is listed, not exhaustively audited.
