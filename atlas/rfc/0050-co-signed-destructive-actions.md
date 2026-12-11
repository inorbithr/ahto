---
kind: rfc
number: 50
title: Co-signed destructive actions
status: proposed
date: 2026-12-11
public: false
summary: "A destructive rpc on a members network runs only after k approvers, distinct persons from a named approver set and never the requester, have signed the exact operation. It reuses the request, sign, expire and cancel shape of the guardian quorum of RFC 0014, but it is new work in the log and the verifier: an approver set of credential keys (the log already maps each to a person), signatures of all three key types, a WebAuthn challenge format, a used-approval entry in the log, a gate in Authorize after the grant check on both call paths, and an apply rule per log-applied rpc. One new method option (needs_cosign, 51003). A group key by DKG is a later phase, only if the owner answers an open question. An independent security read of 2026-12-11 put the first draft on hold; each finding is closed in the design or stated as an open question or known limit in 'Security read 2026-12-11'. No code until the owner approves this RFC."
---

# Co-signed destructive actions

## Open questions for the owner

1. Who approves by default, a new approver set or the guardians? Recommendation: a separate named approver set, the guardians only as the delayed fallback, because guardians are cold recovery keys and routine approvals would wear that path out.
2. The numbers: k floor 2, default 2 of 3, at least k + 1 distinct persons, expiry 24 h, 4 open requests per requester and 16 in all? Recommendation: yes as proposed; they are cheap to change before code.
3. Is hiding who approved ever wanted (it would move a threshold scheme up; the survey picks BLS then)? Recommendation: no; it conflicts with accountability, so it is not a trigger for phase 2.
4. Break-glass: may one admin act alone after a time lock while the approvers are away? Recommendation: not in phase 1; the guardian path with its delay is the way back.
5. May a passkey on a phone approve class W rpcs (grants, invites, policy, admit, settings), or only class D? Recommendation: class D only by passkey; class W needs the CLI or an offline key, because a passkey signs a text shown by a page the gateway serves.
6. `storage gc` and the other CLI-only commands: give each an rpc or leave them single-admin? Recommendation: an rpc for `gc` (it makes `RemoveRepository` final); the rest stay local.
7. Guardian-path delay for replacing the approver set: 48 h default, 24 h minimum, approver veto? Recommendation: yes as proposed.
8. How is a non-voter node's binary version known, so the gate is enabled only when every node enforces it? Recommendation: add the reader version to the peer hello and refuse enabling until all report the new one.
9. Should a members gateway open to the network (`allow_remote`) with no approver set refuse to start after the upgrade? Recommendation: refuse, with a message naming `ahto p2p approvers set`; one release of warning first only if the owner has such gateways today.
10. Phone push notification of a pending approval in phase 1? Recommendation: later; it needs a channel the repo does not have.
11. Local gateways with sign-in off and the light CLI have no gate: acceptable (PRD 0001)? Recommendation: yes; state it in the docs.
12. Should a threshold group key ever be the base? Recommendation: no (survey of 2026-12-11, Study 0071 4.0b). If the owner wants one anyway, the best scheme is threshold BLS with the internal implementation as the starting point, runner-up FROST with ROAST; both need an independent review first.
13. May the first approver set be confirmed out of band by the humans, and may `RekeyCA` by guardian key stay outside the gate? Recommendation: yes to both; they are stated limits.

PRD 0001 (sign-in only on members networks), PRD 0012 (applied once). Extends RFC 0014 (identity, guardians, the quorum), RFC 0049 (operation id and request key; ADR 0074), RFC 0036 (formal specs), RFC 0047 (reader versions). One binary, no cgo (ADR 0008). Study 0071 holds the facts and the comparison. Status: proposed; no code until the owner approves.

## Asked (owner, 2026-12-11)

A destructive action on an ahto network is carried out by a peer only after several approvers co-sign it, so one compromised machine or one person alone cannot push it through. Distributed key generation, a group key held in shares, is to be considered as the basis.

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

## Decision

