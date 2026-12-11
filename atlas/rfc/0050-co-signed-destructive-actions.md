---
kind: rfc
number: 50
title: Co-signed destructive actions
status: proposed
date: 2026-12-11
public: false
summary: "A destructive rpc on a members network runs only after t holders of a threshold BLS group key (BLS12-381, Pedersen DKG with resharing, owner decision 2026-12-11) have each contributed a partial signature over the exact operation, none of them the requester. The group key is made and refreshed by ceremonies that are signed log entries; each partial is a log entry that also carries the holder's own credential-key signature, so the log still records who approved even though the group signature hides it; the executor aggregates and verifies one group signature and records its use once in the log. The request, expire, cancel, binding, single-use and gate placement of the first draft are unchanged; the approver set becomes the share holders. A new key type and a reader bump carry the group key. An implementation the owner licensed to ahto under Apache-2.0 is the starting point. No audited Go threshold library exists: an independent review is needed before production, and phase 1 is a spike. No code until the owner approves this RFC."
---

# Co-signed destructive actions

> **Owner decision, 2026-12-11 (approvals lane, chosen from the options):** "Threshold BLS group key as the base: rewrite the RFC around DKG." This revision replaces the first draft's base (k separate signatures from a named approver set, scheme A of Study 0071) with a threshold BLS group key from a Pedersen DKG with resharing. What the decision did not change is kept: the eleven marked rpcs and the `needs_cosign` option, the gate placement, the binding, single use, the request, expire and cancel shape, the per-requester cap and the stated limits. The study's objections to a group key are not dropped; they are the Risks section, with mitigations. Study 0071 carries the same dated note and keeps its analysis.

## Open questions for the owner