1. **Phase 1 is scheme A of Study 0071: a new quorum kind on the approvers' own keys. It is not "no new crypto".** The first draft said so; the read of 2026-12-11 showed it was wrong (finding 1). New work in chunk (c): an approver set of credential keys with the person read from the log; one verification helper over all key types (built on `VerifyKey`); a WebAuthn challenge format for approvals; a used-approval entry; a new reader version. Spec impact: `GuardianQuorum.tla` is extended with a new kind whose invariants differ from the guardian ones (listed under Phases).
2. **DKG is not the base.** Reasons: no one holds a key whole in A either; A records who approved; A works with passkeys and ML-DSA keys; it needs no online quorum; B and C need a new key type, a new spec, an unaudited Go library and a ceremony per membership change. Hiding who approved is not a trigger for phase 2; it is an open question for the owner (question 3).
3. **One option marks the rpc:** `bool needs_cosign = 51003` in `ahto.options.v1`. The gate sits in `authorize` after the grant check has passed, on both `Authorize` and `Reauthorize` (see "The gate").
4. **The approvers are a named set per network** in the log: credential keys, k, with the rules in "The approver set".
5. **An approval is for one operation.** It binds the method, the caller's person, the operation (RFC 0049 operation id and request key), the resolved target, the network, the executor and an expiry of at most 24 h, plus a hash of a plain-language summary. Its use is recorded in the log, for every action, including the ones on one gateway's own files.
6. **Log-applied actions are enforced by every node inside `apply`; gateway-local actions are enforced by that gateway and recorded in the log.**
7. **The gate cannot be enabled by one admin session, and not while a node that does not know it can still serve calls.**

## Design

### The rpcs

Marked in phase 1 (eleven after the read; Study 0071 section 1): class D `SourceService.RemoveRepository`, `FunctionService.Remove`, `TaskService.RemoveTask`, `IdentityService.Revoke`, `IdentityService.RevokeRole`; class W `IdentityService.SetNetworkPolicy`, `IdentityService.GrantRole` (admin or whole-network grants), **`IdentityService.CreateInvite` and `P2PService.CreateInvite` (an invite may carry the admin role: `grantSet` takes the same roles as `GrantRole`, `invites.go:113`, so without it an invite is a way around the grant gate; found in the read)**, `P2PService.AdmitMember`, `SettingsService.UpdateSettings` (guard keys). The three rpcs of class Q (`SetGuardians`, `StartRecoveryRehearsal`, `RekeyCA`) stay on the guardian quorum. `TestCosignMarked` (in the style of `TestLongLivedStreamsMarked`, `src/protocol/longlived_test.go`) fails when a `NEED_ADMIN` rpc named Remove, Revoke, Delete, Drop or Destroy is neither marked nor on a named exception list; it also fails when a marked rpc is a stream, is `NEED_PUBLIC`, is in `idleOK`, or can be answered before the grant check (below). A small predicate per rpc says whether this request needs co-signing (GrantRole, CreateInvite, UpdateSettings only).

### The gate

`authorize` (`authorize.go:59-188`) returns early in these cases; the gate must not be skipped by any rpc it covers, and the test pins each:

| Early return | Line | Why the gate does not apply, and how it is pinned |
|---|---|---|
| identity off (`!s.on()`) | 75 | no log, no approvers: known limit (Security read, finding 3); the gateway refuses unsafe listen settings instead |
| `NEED_PUBLIC` rpc of the identity service | 96-100 | none of the marked rpcs is public; `TestCosignMarked` refuses marking one |
| `RekeyCA` proved by a guardian key | 102 | class Q, the guardians' own quorum |
| `idleOK` (`GetSession`, `SignOut`) | 123 | not marked; the test asserts the empty intersection |
| `SignQuorumRequest` | 129 | not marked; the signature is its own authority |
| public visitor (read only) | 113 | reads only |

The gate is a function called where the grant check ends in an allow for a marked rpc (the `write` case, line 164, and the `network.admin` case, line 179), not at the top. A refused grant is refused as today and opens nothing. `Authorize` passes `consume = true`; `Reauthorize` (streams, `journal=false`) runs the same check with `consume = false`, so it never uses up an approval. Marked rpcs are unary, so `Reauthorize` never meets one; it is covered by the test, not by hope. The check order is: the grant, then the lease rules already above it, then the gate.