1. Where does a share live: on the holder's own gateway or workstation, released by a passkey assertion on the phone, with a share inside a phone app only once a native app exists? Recommendation: yes; the web app cannot protect a share (see "Shares: storage, phone, loss").
2. The numbers: n from 3 to 32 holders, t at least 2 and more than n/2, at least t + 1 distinct persons, one share per person, ceremony phases of 24 h (floor 1 h), approval expiry 24 h, 4 open requests per requester and 16 in all? Recommendation: yes as proposed; they are cheap to change before code, and the spike checks the DKG bound.
3. Must the log record of partials (each with the holder's credential-key signature) be required in addition to the group signature? Recommendation: yes. The group signature is necessary, never sufficient: the partials in the log are what bind the requester exclusion, the epoch and who approved, and they keep a stolen or reconstructed group key from acting alone.
4. Which code is the base: the licensed implementation, kyber v4.0.2 pinned, or both? Recommendation: the spike builds on the licensed implementation behind a small interface and uses kyber v4.0.2 as a cross-check on the same test vectors; two implementations agreeing is a cheap partial substitute for an audit, not a replacement.
5. Who arranges the independent review, and is the gate shipped dark (no enabling entry accepted) until its report is attached? Recommendation: the owner arranges it; yes to dark until then.
6. Which key encrypts DKG deals to a holder? Decided by the spike (Phase 1 results, deviation 2): a hashed ElGamal in G1 (a one-time pad from a G1 point; the holder's KEM key is a G1 point of 48 bytes), with a discrete-log-equality proof on every complaint so that anyone can decrypt and judge it; not X25519 and not a hybrid with ML-KEM-768. Say plainly it protects nothing against a quantum recorder, because the public commitments and public shares in the log already give the group key's discrete log to such an adversary. Only the ML-DSA credential signature required alongside the group signature gives post-quantum strength.
7. May a passkey assertion be the credential signature on a partial for class W rpcs (grants, invites, policy, admit, settings), or only class D? Recommendation: class D only by passkey; class W needs the CLI or an offline key, because a passkey signs a text shown by a page the gateway serves.
8. Break-glass: may one admin act alone after a time lock while the holders are away? Recommendation: not in phase 1; the guardian path with its delay is the way back.
9. Guardian-path delay for replacing the holder set (and so the group key): 48 h default, 24 h minimum, holder veto? Recommendation: yes as proposed.
10. `storage gc` and the other CLI-only commands: give each an rpc or leave them single-admin? Recommendation: an rpc for `gc` (it makes `RemoveRepository` final); the rest stay local.
11. How is a non-voter node's binary version known, so the gate is enabled only when every node enforces it? Recommendation: add the reader version to the peer hello and refuse enabling until all report the new one.
12. Should a members gateway open to the network (`allow_remote`) with no holder set refuse to start after the upgrade? Recommendation: refuse, with a message naming `ahto p2p holders set`; one release of warning first only if the owner has such gateways today.
13. Phone push notification of a pending approval in phase 1? Recommendation: later; it needs a channel the repo does not have.
14. Local gateways with sign-in off and the light CLI have no gate: acceptable (PRD 0001)? Recommendation: yes; state it in the docs.
15. May the first holder set be confirmed out of band by the humans, and may `RekeyCA` by guardian key stay outside the gate? Recommendation: yes to both; they are stated limits.

PRD 0001 (sign-in only on members networks), PRD 0012 (applied once). Extends RFC 0014 (identity, guardians, the quorum), RFC 0049 (operation id and request key; ADR 0074), RFC 0036 (formal specs), RFC 0047 (reader versions). One binary, light build without cgo (ADR 0008). Study 0071 holds the facts and the scheme comparison. Status: proposed; no code until the owner approves.


## Asked (owner, 2026-12-11)

A destructive action on an ahto network is carried out by a peer only after several approvers co-sign it, so one compromised machine or one person alone cannot push it through. Distributed key generation, a group key held in shares, is to be considered as the basis.

The owner then decided (2026-12-11) that the group key is the base, not a later option; this revision follows that decision.

## What exists (read 2026-12-11, origin/main 0cd79797)

| Piece | State | Where |
|---|---|---|
| k-of-n quorum: request, sign, expire, cancel | built, for guardian change, rehearsal, CA rekey. The set is raw 32-byte Ed25519 keys only; a signature is checked with `ed25519.Verify` only; no person field | `src/p2p/quorum.go:117` (`CheckGuardians`), `:399` (`signQuorum`, verify at `:420`), `:460` (`complete`); proto `Guardian.key_type`: "only Ed25519 for now" (`identity.proto:1069`) |
| Signature check for the three key types | built for log entries and device-key sign-in, not used by the quorum | `VerifyKey`, `VerifyDomain` (`src/p2p/logv2.go:413`, `:509`) |
| Credential key to person | built: `KindCredential` binds a credential key (device key or passkey) to a person; `Snapshot.Credential(key)` answers the grant and person while the key counts | `logv2.go:44`, `src/p2p/snapshot.go:325` |
| Passkey assertion check | built for sign-in, with the sign-in challenge | `src/identity/webauthn.go`, `VerifySignIn` (`service.go:296`) |
| The call gate | built: `Authorize` and `Reauthorize` call one `authorize`; returns early in six places (below) | `src/identity/authorize.go:45`, `:52`, `:59` |
| Every surface reaches the rpcs through one function | verified: REST, gRPC (`grpc.go:35`), WebSocket, JSON-RPC, GraphQL, MQTT, MCP and the MCP resources all end in `Gateway.Invoke` or `Gateway.Call`; the only backend dispatch is in `invoke.go` | `src/protocol/invoke.go:160`, `catalog.go:72` |
| Method options | `needs` 51001, `long_lived` 51002, `tool` 51000 | `proto/ahto/options/v1/options.proto:38,47`, `proto/ahto/base/v1/options.proto:32` |
| Request record (RFC 0049, chunk A2) | partly built: a stored table with a pending-then-settle rule and `key_ttl`. It is keyed on the caller's optional `Idempotency-Key`; a call without a key is not recorded. The operation id and the reason `operation_id_reused` are not in the code (only in RFC 0049) | `src/protocol/records.go:469-475` (`v.key == ""` skips), `:20-34` (reasons that exist) |
| Reader fence | built: a node whose reader is below the log's `KindMinReader` takes a `blocked` snapshot and authorizes nothing; entries of a known kind are refused with `errStale` | `src/p2p/snapshot.go:63`, `:640`, `:667`; `logv2.go:89` (`ReaderVersion` 7), `:94` (`VerifyVersion` 5) |
| The model | built | `atlas/specs/GuardianQuorum.tla` |

| Entry signer rule | built: an entry is signed by the CA or a key it delegated, never by a person's credential key; a person's key appears only as a field (`Actor`) or inside a signature carried in a field | `src/p2p/snapshot.go:671` ("the signer is not the CA or a key it delegated"), `logv2.go:206-208` (`Actor`) |
| Guardian signatures ride in a field | built: `KindQuorumSign` carries the guardian key and its signature as fields F1 and F2; `signQuorum` checks them; the entry itself is signed by the node. The kind is in `OfflineKinds` | `logv2.go:61`, `quorum.go:396-420`, `snapshot.go:1146` |
| Key types in the log | Ed25519 1, P-256 2, ML-DSA-65 3; `VerifyKey` and `validKey` know exactly these; no BLS type | `logv2.go:78-80`, `:244`, `:413` |
| Group-key code in the repo | none: no `kyber`, no BLS in `go.mod` on origin/main (read 2026-12-11) | `go.mod` |

## Decision

1. **The base is a threshold BLS group key on BLS12-381, made by a Pedersen DKG and kept by resharing (owner, 2026-12-11).** The approvers of the first draft become the share holders. A destructive rpc runs only when t of the n holders have each contributed a partial signature over the exact operation and the executor has aggregated them into one group signature that verifies under the network's group public key.
2. **The ceremonies are signed log entries, never an open transport.** DKG and resharing messages are entries in the membership log, so order, deadlines, complaints and the result are the log's facts, replayed identically by every node.
3. **The log still records who approved.** Each partial is a log entry that also carries the holder's own credential-key signature, checked with `VerifyKey` and mapped to a person by `Snapshot.Credential`. The group signature alone hides the approvers; the log does not. "Accountability" says exactly what is and is not attributable.
4. **The group signature is necessary, never sufficient.** An executor acts only when the group signature verifies and the log holds t valid partials from t distinct persons, none the requester's, of the current epoch (open question 3).
5. **One option marks the rpc:** `bool needs_cosign = 51003` in `ahto.options.v1`. The gate sits in `authorize` after the grant check has passed, on both `Authorize` and `Reauthorize` (see "The gate").
6. **An approval is for one operation.** It binds the method, the caller's person, the operation (RFC 0049 operation id and request key), the resolved target, the network, the executor, the group key and epoch, an expiry of at most 24 h, and a hash of a plain-language summary. Its use is recorded once in the log, for every action, including the ones on one gateway's own files.
7. **Log-applied actions are enforced by every node inside `apply`; gateway-local actions are enforced by that gateway and recorded in the log.**
8. **The gate cannot be enabled by one admin session, and not while a node that does not know it can still serve calls.** The guardians stay the delayed fallback that can replace the holder set, so a lost group key does not lock the network out.
9. **Phase 1 is a spike, not the gate:** DKG, resharing, signing and verifying among three in-process nodes over the log, with tests, and a `CGO_ENABLED=0` build check. The gate follows only if the spike holds (Phases). Nothing reaches production before an independent review (Audit gap).


## Design

### The rpcs

Marked by the gate in phase 2 (eleven after the read; Study 0071 section 1): class D `SourceService.RemoveRepository`, `FunctionService.Remove`, `TaskService.RemoveTask`, `IdentityService.Revoke`, `IdentityService.RevokeRole`; class W `IdentityService.SetNetworkPolicy`, `IdentityService.GrantRole` (admin or whole-network grants), **`IdentityService.CreateInvite` and `P2PService.CreateInvite` (an invite may carry the admin role: `grantSet` takes the same roles as `GrantRole`, `invites.go:113`, so without it an invite is a way around the grant gate; found in the read)**, `P2PService.AdmitMember`, `SettingsService.UpdateSettings` (guard keys). The three rpcs of class Q (`SetGuardians`, `StartRecoveryRehearsal`, `RekeyCA`) stay on the guardian quorum. `TestCosignMarked` (in the style of `TestLongLivedStreamsMarked`, `src/protocol/longlived_test.go`) fails when a `NEED_ADMIN` rpc named Remove, Revoke, Delete, Drop or Destroy is neither marked nor on a named exception list; it also fails when a marked rpc is a stream, is `NEED_PUBLIC`, is in `idleOK`, or can be answered before the grant check (below). A small predicate per rpc says whether this request needs co-signing (GrantRole, CreateInvite, UpdateSettings only).

### The gate

`authorize` (`authorize.go:59-188`) returns early in these cases; the gate must not be skipped by any rpc it covers, and the test pins each:

| Early return | Line | Why the gate does not apply, and how it is pinned |
|---|---|---|
| identity off (`!s.on()`) | 75 | no log, no holders: known limit (Security read, finding 3); the gateway refuses unsafe listen settings instead |
| `NEED_PUBLIC` rpc of the identity service | 96-100 | none of the marked rpcs is public; `TestCosignMarked` refuses marking one |
| `RekeyCA` proved by a guardian key | 102 | class Q, the guardians' own quorum |
| `idleOK` (`GetSession`, `SignOut`) | 123 | not marked; the test asserts the empty intersection |
| `SignQuorumRequest` | 129 | not marked; the signature is its own authority |
| public visitor (read only) | 113 | reads only |

The gate is a function called where the grant check ends in an allow for a marked rpc (the `write` case, line 164, and the `network.admin` case, line 179), not at the top. A refused grant is refused as today and opens nothing. `Authorize` passes `consume = true`; `Reauthorize` (streams, `journal=false`) runs the same check with `consume = false`, so it never uses up an approval. Marked rpcs are unary, so `Reauthorize` never meets one; it is covered by the test, not by hope. The check order is: the grant, then the lease rules already above it, then the gate.

Other callers of the rpcs, read on 2026-12-11:

- Every transport ends in `Gateway.Invoke`, which calls `Options.Authorize` (`invoke.go:189`) before any backend call. Local services sit on an in-memory pipe (`src/inproc`) reachable only through the gateway's `backends`.
- `FunctionService.Call` is itself an rpc (`NEED_RUNS_DISPATCH`, lowered to read for a built-in by `NeedFor`, `mcpbuiltin.go:246`). The function it runs is a sandboxed module or a built-in over the lake; the function host (`src/function/host.go`) has no gateway or rpc reference, so a function cannot call a marked rpc. No in-process path to a marked rpc was found.
- Agent runs reach the gateway over its MCP route with a per-run credential holding read on one repository (`cli/mcpheaders.go:314-322`); every call goes through `Authorize` like any other. A run cannot hold an holder key (a run credential is a read grant; an holder key is a credential in the holder set).
- Not through the gateway: the light CLI (`src/light`) runs services in one process with no identity; and `ahto p2p admit` and `ahto p2p revoke` sign log entries with the CA key on the node. The first is single-user with identity off (known limit). The second is covered because the rule is also in `apply` (below), where a CA-signed entry without an approval is refused on every node.


### The binding

The payload (tag `ahto-act`, version, in the style of `Quorum.Payload`, `quorum.go:226`) is built by the holder's signer from fields it can read and show, never from a digest handed over (`Guardian.SignQuorum` pattern, `authority/guardian.go:89`):

- the request id (hash of the opening entry), the network, the executor (peer id, or empty for a log-applied action), the expiry;
- **the group key id and the epoch** of the holder set (new with the group key): a partial made with a share of an older epoch fails verification against the current public shares, and the log refuses it;
- **the caller's person id**: the person the session belongs to. Another admin who replays the approval is refused;
- **the operation**: the RFC 0049 operation id (hash of method and request content). Until RFC 0049's operation id is built, the gate computes the same hash itself (method, a zero byte, the deterministic request bytes, as `records.go:476-484` does for the fingerprint). **The request key**: a call to a marked rpc must carry an `Idempotency-Key` (the gate answers `needs_cosign` with `idempotency_key_required` otherwise), so the request record always holds the call, and the approval binds that key; a retry with the same key replays the first answer, a new key needs a new approval;
- **the resolved target**, not the text the caller typed: the gate resolves it before it hashes. A repository is its id and identity key (`ResolveRepo`, `source.go:846`; today `authorize` resolves only for a caller with scoped roles, `authorize.go:139`, and `ResolveRepo` answers false for an empty name while the service's own lookup takes an empty name to mean "the only repository", `source.go:862`; an empty field is refused for a marked rpc). A task is its id and, for `RemoveTask`, the ids and versions of its whole subtree (the removal deletes the subtree as found at apply time, `task/write.go:399-413`; a child added after the approval would otherwise go with it); a mismatch at use is `target_changed`, nothing runs, a new request is needed. A function is its name and its stored module digest (confirmed in chunk (d)). A log-applied action is the ordered list of log entries it will write (kind, fields, arguments), because a peer sees entries, not the request;
- **a summary hash**: the SHA-256 of a plain-language text built from the same fields (what is removed, from where, how many tasks, who asked). Signers that can render (the CLI signer, an offline signer) rebuild the text from the fields and refuse to sign when the hash differs; they never display a text they were handed.

The partial signature is over the SHA-256 of this payload with a fixed domain tag (hash to the curve with a tag of its own, so a BLS signature made for another use cannot be replayed here). The payload is at most a few hundred bytes. `QuorumRequest` gains `KIND_ACTION = 4` and carries the method, the target in words and the digest so a client can show what is being approved.

### The request kind

`KindAction` joins `KindGuardians`, `KindRehearsal`, `KindRekey` in `quorumKinds`. The opening is as the first draft: the call to a marked rpc without an approval does not run; the gateway answers `FAILED_PRECONDITION` with reason `needs_cosign`, opens the request (an entry authored by the caller) and returns its id and the k needed; the caller runs the rpc again with the approval id, or the CLI waits (`--wait`).

**Caps.** `openQuorum` counts every live request but the rekey against `maxOpen` (8) (`quorum.go:357`), so action requests are counted apart: at most 16 open in all and **at most 4 open per requester person**, so one admin cannot fill the table and starve the others or the guardians' recovery (finding 10). A cancelled or expired request frees its slot as today.


A partial is written with the new entry `KindPartial` (below), one per holder, on the request; `SignQuorumRequest` stays the one signing call of the surface and takes a partial as its payload for an action request, so there is no parallel approve rpc. Cancel: `CancelQuorumRequest`, by the requester, an admin or any holder. The request, expiry and cancel code is the guardian code, shared, not a second copy.


### The holder set and the group key

Stored in the log beside `Guardians`, written only by a finished ceremony:

- the **group public key** (a new key type, below), the **epoch** (starts at 1, rises by one at each resharing), t and n;
- for each holder: its **credential key** (a device key, passkey or offline key that already has a `KindCredential` entry, so the log already maps it to a person), its **public share** for this epoch (the point its partials verify against), and its **KEM key** (a G1 point) for receiving deals;
- the public polynomial commitments of the epoch, and the digest of the ceremony entries that made them.

Rules, checked by the log on every node:

- 3 <= n <= 32; 2 <= t <= n - 1; **t > n/2** (the same majority rule as `CheckGuardians`); **at least t + 1 distinct persons**, so any one person asking leaves t others able to approve (finding 6 of the security read); **one share per person**, so t shares are t persons; spare credential keys of a person do not give a second share. **Robustness stated (corrected by the spike, Phase 1 results, deviation 1):** classical Pedersen DKG is robust against t-1 malicious holders when n >= 2t-1, but this RFC also requires t > n/2 (so n <= 2t-1) and at least t + 1 qualified persons at finish, and those do not meet that claim: with t-1 holders disqualified at most t honest ones are left. So a ceremony finishes only while at most n-t-1 holders are disqualified; with t-1 malicious holders it fails safe (a failed ceremony, no key, no change of state, never a wrong key), and the guardian path is the way back. The tolerance is n-t-1 for every allowed shape, not t-1. Pedersen DKG also has a known **key-bias** weakness (a dealer that sees others' commitments can bias the group key's distribution by dropping out); for a signing key this is accepted in the literature, but it is stated here and tested in the spike; the spike tests t-1 and n-t-1 malicious holders on both sides of n >= 2t-1 and confirms the tolerance above;
- **the requester's person never counts toward t**, whatever key signs: a partial from a holder whose person is the requester's is refused by `apply`;
- a partial counts only if its holder is in the epoch in force, its credential is live at this snapshot, its person differs from the requester's and from every other counted holder's, and its credential-key signature verifies.

**The group key type.** A new `KeyBLS12381 = 4`, stored with its type tag as the other keys are, and a new `VerifyGroup` beside `VerifyKey`. It is deliberately **not** added to `VerifyKey` or `validKey`: the group key must never be usable as a credential key or an entry signer, since no one holds it whole. This is a log format change: a new `ReaderVersion` above 7, a `VerifyVersion` bump (`logv2.go:94`), and `KindMinReader` written once before the first ceremony entry, as `roles.go:134` does for expiring grants. A node below it takes a `blocked` snapshot and authorizes nothing (`snapshot.go:640`). Entries before the fence replay as they did. Sizes (a BLS12-381 point is 48 or 96 bytes by group, commitments are t points per dealer, up to 17 at n = 32) are checked against `maxFieldV2` (1024, `logv2.go:146`) in the spike; larger fields need the wide-entry reader that `mldsaReader` already gates.

**The first holder set** is not written by a session. The first DKG is opened by an entry signed by the CA key (held offline per RFC 0014) or by k guardians, signed offline as a guardian change is. **The CA key alone is one person's path**, and the t + 1 distinct-persons rule counts only persons already in the log, so the opening entry must list every holder key with its person, and the humans confirm that list out of band (each person checks the key fingerprint and the person label with the others) before it is signed. "Distinct persons" is only as strong as invite hygiene before the gate is on: a person entry made for the same human twice counts as two. The finished DKG is the entry that turns the gate on. **Every later change** (a holder joins or leaves, t changes, the gate goes off) is a resharing opened by an action request signed by t holders of the epoch in force. **The guardians outrank the holders**: k guardians may open a fresh DKG that replaces the holder set and the group key alone, so the holders cannot lock the network out; that path takes effect only after a delay (default 48 h, never below 24 h) written in the log when the request completes, shown in `GetHolders` and the Approvals page, and raised as an alert event; t holders in force may cancel it inside the delay. A guardian-path change by k colluding guardians is not preventable and is attributable.

### Ceremonies as log entries

Both ceremonies are the Pedersen DKG of the starting implementation (deals, responses, justifications), with the broadcast channel being the log. Every ceremony entry is signed by the node as all log entries are (`snapshot.go:671`) and carries in a field the sending holder's credential-key signature over its content, so a node cannot speak for a holder.

| Entry | Carries | Rule in `apply` |
|---|---|---|
| `KindCeremonyOpen` | kind (dkg or reshare), the new holder list with persons, credential keys and KEM keys, t, n, new epoch, the phase deadlines, for a reshare the old epoch and group key | CA or k guardians for the first DKG; for a reshare, an action request whose **payload target is the SHA-256 of this entry's exact content** (holder list, t, n, new epoch, deadlines, old epoch and group key), so a generic approval cannot be spent on another open; `apply` refuses any `KindCeremonyOpen` whose content hash is not the approved one; at most one open ceremony; bounds above |
| `KindDeal` | from holder i: the commitments to its polynomial, a **Schnorr proof of possession of its constant term** (bound to the ceremony id, the epoch and its own index, so it cannot be copied between dealers or ceremonies), and one share per recipient, masked with a hashed ElGamal in G1 (the dealer's one point E and a one-time pad from the recipient's G1 KEM key; a complaint carries a discrete-log-equality proof so anyone can decrypt and judge it), not X25519 | only in the deal window; one per dealer; the proof must verify; points in the subgroup and not infinity; a reshare deal must use the dealer's old share as the constant term, so the old public share is the check |
| `KindResponse` | from holder j: per dealer, approve or complaint | only in the response window; a complaint names the dealer |
| `KindJustify` | from the accused dealer: the share revealed for the complaining holder | only in the justify window; `apply` checks it against the commitments |
| `KindCeremonyFinish` | the qualified set, the group key, the public shares, the epoch | accepted only if it equals what `apply` recomputes from the entries above; a finish that differs is refused on every node |

**Who must be online.** DKG: all n proposed holders, in the deal and response windows (24 h each by default, minimum 1 h, written in the open entry; clocks are the log's entry times with `WallSkew`, not a network timeout, so a holder may answer at any moment inside the window). Reshare: at least t of the old holders must deal; every new holder must respond; an old holder who is offline is simply not used while t dealt. The windows are long because the holders are people on phones and cold keys, and the log carries the messages while they are away.

**Offline holder.** In a DKG a holder that has not dealt or answered by its deadline is disqualified; the ceremony finishes if at least t + 1 persons stay qualified, and otherwise ends as `failed` with no change of state. In a reshare a new holder that did not respond is left out of the new set, and the ceremony finishes if the rest still meets the bounds; an old holder that did not deal changes nothing while t dealt.

**Misbehaviour.** A deal that fails the check of a recipient draws a complaint in the response window; the dealer answers with a justification that reveals the disputed share. A justification that does not match the commitments, or none, disqualifies the dealer; a complaint that the justification shows false disqualifies the complainer. Disqualification is computed by `apply` from the entries and deadlines, so every node reaches the same qualified set, and it is a recorded event. A holder that deals with a polynomial of the wrong degree is caught by the commitment check (the known DKG weakness the survey cites, Study 0071 4.0). Rushing and bias of the key distribution (Pedersen DKG's known property) is stated as a risk below.

**The log writer can delay entries.** Windows are measured in entry times (`WallSkew`), and entries are ordered by the writer. A malicious or compromised writer can withhold an honest holder's deal or response past its deadline and so get that holder disqualified. This is stated, not solved: it needs a writer at all, and a holder's entry that reached any honest node is visible at the next sync. Mitigations: a deadline counts only once the log head's own time is past it (so a stalled writer stalls the clock too). This does not stop a malicious writer, which stamps entry times itself and can withhold a deal while advancing the clock; that case stays stated, not solved. A holder that sees itself disqualified by delay raises an alert event, and the ceremony is reopened only with a **new** approval: the open-hash target includes the deadlines and the earlier approval is spent; a disqualified dealer in a DKG **does not keep a share of the finished key**: the qualified set alone forms the group key and the public shares, and a disqualified holder is simply not in the new holder set (a reshare then lacks one holder, not a key). **The bounds are re-checked at finish**: `apply` refuses `KindCeremonyFinish` unless, after disqualification, 3 <= n' <= 32, 2 <= t <= n' - 1, t > n'/2 and at least t + 1 distinct persons remain; otherwise the ceremony ends `failed` with no state change. The spike has a test with a withholding writer.

**Resharing keeps the group public key** and replaces every share, so a share from an older epoch and a share of the new epoch do not combine. It does **not** revoke the key: t old shares from one epoch still reconstruct the old secret, which is the same secret. That is why the epoch is in the payload and the log refuses partials of an old epoch (decision 4); if t shares may have leaked, the answer is a fresh DKG with a new group key through the guardian path.

### Signing and verification

1. **Collect.** Each holder, after reading the request and rebuilding the summary from the payload, signs the payload hash with its share (a BLS partial) and writes `KindPartial`: request id, epoch, holder index, the partial signature, and the holder's **credential-key signature over the bytes `ahto-partial-cred`, a version byte, the network, the request id, the epoch, the group key id and the partial**. The tag is distinct from the sign-in, guardian-quorum and entry-signing domains, so a signature made for one of those cannot be replayed here and the reverse (the tag is in the signed bytes because `VerifyKey` checks a raw digest, `logv2.go:413`; `VerifyDomain` at `logv2.go:509` is the model). Partials are non-interactive, so holders may answer hours apart in any order; nothing is online together.
2. **Check in `apply`.** Suite: **BLS12-381 with public keys in G2 and signatures in G1 (the "min-sig" assignment, 48-byte signatures)**, hash to curve per RFC 9380 (`BLS12381G1_XMD:SHA-256_SSWU_RO_`) with the domain separation tag `BLS_SIG_BLS12381G1_XMD:SHA-256_SSWU_RO_NUL_AHTO-ACT-V1`, the ahto suffix keeping these signatures apart from any other BLS use. If the licensed implementation uses min-pk, the spike converts or the RFC changes; the choice is fixed before the key type is written (the type tag names the suite). `apply` verifies the partial against the holder's public share, the credential-key signature with `VerifyKey`, the person with `Snapshot.Credential`, the exclusion of the requester's person, one partial per person, and that the epoch is the one in force. A bad partial is refused, not stored, so garbage cannot poison the collection. Point checks are an `apply` rule, not only an audit item: a public share, a commitment or a partial that is the point at infinity or not in the prime-order subgroup is refused (same for the group key at finish).
3. **Aggregate.** The executor takes t valid partials from the log, interpolates one group signature, and verifies it under the group public key (`VerifyGroup`). One signature, verified once.
4. **Check the gate's conditions.** The executor builds the same payload from the request it received (caller's person, operation id, resolved target, summary hash) and finds t valid partials for exactly that payload, all live at this snapshot, before the expiry on its clock (`WallSkew` as in `signQuorum`).
5. **Write a used-approval entry to the log before acting** (`KindApprovalUsed`: approval id, executing peer, payload digest, the group signature). `apply` refuses a second entry with the same approval id **and refuses any entry that does not prove its own right**: it requires t valid partials in the log for that payload digest, an executor equal to the named one **and the entry signed by that executor's own node key** (so no other admin node can log the use first and burn a complete approval), a live approval at that snapshot, and a group signature that verifies under the group key of the epoch. A node therefore cannot burn a pending approval, complete or not, or log a use without the holders' partials. Single use is a fact of the replicated, hash-chained log: it survives a lake wipe, a restart and a second gateway, and a restore of one node while others hold the later head. **A restore of the whole log to a head older than the used-approval entry drops that entry, and an approval still unexpired (at most 24 h) can run again on its named executor.** Binding the log head into the approval payload does not close this: the holders sign before the use, so the head they could name is older than the restore point and still valid after it. The limit is bounded by the expiry and by the executor named in the payload, and it is stated, not solved. A mitigation to consider later: each executor keeps a local high-water mark of the log head it has seen and refuses a lower one, which a restore of that node's own data would also lose. Single use does not depend on the local request record (`records.go`).
6. **Act.** A crash between 5 and 6 spends the approval and does nothing: **at most once**, and a new approval is needed. This is chosen on purpose (fail closed). The entry is dropped from the state once the approval's expiry plus `WallSkew` has passed.
7. This needs the executing node to write the log (`s.Writer`, `invites.go:74`). A gateway that is not a log writer forwards the used-approval write to one, or refuses the action with `needs_log_writer`; chunk (e) decides which.

Offline: the log is replicated; a peer with the entries needs no one else. Fail closed: a peer that cannot show a log head at least as new as the approval's entries, or a valid lease where the call requires it, refuses.

### Accountability: what is and is not attributable

Checked in the code on 2026-12-11 (origin/main 1db33c4a ancestry, 0cd79797 read):

- **A holder's key does not sign log entries.** `apply` refuses an entry whose signer is not the CA or a key it delegated (`src/p2p/snapshot.go:671`). So "partials are signed by each holder's own log key" does not hold by itself: the entry that carries a partial is signed by the node. The first draft's `KindQuorumSign` shows the working pattern: the guardian's key and its signature are fields F1 and F2 and `signQuorum` checks them (`src/p2p/logv2.go:61`, `src/p2p/quorum.go:420`). `KindPartial` copies that pattern with `VerifyKey` (`logv2.go:413`, all three key types) in place of `ed25519.Verify`, so the holder's attribution is the signature inside the field.
- **The person comes from the log.** `Snapshot.Credential(key)` answers the grant and person for a credential key while it counts (`src/p2p/snapshot.go:325`), and `KindCredential` binds a key to a person (`logv2.go:44`, applied at `snapshot.go:778`). A revoked credential counts for nothing from the snapshot that shows it.
- **The `Actor` field is not proof.** An entry's actor is a named key in a field (`logv2.go:206-208`), set by the node; it says who asked, not that the key signed. Attribution rests on the credential-key signature, never on `Actor`.

| Attributable | Not attributable |
|---|---|
| Which persons contributed a valid partial to this payload, each by a signature of their own credential key and their share's public check, recorded with time in the log | The group signature on its own: it reveals no holder. A third party who holds only that signature learns nothing about who approved |
| That a share was used with the holder's key: a stolen share alone cannot make an accepted partial, because `apply` also needs the credential-key signature | A holder who signs without reading, or whose device (share and credential) is taken together |
| Who asked (the requester's person, bound in the payload) | A signature made outside the log by t holders (or an attacker with t shares) who reconstruct or jointly use the key: the group signature verifies and nothing is recorded. Executors refuse it because the log has no partials (decision 4); an outside verifier that checks only the group signature would accept it |
| That a partial from an old epoch or a disqualified holder was refused | A partial's content before aggregation if the log is later restored whole to an older head (limit of step 5) |

So the group signature gives a third party one object to verify, and the log gives ahto its accountability. Without the partials in the log the scheme would be less accountable than the first draft's k signatures; with them it is equal, plus the one signature.

### Shares: storage, phone, loss

- **On a gateway or workstation.** The share is sealed at rest next to the node key under the same file permissions and rules as that key (the spike confirms the exact existing storage and reuses it). It is software: whoever has the machine's account has the share. What protects it is that a partial also needs the holder's credential-key signature, and the credential key may be a hardware-backed key or a passkey.
- **On a phone, plainly: a share in a phone app is a software share.** No phone enclave or passkey authenticator does BLS arithmetic or stores a BLS scalar; the authenticator signs only WebAuthn assertions (Study 0071 4.0). A share on a phone sits in app storage, wrapped by a key the operating system keeps in its keychain and releases after the biometric or device unlock; while the app signs, the share is in app memory. Protection is therefore the OS keystore wrapping, the unlock gate, and the second factor of the credential-key signature, not hardware custody of the share. A rooted or jailbroken device, or malware running as the app, can take it. The web app is weaker still: a page script can read browser storage, so a share is never kept in the web app. ahto has no native phone app in this repository today. So in phase 1 a person's share lives on the person's own gateway or workstation, and the phone's passkey assertion authorizes the release of a partial (the phone is the approval factor, the machine holds the share); a share in a native app is a later step (open question 1).
- **Loss of one share.** The holder's device is lost or stolen. The remaining holders (at least t) run a resharing to a set without that holder, or with a replacement, signed as an action request. After the reshare the lost share no longer combines with the new ones. If t shares may have leaked, resharing is not enough (above): a fresh DKG.
- **Loss of more than n - t shares.** Fewer than t shares are left, so the group key is unrecoverable. The guardians open a fresh DKG after their delay. This is the cost the study named for any group key.
- **A compromised holder** is handled as loss: reshare without it; its credential is revoked in the log at once, which stops its partials immediately, before the reshare finishes.


### Where each rpc is applied (read 2026-12-11)

| rpc | What applies it | Enforced by | Notes found |
|---|---|---|---|
| `RemoveRepository` | `source/sync.go:87` calls `syncer.Remove` (`jobs.go:669`): resolves the name, `crawl.Remove` on the lake, drops the schedule | the gateway | gateway-local; used-approval entry in the log; rows stay until `storage gc` (a CLI command with no rpc, `cli/storage.go:44`) |
| `FunctionService.Remove` | `function/service.go:649`: `os.RemoveAll` of the function folder, removes its runs; refuses a built-in | the gateway | gateway-local; same |
| `RemoveTask` | `task/write.go:396`: deletes the whole live subtree found in the transaction | the gateway | bind the subtree (above); `expected_version` is optional in the request |
| `Revoke` | `identity/revoke.go:19` builds one draft (`KindRevokePerson`, `Credential`, `Node` or `Invite`) and `s.write` signs it with this node's own delegated admin key (`invites.go:73`); the caller's credential is only a field (the actor) | `apply` on every node | log entries are signed by a node key, not by the human; the approval is what ties a human decision to the entry |
| `RevokeRole` | `identity/roles.go:159`: may write a `KindMinReader` entry, then for each step a re-grant of the roles that stay and the ungrant, each its own entry | `apply` | several entries per call, not atomic today: the approval covers the ordered list; a crash between entries is possible now and stays a known limit until the log has a batch |
| `GrantRole` | `roles.go:108`: may write `KindMinReader`, then one `KindGrant` | `apply` | the predicate reads the role bits |
| `CreateInvite` (both) | `invites.go:108` writes `KindInvite` with the role bits; the joiner's admin comes later at `KindJoin` | `apply` on `KindInvite` with an admin or wide role | closes the invite route around `GrantRole` |
| `SetNetworkPolicy` | `identity/policy.go:118`: a `KindPolicy` entry and the authenticator and attestation entries (`KindAuthenticators`, `KindAttestation`) | `apply`, per entry | several entries per call, as above |
| `AdmitMember` | `p2p/service.go:128` calls `Ops.Admit`, which loads the CA key on the node and signs `KindAdmit` (`cli/p2p_invite.go:625`, `admitMember`); a psk network also seals the key to the peer | `apply` for the entry | the sealed psk key is outside the log; the CLI command shares the function and is covered by `apply` |
| `UpdateSettings` | `settings/settings.go:192`: writes this gateway's saved settings file | the gateway | **not in the log**; gateway-local; the guard keys are the ones that need a request |
| `SetGuardians`, `StartRecoveryRehearsal`, `RekeyCA` | the guardian quorum | the log | unchanged |

`apply` rules are new rules of the log; they ride the reader bump and `VerifyVersion` bump described under "The holder set and the group key". Entries before the fence replay as they did.

### Enabling, and old nodes

- The first finished DKG (above) is the enabling act. It writes `KindMinReader` at the new reader first. A node below it takes a `blocked` snapshot and authorizes nothing (`snapshot.go:640`). The gate is not on before that entry is committed.
- **A node's binary version is not visible today.** `GetNetworkPolicy` returns the profile and the outage only (`policy.go:23`, `:31`), and the lease check proves a voter is live, not its version. So the opening entry of the first DKG is refused while a voter has not applied the `KindMinReader` entry (the authority group can tell which voters answer at the new head); how a non-voter's version is known is open question 11.
- A node that has not yet received the fence entry (partitioned) keeps serving from its old snapshot until its lease lapses, and a caller on its own socket is answered without the lease (`authorize.go:85`). Stated as a known limit: the window is the lease length, and it ends when the node syncs.

**Requests in flight at a change of holder set.** A completed reshare moves the epoch; every open action request keeps its own payload epoch, so its partials of the old epoch stop counting once the new epoch is in force and the request is `stale` (it needs a new request under the new epoch; nothing runs by accident). A guardian-path replacement (new DKG, new group key) voids every open action request at the moment it takes effect, not at the start of its delay, and the delay window itself still serves requests under the old key (their approvals expire in 24 h at most). A request that already has its `KindApprovalUsed` entry is finished and unaffected. This is one rule for both changes: a partial counts only for the epoch and group key named in its payload that are in force when it is used.

### Listen settings

On a node with identity on (a log), **`allow_remote` or a non-loopback `listen` without an holder set is refused**: at start (next to the listen check, `protocol/config.go:294`) and in `UpdateSettings` (turning `allow_remote` on is itself a guard key). The message names `ahto p2p holders set`. From the new reader on, an existing remote-open gateway without a set fails to start until one exists (open question 12). With identity off there is no log, no holder set and no gate; a gateway open to the network with sign-in off relies on the write token of ADR 0071, one secret (`invoke.go:79-92`). That stays a stated known limit; the gate is a members-network feature.

### Surface

- **Proto:** `needs_cosign` option; `QuorumRequest.Kind = KIND_ACTION`; fields `method`, `request_digest`, `summary`, `target`, `epoch` on `QuorumRequest` (output); `approval_id` on the marked requests as an optional header or field set by the SDK; `GetHolders`, `OpenCeremony`; the ceremony and partial entries are log entries, written through `SignQuorumRequest` and the ceremony calls, not a parallel approve rpc. REST under `/v1/identity/holders` and `/v1/identity/approvals`. The generated SDKs follow `mise run proto:sdk`; this RFC changes no SDK by hand.
- **CLI:** `ahto approvals list`, `show <id>` (method, the request in plain words, the digest, which holders contributed), `sign <id>` (reuses `p2pGuardianSign`, `cli/p2p_guardian.go:277`; rebuilds the summary from the payload and writes the partial with the holder's credential signature; `--print` and `--signature` for offline credential keys), `cancel <id>`; a marked command prints "needs 2 of 3 holders: id ..." and with `--wait` runs when complete. `ahto p2p holders list|set|open|reshare` (`set` is the guardian or CA path that opens the first DKG, the command the listen refusal names), and `ahto p2p holders deal|respond` for the ceremony steps (a gateway does them automatically for its own holder).
- **UI:** an Approvals page, built in the UI task, not by hand here; the design is the owner's to review first.
- **Phone:** the phone is the web app signed in with a passkey (RFC 0047, "Phone sign-in"). The credential-key signature on a partial is a WebAuthn assertion over an approval challenge. **This is new work**: the sign-in verifier checks the sign-in challenge (`webauthn.go:201-208`); an approval needs its own challenge format (SHA-256 of the payload and the partial, a distinct purpose so a sign-in assertion cannot be replayed as an approval and the reverse), origin and RP checks, and its verification inside `apply`, which has no session. A passkey has no trusted display: the page that shows the text is served by a gateway that may be the compromised one, so a passkey approval is blind signing of the summary hash. The CLI or an offline key rebuilds the text itself. Whether a passkey may approve class W is open question 7. The share itself does not live in the web app (above).
- **SDK, MCP:** the idempotency interceptor of RFC 0049 carries the `approval_id`; an agent over MCP gets `needs_cosign` as the error reason and the request id, and may never sign (a run credential is not a holder credential).


### Sequence

```mermaid
sequenceDiagram
    participant R as Requester (admin)
    participant G as Gateway (executor)
    participant L as Membership log (Raft)
    participant H1 as Holder 1
    participant H2 as Holder 2
    R->>G: RemoveRepository(repo), Idempotency-Key
    G->>G: authorize: grant ok, then gate: needs_cosign, no approval
    G->>G: resolve repo to id, build payload, summary, epoch
    G->>L: KindAction (payload, requester person, expiry)
    G-->>R: FAILED_PRECONDITION needs_cosign, request id, t = 2
    H1->>G: ahto approvals show id
    G-->>H1: the action in words, digest
    H1->>L: KindPartial (BLS partial + credential-key signature)
    H2->>L: KindPartial
    L->>L: apply checks each partial, person, epoch, not the requester
    R->>G: RemoveRepository(repo) with approval id, same key
    G->>L: read t partials, aggregate, verify ONE group signature
    G->>L: KindApprovalUsed (approval id, group signature): refused if already used
    G->>G: act (repository removed)
    G-->>R: ok
    R->>G: same call again, new key (replay)
    G->>L: KindApprovalUsed: refused, nothing runs
    G-->>R: approval_used
```

The ceremonies have their own flow on the same log: `KindCeremonyOpen`, then `KindDeal` from each holder, `KindResponse`, `KindJustify` only on a complaint, `KindCeremonyFinish`.


## Migration from the guardian quorum

- **Class Q stays on the guardians.** `SetGuardians`, `StartRecoveryRehearsal` and `RekeyCA` remain guardian-gated and unchanged. They are the recovery path of the holder set, so they cannot depend on it. No rpc moves from the guardians to the holders, and no rpc that guardians gate today becomes gated by both.
- **The eleven marked rpcs** are not guardian-gated today; they are gated by the holders from the day the first DKG finishes, and by nothing before (the existing admin grant check only).
- **Guardian keys do not become shares.** A guardian key is a cold Ed25519 recovery key; a share is a warm software secret used for routine approvals. A person may be both a guardian and a holder with separate keys.
- **The code is shared, not copied.** The first-draft design extended `quorum.go` with a new kind; that stays: request, expiry, cancel, caps and the sign entry shape are one implementation, and only the signature check differs (a credential-key signature plus a partial, instead of `ed25519.Verify` of a guardian key).
- **The guardians' recovery rehearsal** is extended to cover a fresh DKG by the guardians, so the fallback is exercised before it is needed.
- **Upgrade order:** the reader bump first (nodes below it are blocked), then the first DKG, then the gate. Until the first DKG is finished nothing changes for users.

## Risks

The study's objections stand as risks of the chosen base. None is a recommendation against it; each has a mitigation and a limit.

| Risk | Why it matters | Mitigation | What stays |
|---|---|---|---|
| **A ceremony for every membership change** | A joiner or leaver needs a resharing with at least t old holders dealing and every new holder responding; with the first draft it was one log entry | Windows of 24 h on the log, so holders answer when they can and nothing needs everyone at once; a gateway does its own holder's steps automatically; resharing keeps the group key; one reshare covers several changes; the guardian path if t holders cannot be reached | Membership change is slower and has failure states (`failed` ceremony, disqualification); a network with holders who are never reachable needs the guardians |
| **Phones and shares** | A phone cannot hold a share in hardware; a software share is a weaker secret | Shares live on a person's gateway or workstation in phase 1; the phone's passkey authorizes release; a partial also needs the credential-key signature, so a share alone is not enough; sealed at rest; revoke the credential at once on loss, then reshare | A share on a gateway is only as safe as that machine's account; a native-app share is software (above) |
| **The group signature hides the approver** | Reviewers want to know who approved | Each partial is a log entry with the holder's own credential-key signature; the executor requires them (decision 4); "Accountability" lists what is and is not attributable | A third party with only the group signature cannot attribute it; t holders working outside the log can sign without a record, which executors refuse and an outside verifier would not |
| **No post-quantum** | BLS12-381 falls to a quantum computer that computes discrete logs; so does a stolen group public key's secret. DKG commitments and public shares sit in the log forever, so a quantum adversary with the log gets the discrete log of the group key and of every public share | The credential-key signature is also required, and the log's key types include ML-DSA-65: a forger must break both, so one post-quantum factor keeps the gate; a hybrid KEM for deals (open question 6; the deals use a hashed ElGamal in G1, which is no more post-quantum than X25519 would be) is not relied on: it protects nothing the public commitments do not already expose; a post-quantum threshold scheme is a later migration (NIST's call of 2026-01-20 has no selection yet, Study 0071 4.0) | The group key alone is not post-quantum; a holder who keeps only classical credential keys loses the second factor; threshold ML-DSA has no Go library |
| **No audited Go library** | Consensus-critical crypto in the log (a verification bug forks or admits a forgery) with no public audit | See "Audit gap"; the gate ships dark until a review report; two implementations cross-checked on shared vectors; the apply rules check structure with the standard library where they can | The risk is reduced, not removed, until the review is done |
| **Pedersen DKG bias** | A rushing adversary can bias the distribution of the key; known, acceptable for signing but not for every use | Signing needs only unforgeability, not an unbiased key; the log orders messages, so there is no network rushing, though a late-dealing holder still sees earlier deals; the spike notes whether a commit-then-reveal round is cheap | The key distribution is not uniform in the strict sense |
| **The log carries more** | Deals, responses and partials are entries; sizes up to about 150 KB per DKG at n = 32 | n at most 32; ceremony entries are dropped from the checkpoint once finished, keeping the epoch, key and public shares | Log growth per ceremony |
| **Group key plus log partials cost more than k signatures** | The group signature is one object and the log already orders everything, so its main gain (one checkable signature) is only for a verifier outside the log, which ahto has none today (Study 0071 4.3) | The owner decided; the group signature is also a ready basis for a future bundle or external verifier | Complexity above the first draft's scheme A, accepted |

## Audit gap

- **No audited Go threshold library exists** (survey of 2026-12-11, Study 0071 4.0 and 4.1): `go.dedis.ch/kyber/v4` is MPL-2.0 and its README says it needs an independent review before security-critical use; the FROST Go libraries are untagged and unaudited; the only public audit found is for a Rust FROST library.
- **If kyber is used, pin a tagged release: `go.dedis.ch/kyber/v4` v4.0.2** (tag of 2026-04-14, current as of 2026-12; re-check against the proxy before the commit, as the repository rule says). Unmodified, MPL-2.0 is compatible with an Apache-2.0 program; a modified kyber file would stay MPL.
- **The starting point** is an implementation the owner licensed to ahto under Apache-2.0. Reuse what is sound; every part is reviewed, tested and given signed messages before use, and it gets the same review as any library. Anything adopted is stated in the commit that adds it.
- **Independent review before production.** Scope: the DKG and resharing protocol and its deterministic disqualification rules; the deal encryption; partial signing, aggregation and verification; hash to the curve and the domain tag; subgroup and point-at-infinity checks; rogue-key and share-substitution cases; constant-time behaviour; serialization; the `apply` rules that call them. The reviewer is independent of the authors. Until the report is attached, the gate ships dark: no enabling entry is accepted, and the first finished DKG cannot turn it on (open question 5). The spike's results do not replace the review.

## Post-quantum limit

Stated plainly: a threshold BLS group key is not post-quantum, and neither is any threshold scheme with a Go library today. The gate does not depend on it alone: it also needs each holder's credential-key signature, which may be ML-DSA-65 (a log key type today, `logv2.go:80`). A hybrid KEM on deals would not change this (open question 6). A forger must break the group signature and the credential signatures; the gate stays as strong as the stronger. What is lost against a quantum adversary is the group key's secrecy and the one-signature check for outside verifiers.


## Threat model

| Threat | What stops it | What does not |
|---|---|---|
| A compromised admin session or caller | the action needs t partials over the exact operation, caller, target and summary; a different request has a different payload | a holder who signs without reading; a passkey approval is blind to a lying page |
| A compromised holder (one share and key) | t >= 2 and distinct persons; its credential is revoked in the log at once and the share is replaced by resharing; it can contribute only to requests that exist, before they expire | a request the attacker opens and a second compromised holder completes |
| t-1 colluding or compromised | t > n/2 over persons; t-1 shares cannot make a group signature; in a ceremony, t-1 malicious holders make it fail safe (a ceremony survives n-t-1 disqualified) | t colluding holders: they can sign outside the log, which executors refuse; every partial in the log is attributable; the guardian path has a visible delay |
| Compromised target machine | for log-applied actions every node refuses an entry without the partials | root on the machine that owns the files: it can delete its own lake without asking anyone. Out of scope, said in the docs |
| Replay | the payload binds method, caller, operation, target, network, executor, epoch and expiry; use is an entry in the log | a clock far off (`WallSkew`); a restore of the whole log to an older head (step 5) |
| Downgrade to a non-co-signed path | the gate is in `authorize` after the grant check on both paths; the early returns are pinned by a test; the log fence blocks old nodes; the first DKG needs the CA or guardians; turning off needs t holders or the guardian delay; unsafe listen settings are refused | a node that has not yet received the fence (lease window); a gateway with identity off; the light CLI; `storage gc` and local file edits until each gets an rpc |
| Holders offline | the request stays open to the expiry; partials are non-interactive, so t holders may answer hours apart; cold keys sign with `--print` | an emergency that cannot wait: no break-glass in phase 1; guardian recovery stays |
| Ceremony abuse (a holder deals badly, stalls, floods) | complaints and justifications on the log; deterministic disqualification; one open ceremony; per-requester caps | a stalled ceremony fails and needs reopening; a flood is bounded by the caps |
| Share lost | reshare without it; revoke its credential first | fewer than t left: the guardians' fresh DKG after its delay |
| Holder set captured | the first DKG needs the CA or guardians; later changes need t holders of the epoch in force | colluding guardians, with the delay |
| Requester is a holder | the requester's person never counts | one human with two persons' accounts: an identity matter outside this RFC |
| Request flood | per-requester cap 4, action cap 16, separate from the guardians' 8 | a set of admins each filling their 4: bounded at 16 in all |
| Target changes after approval | the resolved id and the subtree are in the payload; a mismatch is `target_changed` | a change inside what is bound (a function's contents are bound by digest) |
| Library bug in the group code | the gate ships dark; cross-check of two implementations; independent review | until the review is done and attached |


## Phases

1. **Phase 1, the spike (first, before any gate).** In-process, three nodes, over the real membership log (a test harness, no network): DKG, reshare (a holder leaves, one joins), sign with partials in the log, aggregate and verify one group signature, a refused bad partial, a complaint and disqualification, an offline holder, a partial of an old epoch refused, the requester excluded, the used-approval entry once. Tests: table and property tests (any t of n sign, any t-1 cannot), vectors shared by the licensed implementation and kyber v4.0.2 (open question 4), and the size check against `maxFieldV2`; a **withholding-writer test** (a writer delays an honest holder's deal until its deadline: the disqualification is computed identically on every node, the bounds are re-checked at finish, a failed ceremony changes no state); a **robustness test with t-1 malicious holders** on both sides of n >= 2t-1 (bad deals, missing deals, a copied constant term); a **proof-of-possession test** (a deal without a valid Schnorr proof, or with another dealer's proof, is refused); a **subgroup and infinity test** (a public share, commitment or partial at infinity or off the subgroup is refused); a **domain-tag test** (a credential signature made for sign-in or the guardian quorum is refused as a partial's); a **key-bias test** (a dealer that withdraws after seeing commitments changes the qualified set but cannot pick the key, and the finished key still verifies); and a **reshare-open test** (an approval for one `KindCeremonyOpen` content cannot open another). **The no-cgo check:** `CGO_ENABLED=0 go build` of the new package and of `./entrypoint/check`, and `mise run build:light`, because the main binary is cgo for DuckDB and the grammars (ADR 0008) but the light build and the check must stay cgo-free and so must the verifier. The spike is behind a build tag and off by default; it writes no production state and enables nothing. Its output decides whether phase 2 is built as designed; the results go into this RFC and Study 0071.
2. **Phase 2, the gate.** Chunks, each with grouped tests; the spec first, as RFC 0036 asks:
   - (a) the option, `TestCosignMarked` with its exception list and the early-return pins;
   - (b) the spec: `GuardianQuorum.tla` gains `ActionApproval` as a **new kind with its own invariants** (the guardian invariant `NoQuorumOutlivesSet`, `GuardianQuorum.tla:281`, is false by design for it), and a **new spec `HolderCeremony.tla`** for the DKG and reshare state machine (phases, deadlines, complaints, disqualification, epochs). New invariants: `ActionNeedsTDistinctPersons`, `NoSelfApproval`, `ApprovalUsedOnce` (including after local state is lost), `EpochMonotonic`, `OldEpochPartialRefused`, `ReshareKeepsGroupKey`, `DisqualifiedNeverCounts`, `FinishEqualsRecomputed`, `OnlyGuardiansOrHoldersChangeSet`, `GuardianPathDelayed`, `OldNodeBlocked`, and cfgs for the replay after a lake wipe, the downgrade, a holder set with fewer than t + 1 persons, a stalled ceremony and a request flood; `Grants.oldnode.cfg` is the model to copy for the old node. TLC checks the protocol around the cryptography, not the cryptography;
   - (c) the group key type, the holder set in the log, the reader and `VerifyVersion` bump, `VerifyGroup`, the WebAuthn approval challenge;
   - (d) the request kind, the payload, the summary, resolved targets, `KindPartial`, `KindApprovalUsed` and its apply rule, the per-requester caps, the ceremony entries and their apply rules;
   - (e) the gate in `authorize` on both paths, the gateway-local flow, the `apply` rules for the log-applied rpcs, the listen refusal, the dark switch;
   - (f) CLI; (g) UI and phone.
3. **Phase 3, before the gate may be switched on:** the independent review of the Audit gap section, attached; the guardians' fresh-DKG rehearsal; the owner's go.
4. **Later:** a native phone share, a post-quantum threshold scheme when NIST selects one and a Go library exists (the request, payload and single-use rule stay; only the group check changes), push notification of a pending approval.

## Phase 1 results (2026-12-11)

The spike is built and passes. It is `src/p2p/threshold`, behind the build tag `threshold_spike` (off by default; without the tag the package is a documentation file only). It is not called by `authorize`, the log's `apply`, any rpc, the CLI or a gate, and it enables nothing. Run with `go test -tags threshold_spike ./src/p2p/threshold`; 10 s plain, 136 s with `-race` (the exhaustive subset property test is most of it).

**Built.** A Pedersen DKG and a reshare as pure records (open, deal, response, justify, finish), their deterministic apply rules in a `Ledger` that replays the real membership log (`p2p.LogV2`), and threshold signing with partials as log-entry-shaped records (request, partial, used-approval). The records are real entries of the real log: unknown kinds 0xF0 to 0xF7 with `FlagNonCritical`, so the log's own chain, signer and field-size rules (1024 bytes per field, `maxFieldV2`) apply to them unchanged and every other reader skips them. Holders are people of the real log (`KindPerson`, `KindCredential`); `Snapshot.Credential` maps a credential key to its person; the credential signature on a partial is `p2p.SignDomain` over `PartialCredMsg` under the tag `ahto-partial-cred` (version, network, request id, epoch, group key id, partial), checked by `p2p.VerifyDomain`. Three replicas of the log, each with its own ledger, are compared after every ceremony.

**Code.** kyber v4.0.2 (MPL-2.0 `LICENSE` in the module; unmodified; no `replace`; tagged; the newest on the proxy on 2026-12-11) supplies the BLS12-381 groups (`pairing/bls12381/circl`), the polynomial and Lagrange code (`share`) and the point recovery; `tbls` is the cross-check only. The pure-Go dependencies it adds are circl (bumped to v1.6.5, the newest) and fixbuf; none has cgo files and none is in the dependency graph of `./entrypoint` or `./entrypoint/check` (checked with `go list -deps`). govulncheck finds nothing in them (its one finding is the existing kad-dht advisory GO-2024-3218, reached through `src/p2p`). **Nothing was copied from the implementation the owner licensed, and this is why.** Its DKG messages are unsigned, so a holder cannot be held to what it sent and the log's accountability has nothing to carry; it has no proof of possession of the constant term, so a rogue-key deal is not refused; it wraps kyber's own DKG handler over a pub/sub transport tied to a validator set, so it has no deal, response and justification records that a log can replay; and its signing is kyber's own `tbls` with kyber's default tag, which cannot carry the RFC's tag. Reusing it would have meant rewriting every one of those parts. The spike therefore uses kyber v4.0.2 directly, with its own DKG, reshare and ledger. The spike keeps its design (Pedersen phases, signatures in G1 and keys in G2) and writes the rest on kyber's primitives. So open question 4's "vectors shared by the licensed implementation and kyber" reduces to the spike against plain kyber `tbls`.

**The tag.** kyber's `bls` and `tbls` always hash with the default tag `BLS_SIG_BLS12381G1_XMD:SHA-256_SSWU_RO_NUL_`. kyber's circl G1 point has `Hash2(msg, dst)`, so the spike signs, verifies and aggregates itself with `BLS_SIG_BLS12381G1_XMD:SHA-256_SSWU_RO_NUL_AHTO-ACT-V1` and uses only the point and share code of kyber. With the default tag the spike's partials and recovered signature equal kyber `tbls` byte for byte, and kyber verifies them; with the ahto tag the signature verifies only under the ahto tag. The hash to curve matches the RFC 9380 J.9.1 vector for the empty message (x coordinate).

**Tests (all pass, also under `-race`).** `TestAnyTSignAndT1Cannot` (every subset of five shapes up to n = 7; t sign, t-1 cannot), `TestVectorsAgainstKyberTBLS`, `TestHashToCurveVector`, `TestDKGSharesUnderKyber` (shares made by the ceremony sign and verify under kyber `tbls`), `TestDKGAndSign` (DKG, three nodes, used-approval once), `TestReshare` (a holder leaves, one joins, the group key is unchanged, the new set signs under the old key, an old-epoch partial and a partial of a leaver are refused), `TestReshareOpenBinding`, `TestOfflineHolder` (finishes at n' = 4; fails with no state change at n' = t), `TestWithholdingWriter`, `TestMaliciousHolders` (six shapes on both sides of n >= 2t-1, with t-1 malicious and with the most the finish bound allows; bad share, missing deal, copied constants, zero proof, infinite commitment), `TestProofOfPossession`, `TestSubgroupAndInfinityRefused`, `TestInfinityInDealRefused`, `TestDomainTag`, `TestKeyBias`, `TestComplaintsAndJustification` (four cases), `TestBadPartialsRefused` (wrong share, wrong message, wrong tag, the requester, a non-holder, a second partial of one person, a use with t-1 partials, a use logged by a node that is not the executor), `TestSizesAndTimes`.

**Measured (Apple silicon, one core, in process).**

| Item | Size or time |
|---|---|
| partial and group signature | 48 bytes each |
| group key, public share, commitment | 96 bytes (G2) |
| scalar, masked share | 32 bytes |
| deal body, n = 3 / 5 / 9 / 17 / 32 (t = 2 / 3 / 5 / 9 / 17) | 472 / 636 / 964 / 1620 / 2898 bytes |
| commitments alone (t x 96) | exceed one field (1024) from t = 11; 1632 bytes at t = 17 |
| opening spec at n = 32 | about 3.1 KB |
| make one deal, n = 32 / verify it (proof and 32 share checks) | 13 ms / 207 ms |
| partial: sign / verify / aggregate 3 | 0.2 ms / 2.3 ms / 0.6 ms |
| full DKG of five holders over the log and three replicas | about 0.2 s |

A field holds at most 1000 bytes of a record body; the deal, the opening and the finish are split over up to five fields (the log allows seven), so the spike runs on the log with no wide-entry reader. Against `maxFieldV2` the answer is: partials, signatures, keys and shares fit one field; commitments fit one field only up to t = 10, and a deal, an opening or a finish needs two to five fields. Without chunking, `maxFieldV2` is exceeded at t >= 11, so phase 2 either chunks as the spike does or takes the wide-entry reader.

**What worked.** Everything in the Phases list for phase 1 ran: the ceremony records, deterministic disqualification (the three replicas reach the same result in every test), the finish recomputed and compared byte for byte, bounds re-checked at finish, the one-open-ceremony rule, the reshare approval bound to the exact opening, partials refused for a wrong share, tag, epoch, person or requester, single use of an approval, and the check that only the named executor's node key may log the use. The cgo-free builds pass: `CGO_ENABLED=0 go build` of the package (with and without the tag) and of `./entrypoint/check`, and `mise run build:light`.

**What failed, and deviations from this RFC.**

1. **The robustness condition cannot hold with the other bounds.** The RFC asks `t > n/2` (so `n <= 2t-1`), at least `t + 1` distinct persons at finish, and states robustness against `t-1` malicious holders when `n >= 2t-1`. With `t-1` holders disqualified, `n-t+1 <= t` are left, fewer than `t + 1`, so the finish bound refuses the ceremony. A ceremony survives exactly `n-t-1` disqualified holders and never `t-1`. The spike tests both: with `t-1` malicious holders every shape ends as a failed ceremony with no state change and never a wrong key; with `n-t-1` it finishes and the honest holders sign. Either the condition is restated (survives `n-t-1`, not `t-1`) or the finish bound is relaxed to `n' >= t` with at least `t` persons, which restores the claim at `n = 2t-1` but lets one more holder block every future signing. Recommendation: restate, because a set with exactly `t` holders left has no spare.
2. **Deal encryption is not X25519 (open question 6).** The RFC's literal justification rule disqualifies a complainer whose accusation the dealer's revealed share rebuts. A dealer that sends an undecryptable ciphertext to an honest holder and then reveals the correct share would get the honest holder disqualified (the test `a bare complaint is rebutted by a valid justification` shows it). The spike masks each share with a one-time pad derived from a G1 point (a hashed ElGamal in the BLS group: the dealer's one point `E = rG`, the holder's KEM key `xG` in G1, 48 bytes), so a complaint can carry the point `xE` with a discrete-log-equality proof and anyone can decrypt and judge. A complaint with a valid proof decides at once (the dealer is disqualified if the share is wrong, the complainer if it is right, even when the dealer then justifies); a bare complaint falls back to the RFC's justification rule. A deal at n = 32 is about 1.5 KB smaller than with a sealed box (32 bytes per recipient instead of 80) and a proof costs 64 bytes per complaint. It is no more post-quantum than X25519.
3. **The finish carries the commitments, not the public shares.** The public shares are computed from them, so the entry is smaller (at n = 32 it is about 1.8 KB, not 4.8 KB) and the check "equals what `apply` recomputes" is the same.
4. **The apply rules are not in the log's `apply`.** They run in a `Ledger` that replays the log, so the real log still stores a refused record's bytes; "refused, not stored" means recorded in `Ledger.Refused` and not counted. Phase 2 moves the rules into `apply`. Deadlines and the credential check use the log head's time and the snapshot the ledger reads when it applies, not the snapshot at each entry's index.
5. **Minimal request.** The request record carries the method, the executor, the expiry (at most 24 h), the operation, target and summary digests, and the requester's person. There are no per-requester caps, no resolved targets and no gate; those are phase 2.
6. **Credential keys in the tests are Ed25519.** P-256 and ML-DSA-65 go through the same `p2p.VerifyDomain`, but no test made a wide entry.

**Not proven here.** No network, no concurrency between nodes, no timing under load. G2 points at infinity and garbage are refused, but the off-subgroup test builds a G1 point only (a G2 point outside the subgroup was not constructed); both groups use the same circl check. The proof of possession and the decryption proof are Schnorr and Chaum-Pedersen proofs written for the spike with a SHA-512 hash to scalar; they are not reviewed. Constant-time behaviour, serialization corner cases and the rogue-key and share-substitution cases beyond the tests are for the independent review (Audit gap). The TLA+ models are not written. Nothing in this section replaces the review.

### Security read of the spike (2026-12-11, head 9d748037)

An independent read of the spike put it on HOLD for any wiring and found it sound as an unwired spike (subgroup and infinity checks, the proof-of-possession transcript, the proven complaint deciding first, deterministic replay and the robustness finding were confirmed). Each finding and its resolution in the next commit:

| # | Sev | Finding | Resolution |
|---|---|---|---|
| 1 | MED | Phase windows and the finish gate used the entry's own time, which its signer chooses | First read: the ledger used the log head's time with a cap of 3600 s per entry. Second read (head f0daa6be): that cap added up across entries and ran before the kind filter, so N cheap entries moved the clock N hours. Now the clock is the head's time and only an accepted record signed by a holder (open, deal, response, justification, partial) advances it, by at most 3600 s per record; entries of other kinds, refused records and node-written records (request, finish, used-approval) never move it, and a node-written record is judged at min(its time, clock + 3600 s) without moving the clock (`TestCheapEntriesDoNotMoveClock`, `TestHeadTimeNotEntryTime`). The first entry, the genesis, sets the clock uncapped because the genesis is trusted. The real log refuses an entry older than the one before it, so backdating is closed. Residual: a writer can still skew a deadline or an expiry by up to 3600 s, and a holder's own record by the same per record. Phase 2: the log enforces a monotone, bounded entry time (a MUST-FIX, see the stalled clock below) |
| 2 | MED-LOW | A response could carry up to 255 unchecked, duplicate complaints (cost) | A response is refused if it has more complaints than dealers, a duplicate, or a dealer that is not a dealer slot (`TestComplaintCapsAndCanonicalChunks`) |
| 3 | LOW | KEM keys in the opening carry no holder signature, so an opener could list a key it knows | A holder refuses to deal or respond in an opening that lists another KEM key for its slot (`TestOwnKEMAndMethod`) |
| 4 | LOW | Unsolicited, repeated or unverified justifications | Refused unless a complaint asked for it; the first one wins; `DeriveShare` checks a justified share against the commitments |
| 5 | LOW | The decryption proof's transcript omitted the ceremony and the recipient | Both are in the challenge; the second read also added the dealer slot |
| 9 | LOW | (second read) A repeated slot inside one justification body collapsed silently | Refused while reading |
| 6 | LOW | A reshare approval's method was not checked | The request's method must be `reshare` (`TestReshareOpenBinding` uses it) |
| 7 | LOW | Different chunk splits of one body gave different request ids | `joinFields` requires every chunk but the last to be full and the last non-empty (`TestCanonicalChunks`) |
| 8 | LOW | Shares, KEM key and plain shares are never zeroed | Follow-up for phase 2 (a share store and wiping belong with the share storage design) |

The second read (head f0daa6be) passed the complaint limits, the own-KEM check, the justification rule, the reshare method, the canonical chunks and the hashed ElGamal, and found no kyber or circl in any shipped binary; its one MEDIUM is finding 1 above. **Stalled clock (MUST-FIX for phase 2, found 2026-12-11 and documented by `TestStalledClockDoesNotExpireApproval`).** The ledger's clock moves only on accepted holder-signed records (`Ledger.Apply`, the switch after `l.apply`), and a used-approval entry is judged at `min(its time, clock + 3600 s)` without moving it. If no holder record follows the last partial, the clock stalls there, so a used-approval entry is judged at most one hour after that partial however late it really is, the 24 h expiry is never reached, and an approval that looks unexpired can be used days later. Nothing in the code prevents it. The spike accepts this as a known-unsafe limit; phase 2 must take time from a log-enforced, monotone, bounded entry time (and the executor must compare it with its own clock) before any gate is enabled.

Not checked by the reads: constant-time behaviour, the TLA+ models, the hash to curve beyond the vector.

## Security read 2026-12-11

> Written against the first draft's design (an approver set of k separate signatures). Where it says "approver set" read "holder set", and where it says "k approvers" read "t holders". The gate, binding, single-use and early-return findings are unchanged by the owner decision of 2026-12-11; the findings on `CheckGuardians` over keys (6), the quorum's Ed25519-only check (1) and set-change voiding (5) now concern the holder set and the partial check as described above. Question numbers in the table (3, 5, 7, 8, 9) are the first draft's and no longer match the list at the top. The security read has not been repeated on this revision (Not proven).


An independent read of the first draft, before the owner decision (head f599d419), against origin/main put it on HOLD. Each finding and where it is closed. "Verified" means the file and line were read on origin/main 0cd79797.

| # | Sev | Finding | Verified against code | Resolution |
|---|---|---|---|---|
| 1 | HIGH | The text said the log maps key to person and P-256, ML-DSA and passkeys count with no new crypto | Right on the quorum: raw 32-byte Ed25519 set (`quorum.go:117`), `ed25519.Verify` only (`:420`), proto says "only Ed25519 for now" (`identity.proto:1069`). The log does map credential key to person (`KindCredential`, `snapshot.go:325`), and `VerifyKey` (`logv2.go:413`) checks all three key types, but neither is used by the quorum, and the passkey verifier takes a sign-in challenge | "No new crypto" removed. Approver set of credential keys, one helper over `VerifyKey`, a WebAuthn approval challenge, a new reader and `VerifyVersion`, a spec update: chunks (b), (c) |
| 2 | HIGH | The gate inside `Authorize` is skipped by early returns; `Reauthorize` is the same function; gateway-local actions have one peer as the gate | Early returns at `authorize.go:75`, `:96-100`, `:102`, `:113`, `:123`, `:129`; `Reauthorize` calls `authorize` with `journal=false` (`:52-55`); `RemoveRepository`, `Function.Remove`, `RemoveTask` act on this gateway's own files | Gate runs after the grant check on both paths, `consume` only on `Authorize`; each early return listed and pinned by `TestCosignMarked`; gateway-local actions write a used-approval entry to the log; the single-peer limit for root on the machine is stated |
| 3 | HIGH | Gate off until a set exists; first set by one admin; loopback sign-in off has no gate; `allow_remote` plus write token is one secret | `invoke.go:79-92` (`allowWrite`), `:133` (`WritesNeedToken`); `config.go:294`; `!s.on()` at `authorize.go:75` | First set needs the CA key or k guardians, not a session; `allow_remote` or a non-loopback listen without a set is refused at start and in `UpdateSettings` on a node with identity on. With identity off the gate cannot exist: stated known limit (ADR 0071's token stays). Upgrade impact is open question 12 |
| 4 | HIGH | The digest covers the body only, executor any; the record deletes on completion; the local used-set is lost on a wipe | `records.go:470-475` (a call with no key is not recorded); `quorum.go:433-435` (a completed rehearsal request is deleted); `authorize.go:139-152` resolves a repo only for scoped callers; `ResolveRepo` is false for an empty name (`source.go:847`); `RemoveTask` deletes the subtree found at apply time (`task/write.go:399-413`); `operation_id_reused` and the operation id do not exist in code | Payload binds caller person, operation id and request key, the resolved target (subtree for tasks), summary hash; the used-approval id is a log entry for every action, also gateway-local; an Idempotency-Key is required on marked calls; the request record is a convenience, not the single-use guarantee; RFC 0049's operation id is a dependency the gate can compute itself until it is built |
| 5 | MED | A set change voids all open requests; one approver can starve | `quorum.go:437-449` clears `s.quorums` on a set change | Only requests signed by a removed key lose that signature (spec invariant `SetChangeVoidsOnlyRemoved`) |
| 6 | MED | `CheckGuardians` lets an admin put all keys on one person's devices | `CheckGuardians` checks keys only (`quorum.go:117-132`) | At least k + 1 distinct persons in the set, k >= 2, requester's person never counts, `n/2 < k` read over persons. Exact numbers are open question 2 |
| 7 | MED | Old peers ignore the option for locally handled REST calls | An unknown method option is ignored by an old binary; `blocked` fences nodes that apply the `KindMinReader` entry (`snapshot.go:640`); `GetNetworkPolicy` shows no versions (`policy.go:23`) | The first-set entry writes `KindMinReader` first; refused while a voter has not applied it; partition window and own-socket calls (`authorize.go:85`) stated as a known limit; seeing non-voters' versions is open question 11 |
| 8 | MED | Guardians can sign a new approver set alone | By design of the guardian quorum | Stated: guardians outrank approvers so recovery works; that path has a log-visible delay (default 48 h, minimum 24 h), an alert event, and a veto by k approvers inside it. Delay length is open question 7 |
| 9 | MED | `FunctionService.Call` and agent runs invoke rpcs in-process with `NeedFor` and `Builtin` lowering | `Call` runs a sandboxed module or built-in; the host has no rpc reference (`src/function/host.go`); `NeedFor` lowers only `FunctionService.Call` itself (`mcpbuiltin.go:246`); agent runs call over the gateway's MCP route with a read credential (`cli/mcpheaders.go:314`); every surface ends in `Invoke` (`invoke.go:189`) | Same gate for all; no in-process path to a marked rpc found; `TestCosignMarked` asserts a marked rpc is never lowered. A run cannot present an approval it did not get: the approval id is bound to the caller's person |
| 10 | LOW | Open-request cap 16 can be flooded by one admin | `maxOpen` 8 counts every kind but the rekey (`quorum.go:357`) | Per-requester cap 4, action cap 16 apart from the guardians' 8. Numbers are open question 2 |
| 11 | LOW | Phone and WebAuthn blind signing | no trusted display exists for a passkey | Summary text hashed into the payload; offline and CLI signers rebuild it; a passkey approval is stated as blind to a lying page. Whether a passkey may approve class W is open question 5 |
| 12 | LOW | The "hide approvers" DKG trigger conflicts with accountability | n/a | Removed as an automatic trigger; it is open question 3 |
| 13 | HIGH | (found while checking) `CreateInvite` takes the admin role | `invites.go:113` and `roles.go:36` (`grantSet`); `identity.proto:167`, `p2p.proto:45` both `NEED_ADMIN` | Both rpcs are marked with a predicate on the role bits; gated in `apply` at `KindInvite` |
| 14 | MED | (found while checking) `RevokeRole` and `SetNetworkPolicy` write several entries, not atomically | `roles.go:179-203`, `policy.go:160-168` | The approval binds the ordered list of entries; partial writes are a known limit until the log has a batch |
| 15 | MED | (found while checking) `UpdateSettings` is not log-applied | `settings/settings.go:192` writes a saved file | Stated gateway-local; recorded with a used-approval entry like the other local rpcs |
| 16 | MED | (found while checking) log entries are signed by the node's delegated admin key; the caller is only a field | `invites.go:73-82` (`actor` is a field), `snapshot.go:670` | The human decision reaches the log only through the approval; this is why `apply` must check approvals and why the payload binds the caller's person |

Items the read did not check, and what I found: **the apply path of each of the nine rpcs** (table above); **gRPC and MCP routing beyond `invoke.go`** (every surface ends in `Gateway.Invoke` or `Gateway.Call`; `catalog.go:72`, `grpc.go:35`, `http.go:308`, `ws.go:227`, `jsonrpc.go:154`, `mcp.go:288`, `mqtt.go:283`, `graphql.go:57`); the in-memory pipe is reachable only through the gateway; **RFC 0049 retention** (the record's `key_ttl` exists; it is keyed on an optional key, so it is not relied on for single use); **the TLA+ spec** (read: no invariant of `GuardianQuorum.tla` covers persons, single-use or a set change that keeps requests; the new kind needs its own, chunk (b)). Not done: nothing here ran; the spec is described, not written.

### Second read, of the threshold BLS rewrite (head bd77fa32, 2026-12-11)

An independent read of the rewrite put it on HOLD with eight points; it found the accountability finding and the kyber pin sound. Each point and where it is closed:

| # | Sev | Finding | Resolution |
|---|---|---|---|
| 1 | HIGH | A reshare opened by a generic action approval could be spent on a ceremony that names attacker holders | The approval payload's target is the SHA-256 of the exact `KindCeremonyOpen` content (holders, t, n, epoch, deadlines, old epoch); `apply` refuses any other open (table "Ceremonies as log entries"); spike test |
| 2 | MED | `apply` on `KindApprovalUsed` only refused a second id, so any admin node could burn an approval or log a use without partials | `apply` requires t valid partials for that digest, the named executor, a live approval and a group signature that verifies (Signing, step 5) |
| 3 | MED | The credential-key signature used the shared `VerifyKey` on a raw digest with no domain | Signed bytes start with `ahto-partial-cred`, a version byte, network, request id, epoch, group key id and partial (Signing, step 1); spike test |
| 4 | MED | No BLS suite or DST; subgroup and infinity checks only in the audit scope | Suite named (min-sig: public keys G2, signatures G1), RFC 9380 hash to curve with an `AHTO-ACT-V1` DST; infinity and non-subgroup points are an `apply` rule for shares, commitments, partials and the group key (Signing, step 2); spike test |
| 5 | MED | A writer can delay entries past a deadline and get an honest holder disqualified; unstated whether a disqualified dealer keeps a share; t > n/2 not re-checked | Stated; the deadline counts only when the log head's time passes it; a disqualified dealer keeps no share; bounds re-checked at finish; withholding-writer spike test (Ceremonies) |
| 6 | MED | The hybrid KEM does not protect the group secret from a recorder: public commitments already expose its discrete log | The claim is dropped everywhere; only the ML-DSA credential signature alongside the group signature gives post-quantum strength; open question 6 reworded (Risks, Post-quantum limit) |
| 7 | LOW | No proof of possession of the DKG constant term; robustness bound unstated | Schnorr proof in `KindDeal`, bound to ceremony, epoch and dealer index; n >= 2t-1 stated, shapes below it fail safely; tests with t-1 malicious holders (Holder set, Ceremonies, Phases) |
| 8 | LOW | Wrong question references; `ahto p2p holders set` missing; in-flight requests unstated | References fixed to questions 11 and 12; the CLI list names `set`; one rule for requests in flight at an epoch change or a guardian-path replacement (Enabling) |

Third read, of the fixes (head 2374dee2, 2026-12-11): PASS with three small gaps, closed in the next commit:

| # | Sev | Finding | Resolution |
|---|---|---|---|
| N1 | MED | "Executor equal to the named one" checked only a field, so any admin node could log the use first and burn a complete approval | `KindApprovalUsed` must be signed by the named executor's own node key (Signing, step 5) |
| N2 | LOW | The head-time deadline rule covers only a stalled writer; "reopened by the same approval path" conflicted with single use | Stated that a malicious writer, which stamps entry times itself, is not stopped; a reopen needs a new approval (Ceremonies) |
| N3 | LOW | Pedersen DKG key bias unstated | Stated in the holder-set rules; a key-bias test is in the spike list (Phases) |

Not read by that review: the TLA+ claims and the Study diff.

## Where the open questions are

The list is at the top of this document, after the title.

## Not proven

- The spike of phase 1 ran on 2026-12-11 ("Phase 1 results"); no TLA+ model ran. The TLA+ models are described, not written.
- That kyber v4.0.2, or the licensed implementation, builds with `CGO_ENABLED=0` and produces the stated sizes is expected, not tried; the spike answers it.
- That Pedersen DKG with resharing and the complaint rules above stays robust across n up to 32 and t > n/2 is not checked; the spike tests it and the bounds are narrowed if it fails.
- That a gateway's log writer can be reached for the used-approval entry from every node is not checked (`s.Writer`).
- Passkey assertions as credential signatures on partials (the new challenge format) are expected, not tried.
- That `KindPartial` and the ceremony kinds may be authored offline (in `OfflineKinds`, `snapshot.go:1146`, as `KindQuorumSign` is) is not checked.
- The accountability result is a code reading of the log's signing path (`snapshot.go:671`, `quorum.go:420`, `logv2.go:413`, `snapshot.go:325`), not a test; the spike proves it.
- A second read (head bd77fa32) found eight points, all closed above; this revision (the fixes) has not been read again.
- The expiry, t and n bounds, windows, caps and the delay are proposals.
- `RekeyCA` by guardian key (`src/identity/authorize.go:102`) stays outside the gate: it is authorized by the guardian quorum path, not by the holders, so a caller who holds guardian keys is not stopped by the holder set; the guardian quorum is its only check.
- The scheme survey (Study 0071, 4.0) is one day of web research; several papers were read through search summaries only.

## Reuse and duplicates

Reuses: `Quorum`, `Payload`/`ParseQuorum` style, `signQuorum`, `cancelQuorum`, `Guardian.SignQuorum`, `SignQuorumRequest`, `p2pGuardianSign`, `CheckGuardians` (read over persons), `VerifyKey` and `VerifyDomain`, `KindCredential` and `Snapshot.Credential`, `KindQuorumSign`'s field-carried-signature pattern, `KindMinReader`, the `needs` and `long_lived` option pattern, `TestLongLivedStreamsMarked`, the RFC 0049 request record, `Grants.oldnode.cfg`, and the licensed implementation's DKG and BLS code where sound. Duplicates found are listed in Study 0071 section 6; the gate must call one signature-check helper over `VerifyKey` for credential signatures instead of adding a fourth, and `VerifyGroup` is the only new verifier.