Other callers of the rpcs, read on 2026-12-11:

- Every transport ends in `Gateway.Invoke`, which calls `Options.Authorize` (`invoke.go:189`) before any backend call. Local services sit on an in-memory pipe (`src/inproc`) reachable only through the gateway's `backends`.
- `FunctionService.Call` is itself an rpc (`NEED_RUNS_DISPATCH`, lowered to read for a built-in by `NeedFor`, `mcpbuiltin.go:246`). The function it runs is a sandboxed module or a built-in over the lake; the function host (`src/function/host.go`) has no gateway or rpc reference, so a function cannot call a marked rpc. No in-process path to a marked rpc was found.
- Agent runs reach the gateway over its MCP route with a per-run credential holding read on one repository (`cli/mcpheaders.go:314-322`); every call goes through `Authorize` like any other. A run cannot hold an approver key (a run credential is a read grant; an approver key is a credential in the approver set).
- Not through the gateway: the light CLI (`src/light`) runs services in one process with no identity; and `ahto p2p admit` and `ahto p2p revoke` sign log entries with the CA key on the node. The first is single-user with identity off (known limit). The second is covered because the rule is also in `apply` (below), where a CA-signed entry without an approval is refused on every node.

### The binding

The payload (tag `ahto-act`, version, in the style of `Quorum.Payload`, `quorum.go:226`) is built by the approver's signer from fields it can read and show, never from a digest handed over (`Guardian.SignQuorum` pattern, `authority/guardian.go:89`):

- the request id (hash of the opening entry), the network, the executor (peer id, or empty for a log-applied action), the expiry;
- **the caller's person id**: the person the session belongs to. Another admin who replays the approval is refused;
- **the operation**: the RFC 0049 operation id (hash of method and request content). Until RFC 0049's operation id is built, the gate computes the same hash itself (method, a zero byte, the deterministic request bytes, as `records.go:476-484` does for the fingerprint). **The request key**: a call to a marked rpc must carry an `Idempotency-Key` (the gate answers `needs_cosign` with `idempotency_key_required` otherwise), so the request record always holds the call, and the approval binds that key; a retry with the same key replays the first answer, a new key needs a new approval;
- **the resolved target**, not the text the caller typed: the gate resolves it before it hashes. A repository is its id and identity key (`ResolveRepo`, `source.go:846`; today `authorize` resolves only for a caller with scoped roles, `authorize.go:139`, and `ResolveRepo` answers false for an empty name while the service's own lookup takes an empty name to mean "the only repository", `source.go:862`; an empty field is refused for a marked rpc). A task is its id and, for `RemoveTask`, the ids and versions of its whole subtree (the removal deletes the subtree as found at apply time, `task/write.go:399-413`; a child added after the approval would otherwise go with it); a mismatch at use is `target_changed`, nothing runs, a new request is needed. A function is its name and its stored module digest (confirmed in chunk (d)). A log-applied action is the ordered list of log entries it will write (kind, fields, arguments), because a peer sees entries, not the request;
- **a summary hash**: the SHA-256 of a plain-language text built from the same fields (what is removed, from where, how many tasks, who asked). Signers that can render (the CLI signer, an offline signer) rebuild the text from the fields and refuse to sign when the hash differs; they never display a text they were handed.

The payload is at most a few hundred bytes. `QuorumRequest` gains `KIND_ACTION = 4` and carries the method, the target in words and the digest so a client can show what is being approved.

### The request kind

`KindAction` joins `KindGuardians`, `KindRehearsal`, `KindRekey` in `quorumKinds`. The opening is as the first draft: the call to a marked rpc without an approval does not run; the gateway answers `FAILED_PRECONDITION` with reason `needs_cosign`, opens the request (an entry authored by the caller) and returns its id and the k needed; the caller runs the rpc again with the approval id, or the CLI waits (`--wait`).

**Caps.** `openQuorum` counts every live request but the rekey against `maxOpen` (8) (`quorum.go:357`), so action requests are counted apart: at most 16 open in all and **at most 4 open per requester person**, so one admin cannot fill the table and starve the others or the guardians' recovery (finding 10). A cancelled or expired request frees its slot as today.

Signing is the existing `SignQuorumRequest` and `KindQuorumSign` entry, with the signer chosen from the approver set and the check done by one helper that takes any of the three key types (not a fourth copy of the Ed25519 check; Study 0071 section 6). Cancel: `CancelQuorumRequest`, by the requester, an admin or any approver.

### The approver set

Stored in the log beside `Guardians`: **credential keys that already have a `KindCredential` entry** (device key, passkey, offline key enrolled as a credential), k, labels. The person of a key is read from the log at the time of use (`Snapshot.Credential`), so no second person table is written, and a revoked credential or person counts for nothing from the moment the snapshot shows it. Rules, checked by the log on every node:

- k >= 2; **at least k + 1 distinct persons** among the keys, so any one person asking leaves k others able to approve; the `n/2 < k` rule of `CheckGuardians` is read over persons, not keys; spare keys of one person are allowed and count once (finding 6);
- **the requester's person never counts toward k**, whatever key signs (no self-approval);
- a signature counts only if its key is in the set in force at the time of use, its credential is live, and its person differs from the requester's and from every other counted signer's.

**The first set** is not written by a session. It needs the CA key (held offline per RFC 0014) or k guardians, signed offline as a guardian change is, and it is the entry that turns the gate on (finding 3). **The CA key alone is one person's path**, and the k + 1 distinct-persons rule counts only persons already in the log, so the first-set entry must list every approver key with its person, and the humans confirm that list out of band (each person checks the key fingerprint and the person label with the others) before it is signed. "Distinct persons" is only as strong as invite hygiene before the gate is on: a person entry made for the same human twice, or an admin who invited a second identity, counts as two. **Every later change**, including a lower k, a new key, a removed key and turning the gate off, is an action request signed by k of the set in force, with each new key signing once to prove it holds its key. **The guardians outrank the approvers** (finding 8): k guardians may replace the set alone, so the approvers cannot lock the network out; but that path takes effect only after a delay (default 48 h, never below 24 h) that is written in the log when the request completes, shown in `GetApprovers` and the Approvals page, and raised as an alert event; k approvers in force may cancel it inside the delay. Approvers cannot be reduced below k by anyone but a guardian-path change, and the delay is the window in which the owner sees it. A guardian-path change by k colluding guardians is not preventable and is attributable.

**A set change voids only the open requests signed by a removed key** (finding 5), not every open request as `signQuorum` does for guardians (`quorum.go:437-449`): the signatures of the removed keys are dropped, the others stay, and an approval that no longer reaches k is simply not complete. A completed approval is counted again at the moment of use against the set then in force. Proposing a set change cannot starve the pending requests of others.

### Verification by a peer and the used-approval record

1. Build the same payload from the request received: the caller's person, the operation id, the resolved target, the summary hash. Find a complete approval in the snapshot with that payload.
2. Check k distinct persons signed, none the requester's, all live at this snapshot, before the expiry on the peer's clock (`WallSkew` as in `signQuorum`).
3. **Write a used-approval entry to the log before acting** (`KindApprovalUsed`: approval id, executing peer, payload digest). `apply` refuses a second entry with the same approval id, so single use is a fact of the replicated, hash-chained log: it survives a lake wipe, a restart and a second gateway, and a restore of one node while others hold the later head (that node syncs the used entry back). **A restore of the whole log to a head older than the used-approval entry drops that entry, and an approval still unexpired (at most 24 h) can run again on its named executor.** Binding the log head into the approval payload does not close this: the signers sign before the use, so the head they could name is older than the restore point and still valid after it. The limit is bounded by the expiry and by the executor named in the payload, and it is stated, not solved. A mitigation to consider in chunk (d), not decided: each executor keeps a local high-water mark of the log head it has seen and refuses a lower one, which a restore of that node's own data would also lose. Single use does not depend on the local request record, whose rows live in the gateway's own data and do not survive a wipe (`records.go`, "the light build keeps it in memory"). The request record still answers a same-key retry with the first answer.
4. Act. A crash between 3 and 4 spends the approval and does nothing: **at most once**, and a new approval is needed. This is chosen on purpose (fail closed). The entry is dropped from the state once the approval's expiry plus `WallSkew` has passed, since no payload could pass step 2 after that; the checkpoint keeps only the unexpired ones.
5. This needs the executing node to write the log (`s.Writer`, `invites.go:74`). A gateway that is not a log writer forwards the used-approval write to one, or refuses the action with `needs_log_writer`; chunk (e) decides which.

Offline: the log is replicated; a peer with the entries needs no one else. Fail closed: a peer that cannot show a log head at least as new as the approval's entry, or a valid lease where the call requires it, refuses.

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

`apply` rules are new rules of the log: they need a new `ReaderVersion` (above 7), a `VerifyVersion` bump (`logv2.go:94`), and `KindMinReader` written once before the first marked entry (as `roles.go:134` does for expiring grants). Entries before the fence replay as they did.

### Enabling, and old nodes

- The first set (above) is the enabling act. It writes `KindMinReader` at the new reader first. A node below it takes a `blocked` snapshot and authorizes nothing (`snapshot.go:640`). The gate is not on before that entry is committed.
- **A node's binary version is not visible today.** `GetNetworkPolicy` returns the profile and the outage only (`policy.go:23`, `:31`), and the lease check proves a voter is live, not its version. So the first-set entry is refused while a voter has not applied the `KindMinReader` entry (the authority group can tell which voters answer at the new head); how a non-voter's version is known is open question 8.
- A node that has not yet received the fence entry (partitioned) keeps serving from its old snapshot until its lease lapses, and a caller on its own socket is answered without the lease (`authorize.go:85`). Stated as a known limit: the window is the lease length, and it ends when the node syncs.

### Listen settings

On a node with identity on (a log), **`allow_remote` or a non-loopback `listen` without an approver set is refused**: at start (next to the listen check, `protocol/config.go:294`) and in `UpdateSettings` (turning `allow_remote` on is itself a guard key). The message names `ahto p2p approvers set`. From the new reader on, an existing remote-open gateway without a set fails to start until one exists (open question 9). With identity off there is no log, no approver set and no gate; a gateway open to the network with sign-in off relies on the write token of ADR 0071, one secret (`invoke.go:79-92`). That stays a stated known limit; the gate is a members-network feature.

### Surface

- **Proto:** `needs_cosign` option; `QuorumRequest.Kind = KIND_ACTION`; fields `method`, `request_digest`, `summary`, `target` on `QuorumRequest` (output); `approval_id` on the marked requests as an optional header or field set by the SDK; `GetApprovers`, `SetApprovers`. REST under `/v1/identity/approvers` and `/v1/identity/approvals`. No parallel `Approve` rpc: `SignQuorumRequest` is the one signing call.
- **CLI:** `ahto approvals list`, `show <id>` (prints method, the request in plain words, the digest, who signed), `sign <id>` (reuses `p2pGuardianSign`, `cli/p2p_guardian.go:277`; `--print` and `--signature` for offline keys; rebuilds the summary from the payload), `cancel <id>`; a marked command prints "needs 2 of 3 approvers: id ..." and with `--wait` runs when complete. `ahto p2p approvers list|set`.
- **UI:** an Approvals page, built in the UI task, not by hand here; the design is the owner's to review first.
- **Phone:** the phone is the web app signed in with a passkey (RFC 0047, "Phone sign-in"). The approval signature is a WebAuthn assertion. **This is new work**: the sign-in verifier checks the sign-in challenge (`webauthn.go:201-208`); an approval needs its own challenge format (SHA-256 of the payload, a distinct purpose so a sign-in assertion cannot be replayed as an approval and the reverse), origin and RP checks, and its verification inside `apply`, which has no session. A passkey has no trusted display: the page that shows the text is served by a gateway that may be the compromised one, so a passkey approval is blind signing of the summary hash (finding 11). The CLI or an offline key rebuilds the text itself. Whether a passkey may approve class W rpcs is open question 5. Push notification is a follow-up.
- **SDK, MCP:** the idempotency interceptor of RFC 0049 carries the `approval_id`; an agent over MCP gets `needs_cosign` as the error reason and the request id, and may never sign (a run credential is not an approver key).

### Sequence

```mermaid
sequenceDiagram
    participant R as Requester (admin)
    participant G as Gateway (peer)
    participant L as Membership log (Raft)
    participant A1 as Approver 1
    participant A2 as Approver 2
    R->>G: RemoveRepository(repo), Idempotency-Key
    G->>G: authorize: grant ok, then gate: needs_cosign, no approval
    G->>G: resolve repo to id, build payload and summary
    G->>L: KindAction (payload, requester person, expiry)
    G-->>R: FAILED_PRECONDITION needs_cosign, request id, k = 2
    A1->>G: ahto approvals show id
    G-->>A1: the action in words, digest
    A1->>L: SignQuorumRequest (signature over the payload A1 rebuilt)
    A2->>L: SignQuorumRequest
    L->>L: k distinct persons, none the requester: complete
    R->>G: RemoveRepository(repo) with approval id, same key
    G->>G: authorize, then gate: rebuild payload, check k signers live now
    G->>L: KindApprovalUsed (approval id): refused if already used
    G->>G: act (repository removed)
    G-->>R: ok
    R->>G: same call again, new key (replay)
    G->>L: KindApprovalUsed: refused, nothing runs
    G-->>R: approval_used
```

## Threat model

| Threat | What stops it | What does not |
|---|---|---|
| A compromised admin session or caller | the action needs k approvers over the exact operation, caller, target and summary; a different request has a different payload | an approver who signs without reading; a passkey approval is blind to a lying page (finding 11) |
| A compromised approver (one key) | k >= 2 and distinct persons; its key is replaced by a set change; it can sign only requests that exist, before they expire | a request the attacker opens and a second compromised approver signs |
| k-1 colluding or compromised | `n/2 < k` over persons; k-1 cannot complete | k colluding approvers or k colluding guardians: no scheme prevents it; every signature is in the log and the guardian path has a visible delay |
| Compromised target machine | for log-applied actions every node refuses an entry without the approvals | root on the machine that owns the files: it can delete its own lake without asking anyone. Out of scope, said in the docs |
| Replay | the payload binds method, caller, operation, target, network, executor and expiry; use is an entry in the log, so a lake wipe or a restart cannot reset it | a clock far off: `WallSkew` bounds it; a restore of the whole log to a head older than the used-approval entry makes an unexpired approval (at most 24 h) usable again on its named executor, and head binding cannot stop it (verification step 3) |
| Downgrade to a non-co-signed path | the gate is in `authorize` after the grant check on both paths; the early returns are pinned by a test; the log fence blocks old nodes; the first set needs the CA or guardians; turning off needs k approvers or the guardian delay; unsafe listen settings are refused | a node that has not yet received the fence (lease window); a gateway with identity off; the light CLI; `storage gc` and local file edits until each gets an rpc |
| Offline approvers | the request stays open to the expiry; cold keys sign with `--print` | an emergency that cannot wait: no break-glass in phase 1 (open question 4); guardian recovery stays |
| Lost key | a set change signed by k others replaces it; only requests signed by the removed key lose that signature | below k keys left: the guardians' replacement after its delay |
| Approver set captured | the first set needs the CA or guardians; later changes need the set in force | colluding guardians, with the delay |
| Requester is an approver | the requester's person never counts | one human with two persons' accounts: an identity matter outside this RFC |
| Request flood | per-requester cap 4, action cap 16, separate from the guardians' 8 | a set of admins each filling their 4: bounded at 16 in all |
| Target changes after approval | the resolved id and the subtree are in the payload; a mismatch is `target_changed` | a change inside what is bound (a function's contents are bound by digest) |

## Phases

1. **Phase 1, the user-visible gate (this RFC).** Chunks, each with grouped tests; the spec first, as RFC 0036 asks:
   - (a) the option, `TestCosignMarked` with its exception list and the early-return pins;
   - (b) the spec: `GuardianQuorum.tla` gains `ActionApproval` as a **new kind with its own invariants**. The guardian invariant `NoQuorumOutlivesSet` (`GuardianQuorum.tla:281`) is false by design for it (a set change voids only removed keys' signatures), so it is not reused. New invariants: `ActionNeedsKDistinctPersons`, `NoSelfApproval`, `ApprovalUsedOnce` (including after local state is lost), `SetChangeVoidsOnlyRemoved`, `OnlyGuardiansOrApproversChangeSet`, `GuardianPathDelayed`, `OldNodeBlocked`, and cfgs for the replay after a lake wipe, the downgrade, an approver set with fewer than k + 1 persons, and a request flood; `Grants.oldnode.cfg` is the model to copy for the old node;
   - (c) the approver set in the log, the person read from `KindCredential`, one signature helper over the three key types, the WebAuthn approval challenge, the new reader version and `VerifyVersion`;
   - (d) the request kind, the payload, the summary, resolved targets, `KindApprovalUsed` and its apply rule, the per-requester caps;
   - (e) the gate in `authorize` on both paths, the gateway-local flow, the `apply` rules for the log-applied rpcs, the listen refusal;
   - (f) CLI; (g) UI and phone.
2. **Phase 2, only if the owner answers open question 3 with yes, or on another trigger, and a spike first:** a verifier outside the log needs one public key; more than 32 approvers; a public audit of a Go FROST or BLS library. Study 0071 section 4.0 (survey of 2026-12-11) names threshold BLS as the best threshold scheme (asynchronous partial signatures, resharing keeps the key) and FROST with ROAST as runner-up (output verifies with `crypto/ed25519`); choose FROST if the key must stay Ed25519, otherwise BLS; a post-quantum threshold scheme (threshold ML-DSA) is a further trigger once NIST selects one and a Go library exists; the DKG messages go in signed log entries, not over an open transport. The request, payload and single-use rule stay; only the signature check changes. For C an existing internal Pedersen DKG implementation that the owner licenses to ahto under Apache-2.0 is a possible starting point; it would still need tests, signed messages and a pinned library tag before use.
3. **Why DKG is not first:** it changes the key and the ceremony, and the user sees nothing new; A gives the safety and the screen now. **The survey of 2026-12-11 did not change this recommendation**: whichever threshold scheme is best (BLS), each turns the frequent membership change into a ceremony with the old holders online, phones cannot hold shares, a group signature hides who approved, the log already orders and signs, and the post-quantum key type in the log (ML-DSA-65) works as an individual approver key today while no threshold scheme is post-quantum and in Go. The scheme question and the base-key question are answered separately in Study 0071 4.0b.

## Security read 2026-12-11

An independent read of the first draft (head f599d419) against origin/main put it on HOLD. Each finding and where it is closed. "Verified" means the file and line were read on origin/main 0cd79797.

| # | Sev | Finding | Verified against code | Resolution |
|---|---|---|---|---|
| 1 | HIGH | The text said the log maps key to person and P-256, ML-DSA and passkeys count with no new crypto | Right on the quorum: raw 32-byte Ed25519 set (`quorum.go:117`), `ed25519.Verify` only (`:420`), proto says "only Ed25519 for now" (`identity.proto:1069`). The log does map credential key to person (`KindCredential`, `snapshot.go:325`), and `VerifyKey` (`logv2.go:413`) checks all three key types, but neither is used by the quorum, and the passkey verifier takes a sign-in challenge | "No new crypto" removed. Approver set of credential keys, one helper over `VerifyKey`, a WebAuthn approval challenge, a new reader and `VerifyVersion`, a spec update: chunks (b), (c) |
| 2 | HIGH | The gate inside `Authorize` is skipped by early returns; `Reauthorize` is the same function; gateway-local actions have one peer as the gate | Early returns at `authorize.go:75`, `:96-100`, `:102`, `:113`, `:123`, `:129`; `Reauthorize` calls `authorize` with `journal=false` (`:52-55`); `RemoveRepository`, `Function.Remove`, `RemoveTask` act on this gateway's own files | Gate runs after the grant check on both paths, `consume` only on `Authorize`; each early return listed and pinned by `TestCosignMarked`; gateway-local actions write a used-approval entry to the log; the single-peer limit for root on the machine is stated |
| 3 | HIGH | Gate off until a set exists; first set by one admin; loopback sign-in off has no gate; `allow_remote` plus write token is one secret | `invoke.go:79-92` (`allowWrite`), `:133` (`WritesNeedToken`); `config.go:294`; `!s.on()` at `authorize.go:75` | First set needs the CA key or k guardians, not a session; `allow_remote` or a non-loopback listen without a set is refused at start and in `UpdateSettings` on a node with identity on. With identity off the gate cannot exist: stated known limit (ADR 0071's token stays). Upgrade impact is open question 9 |
| 4 | HIGH | The digest covers the body only, executor any; the record deletes on completion; the local used-set is lost on a wipe | `records.go:470-475` (a call with no key is not recorded); `quorum.go:433-435` (a completed rehearsal request is deleted); `authorize.go:139-152` resolves a repo only for scoped callers; `ResolveRepo` is false for an empty name (`source.go:847`); `RemoveTask` deletes the subtree found at apply time (`task/write.go:399-413`); `operation_id_reused` and the operation id do not exist in code | Payload binds caller person, operation id and request key, the resolved target (subtree for tasks), summary hash; the used-approval id is a log entry for every action, also gateway-local; an Idempotency-Key is required on marked calls; the request record is a convenience, not the single-use guarantee; RFC 0049's operation id is a dependency the gate can compute itself until it is built |
| 5 | MED | A set change voids all open requests; one approver can starve | `quorum.go:437-449` clears `s.quorums` on a set change | Only requests signed by a removed key lose that signature (spec invariant `SetChangeVoidsOnlyRemoved`) |
| 6 | MED | `CheckGuardians` lets an admin put all keys on one person's devices | `CheckGuardians` checks keys only (`quorum.go:117-132`) | At least k + 1 distinct persons in the set, k >= 2, requester's person never counts, `n/2 < k` read over persons. Exact numbers are open question 2 |
| 7 | MED | Old peers ignore the option for locally handled REST calls | An unknown method option is ignored by an old binary; `blocked` fences nodes that apply the `KindMinReader` entry (`snapshot.go:640`); `GetNetworkPolicy` shows no versions (`policy.go:23`) | The first-set entry writes `KindMinReader` first; refused while a voter has not applied it; partition window and own-socket calls (`authorize.go:85`) stated as a known limit; seeing non-voters' versions is open question 8 |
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

## Open questions for the owner

The list is at the top of this document, after the title.

## Not proven

- No code, no build, no spec ran. The TLA+ model is described, not written.
- Passkey assertions as approval signatures (the new challenge format) and kyber in a `CGO_ENABLED=0` build are expected, not tried.
- That a gateway's log writer can be reached for the used-approval entry from every node is not checked (`s.Writer`).
- The second reader has read the first draft; this revision has not been read again.
- The expiry, the k floor, the person rule, the caps and the delay are proposals.
- `RekeyCA` by guardian key (`src/identity/authorize.go:102`) stays outside the gate: it is authorized by the guardian quorum path, not by the approvers, so a caller who holds guardian keys is not stopped by the approver set; the guardian quorum is its only check.
- The scheme survey (Study 0071, 4.0) is one day of web research; several papers were read through search summaries only.

## Reuse and duplicates

Reuses: `Quorum`, `Payload`/`ParseQuorum` style, `signQuorum`, `cancelQuorum`, `Guardian.SignQuorum`, `SignQuorumRequest`, `p2pGuardianSign`, `CheckGuardians` (read over persons), `VerifyKey` and `VerifyDomain`, `KindCredential` and `Snapshot.Credential`, `KindMinReader`, the `needs` and `long_lived` option pattern, `TestLongLivedStreamsMarked`, the RFC 0049 request record, `Grants.oldnode.cfg`. Duplicates found are listed in Study 0071 section 6; phase 1 must call one signature-check helper over `VerifyKey` instead of adding a fourth.
