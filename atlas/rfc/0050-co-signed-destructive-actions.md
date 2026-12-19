---
kind: rfc
number: 50
title: Co-signed destructive actions
status: proposed
date: 2026-12-11
public: false
summary: "A destructive rpc on a members network runs only after k of n holders have each signed the exact operation with their own credential key (Ed25519, P-256 or ML-DSA-65, a passkey or Face ID signature in the native phone app), none of them the requester. Each signature is an entry on the membership log, so the log records who approved; the executor and every node's apply count distinct live holders' valid signatures against the threshold; use is recorded once in the log; expiry runs on log time (phase 2 step 1). The holder set and k are log state beside the guardian set. There is no group key, no distributed key generation, no resharing, and no share on any gateway or phone. This revision (owner decision 2026-12-12) replaces the threshold BLS design of 2026-12-11 with it; the spike src/p2p/threshold stays behind its tag, unused. The gate ships dark until an ordinary security read passes. No code of the gate until the owner approves the plan."
---

# Co-signed destructive actions

## Decision 2026-12-12

The owner decided on 2026-12-12 (approvals lane): simplify to k of n holders' signatures on the log, and rewrite phase 2 steps 2 to 6. This section is the change; the text below is rewritten to match it, and what no longer applies is marked "void after 2026-12-12".

**What changes.** The base of 2026-12-11 (a threshold BLS group key from a Pedersen DKG with resharing) is dropped. There is no shared group key, no DKG, no resharing, and no share on a gateway or a phone. An approval is k of n holders' own credential-key signatures over the request, each one a log entry. The executor, and `apply` on every node, count distinct live holders' valid signatures against the threshold. This is again the scheme A of Study 0071 (k separate signatures), now with its first security read already behind it (findings 1 to 16 below stand).

**What stays.** The eleven marked rpcs and the `needs_cosign` option; the gate placement in `authorize` after the grant check on `Authorize` and `Reauthorize`; the binding (method, caller's person, operation, resolved target, network, executor, expiry, summary hash); request, expire and cancel; single use recorded in the log before acting; the per-requester caps; the requester never counts; the guardians outrank the holders through a delayed path; class Q rpcs stay on the guardians; expiry on log time (phase 2 step 1, unchanged, being built in PR 1530).

**What is given up, plainly.**
1. No single group signature that a third party can verify without the log. A verifier outside the log must read the log (or a proof of its entries) and count k signatures. ahto has no such verifier today (Study 0071 4.3); a future bundle or external verifier would need the log or a new scheme.
2. Approvers are visible. Each approval entry names the holder's key and so, through `Snapshot.Credential`, the person. Accountability is better than under the group key (no extra partial-plus-credential pairing is needed), and the privacy of who approved is gone: anyone who can read the log sees who approved what and when.
3. The robustness and ceremony machinery goes with the group key: no key bias, no ceremony windows, no disqualification, no failed ceremony, no `n-t-1` bound. A holder-set change is one request, not a multi-party protocol.

**What is gained.** No new key class, no second secret store, no new dependency (kyber and circl are used only by the spike), no unaudited cryptography in the log: the only verifier is the existing `VerifyKey` and `VerifyDomain` (`src/p2p/logv2.go:413`, `:509`), which already checks all three credential key types, so an ML-DSA-65 credential keeps a post-quantum approval. Approval is fully asynchronous. Nothing is shared, so nothing leaks from a lost device beyond that holder's own key, which is revoked in the log.

**The spike `src/p2p/threshold`** is kept behind its build tag `threshold_spike`, off by default, and unused by any shipped path. Whether to delete it and its two dependencies is open question N1; the recommendation is to delete after step 2 merges, not now.

**Documents.** Study 0071 carries a dated line of the same decision and keeps its analysis (its recommendation of section 5, scheme A, is now the base).

## Open questions for the owner

### The 16 earlier questions after the decision of 2026-12-12

The repository records the questions, not the answers (the answers were given in the approvals lane). So the table says, for each question, whether it still exists; an earlier answer to a question marked void is void, and an answer to a question marked stands still stands.

| # | Question (short) | After 2026-12-12 |
|---|---|---|
| 1 | Where a share lives (gateway, workstation, phone app) | **Void**: there are no shares. The part that survives is the credential key's custody, answered by the keys that already exist (device key, passkey, offline key); the phone app approves with its own credential key (step 5) |
| 2 | The numbers: n 3 to 32, t > n/2, t + 1 distinct persons, one share per person, ceremony windows 24 h, approval expiry 24 h, caps 4 and 16 | **Stands in part.** Stand: n 3 to 32, k > n/2, at least k + 1 distinct persons, one holder key per person, approval expiry 24 h, caps 4 per requester and 16 in all. **Void:** ceremony windows (no ceremonies) and the robustness restatement (n-t-1) |
| 3 | Require the log record of partials in addition to the group signature | **Void**: there is no group signature; the log entries are the approval |
| 4 | Which code is the base (licensed implementation or kyber) | **Void**: no threshold code is used; the existing `VerifyKey` and `VerifyDomain` are the only verifiers |
| 5 | Who arranges the independent review; ship dark until its report | **Changed**: the review is an ordinary security read (not a cryptographer's review); the gate still ships dark until it passes |
| 6 | Which key encrypts DKG deals | **Void**: no deals |
| 7 | May a passkey assertion approve class W rpcs | **Answered 2026-12-13**: a passkey or Face ID approval is made only in a native client that rebuilds the text itself (the ahto mobile app, Term on the Mac), never from the web page a gateway serves. In the native app it may approve class D and class W alike, because the app shows the text it built from the bytes it signs; the CLI and an offline key stay as they are. See "Decision, 2026-12-13" at the end |
| 8 | Break-glass by one admin after a time lock | **Stands** (recommendation: not in phase 1) |
| 9 | Guardian-path delay for replacing the holder set (and the group key) | **Stands for the holder set** (48 h default, 24 h minimum, holder veto); "and the group key" is void |
| 10 | `storage gc` and the other CLI-only commands | **Stands** |
| 11 | How a non-voter node's binary version is known | **Stands** |
| 12 | A remote-open gateway with no holder set refuses to start | **Stands** |
| 13 | Phone push of a pending approval | **Stands** (later) |
| 14 | Local gateways with sign-in off and the light CLI have no gate | **Stands** |
| 15 | First holder set confirmed out of band; `RekeyCA` outside the gate | **Stands** |
| 16 | Go for step 1 and approval of the six-step plan | **Step 1 stands** (reader 8, log time; in PR 1530). **The six-step plan is replaced**: steps 2 to 6 are rewritten below and each needs its own go after the step before it merges |

### New questions

N1. Delete the spike `src/p2p/threshold` and its dependencies `go.dedis.ch/kyber/v4` and `github.com/cloudflare/circl` (circl is pulled in by kyber)? Recommendation: delete after step 2 merges, so step 1's flipped clock test and the spike's replay harness stay available while the log kinds are moved; not now. Until then the spike is kept behind its tag and unused (checked with `go list -deps ./entrypoint ./entrypoint/check`, which must show neither module).

N2. The numbers of the new holder set: n 3 to 32 (a set of key hashes fits one 1024-byte field at n = 32), k > n/2 and at most n - 1, at least k + 1 distinct persons. Recommendation: as in question 2, which stand.

N3. Is a request that completes with approvals of more than k holders a problem? Recommendation: no; the used entry counts distinct live holders at use time and needs at least k; extra approvals are recorded and harmless.

N4. How is a passkey assertion verified inside `apply`, which has no session and may not read settings, counters or the clock? See step 5. Recommendation: `apply` checks only what the log can replay (the signature over authenticator data and the hash of the client data, the challenge, the type, the user-presence and user-verification flags); the relying-party id, origin and sign counter are checked by the gateway that accepts the assertion, and a node that was lied to about them is the limit stated in step 5.

## Asked (owner, 2026-12-11)

A destructive action on an ahto network is carried out by a peer only after several approvers co-sign it, so one compromised machine or one person alone cannot push it through. Distributed key generation, a group key held in shares, is to be considered as the basis.

The owner then decided (2026-12-11) that the group key is the base, not a later option (void after 2026-12-12).

On 2026-12-12 the owner simplified the base to k of n holders' signatures on the log (see "Decision 2026-12-12" at the top); the group key and the DKG are no longer part of the design.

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
| Group-key code in the repo | none on origin/main when read 2026-12-11. Since PR 1517 `go.mod` holds `go.dedis.ch/kyber/v4` v4.0.2 and circl for the spike `src/p2p/threshold` (behind its tag, unused, no shipped path imports them); void as a base after 2026-12-12 | `go.mod`, question N1 |

## Decision

1. **The base is k of n holders' own signatures on the log (owner, 2026-12-12).** A holder is a person's credential key already in the log (`KindCredential`). A destructive rpc runs only when at least k distinct live holders have each signed the exact operation, none of them the requester. No group key exists.
2. **An approval is a log entry.** One entry per holder, carrying the holder's key and signature as fields (the `KindQuorumSign` pattern, `logv2.go:61`, `quorum.go:420`), checked by `apply` with the existing `VerifyDomain`. The entry is signed by the node as every entry is (`snapshot.go:671`); the holder's attribution is the signature inside the field.
3. **The executor and `apply` count.** A node counts distinct live holders' valid signatures for the request against k. The count is state of the log (every node derives the same number), so the executor reads it from its snapshot and does not verify a signature again.
4. **One option marks the rpc:** `bool needs_cosign = 51003` in `ahto.options.v1`. The gate sits in `authorize` after the grant check has passed, on both `Authorize` and `Reauthorize` (see "The gate"). The option is added in step 3, with `TestCosignMarked`.
5. **An approval is for one operation.** It binds the method, the caller's person, the operation (RFC 0049 operation id and request key), the resolved target, the network, the executor, the holder-set digest, an expiry of at most 24 h, and a hash of a plain-language summary. Its use is recorded once in the log, for every action, including the ones on one gateway's own files.
6. **Log-applied actions are enforced by every node inside `apply`; gateway-local actions are enforced by that gateway and recorded in the log.**
7. **The gate cannot be enabled by one admin session, and not while a node that does not know it can still serve calls.** The guardians stay the delayed fallback that can replace the holder set, so a lost set does not lock the network out.
8. **Expiry is judged on log time the log itself enforces** (phase 2 step 1, unchanged).
9. **The gate ships dark** until an ordinary security read of steps 2 to 5 passes (step 6).

## Design

### The rpcs

Marked by the gate in phase 2 (eleven after the read; Study 0071 section 1): class D `SourceService.RemoveRepository`, `FunctionService.Remove`, `TaskService.RemoveTask`, `IdentityService.Revoke` and `IdentityService.RevokeRole` **for an admin, owner, holder or guardian target only (changed 2026-12-16 by RFC 0059 D6, behind its reader fence: the revoke of a credential, a device or a person with no admin role and no holder key is ungated and rate limited, and an admin or holder, when a holder set exists, is first suspended by an ungated `KindSuspend` that only k approvals turn into a removal (no timeout); `RevokeRole` of `network.admin` stays class D as a role-only ungrant; the predicate is one function of the target in `apply`, the rpc and `ahto p2p revoke`)**, `IdentityService.SetSignInRules` (RFC 0059); class W `IdentityService.SetNetworkPolicy`, `IdentityService.GrantRole` (admin or whole-network grants), **`IdentityService.CreateInvite` and `P2PService.CreateInvite` (an invite may carry the admin role: `grantSet` takes the same roles as `GrantRole`, `invites.go:113`, so without it an invite is a way around the grant gate; found in the read)**, `P2PService.AdmitMember`, `SettingsService.UpdateSettings` (guard keys). The three rpcs of class Q (`SetGuardians`, `StartRecoveryRehearsal`, `RekeyCA`) stay on the guardian quorum. `TestCosignMarked` (in the style of `TestLongLivedStreamsMarked`, `src/protocol/longlived_test.go`) fails when a `NEED_ADMIN` rpc named Remove, Revoke, Delete, Drop or Destroy is neither marked nor on a named exception list; it also fails when a marked rpc is a stream, is `NEED_PUBLIC`, is in `idleOK`, or can be answered before the grant check (below). A small predicate per rpc says whether this request needs co-signing (GrantRole, CreateInvite, UpdateSettings only).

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
- Not through the gateway: the light CLI (`src/light`) runs services in one process with no identity; and `ahto p2p admit` and `ahto p2p revoke` sign log entries with the CA key on the node. The first is single-user with identity off (known limit). The second is covered because the rule is also in `apply` (below), where a CA-signed entry without an approval is refused on every node. Except member and device revokes under RFC 0059 D6, behind its reader fence (reader 10): there `ahto p2p revoke` of a credential or of a person with no admin role and no holder key is ungated and rate limited, and of an admin or holder is a suspend, by the same predicate as the rpc.


### The binding

The payload (tag `ahto-act`, version, in the style of `Quorum.Payload`, `quorum.go:226`) is built by the holder's signer from fields it can read and show, never from a digest handed over (`Guardian.SignQuorum` pattern, `src/p2p/authority/guardian.go:89`):

- the request id (hash of the opening entry), the network, the requester (the SHA-256 of the key that signed the request) and the executor (peer id, or empty for a log-applied action), the expiry;
- **the holder-set digest**: SHA-256 of the holder set and k in force (below). An approval made under an older set stops counting when the set changes (rule "Requests in flight" under "Enabling");
- **the caller's person id**: the person the session belongs to. Another admin who replays the approval is refused;
- **the operation**: the RFC 0049 operation id (hash of method and request content). Until RFC 0049's operation id is built, the gate computes the same hash itself (method, a zero byte, the deterministic request bytes, as `records.go:476-484` does for the fingerprint). **The request key**: a call to a marked rpc must carry an `Idempotency-Key` (the gate answers `needs_cosign` with `idempotency_key_required` otherwise), so the request record always holds the call, and the approval binds that key; a retry with the same key replays the first answer, a new key needs a new approval;
- **the resolved target**, not the text the caller typed: the gate resolves it before it hashes. A repository is its id and identity key (`ResolveRepo`, `source.go:846`; today `authorize` resolves only for a caller with scoped roles, `authorize.go:139`, and `ResolveRepo` answers false for an empty name while the service's own lookup takes an empty name to mean "the only repository", `source.go:862`; an empty field is refused for a marked rpc). A task is its id and, for `RemoveTask`, the ids and versions of its whole subtree (the removal deletes the subtree as found at apply time, `task/write.go:399-413`; a child added after the approval would otherwise go with it); a mismatch at use is `target_changed`, nothing runs, a new request is needed. A function is its name and its stored module digest. A log-applied action is the ordered list of log entries it will write (kind, fields, arguments), because a peer sees entries, not the request;
- **a summary hash**: the SHA-256 of a plain-language text built from the same fields (what is removed, from where, how many tasks, who asked). Signers that can render (the CLI signer, an offline signer) rebuild the text from the fields and refuse to sign when the hash differs; they never display a text they were handed.

**The request is authored and signed by the requester** (binding, built 2026-12-14). A `KindAction` entry carries, besides the requester's key, the operation digest and the executor, the requester's own `SignDomain(key, "ahto-request-v1", message)` with `message = u8 len(network) | network | u64 expires (unix s, big endian) | 32-byte operation digest | u8 len(executor) | executor`, checked against the key the entry names exactly as an approval's is; an action with no signature, or one made by another key or over another network, expiry or operation, is not stored. The entry is still written by an admin node, as an approval is; the signature is what makes the request the requester's. The executor is in the message, so whoever writes the entry cannot choose it (updated 2026-12-14). A signed request opens at most one action, ever, until its signed expiry: `openAction` keeps a used set of (person, SHA-256 of the signed message) beside the open actions, so a cancel, a void, a new holder set or a restart from a checkpoint does not let the same signed entry open again (the set is in the checkpoint, and the step 3 use entry will consult it too). An entry leaves the set at its signed expiry (pruned when the next request is added). The set is bounded per person only: 16 unexpired entries each; a full share refuses a new request rather than evicting one, so a requester who cancels many distinct requests can only lock themselves out until those expire. There is no global cap (the persons are bounded by the membership, and a global cap would let a few requesters lock everyone out for up to 24 h). The checkpoint carries the set in the holder trailer; `checkpointVersion` is 4, a version 3 checkpoint is not read and the restore replays the log, and a checkpoint holding more than 16 for one person is refused, not clamped. Open for step 3: an agent run credential can never be a requester; the requester's credential is rechecked live at each approval; a client rebuilds the text it shows from the signed bytes, never from a field the writer chose. The id cannot be in the message (it is the hash of the entry that carries the signature). The payload's version is 3 (version 2 added the requester's key hash and the executor to the payload; version 3 adds the executor to the requester's signed message); there is no version 1 action to read (nothing writes one in production, `maxReader` is 7, and the payload is rebuilt from the entry's fields, never read from a log), so a two-field `KindAction` is refused and a signature over a version 1 payload does not verify.

A holder signs `SignDomain(key, "ahto-approve-v1", payload)`: SHA-256 of the domain tag followed by the payload, which `VerifyDomain` (`logv2.go:509`) checks for all three key types. The tag differs from the sign-in, guardian-quorum, entry-signing and `ahto-request-v1` domains (`TestSigningDomainsArePrefixFree` fails if any two signing domains in the tree are prefix-related, since `DomainDigest` has no length prefix), so a signature made for one of those cannot be replayed here and the reverse. The payload is at most a few hundred bytes. `QuorumRequest` gains `KIND_ACTION = 4` and carries the method, the target in words and the digest so a client can show what is being approved.

### The request kind and the approval kind

`KindAction` joins `KindGuardians`, `KindRehearsal`, `KindRekey` in `quorumKinds`. The call to a marked rpc without an approval does not run; the gateway answers `FAILED_PRECONDITION` with reason `needs_cosign`, opens the request (an entry authored by the caller) and returns its id and the k needed; the caller runs the rpc again with the request id, or the CLI waits (`--wait`).

`KindApprove` (new): F0 the request id, F1 the holder's tagged credential key, F2 its signature (for a passkey, the packed assertion, step 5). `apply` accepts it only if all of these hold, and refuses it otherwise (a refused entry is not stored in state, so garbage cannot poison the count):
- the request is open and its expiry is after the log time of the entry (step 1);
- the holder-set digest in the payload is the one in force;
- the key's hash is in the holder set, and the key is a live credential at this snapshot (`Snapshot.Credential`, `snapshot.go:325`), so a revoked credential counts for nothing;
- the key's person is not the requester's person, and the person has not approved this request already (distinct persons, so a person with two keys counts once);
- `VerifyDomain(key, "ahto-approve-v1", payload, sig)` holds.

A request carries its approvers like `Quorum.Signers` and `Quorum.Times` (`quorum.go`), so the state shows who approved and when. `SignQuorumRequest` stays the one signing call of the surface and takes an approval for an action request, so there is no parallel approve rpc. Cancel: `CancelQuorumRequest`, by the requester, an admin or any holder. The request, expiry and cancel code is the guardian code, shared, not a second copy.

**Caps.** `openQuorum` counts every live request but the rekey against `maxOpen` (8) (`quorum.go:357`), so action requests are counted apart: at most 16 open in all and **at most 4 open per requester person**, so one admin cannot fill the table and starve the others or the guardians' recovery (finding 10). A cancelled or expired request frees its slot as today.

**Use.** `KindApprovalUsed` (new): the approval id, the executing peer, the payload digest. `apply` refuses a second entry with the same id and refuses any entry that does not prove its own right: it counts the distinct holders whose approval is stored for that request, still in the set and still live at this snapshot, and requires at least k; it requires the executor to equal the named one **and the entry to be signed by that executor's own node key** (so no other admin node can log the use first and burn a complete approval); it requires the approval unexpired on log time plus `WallSkew` (`epoch.go:37`). No signature is verified again: each was verified when its own entry applied. Single use is a fact of the replicated, hash-chained log: it survives a lake wipe, a restart and a second gateway. **A restore of the whole log to a head older than the used entry drops that entry, and an approval still unexpired (at most 24 h) can run again on its named executor.** Binding the log head into the payload does not close this (holders sign before the use). The limit is bounded by the expiry and the executor, and stated. A later mitigation: each executor keeps a local high-water mark of the log head it has seen. The entry is dropped from the state once the approval's expiry plus `WallSkew` has passed.

**Act.** The executor reads the count from its snapshot, builds the same payload from the request it received (caller's person, operation, resolved target, summary hash), writes the used entry, then acts. A crash between the entry and the act spends the approval and does nothing: **at most once**, and a new approval is needed (fail closed). It also checks its own wall clock before acting (step 1, measure i). A gateway that is not a log writer forwards the used-entry write to one, or refuses with `needs_log_writer` (`s.Writer`, `invites.go:74`); step 3 decides which. Offline: the log is replicated; a peer with the entries needs no one else. Fail closed: a peer that cannot show a log head at least as new as the approval's entries refuses.

### The holder set and the threshold, as log state

The set sits in the log beside `Guardians` (`s.guardians`, `s.threshold`), written by a new entry `KindHolders`: **F0 the SHA-256 hashes of the holders' tagged credential keys, 32 bytes each (at most 32, so one field of at most 1024 bytes, `maxFieldV2`), and `Arg` k.** A holder must already be a credential in the log (`KindCredential`, `logv2.go:44`), so the person comes from the log, never from the entry.

**What is reused from the guardian quorum, and what is not.**
- Reused as is: the request, expiry and cancel code and the delay and veto rule of a set change (`openQuorum`, `live`, `cancelQuorum`, `Quorum.Payload`, `signQuorum`'s shape); the majority rule of `CheckGuardians` (`quorum.go:117`, `n/2 < k <= n`; the count part is one shared function in step 2, so the two sets cannot drift); `KindGuardians` as the model for a set that changes only by a completed request.
- New, because the guardian set cannot hold them: a holder is a tagged key of any of the three types (the guardian set is 32-byte Ed25519 keys only, `identity.proto:1069`), carried as a key hash because 32 tagged keys do not fit one field; a person binding (`CheckGuardians` reads keys only); the rule of at least k + 1 distinct persons and one holder key per person; k at most n - 1.

**Rules checked by the log on every node (apply and replay):** 3 <= n <= 32; 2 <= k <= n - 1; **k > n/2**; **at least k + 1 distinct persons**, so any one person asking leaves k others able to approve (finding 6); **one key per person**, so k approvals are k persons; every key a live credential when the entry applies. The numbers are question N2.

**The first set** is not written by a session. It is a `KindHolders` entry signed by the CA key (held offline, RFC 0014) or completed by k guardians through the existing quorum (`KindRehearsal`'s completion path). The CA key alone is one person's path, and "distinct persons" counts only persons already in the log, so the entry lists every holder key and the humans confirm that list out of band (each person checks the key fingerprint and the person label with the others) before it is signed. "Distinct persons" is only as strong as invite hygiene before the gate is on. **Every later change** (a holder joins or leaves, k changes, the gate goes off) is a `KindHolders` request whose payload target is the SHA-256 of the exact proposed set and k, completed by k approvals of the holders in force, so a generic approval cannot be spent on another set. **The guardians outrank the holders:** k guardians may replace the holder set alone, so the holders cannot lock the network out; that path takes effect only after a delay (default 48 h, never below 24 h) written in the log when the request completes, shown in `GetHolders` and the Approvals page, and raised as an alert event; k holders in force may cancel it inside the delay. A change by k colluding guardians is not preventable and is attributable.

### Accountability: what is and is not attributable

Checked in the code on 2026-12-11 and again on 2026-12-12 (origin/main 0fd81a5e):

- **A holder's key does not sign log entries.** `apply` refuses an entry whose signer is not the CA or a key it delegated (`src/p2p/snapshot.go:671`). The entry that carries an approval is signed by the node; the holder's attribution is the signature inside the field, as `KindQuorumSign` does (`logv2.go:61`, `quorum.go:420`), checked with `VerifyDomain` in place of `ed25519.Verify`.
- **The person comes from the log.** `Snapshot.Credential(key)` answers the grant and person for a credential key while it counts (`snapshot.go:325`); a revoked credential counts for nothing from the snapshot that shows it.
- **The `Actor` field is not proof** (`logv2.go:206-208`); attribution rests on the signature, never on `Actor`.

| Attributable | Not attributable |
|---|---|
| Which persons approved this payload, each by a signature of their own credential key, with the log time of the entry | A holder who signs without reading; a passkey approval is blind to a page that lies about the summary |
| Who asked (the requester's person, bound in the payload) | An approval made outside the log: it is not an approval, because no executor and no `apply` counts anything but log entries |
| That an approval of an old set, a revoked credential or the requester's own person was refused | The content of approvals if the log is restored whole to an older head (limit of "Use") |

Anyone who can read the log sees who approved. That is the accountability the owner asked for in the first draft, and it is what the group key could not give.

### Keys: custody and the phone

There is no share. A holder uses the credential key it already has: a device key on a workstation or gateway (the node's key store, unchanged), an offline key (`--print` and `--signature`, as guardians do), or the credential key of the native phone app (a passkey released by Face ID). A holder never approves from the web page a gateway serves (Decision, 2026-12-13).

- **Phone, plainly.** The approving phone client is the ahto mobile app, a native client, not the web app. It rebuilds the plain-language text itself from the exact payload bytes it is about to sign, shows that text, and signs after Face ID or the device passcode. A web page cannot do this safely: the page is served by a gateway that may be the compromised one, so it could show one text while the passkey signs another (blind signing of the summary hash). So the page never approves (Decision, 2026-12-13). A native client, the CLI, Term on the Mac and an offline key all rebuild the text from the signed bytes; that is the property that makes the approval mean what the holder read.
- **A lost or stolen key.** Its credential is revoked in the log at once. In step 2 an approval already stored still counts (a stored approval is a fact of the log), unless the revoke lands within the act-after window after the k-th approval, which voids the action; a revoke before k does not remove it. Step 3 keeps the live re-check: the used entry counts only approvers whose credential is live at that entry, so a revoked approver stops counting where it matters, at use. The holder set is changed without it by a `KindHolders` request completed by k other holders. A person who loses every key is a guardian-path matter.
- **Loss of more than n - k holders.** Fewer than k live holders are left, so no approval can complete. The guardians replace the set after their delay. This is the cost of any k-of-n scheme and is the reason the guardians outrank the holders.

### Where each rpc is applied (read 2026-12-11)

| rpc | What applies it | Enforced by | Notes found |
|---|---|---|---|
| `RemoveRepository` | `source/sync.go:87` calls `syncer.Remove` (`jobs.go:669`): resolves the name, `crawl.Remove` on the lake, drops the schedule | the gateway | gateway-local; used-approval entry in the log; rows stay until `storage gc` (a CLI command with no rpc, `cli/storage.go:44`) |
| `FunctionService.Remove` | `function/service.go:649`: `os.RemoveAll` of the function folder, removes its runs; refuses a built-in | the gateway | gateway-local; same |
| `RemoveTask` | `task/write.go:396`: deletes the whole live subtree found in the transaction | the gateway | bind the subtree (above); `expected_version` is optional in the request |
| `Revoke` | `identity/revoke.go:19` builds one draft (`KindRevokePerson`, `Credential`, `Node` or `Invite`) and `s.write` signs it with this node's own delegated admin key (`invites.go:73`); the caller's credential is only a field (the actor) | `apply` on every node | log entries are signed by a node key, not by the human; the approval is what ties a human decision to the entry (except member/device revokes under RFC 0059 D6, behind its reader fence) |
| `RevokeRole` | `identity/roles.go:159`: may write a `KindMinReader` entry, then for each step a re-grant of the roles that stay and the ungrant, each its own entry | `apply` | several entries per call, not atomic today: the approval covers the ordered list; a crash between entries is possible now and stays a known limit until the log has a batch (except member/device revokes under RFC 0059 D6, behind its reader fence) |
| `GrantRole` | `roles.go:108`: may write `KindMinReader`, then one `KindGrant` | `apply` | the predicate reads the role bits |
| `CreateInvite` (both) | `invites.go:108` writes `KindInvite` with the role bits; the joiner's admin comes later at `KindJoin` | `apply` on `KindInvite` with an admin or wide role | closes the invite route around `GrantRole` |
| `SetNetworkPolicy` | `identity/policy.go:118`: a `KindPolicy` entry and the authenticator and attestation entries (`KindAuthenticators`, `KindAttestation`) | `apply`, per entry | several entries per call, as above |
| `AdmitMember` | `p2p/service.go:128` calls `Ops.Admit`, which loads the CA key on the node and signs `KindAdmit` (`cli/p2p_invite.go:625`, `admitMember`); a psk network also seals the key to the peer | `apply` for the entry | the sealed psk key is outside the log; the CLI command shares the function and is covered by `apply` |
| `UpdateSettings` | `settings/settings.go:192`: writes this gateway's saved settings file | the gateway | **not in the log**; gateway-local; the guard keys are the ones that need a request |
| `SetGuardians`, `StartRecoveryRehearsal`, `RekeyCA` | the guardian quorum | the log | unchanged |

`apply` rules are new rules of the log; they ride the reader bump and `VerifyVersion` bump of step 2. Entries before the fence replay as they did.

### Enabling, and old nodes

- The first `KindHolders` entry (above) is the enabling act. A `KindMinReader` entry at the cosign reader is written first. A node below it takes a `blocked` snapshot and authorizes nothing (`snapshot.go:640`). The gate is not on before that entry is committed.
- **A node's binary version is not visible today.** `GetNetworkPolicy` returns the profile and the outage only (`policy.go:23`, `:31`), and the lease check proves a voter is live, not its version. So the first `KindHolders` entry is refused while a voter has not applied the `KindMinReader` entry (the authority group can tell which voters answer at the new head); how a non-voter's version is known is open question 11.
- A node that has not yet received the fence entry (partitioned) keeps serving from its old snapshot until its lease lapses, and a caller on its own socket is answered without the lease (`authorize.go:85`). Stated as a known limit: the window is the lease length, and it ends when the node syncs.

**Requests in flight at a change of holder set.** A completed `KindHolders` change moves the holder-set digest; every open action request keeps its own payload digest, so its approvals stop counting once the new set is in force and the request is `stale` (it needs a new request under the new set; nothing runs by accident). A guardian-path replacement voids every open action request at the moment it takes effect, not at the start of its delay, and the delay window still serves requests under the old set (their approvals expire in 24 h at most). A request that already has its `KindApprovalUsed` entry is finished and unaffected. One rule for both: an approval counts only for the set named in its payload that is in force when it is used. (Finding 5 of the first read, "only requests signed by a removed key lose that signature", is the alternative if the owner prefers fewer voided requests; recommendation: the simple rule above.)

### Listen settings

On a node with identity on (a log), **`allow_remote` or a non-loopback `listen` without a holder set is refused**: at start (next to the listen check, `protocol/config.go:294`) and in `UpdateSettings` (turning `allow_remote` on is itself a guard key). The message names `ahto p2p holders set`. From the new reader on, an existing remote-open gateway without a set fails to start until one exists (open question 12). With identity off there is no log, no holder set and no gate; a gateway open to the network with sign-in off relies on the write token of ADR 0071, one secret (`invoke.go:79-92`). That stays a stated known limit; the gate is a members-network feature.

### Surface

- **Proto:** `needs_cosign` option; `QuorumRequest.Kind = KIND_ACTION`; fields `method`, `request_digest`, `summary`, `target` on `QuorumRequest` (output) and the approvers who signed; `approval_id` on the marked requests as an optional header or field set by the SDK; `GetHolders`. The holder entries are log entries written through `SignQuorumRequest`, not a parallel approve rpc. REST under `/v1/identity/holders` and `/v1/identity/approvals`. The generated SDKs follow `mise run proto:sdk`; this RFC changes no SDK by hand.
- **CLI:** `ahto approvals list`, `show <id>` (method, the request in plain words, the digest, which holders approved), `sign <id>` (reuses `p2pGuardianSign`, `cli/p2p_guardian.go:277`; rebuilds the summary from the payload and signs with the holder's credential key; `--print` and `--signature` for offline keys), `cancel <id>`; a marked command prints "needs 2 of 3 holders: id ..." and with `--wait` runs when complete. `ahto p2p holders list|set|propose` (`set` is the guardian or CA path that writes the first set, the command the listen refusal names).
- **UI:** an Approvals page, built in the UI task, not by hand here; the design is the owner's to review first. It lists, shows and may cancel; it has no approve control and calls no approving rpc (Decision, 2026-12-13).
- **Phone:** step 5, the native ahto mobile app. Term on the Mac approves the same way.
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
    G->>G: resolve repo to id, build payload, summary, set digest
    G->>L: KindAction (payload, requester person, expiry)
    G-->>R: FAILED_PRECONDITION needs_cosign, request id, k = 2
    H1->>G: ahto approvals show id
    G-->>H1: the action in words, digest
    H1->>L: KindApprove (holder key + its signature)
    H2->>L: KindApprove
    L->>L: apply: VerifyDomain, live holder, person differs from requester, distinct persons
    R->>G: RemoveRepository(repo) with request id, same key
    G->>L: read the count from the snapshot: k distinct live holders
    G->>L: KindApprovalUsed (approval id, executor): refused if already used
    G->>G: act (repository removed)
    G-->>R: ok
    R->>G: same call again, new key (replay)
    G->>L: KindApprovalUsed: refused, nothing runs
    G-->>R: approval_used
```

## Cost of an approval

**Verification (latency).** An approval costs one signature verification of the holder's key in `apply`, on top of the node's own entry signature that every entry costs. Numbers, Apple M-series, one core, from this repository's own measurements and one scratch run of 2026-12-12 (a standalone benchmark of `crypto/ecdsa` and `crypto/ed25519` verify, not committed, removed):

| Verify | Time | Source |
|---|---|---|
| Ed25519 | 27.5 µs (`BenchmarkParseVerifyV2` 27.4 µs, which is parse plus one verify, 0 allocs) | RFC 0014 chunk table; scratch run 27.6 µs |
| P-256 | 37.6 µs | scratch run 2026-12-12 (no number existed in the repo) |
| ML-DSA-65 | 88.6 µs, 1 allocation (3 KiB, the parsed key) (`BenchmarkParseVerifyMLDSA`) | RFC 0014 |
| BLS partial verify of the spike (the void design) | 2.3 ms (Phase 1 results), 0.2 ms to sign, 0.6 ms to aggregate three | spike, 2026-12-11 |

So the dropped design cost 2.3 ms per partial against 27.5 µs (Ed25519, 84 times less), 37.6 µs (P-256, 61 times less) and 88.6 µs (ML-DSA-65, 26 times less); a DKG deal alone cost 207 ms to verify at n = 32. An approval entry costs two verifies at admission: the node's signature plus the holder's (about 55 µs for an Ed25519 holder, 65 µs for P-256, 116 µs for ML-DSA-65, with an Ed25519 node key). **k approvals: for 2 of 3 about 0.11 ms; for 17 of 32 about 0.94 ms with Ed25519, 1.1 ms with P-256, 2.0 ms with ML-DSA-65** (all admission; one core; replay repeats the verifies unless a stored verification is reused, which step 2 measures). At roughly 55 µs per Ed25519 approval one core admits about 18,000 approvals a second, far above any rate approvals happen; the cost that matters is not per approval but that nothing else on the log slows down (below). The count at use is O(k) lookups in the snapshot with no signature work; the used entry costs one node-signature verify.

**Bytes and entries.** An entry is a 68-byte header, per field 2 bytes of length and the field, and the node's signer (1 + 32 + 64 = 97 bytes for an Ed25519 node key) (`ParseV2`, `logv2.go:142-147`). `KindApprove` has three fields: the request id (32), the holder's tagged key and its signature.

| Holder key | Key + signature in the entry | `KindApprove` entry | Wide entry (over 1024 per field) |
|---|---|---|---|
| Ed25519 | 33 + 64 | 68 + 34 + 35 + 66 + 97 = 300 bytes | no |
| P-256 | 66 + 64 | 68 + 34 + 68 + 66 + 97 = 333 bytes | no |
| ML-DSA-65 | 1953 + 3309 | 68 + 34 + 1955 + 3311 + 97 = 5465 bytes | yes: needs the wide-entry reader that `mldsaReader` already gates (`logv2.go:146`) |
| Native phone app key (ES256, assertion-shaped) | about 37 B authenticator data, about 130 B client data, up to 72 B signature, plus the 66-byte key | about 510 bytes (estimate, not measured) | no |

Carrying the key by index in the set instead of by value would cut 33, 66 and 1953 bytes; the first build copies `KindQuorumSign` (key by value) and step 2 measures whether the saving is worth the shape change.

**Entries per approval: k + 2** (one `KindAction`, k `KindApprove`, one `KindApprovalUsed`), so 4 for 2 of 3 and 19 for 17 of 32; plus one `KindApprovalUsed`-sized entry per executor if an action fans out (it does not today). For 2 of 3 with Ed25519 keys the whole approval is about 1.3 KB on the log (the request about 400 bytes, two approvals 600, the used entry about 300); with ML-DSA-65 holders about 11.6 KB. Approvals are dropped from the state at expiry plus `WallSkew` (state, not the log file).

**How each step is benchmarked, with the existing benches of `src/p2p/logv2_bench_test.go`** (same fixtures `newV2`, `cachedV2`, `f.add`; ns/op, B/op, allocs/op before and after against main with `benchstat`, n = 6):

| Step | Hot path touched | Benches (existing) | One case added beside them, same fixture |
|---|---|---|---|
| 1 (PR 1530) | `LogV2.append` (time bound) | `BenchmarkAppendV2_100k`, `BenchmarkParseVerifyV2`, `BenchmarkLoadV2_100k` (replay must not read the clock) | none |
| 2 | `state.apply` (three new kinds), `append`, load and restore | `BenchmarkParseVerifyV2`, `BenchmarkParseVerifyMLDSA`, `BenchmarkAppendV2_100k`, `BenchmarkEncodeV2_100k`, `BenchmarkLoadV2_10k`, `BenchmarkLoadV2_100k`, `BenchmarkRestoreV2_10k`, `BenchmarkRestoreV2_100k`: must not move on logs with no approval entries (the new cases cost a table lookup for other kinds) | `BenchmarkApplyApproveV2` per key type (Ed25519, P-256, ML-DSA-65): ns/op, B/op, allocs/op and approvals per second for a request plus k approvals; and a 100k log with 1% approval traffic for the load numbers |
| 3 | `authorize` (every call) | `BenchmarkAuthorize` (`src/identity/authorize_test.go:431`), `BenchmarkAuthorizeV2` and `BenchmarkAuthorizeV2_100k` (about 21 ns, 0 allocs today): must stay within noise and at 0 allocs; the marked bit is read once and checked first | the cost of a marked call without an approval (the `needs_cosign` refusal), reported once |
| 4 | start and settings only | none; no hot path | none |
| 5 | the phone-app assertion verify in `apply` | `BenchmarkParseVerifyV2` as the unit of comparison | `BenchmarkVerifyApprovalAssertionV2` (one P-256 verify plus the SHA-256 of client data) |
| 6 | none | none | none |

**Hot paths and copies (owner rule of 2026-12-12).** The hot paths are `state.apply` and `LogV2.append` (every entry) and `authorize` (every call). The three new kinds add switch cases that are not reached by other kinds; the gate runs after the cheap checks (the grant, then one bit test of the method). No new lock, wall-clock read or allocation is added to them: `apply` reads the log time already in the entry, not the clock. The payload digest is hashed once when the request opens and stored in the request's state, so k approvals do not hash it k times; signatures are checked over that digest, not re-built. Fields are slices of the entry bytes (`ParseV2` copies nothing). The one copy left on the path: the holder's key (33 bytes for Ed25519) is copied into the request's approver list, as `Quorum.Signers` does, because snapshots outlive the entry buffer. Verified approvals are not verified again at use.

## What is given up (summary)

No group signature that a verifier outside the log can check alone; approvers are visible on the log (accountability is better, the privacy of who approved is gone); every approval is a log entry (k + 2 entries per approval, up to about 19 at n = 32), which the group key would have cut to the same count plus the ceremonies; the cost per approval is k signature verifications, far lower than the BLS design's but not one. Gained: no new crypto, no new dependency, no share, no ceremony, and an ML-DSA-65 credential keeps the approval post-quantum.

## Migration from the guardian quorum

- **Class Q stays on the guardians.** `SetGuardians`, `StartRecoveryRehearsal` and `RekeyCA` remain guardian-gated and unchanged. They are the recovery path of the holder set, so they cannot depend on it. No rpc moves from the guardians to the holders, and no rpc that guardians gate today becomes gated by both.
- **The eleven marked rpcs** are not guardian-gated today; they are gated by the holders from the day the first `KindHolders` entry applies, and by nothing before (the existing admin grant check only).
- **Guardian keys do not become holder keys.** A guardian key is a cold Ed25519 recovery key; a holder key is a credential key used for routine approvals. A person may be both with separate keys.
- **The code is shared, not copied.** Request, expiry, cancel, caps and the sign entry shape are the one implementation in `quorum.go`; only the signature check differs (a credential-key signature through `VerifyDomain` instead of `ed25519.Verify` of a guardian key). Step 2 folds the guardian paths onto the same helper (see "Reuse and duplicates").
- **The guardians' recovery rehearsal** stays; replacing the holder set by the guardians is added to it, so the fallback is exercised before it is needed.
- **Upgrade order:** the reader bump first (nodes below it are blocked), then the first `KindHolders` entry, then the gate. Until the first set is written nothing changes for users.

## Risks

| Risk | Why it matters | Mitigation | What stays |
|---|---|---|---|
| **No group signature** | A verifier outside the log cannot check one object | ahto has none today (Study 0071 4.3); the log is the record | A future external verifier needs the log or a new scheme |
| **Approvers are visible** | Anyone who reads the log sees who approved | Read access to the log is already a members-network matter; accountability is the aim | Privacy of who approved is given up |
| **Holders sign blind** | A passkey has no trusted display; a lying gateway page can show another text | Summary hash in the payload; approvals are made only by clients that rebuild the text from the signed bytes (the CLI, an offline key, Term, the native phone app); no approval from the web page (Decision, 2026-12-13) | A holder who signs without reading |
| **A holder key is stolen** | One key approves | Distinct persons, k >= 2, requester excluded; credential revoked in the log at once, which stops it approving from then on; its earlier approvals count in step 2 as facts of the log, a revoke within the window after k voids the action, and step 3's live re-check at the used entry drops them | A request the attacker opens and a second compromised holder completes |
| **Holders lost or unreachable** | Fewer than k live holders: no approval can complete | Guardian path replaces the set after its delay; the rehearsal exercises it | No break-glass in phase 1 (question 8) |
| **The log carries more** | k + 2 entries per approval | Entries are small (300 bytes for Ed25519); approvals leave the state at expiry; benchmarks in each step | ML-DSA-65 holders cost 5.4 KB per approval |
| **Clock and replay** | Expiry on the log's time; a restore of the whole log | Step 1 bounds log time; the executor checks its own clock; use is a log entry | A malicious writer inside the bound and a restore to an older head (stated) |

## Security read, and what replaces the cryptographer's review

There is no new cryptography and no new dependency in the design: every signature is checked by the existing `VerifyKey` and `VerifyDomain`, which the log already uses for all entries and the device-key sign-in. So the independent cryptographer's review of the BLS design is replaced by an **ordinary security read** (by a reader independent of the author, on the diff, as for any PR that touches the log or `authorize`) of steps 2 to 5. Its scope: the apply rules of the three kinds (acceptance conditions above), single use and the executor's own node key, distinct persons and the requester exclusion, domain separation of `ahto-approve-v1`, the gate placement and its early returns, the first-set path, the enabling fence, and in step 5 the passkey assertion check. The gate ships **dark** until that read passes and is attached to this RFC (step 6).

## Post-quantum

Nothing in this design depends on a classical-only group key. An approval is as strong as the holder's credential key; a holder with an ML-DSA-65 credential (a log key type, `logv2.go:80`) approves post-quantum. A holder with only classical keys is as strong as that key. (The BLS design could not claim this for the group signature; that limit is void after 2026-12-12.)

## Threat model

Rewritten 2026-12-12. Rows that applied only to the group key, ceremonies or shares are marked void.

| Threat | What stops it | What does not |
|---|---|---|
| A compromised admin session or caller | the action needs k approvals over the exact operation, caller, target and summary; a different request has a different payload | a holder who signs without reading; a passkey approval is blind to a lying page |
| A compromised holder (one key) | k >= 2 and distinct persons; its credential is revoked in the log at once (step 3's live re-check at the used entry stops its earlier approvals counting; step 2 voids the action when the revoke lands within the window after k); it can approve only requests that exist, before they expire | a request the attacker opens and a second compromised holder completes |
| k-1 colluding or compromised | k > n/2 over persons; k-1 approvals never complete a request | k colluding holders: they can approve, visibly and attributably; the guardian path has a visible delay |
| Compromised target machine | for log-applied actions every node refuses an entry without the approvals | root on the machine that owns the files: it can delete its own lake without asking anyone. Out of scope, said in the docs |
| Replay | the payload binds method, caller, operation, target, network, executor, set digest and expiry; use is an entry in the log | a clock far off (`WallSkew`); a restore of the whole log to an older head |
| Downgrade to a non-co-signed path | the gate is in `authorize` after the grant check on both paths; the early returns are pinned by a test; the log fence blocks old nodes; the first set needs the CA or guardians; turning off needs k holders or the guardian delay; unsafe listen settings are refused | a node that has not yet received the fence (lease window); a gateway with identity off; the light CLI; `storage gc` and local file edits until each gets an rpc |
| Holders offline | the request stays open to the expiry; approvals are asynchronous, so k holders may answer hours apart; cold keys sign with `--print` | an emergency that cannot wait: no break-glass in phase 1; guardian recovery stays |
| Key lost | revoke its credential; replace it through a `KindHolders` request | fewer than k live holders left: the guardians replace the set after their delay |
| Holder set captured | the first set needs the CA or guardians; later changes need k holders in force | colluding guardians, with the delay |
| Requester is a holder | the requester's person never counts | one human with two persons' accounts: an identity matter outside this RFC |
| Request flood | per-requester cap 4, action cap 16, separate from the guardians' 8 | a set of admins each filling their 4: bounded at 16 in all |
| Target changes after approval | the resolved id and the subtree are in the payload; a mismatch is `target_changed` | a change inside what is bound (a function's contents are bound by digest) |
| Time manipulation | step 1: log time bounded against the readers' clocks, executor checks its own clock | a malicious writer inside `WallSkew` and the lag residual of step 1 |
| Signing outside the log by k holders | not an approval: only log entries count | an outside verifier that wants one signature has none (given up) |
| Group-key theft, share leak, rogue-key deal, DKG bias, ceremony abuse, library bug in threshold code | **void after 2026-12-12**: no group key, share, ceremony or threshold library exists | n/a |

## Phases

1. **Phase 1, the spike (done 2026-12-11, void as a base).** The threshold BLS spike `src/p2p/threshold` ran; its results are below under "Phase 1 results" and are void as the base after 2026-12-12. The spike stays behind its tag, unused (question N1).
2. **Phase 2, the gate.** Six steps (below), each one PR with its own tests, benchmarks and security read, the spec first (RFC 0036): `GuardianQuorum.tla` gains `ActionApproval` as a new kind with its own invariants (`NoQuorumOutlivesSet`, `GuardianQuorum.tla:281`, is false by design for it): `ActionNeedsKDistinctPersons`, `NoSelfApproval`, `ApprovalUsedOnce` (including after local state is lost), `OldSetApprovalDoesNotCount`, `RevokedHolderDoesNotCount`, `OnlyGuardiansOrHoldersChangeSet`, `GuardianPathDelayed`, `OldNodeBlocked`, with cfgs for the replay after a lake wipe, the downgrade, a set with fewer than k + 1 persons and a request flood (`Grants.oldnode.cfg` is the model for the old node). The `HolderCeremony.tla` model of the BLS design is not written (void). TLC checks the protocol, not the cryptography.
3. **Phase 3, before the gate may be switched on:** the ordinary security read attached, the guardians' set-replacement rehearsal, the owner's go.
4. **Later (the native phone app approval is step 5):** push notification of a pending approval, and, only if a verifier outside the log appears, a scheme that gives one signature (the request, the payload and single use stay; only the check changes).

## Phase 1 results (2026-12-11)

> **Void as a base after 2026-12-12.** The spike measured the threshold BLS design that the owner dropped. It is kept behind its tag `threshold_spike` and unused (question N1). What still stands from it: the stalled-clock finding (step 1), the measured BLS partial verify of 2.3 ms used in "Cost of an approval" as the number the k-of-n design is compared with, and the fact that `VerifyDomain` carries a credential signature for all three key types.

The spike is built and passes. It is `src/p2p/threshold`, behind the build tag `threshold_spike` (off by default; without the tag the package is a documentation file only). It is not called by `authorize`, the log's `apply`, any rpc, the CLI or a gate, and it enables nothing. Run with `go test -tags threshold_spike ./src/p2p/threshold`; 10 s plain, 136 s with `-race` on one Mac, about 6 minutes in CI (the exhaustive subset property test is most of it).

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

| # | Sev | Finding | Resolution | After 2026-12-12 |
|---|---|---|---|---|
| 1 | MED | Phase windows and the finish gate used the entry's own time, which its signer chooses | First read: the ledger used the log head's time with a cap of 3600 s per entry. Second read (head f0daa6be): that cap added up across entries and ran before the kind filter, so N cheap entries moved the clock N hours. Now the clock is the head's time and only an accepted record signed by a holder (open, deal, response, justification, partial) advances it, by at most 3600 s per record; entries of other kinds, refused records and node-written records (request, finish, used-approval) never move it, and a node-written record is judged at min(its time, clock + 3600 s) without moving the clock (`TestCheapEntriesDoNotMoveClock`, `TestHeadTimeNotEntryTime`). The first entry, the genesis, sets the clock uncapped because the genesis is trusted. The real log refuses an entry older than the one before it, so backdating is closed. Residual: a writer can still skew a deadline or an expiry by up to 3600 s, and a holder's own record by the same per record. Phase 2: the log enforces a monotone, bounded entry time (a MUST-FIX, see the stalled clock below) | Stands: the clock finding is step 1 of the plan |
| 2 | MED-LOW | A response could carry up to 255 unchecked, duplicate complaints (cost) | A response is refused if it has more complaints than dealers, a duplicate, or a dealer that is not a dealer slot (`TestComplaintCapsAndCanonicalChunks`) | void after 2026-12-12 (DKG records) |
| 3 | LOW | KEM keys in the opening carry no holder signature, so an opener could list a key it knows | A holder refuses to deal or respond in an opening that lists another KEM key for its slot (`TestOwnKEMAndMethod`) | void after 2026-12-12 (no KEM keys) |
| 4 | LOW | Unsolicited, repeated or unverified justifications | Refused unless a complaint asked for it; the first one wins; `DeriveShare` checks a justified share against the commitments | void after 2026-12-12 (no justifications) |
| 5 | LOW | The decryption proof's transcript omitted the ceremony and the recipient | Both are in the challenge; the second read also added the dealer slot | void after 2026-12-12 (no decryption proof) |
| 9 | LOW | (second read) A repeated slot inside one justification body collapsed silently | Refused while reading | void after 2026-12-12 (DKG records) |
| 6 | LOW | A reshare approval's method was not checked | The request's method must be `reshare` (`TestReshareOpenBinding` uses it) | void after 2026-12-12 (no reshare) |
| 7 | LOW | Different chunk splits of one body gave different request ids | `joinFields` requires every chunk but the last to be full and the last non-empty (`TestCanonicalChunks`) | void after 2026-12-12 (DKG records) |
| 8 | LOW | Shares, KEM key and plain shares are never zeroed | Follow-up for phase 2 (a share store and wiping belong with the share storage design) | void after 2026-12-12 (no shares) |

The second read (head f0daa6be) passed the complaint limits, the own-KEM check, the justification rule, the reshare method, the canonical chunks and the hashed ElGamal, and found no kyber or circl in any shipped binary; its one MEDIUM is finding 1 above. **Stalled clock (MUST-FIX for phase 2, found 2026-12-11 and documented by `TestStalledClockDoesNotExpireApproval`).** The ledger's clock moves only on accepted holder-signed records (`Ledger.Apply`, the switch after `l.apply`), and a used-approval entry is judged at `min(its time, clock + 3600 s)` without moving it. If no holder record follows the last partial, the clock stalls there, so a used-approval entry is judged at most one hour after that partial however late it really is, the 24 h expiry is never reached, and an approval that looks unexpired can be used days later. Nothing in the code prevents it. The spike accepts this as a known-unsafe limit; phase 2 must take time from a log-enforced, monotone, bounded entry time (and the executor must compare it with its own clock) before any gate is enabled.

Not checked by the reads: constant-time behaviour, the TLA+ models, the hash to curve beyond the vector.

## Security read 2026-12-11

> Written against the first draft's design (k separate signatures), which is again the base after 2026-12-12: read it as written, with "approver set" = holder set and "k approvers" = k holders. The last column says what stands. Question numbers in the table (3, 5, 7, 8, 9) are the first draft's and no longer match the list at the top. The read has not been repeated on this revision (step 6).


An independent read of the first draft, before the owner decision (head f599d419), against origin/main put it on HOLD. Each finding and where it is closed. "Verified" means the file and line were read on origin/main 0cd79797.

| # | Sev | Finding | Verified against code | Resolution | After 2026-12-12 |
|---|---|---|---|---|---|
| 1 | HIGH | The text said the log maps key to person and P-256, ML-DSA and passkeys count with no new crypto | Right on the quorum: raw 32-byte Ed25519 set (`quorum.go:117`), `ed25519.Verify` only (`:420`), proto says "only Ed25519 for now" (`identity.proto:1069`). The log does map credential key to person (`KindCredential`, `snapshot.go:325`), and `VerifyKey` (`logv2.go:413`) checks all three key types, but neither is used by the quorum, and the passkey verifier takes a sign-in challenge | "No new crypto" removed. Approver set of credential keys, one helper over `VerifyKey`, a WebAuthn approval challenge, a new reader and `VerifyVersion`, a spec update: chunks (b), (c) | Stands; this is the design again: one helper over `VerifyKey` |
| 2 | HIGH | The gate inside `Authorize` is skipped by early returns; `Reauthorize` is the same function; gateway-local actions have one peer as the gate | Early returns at `authorize.go:75`, `:96-100`, `:102`, `:113`, `:123`, `:129`; `Reauthorize` calls `authorize` with `journal=false` (`:52-55`); `RemoveRepository`, `Function.Remove`, `RemoveTask` act on this gateway's own files | Gate runs after the grant check on both paths, `consume` only on `Authorize`; each early return listed and pinned by `TestCosignMarked`; gateway-local actions write a used-approval entry to the log; the single-peer limit for root on the machine is stated | Stands |
| 3 | HIGH | Gate off until a set exists; first set by one admin; loopback sign-in off has no gate; `allow_remote` plus write token is one secret | `invoke.go:79-92` (`allowWrite`), `:133` (`WritesNeedToken`); `config.go:294`; `!s.on()` at `authorize.go:75` | First set needs the CA key or k guardians, not a session; `allow_remote` or a non-loopback listen without a set is refused at start and in `UpdateSettings` on a node with identity on. With identity off the gate cannot exist: stated known limit (ADR 0071's token stays). Upgrade impact is open question 12 | Stands |
| 4 | HIGH | The digest covers the body only, executor any; the record deletes on completion; the local used-set is lost on a wipe | `records.go:470-475` (a call with no key is not recorded); `quorum.go:433-435` (a completed rehearsal request is deleted); `authorize.go:139-152` resolves a repo only for scoped callers; `ResolveRepo` is false for an empty name (`source.go:847`); `RemoveTask` deletes the subtree found at apply time (`task/write.go:399-413`); `operation_id_reused` and the operation id do not exist in code | Payload binds caller person, operation id and request key, the resolved target (subtree for tasks), summary hash; the used-approval id is a log entry for every action, also gateway-local; an Idempotency-Key is required on marked calls; the request record is a convenience, not the single-use guarantee; RFC 0049's operation id is a dependency the gate can compute itself until it is built | Stands |
| 5 | MED | A set change voids all open requests; one approver can starve | `quorum.go:437-449` clears `s.quorums` on a set change | Only requests signed by a removed key lose that signature (spec invariant `SetChangeVoidsOnlyRemoved`) | Stands |
| 6 | MED | `CheckGuardians` lets an admin put all keys on one person's devices | `CheckGuardians` checks keys only (`quorum.go:117-132`) | At least k + 1 distinct persons in the set, k >= 2, requester's person never counts, `n/2 < k` read over persons. Exact numbers are open question 2 | Stands |
| 7 | MED | Old peers ignore the option for locally handled REST calls | An unknown method option is ignored by an old binary; `blocked` fences nodes that apply the `KindMinReader` entry (`snapshot.go:640`); `GetNetworkPolicy` shows no versions (`policy.go:23`) | The first-set entry writes `KindMinReader` first; refused while a voter has not applied it; partition window and own-socket calls (`authorize.go:85`) stated as a known limit; seeing non-voters' versions is open question 11 | Stands |
| 8 | MED | Guardians can sign a new approver set alone | By design of the guardian quorum | Stated: guardians outrank approvers so recovery works; that path has a log-visible delay (default 48 h, minimum 24 h), an alert event, and a veto by k approvers inside it. Delay length is open question 7 | Stands (the guardians replace the holder set) |
| 9 | MED | `FunctionService.Call` and agent runs invoke rpcs in-process with `NeedFor` and `Builtin` lowering | `Call` runs a sandboxed module or built-in; the host has no rpc reference (`src/function/host.go`); `NeedFor` lowers only `FunctionService.Call` itself (`mcpbuiltin.go:246`); agent runs call over the gateway's MCP route with a read credential (`cli/mcpheaders.go:314`); every surface ends in `Invoke` (`invoke.go:189`) | Same gate for all; no in-process path to a marked rpc found; `TestCosignMarked` asserts a marked rpc is never lowered. A run cannot present an approval it did not get: the approval id is bound to the caller's person | Stands |
| 10 | LOW | Open-request cap 16 can be flooded by one admin | `maxOpen` 8 counts every kind but the rekey (`quorum.go:357`) | Per-requester cap 4, action cap 16 apart from the guardians' 8. Numbers are open question 2 | Stands |
| 11 | LOW | Phone and WebAuthn blind signing | no trusted display exists for a passkey | Summary text hashed into the payload; offline and CLI signers rebuild it; a passkey approval is stated as blind to a lying page. Whether a passkey may approve class W is open question 5 | Stands |
| 12 | LOW | The "hide approvers" DKG trigger conflicts with accountability | n/a | Removed as an automatic trigger; it is open question 3 | void after 2026-12-12 (no group signature exists to hide approvers) |
| 13 | HIGH | (found while checking) `CreateInvite` takes the admin role | `invites.go:113` and `roles.go:36` (`grantSet`); `identity.proto:167`, `p2p.proto:45` both `NEED_ADMIN` | Both rpcs are marked with a predicate on the role bits; gated in `apply` at `KindInvite` | Stands |
| 14 | MED | (found while checking) `RevokeRole` and `SetNetworkPolicy` write several entries, not atomically | `roles.go:179-203`, `policy.go:160-168` | The approval binds the ordered list of entries; partial writes are a known limit until the log has a batch | Stands |
| 15 | MED | (found while checking) `UpdateSettings` is not log-applied | `settings/settings.go:192` writes a saved file | Stated gateway-local; recorded with a used-approval entry like the other local rpcs | Stands |
| 16 | MED | (found while checking) log entries are signed by the node's delegated admin key; the caller is only a field | `invites.go:73-82` (`actor` is a field), `snapshot.go:670` | The human decision reaches the log only through the approval; this is why `apply` must check approvals and why the payload binds the caller's person | Stands |

Items the read did not check, and what I found: **the apply path of each of the nine rpcs** (table above); **gRPC and MCP routing beyond `invoke.go`** (every surface ends in `Gateway.Invoke` or `Gateway.Call`; `catalog.go:72`, `grpc.go:35`, `http.go:308`, `ws.go:227`, `jsonrpc.go:154`, `mcp.go:288`, `mqtt.go:283`, `graphql.go:57`); the in-memory pipe is reachable only through the gateway; **RFC 0049 retention** (the record's `key_ttl` exists; it is keyed on an optional key, so it is not relied on for single use); **the TLA+ spec** (read: no invariant of `GuardianQuorum.tla` covers persons, single-use or a set change that keeps requests; the new kind needs its own, chunk (b)). Not done: nothing here ran; the spec is described, not written.

### Second read, of the threshold BLS rewrite (head bd77fa32, 2026-12-11)

> Void as a base after 2026-12-12 (a read of the BLS rewrite). The last column says which findings still stand.

An independent read of the rewrite put it on HOLD with eight points; it found the accountability finding and the kyber pin sound. Each point and where it is closed:

| # | Sev | Finding | Resolution | After 2026-12-12 |
|---|---|---|---|---|
| 1 | HIGH | A reshare opened by a generic action approval could be spent on a ceremony that names attacker holders | The approval payload's target is the SHA-256 of the exact `KindCeremonyOpen` content (holders, t, n, epoch, deadlines, old epoch); `apply` refuses any other open (table "Ceremonies as log entries"); spike test | void after 2026-12-12 (no reshare); the same binding is kept for a holder-set change (target = hash of the proposed set) |
| 2 | MED | `apply` on `KindApprovalUsed` only refused a second id, so any admin node could burn an approval or log a use without partials | `apply` requires t valid partials for that digest, the named executor, a live approval and a group signature that verifies (Signing, step 5) | Stands, restated: `KindApprovalUsed` counts k approvals, the named executor, its node key |
| 3 | MED | The credential-key signature used the shared `VerifyKey` on a raw digest with no domain | Signed bytes start with `ahto-partial-cred`, a version byte, network, request id, epoch, group key id and partial (Signing, step 1); spike test | Stands: the approval signature is domain-separated (`ahto-approve-v1`) |
| 4 | MED | No BLS suite or DST; subgroup and infinity checks only in the audit scope | Suite named (min-sig: public keys G2, signatures G1), RFC 9380 hash to curve with an `AHTO-ACT-V1` DST; infinity and non-subgroup points are an `apply` rule for shares, commitments, partials and the group key (Signing, step 2); spike test | void after 2026-12-12 (no BLS suite) |
| 5 | MED | A writer can delay entries past a deadline and get an honest holder disqualified; unstated whether a disqualified dealer keeps a share; t > n/2 not re-checked | Stated; the deadline counts only when the log head's time passes it; a disqualified dealer keeps no share; bounds re-checked at finish; withholding-writer spike test (Ceremonies) | void after 2026-12-12 for ceremonies; the clock part stands (step 1) |
| 6 | MED | The hybrid KEM does not protect the group secret from a recorder: public commitments already expose its discrete log | The claim is dropped everywhere; only the ML-DSA credential signature alongside the group signature gives post-quantum strength; open question 6 reworded (Risks, Post-quantum limit) | void after 2026-12-12 (no deals) |
| 7 | LOW | No proof of possession of the DKG constant term; robustness bound unstated | Schnorr proof in `KindDeal`, bound to ceremony, epoch and dealer index; n >= 2t-1 stated, shapes below it fail safely; tests with t-1 malicious holders (Holder set, Ceremonies, Phases) | void after 2026-12-12 (no DKG) |
| 8 | LOW | Wrong question references; `ahto p2p holders set` missing; in-flight requests unstated | References fixed to questions 11 and 12; the CLI list names `set`; one rule for requests in flight at an epoch change or a guardian-path replacement (Enabling) | Stands in part: the in-flight rule is restated for the set digest; the `set` command stays |

Third read, of the fixes (head 2374dee2, 2026-12-11): PASS with three small gaps, closed in the next commit:

| # | Sev | Finding | Resolution | After 2026-12-12 |
|---|---|---|---|---|
| N1 | MED | "Executor equal to the named one" checked only a field, so any admin node could log the use first and burn a complete approval | `KindApprovalUsed` must be signed by the named executor's own node key (Signing, step 5) | Stands (the executor's node key) |
| N2 | LOW | The head-time deadline rule covers only a stalled writer; "reopened by the same approval path" conflicted with single use | Stated that a malicious writer, which stamps entry times itself, is not stopped; a reopen needs a new approval (Ceremonies) | void after 2026-12-12 for ceremonies; the clock part is step 1 |
| N3 | LOW | Pedersen DKG key bias unstated | Stated in the holder-set rules; a key-bias test is in the spike list (Phases) | void after 2026-12-12 (no DKG) |

Not read by that review: the TLA+ claims and the Study diff.

## Phase 2 plan (rewritten 2026-12-12 for k of n signatures; origin/main 0fd81a5e; design only, no code)

Phase 2 does not start without this plan and the owner's go for each step after step 1. It is six steps, each one PR with its tests, its benchmarks (table "Cost of an approval") and its security read, in this order. The gate stays dark until step 6. Read for this plan: `src/p2p/snapshot.go` (`state.apply`, `LogV2.append`, `take`, `seal`, `load`, `startSigned`, `Restore`, `SnapshotAt`), `src/p2p/logv2.go` (reader constants, `VerifyKey`, `VerifyDomain`, `SignDomain`), `src/p2p/quorum.go`, `src/identity/guardians.go`, `src/p2p/epoch.go` (`WallSkew`), `src/identity/webauthn.go`. Step 1 is unchanged by the decision of 2026-12-12. The option `needs_cosign` does not exist in the repo yet (a search of 2026-12-12 finds it only in this RFC and Study 0071); step 3 adds it, so step 2 is gated by a node-local dark switch, not by the option.

### Step 1, the expiry must-fix: log time the log itself enforces

**What the log does today.** Time lives in each entry (`Entry.Time`, unix seconds, in the signed body, `logv2.go:193`). A node writes it: `seal` stamps `max(time.Now(), last entry's time)` when the draft leaves it zero (`snapshot.go:1443`), but a draft may carry any time. `state.apply` refuses an entry whose time is zero or below the previous entry's (`snapshot.go:658`) and one above `MaxInt64`; `take` then sets the state's time to the entry's. So time is already **monotone per log**, for every reader and on replay. Nothing bounds it against any clock: an admitted writer may stamp any time in the future, and the log's time then jumps there for ever (and every later honest entry is refused for being earlier: a stuck log). `WallSkew` (5 min, `epoch.go:37`) is used only for the CA epoch window. `Append` takes entries from peers, `load` and `Restore` replay saved bytes with no clock, `startSigned` starts from a CA-signed checkpoint, `SnapshotAt` replays held entries up to a time. The ledger reads none of this: its clock moves only on accepted holder-signed records (`ledger.go:179`), which is why `TestStalledClockDoesNotExpireApproval` passes the known-unsafe way.

**What the log must enforce (new rule, from a new reader version).**
1. **Monotone**: unchanged (`e.Time >= previous`), already deterministic.
2. **Upper bound against the reader's clock**: on admission through `Append` (live entries, peer sync, `Merge`), an entry is refused with `errTimeAhead` if `e.Time > now + WallSkew`, where `now` is the reader's `time.Now()` (through the existing `clock` variable so tests move it). The writer's own `seal` fills `max(now, last)`, and `Add` refuses to seal a draft whose explicit time is above its own `now`, so an honest writer never uses the margin and the margin only absorbs clock difference between nodes.
3. **Not applied on replay**: `load`, `Restore`, `startSigned` and `SnapshotAt` never read the wall clock, so a saved log replays to the same state on any node at any time, and an old log loads. Entries a node never saw live were bounded by the nodes that admitted them.
4. **What a reader does with an entry outside the bound**: it refuses it (the entry is not stored, the log does not advance, the error is `ErrBadEntry` wrapping `errTimeAhead`), and the peer that sent it is not penalised beyond the existing bad-entry handling. This is not a fork: a refusal because the entry is ahead of this reader's clock is retried by the next sync and accepted once the reader's clock reaches the entry's time minus `WallSkew`, so a reader whose clock is slow sees a delay, never a permanent split. A reader whose clock is more than `WallSkew` behind stalls on a correctly stamped entry until its clock is fixed; this is logged loudly, and the peer hello is not changed.
5. **No lower bound in `apply`**, on purpose. A lower bound against the reader's clock (an entry stamped too long ago) is true on arrival and false for every node that syncs later: a node catching up would refuse for ever an entry its peers accepted, a permanent liveness split. The cost is the lag residual below.

**Reader bump.** A new reader version `timeReader = 8` (`ReaderVersion` 8, `maxReader` follows), written as a `KindMinReader` entry by the service before the gate or any cosign kind exists, exactly the pattern of `expiryReader` (`logv2.go:143`). Rule 2 applies only once the log's `minReader >= 8`, so an older log replays as it did and a node that does not know the rule is fenced by that entry (`blocked`, authorizes nothing, never more). `VerifyVersion` does not change: the stored-entry checks do not change (rule 2 is an admission rule), so no verified marker is invalidated. A `maxReader` test pins that a leaked CA cannot fence past the newest known version.

**How the ledger then uses log time.** The ledger's clock is the time of the newest entry of **any kind** (`state.time` for the real log), not holder-signed records only; the per-record cap of 3600 s and the "node-written records move nothing" rule are removed, because the log now bounds every entry, so entries of other kinds cannot be used to move the clock beyond the readers' clocks plus `WallSkew`. The ledger judges every deadline, window and expiry at that clock plus the entry's own bounded time, and refuses a used-approval entry whose time is after the approval's expiry plus `WallSkew`. `TestStalledClockDoesNotExpireApproval` flips: the executor's entry stamped ten days after an approval that expired in two hours is refused (a new assertion for the refusal, and a second test that an entry stamped ten days ahead is refused by `Append` itself, not only by the ledger). Related tests in `src/p2p`: monotone refusal, upper-bound refusal, accepted-after-clock-catches-up, replay of a log whose last entry is far in the past, no wall clock on `load`, `Restore` and `SnapshotAt`, the `minReader` fence, and a property test that two replicas with clocks `WallSkew` apart end on the same head.

**What it stops.** A writer, or a node holding a delegated admin key, can no longer move the log's clock ahead of the readers' clocks by more than `WallSkew` (so it cannot make an unexpired approval look expired, close a ceremony window early, or open a window late), and no clock that stalls because holders are quiet.

**What it does not stop (stated).**
- **A malicious writer inside the bound.** It can stamp up to `WallSkew` ahead of an honest reader, and it can stamp **behind real time down to the previous entry's time** (monotone allows equal). Lagging stamps stretch an approval's life, or a ceremony window, by the time since the last honest entry. With regular honest traffic that is small; on an idle log it is unbounded.
- **Closing the lag.** Two measures, both in this step's PR, neither a lower bound: (i) the **executor checks its own wall clock before acting** on every approval (as "Use" under "The request kind and the approval kind" says), so a lagging log entry cannot make a gateway-local action run late; (ii) for log-applied rpcs, an **authority tick**: the authority group's service writes a `KindCheckpoint`-style heartbeat at least every 15 minutes while any cosign request is open (the existing checkpoint cadence code is the model; no new kind unless it cannot be reused), so the lag a lone writer can buy is at most one tick period while an honest authority node is up. If none is up, a lagging stamp is possible and the residual is stated.
- **Colluding clocks.** If most nodes' clocks are wrong the same way, the log's time is wrong with them. `WallSkew` is an assumption, as it is for the CA epoch.
- **A restore of the whole log to an older head** (see single use): unchanged.

**Files likely touched.** `src/p2p/snapshot.go` (`state.apply` unchanged; `LogV2.append` gets the bound after `dom.verify`, `seal` gets the writer bound, `errTimeAhead`), `src/p2p/logv2.go` (`timeReader`, `ReaderVersion`, the doc comment), `src/p2p/threshold/ledger.go` (clock), `src/p2p/threshold/spike_test.go` (the flipped test), the log tests under `src/p2p`. The service that writes `KindMinReader` (`src/identity/roles.go`, the `expiryReader` writer) is the model for writing it at 8. Reuse: `clock` (`snapshot.go:414`), `WallSkew`, `KindMinReader`, `pretend` in tests. Duplicates to report: the ledger's own clock rules are a second implementation of entry time; they are removed in this step.
**What proves it.** The tests above, `-race` on `src/p2p`, and the TLA+ cfg for a log with a time-ahead writer is deferred to step 2's spec chunk. **What stays off:** everything of the gate; only the reader bump and the admission rule ship, and the bump is not written to any real network until the owner says so (the fence changes what an old node does).

(Step 1 note, 2026-12-12: "the ledger" in the last paragraphs of step 1 is the spike's `Ledger` in `src/p2p/threshold`. The spike stays behind its tag and is unused, so that edit is only kept consistent with the flipped test; if question N1 deletes the spike after step 2, that part of the PR needs no follow-up. The log-time rule itself, which the approval kinds rely on, is what matters.)

### Step 2, approval kinds in the real log's `apply`, gate off

Add three kinds to the real log behind a new reader version (`cosignReader = 9`): `KindAction` (the request, joining `quorumKinds` next to `KindGuardians`, `KindRehearsal`, `KindRekey`), `KindApprove` (F0 request id, F1 the holder's tagged credential key, F2 its signature) and `KindApprovalUsed`, plus `KindHolders` (F0 key hashes, `Arg` k). `FlagNonCritical` is not set. The rules are the ones of "The request kind and the approval kind" and "The holder set and the threshold, as log state", in `state.apply` and so on every replay, with a refused entry refused and not stored; deadlines and expiry read the log time of step 1 (the entry's own bounded time and the state's time), never the clock.

**Signature check: the existing one, once.** `KindApprove` calls `VerifyDomain(key, "ahto-approve-v1", payload, sig)` (`logv2.go:509`), over `VerifyKey` (`logv2.go:413`), which already checks Ed25519, P-256 and ML-DSA-65. No new crypto, no new dependency. The step also folds the duplicate quorum checks the RFC's earlier read listed onto the same helper, byte-identically (an Ed25519 signature checked by `VerifyKey` on the raw payload is `ed25519.Verify` of it; `VerifyKey` takes any message length): `signQuorum` (`quorum.go:420`), `signRekey` (`quorum.go:561`; it already calls `VerifyKey` at `:581` for another check) and `Service.RekeyCA` (`identity/guardians.go:488`). A test pins that a guardian signature that verified before verifies, and one that did not does not. `VerifyCert`'s bitmap check (`epoch.go:101`) is a different shape and stays, listed as a follow-up.

**Holder set and threshold as log state.** `KindHolders` as designed: key hashes of credentials already in the log, k in `Arg`, the rules of "The holder set" (3 <= n <= 32, k > n/2, k <= n - 1, at least k + 1 distinct persons, one key per person), stored beside `s.guardians` and `s.threshold`. **Reused:** the request, signature-list, expiry and cancel code of `quorum.go` (`openQuorum`, `live`, `cancelQuorum`, `Quorum.Payload`, `signQuorum`'s shape), `CheckGuardians`' majority rule through one shared count function, `KindGuardians` as the model of a set changed by a completed request, `Snapshot.Credential` for person and liveness, `KindMinReader` for the fence, and the guardian delay and veto for a guardians' replacement. **New:** the person binding and the distinct-persons rule, tagged keys of three types by hash, the per-requester cap, the used-approval entry. The first set is written only by the CA key or k guardians, and the entry is refused until step 4's enabling rules exist, so nothing can be opened in production.

**Files:** `src/p2p/snapshot.go`, `src/p2p/logv2.go` (kinds, `fieldCount`, `VerifyVersion` to 6 because stored-entry rules change), `src/p2p/quorum.go`, `src/identity/guardians.go` (the fold), `atlas/specs/GuardianQuorum.tla` and its cfgs. The spike moves nothing; its records and `go.mod` entries stay until question N1. **Tests:** every rule of the acceptance list (live holder, not the requester's person, distinct persons, old set, revoked credential, expired request, wrong key type tag, a forged signature, the requester's own key); the used entry (second use refused, only the named executor's node key, fewer than k refused, expiry on log time); replay equality over three replicas and a lake wipe; fork, gap and checkpoint-start cases (`startSigned` with approval state in the checkpoint: `decodeState` gets the request and holder state); domain separation (a sign-in or guardian signature is refused as an approval); the three key types through the same helper; `CGO_ENABLED=0 go build ./entrypoint/check` and `mise run build:light`; the fold's byte-identity test. **Benchmarks:** the step-2 row of the table (existing benches before and after on main, plus `BenchmarkApplyApproveV2`). **Security read:** state size and replay cost (a flood of refused entries must cost no more than a bad entry), checkpoint encoding, no wall clock in any rule. **Off:** no rpc is gated, no CLI, no phone, no proto option.

### Step 3, the gate on `Authorize` and `Reauthorize`

As planned, unchanged in substance. Add `bool needs_cosign = 51003` to `ahto.options.v1` **in this step**, mark the eleven rpcs, add `TestCosignMarked` with its exception list and the early-return pins of "The gate" table, and a gate function in `authorize` (`authorize.go:59-188`) called where the grant check ends in an allow for a marked rpc (the `write` case and the `network.admin` case), `consume = true` on `Authorize`, `false` on `Reauthorize`. The gateway-local flow (`RemoveRepository`, `FunctionService.Remove`, `RemoveTask`, `UpdateSettings`) reads the count from its snapshot, checks its own wall clock, writes the used entry before acting, then acts; the log-applied rpcs rely on the `apply` rules from step 2. The dark switch decides whether the gate evaluates; with it off every call behaves as today. **Files:** `src/identity/authorize.go`, the option proto and the generated files (`mise run proto`, `proto:sdk`, `proto:check`; generated, never by hand), `src/gateway/invoke.go` (the approval id from the idempotency interceptor of RFC 0049, no new transport), the four gateway-local appliers, a test like `TestLongLivedStreamsMarked`. **Tests:** every early return pinned; a marked rpc without an approval refused with `needs_cosign`; with k approvals runs once and a second call refuses; crash between used entry and act (at most once); `Reauthorize` never consumes; an agent run credential can never sign. **Benchmarks:** the step-3 row (`BenchmarkAuthorize`, `BenchmarkAuthorizeV2`, `BenchmarkAuthorizeV2_100k`: no regression, 0 allocs). **Security read:** the gate cannot be skipped on any path the "Other callers" list names, the order grant, lease, gate, and that a refused grant opens no request. **Off:** the switch stays off in every shipped config; no enabling entry exists yet.

### Step 4, enabling rules

As planned. The first holder set is written by the CA key or by k guardians through the existing quorum (`CheckGuardians`' rule read over persons), as a `KindHolders` entry; enabling writes `KindMinReader` at the cosign reader first, and the entry is refused while a voter has not applied it (open question 11 decides how a non-voter's version is known: the reader version in the peer hello). `allow_remote` or a non-loopback `listen` without a holder set is refused at start (`protocol/config.go:294`) and in `UpdateSettings`, from the new reader on, naming `ahto p2p holders set` (open question 12). The guardian path replaces a lost set after its delay and voids open requests at the moment it takes effect. **Files:** `src/p2p/quorum.go`, `src/p2p/service.go`, `src/protocol/config.go`, `src/settings/settings.go`, `cli/p2p_guardian.go` (the `holders` commands reuse `p2pGuardianSign`), the policy service. **Tests:** enabling by CA and by k guardians; one admin session cannot enable; an old node blocked (the `Grants.oldnode.cfg` pattern as a Go test and in step 2's spec); the listen refusal with and without a set; a lost set replaced by the guardians. **Benchmarks:** none, no hot path. **Security read:** who may write the first set, the delayed fallback, the min-reader fence against a node that cannot parse the kinds. **Off:** still dark: the gate evaluates only on a network whose log holds the first set, and that entry is refused until step 6 attaches its read (open question 5).

### Step 5, native phone approval: the ahto mobile app signs the approval challenge

There is no share to store, so nothing is sealed on a gateway or a phone. The approving phone client is the ahto mobile app, a native client (not the web app, see "Decision, 2026-12-13"). It fetches the request, rebuilds the plain-language text itself from the exact payload bytes (the summary hash in the payload is checked against the text it built), shows it, and after Face ID signs an **approval challenge**, the SHA-256 of the payload with a purpose distinct from sign-in so a sign-in assertion cannot be replayed as an approval and the reverse. The signing key is a credential key of the person already in the log (a passkey P-256 key, private half in the phone's secure hardware). The signature rides in `KindApprove` F2 (packed authenticator data, client data and signature, about 240 bytes; `Arg` 1 marks it). Whether the platform lets the app produce a WebAuthn-shaped assertion for the gateway's relying party, or the app signs the challenge as a plain P-256 signature checked with `VerifyDomain`, is a build detail of this step; both are checked by the one function below. The signing call is `SignQuorumRequest` with the request id and nothing else: the app's own session calls it, no web page does.

**Reuse, no second verifier.** The existing assertion code of `src/identity/webauthn.go` (`parseAuthData` `:80`, `clientData` `:198`, `signed` `:240`, `Service.assert` `:267`) is the model and the source of the checks; step 5 factors its pure part (signature over authenticator data plus the hash of client data, with the key through `VerifyKey` for P-256, the challenge, the type, the user-presence and user-verification flags) into one function that both `Service.assert` and `apply` call, so there is one assertion check. **The constraint (question N4):** `apply` has no session and must replay identically on every node, so it may not read settings, the sign counter (`Service.counted`, `:324`) or the clock. The relying-party id, origin and sign counter are checked by the gateway that accepts the assertion, before it writes the entry; `apply` re-checks what the log can replay. A gateway that lies about those checks is a stated limit: the authenticator itself scopes a passkey to its relying party, so the assertion cannot have been produced for another site, and the challenge binds the purpose and payload. **Files:** `src/identity/webauthn.go` (the factored function and the approval challenge format beside `:201-208`), `src/p2p` (`KindApprove` with `Arg` 1), `cli/p2p_guardian.go` (`ahto approvals sign`). No `ui/` change: the Approvals page is a separate UI task the owner reviews first. **Tests:** the approval assertion cannot pass as a sign-in and the reverse, a wrong challenge, a wrong type, user-verification missing, a flipped bit in each field, the P-256 key tag, replay equality of an assertion entry over three replicas. **Benchmarks:** the step-5 row (`BenchmarkVerifyApprovalAssertionV2` next to `BenchmarkParseVerifyV2`). **Security read:** the challenge domain separation, what `apply` can and cannot check, the gateway-side checks. **Off:** dark.

### Step 6, an ordinary security read, and the dark ship

An ordinary security read of steps 2 to 5 (an independent reader on the diffs, as for any change to the log or `authorize`), in place of the cryptographer's review of the BLS design. Scope as in "Security read, and what replaces the cryptographer's review". The gate ships **dark** until it passes: the enabling entry of step 4 is refused by a build constant until a later PR flips it with the read's reference. Also here: the guardians' set-replacement rehearsal and the owner's go (Phase 3). **Proves it:** the read's report, the rehearsal's record, and the flip PR's tests. **Stays off:** production.

### Follow-ups already listed, placed

- **TLA+ `ActionApproval` in `GuardianQuorum.tla`** (Phase 2): written with step 2 so the spec precedes the apply rules (RFC 0036); the stalled-clock case and a time-ahead writer are cfgs of it. TLC checks the protocol, not the cryptography. `HolderCeremony.tla` is void.
- **Fold `VerifyCert`'s bitmap check** (`epoch.go:101`) onto the same helper: a follow-up of step 2, not part of it.
- **Local high-water mark** of the log head per executor (single-use restore residual): considered in step 3, not promised.
- **Key by index in the approval entry**, to save 33, 66 or 1953 bytes: measured in step 2.
- **Void after 2026-12-12:** share zeroing, the KEM key proof of possession, the robustness restatement, the ceremony kinds, `HolderCeremony.tla`.

### Summary table

| Step | Subject | What is added | Gate |
|---|---|---|---|
| 1 | log time | reader 8, upper bound on admission, ledger clock = log time, test flipped (PR 1530) | none |
| 2 | approval kinds in `apply` | `KindAction`, `KindApprove`, `KindApprovalUsed`, `KindHolders`, reader 9, `VerifyVersion` 6, one `VerifyDomain` helper, the guardian checks folded onto it, spec | off |
| 3 | the gate | `needs_cosign`, `TestCosignMarked`, authorize and gateway-local flow | dark switch |
| 4 | enabling | first set, listen refusal, fence | dark |
| 5 | native clients | the ahto mobile app (Face ID) and Term on the Mac (Touch ID) sign the approval challenge, one assertion check; no web approve path; the co-sign calls on every API (2026-12-14) | dark |
| 6 | ordinary security read | the read, rehearsal, owner's go | ships dark until it passes |

## Phase 2 step 1: built (2026-12-12)

Built as the plan's step 1, in one PR (branch `feat/log-bounded-time`), nothing written to any network.

**What was built.**
- `timeReader = 8` (`TimeReader`, `ReaderVersion` is now 8, `maxReader` follows) in `src/p2p/logv2.go`. `VerifyVersion` is unchanged (5). No service writes `KindMinReader` 8 yet: the writer, like `expiryReader`'s in `src/identity/roles.go`, comes with the step that needs it, and never to a real network without the owner's word.
- Admission bound in `LogV2.append` (`src/p2p/snapshot.go`): from `minReader >= 8`, an entry whose time is past `clock() + WallSkew` is refused with `ErrBadEntry` wrapping `errTimeAhead`, not stored, logged loudly, retried by the next sync. One bound, `p2p.TimeAhead`, shared with the authority group's `Group.commit`, which had its own copy of the same check at every reader.
- Writer bound: `seal` (so `Add`, `Seal`) refuses an explicit draft time past the same bound, and `seal` and `unsigned` stamp through one helper (`stamp`, on `clock`) instead of two copies of `max(time.Now(), last)`.
- No wall clock in `load`, `Restore`, `startSigned` or `SnapshotAt`: they use `take`, which reads none, and `apply` has no lower bound.
- The spike ledger (`src/p2p/threshold`, tag `threshold_spike`) uses log time for every kind: the 3600 s advance rule, `maxSkew` and the `min(et, clock+maxSkew)` judging are removed. `TestStalledClockDoesNotExpireApproval` now asserts the approval expires; `TestCheapEntriesDoNotMoveClock` and `TestHeadTimeNotEntryTime` asserted the removed rule and are replaced by `TestLogTimeIsTheLedgerClock` and `TestFinishBeforeLastDeadlineRefused`; `p2p.TestEntryTimeUpperBound` covers Append refusing an entry too far ahead at reader 8, taking it below 8, taking it once the clock catches up, and replay with a slow clock.
- Authority tick: `Group.OpenRequests(open)` and `TickEvery` (15 min) in `src/p2p/authority/group.go`: the existing checkpoint schedule in `Group.run` also runs when a request is open and the newest entry is `TickEvery` old. No second ticker. No request kind exists yet, so nothing sets the predicate.

**One change to the plan.** The only ingress to a `LogV2` in production is the raft FSM, whose `Apply` called `Append`. A wall-clock refusal there would make a voter with a slow clock, or a replay after a restart, refuse an entry the group committed, a divergence. `FSM.Apply` now calls `LogV2.AppendCommitted`, which skips the clock bound; the bound that guards the group is `Group.commit`'s, on the proposer, before the entry is proposed (it already existed, now at all readers as before). `Append`, for any other caller (tests, a future peer sync), carries the bound.

**What it stops.** A writer or a delegated admin key can no longer move log time ahead of the proposer's clock by more than `WallSkew` once the log is at reader 8, and the ledger no longer has a clock that stalls when holders are quiet.

**What it does not stop.** A writer inside the bound can lag its stamps, down to the previous entry's time, and stretch an approval's or window's life by the time since the last honest entry; the authority tick limits this to one `TickEvery` while an honest CA-holding leader is up, and the executor's own wall-clock check (step 3) covers gateway-local actions. Colluding clocks, and a restore of the whole log to an older head, are unchanged.

**Line numbers (checked on `0fd81a5e`).** Right: `snapshot.go:658` (monotone check), `:414` (`clock`), `epoch.go:37` (`WallSkew`), `logv2.go:193` (`Entry.Time`). Wrong: `snapshot.go:1443` is `:1445` (`seal`'s stamp), and a second copy of the same stamp sits at `:1139` (`unsigned`); the `expiryReader` block is `logv2.go:129-138`, not `:143`. No `docs/` page describes log time or `WallSkew`, so no docs page changed.

**Not proven.** No network, no multi-node run with skewed clocks (a property test with two replicas `WallSkew` apart is left to step 2's spec chunk); the TLA+ models have no wall clock and are unchanged except a comment in `LogV2.tla`.

**Second read, 2026-12-12 (F1, F2, ledger).** F1: the writer refuses `KindMinReader` 8 when the log's last entry time is past `clock() + WallSkew` (`seal`, error names the gap), and `seal` refuses any stamp past the bound, so a node cannot make an entry its own append then refuses; test `TestFenceOverFarAheadLog`. F2: `maxReader` is now a variable that stays at 7 (`expiryReader`) in production, so a node refuses a `KindMinReader` 8 entry ("above 7, the newest there is") until the service that writes it exists; tests set it to 8 through `allowTimeReader`, the one switch; `TestProductionRefusesReader8`. The switch is an unexported package variable, assigned only from `_test.go` (`allowTimeReader`); no rpc, setting, log entry or environment read reaches it, so a running gateway cannot enable reader 8. Ledger: on a log below reader 8 a far-ahead entry moves the spike ledger's clock with no cap (the old `maxSkew` is gone); the spike is tagged `threshold_spike` and unused, so no code change.

## Class D in the log, by target (2026-12-16, RFC 0059 PR 2)

Behind reader 10 (`ssoReader`) `apply` itself holds the class D check for the removals RFC 0059 D6 names, with the gate of step 3 still unbuilt: with a holder set in force, a revoke of a person who holds `network.admin` or a holder key, a revoke of a holder's credential, an ungrant that takes `network.admin` away and `KindSsoRules` apply only with an open action with no executor that k holders approved for `p2p.OpDigest(kind, fields)`, ActWindowD (60 s) after the k-th approval, with k of its approvers still live; the entry spends the action. Step 3's `KindApprovalUsed` keeps the same digest. Everything else is ungated, counted per signer and per network over an hour of log time (`ErrRateLimited`). Below reader 10 nothing changes.

## Where the open questions are

The list is at the top of this document, after the decision of 2026-12-12.

## Not proven

- Nothing of the k-of-n design ran. The apply rules, the sizes of the entries and the per-approval costs are from the code and from the existing numbers; the P-256 verify time (37.6 µs) is from a scratch run of 2026-12-12 on one Mac, not committed; the passkey entry size is an estimate; the ML-DSA-65 and P-256 entry sizes are computed from `ParseV2`'s layout, not from a built entry.
- That a `KindApprove` entry for the native app's assertion-shaped signature can be checked deterministically in `apply` is expected from the shape of the assertion, not tried (question N4).
- That a key-hash holder set of 32 hashes fits one field is arithmetic (32 x 32 = 1024 = `maxFieldV2`), not tried.
- That `KindApprove` and `KindHolders` may be authored offline (in `OfflineKinds`, `snapshot.go:1146`, as `KindQuorumSign` is) is not checked.
- That a gateway's log writer can be reached for the used entry from every node is not checked (`s.Writer`).
- The spike's results (Phase 1 results) are of the BLS design and are void as a base; what they measured about the log (the stalled clock, step 1) stands.
- The expiry, k and n bounds, caps and the delay are proposals.
- `RekeyCA` by guardian key (`src/identity/authorize.go:102`) stays outside the gate: it is authorized by the guardian quorum path, not by the holders.
- The scheme survey (Study 0071, 4.0) is one day of web research; several papers were read through search summaries only.
- The security reads below were of earlier designs; none has been repeated on this revision (step 6).

## Reuse and duplicates

Reuses: `Quorum`, `Payload`/`ParseQuorum` style, `signQuorum`, `cancelQuorum`, `Guardian.SignQuorum`, `SignQuorumRequest`, `p2pGuardianSign`, `CheckGuardians`' majority rule (one shared count function), `VerifyKey` and `VerifyDomain` (the only signature check), `KindCredential` and `Snapshot.Credential`, `KindQuorumSign`'s field-carried-signature pattern, `KindMinReader`, the `needs` and `long_lived` option pattern, `TestLongLivedStreamsMarked`, the RFC 0049 request record, `Grants.oldnode.cfg`, the assertion code of `webauthn.go`. Duplicates found (Study 0071 section 6, re-read 2026-12-12 on origin/main 0fd81a5e): the three guardian signature checks (`quorum.go:420`, `quorum.go:561`, `identity/guardians.go:488`) are folded onto `VerifyKey` in step 2; `epoch.go:101` is a fourth, a bitmap form, listed as a follow-up; `Quorum.complete` (`quorum.go:460`) and `VerifyCert` count a threshold two ways; the passkey assertion check would be a second copy if `apply` had its own, so step 5 factors one. The new approval kind adds no signature check of its own.

## 2026-12-12: a passkey step-up for dangerous writes by one admin (C2, Proposed)

Status: Proposed, 2026-12-12. Design only: no code, no proto change, no log change. Study 0090
holds the evidence.

### Asked

Three writes can end a network's safety if one admin session is stolen or one agent holds the
node key: grant admin, remove a person, change the network policy. Today they need
`NEED_ADMIN` and nothing more; only `AddCredential` checks that the sign-in is recent. Wanted:
a Touch ID or passkey tap for these, bound to the exact action.

### How it relates to the steps above

This is one holder's proof of presence on that holder's own call. It is not the k-of-n
approval of this RFC, which needs other holders and a log entry. It reuses step 5's work and
adds nothing to the log.

| Piece | State on 2026-12-12 |
|---|---|
| Passkey assertion check for sign-in | built: `Service.assert` (`src/identity/webauthn.go:267`) with `clientData` (`:198`), `parseAuthData` and `ad.check` (user presence and user verification both required, `:185-187`), `signed` (`:240`), the signature counter (`Service.counted`) |
| The pure part of that check factored out for `apply` | missing (step 5): signature over authenticator data plus the hash of client data, with the key through `VerifyKey`, challenge, type and flags, in one function that `assert` and `apply` both call |
| A challenge that names an action | missing: today the challenge is the sign-in nonce itself, so an assertion proves presence for a sign-in and nothing more |
| A freshness check | built for `AddCredential` only (`invites.go:234`, five minutes) |

This change is not an approval of a co-signed action and does not make the web page an approving client: the web page never signs a `KindApprove` (Decision, 2026-12-13, at the end). Step 5 and this change share the factored function; whichever builds first creates it, the
other calls it. The action challenge below is a second format beside step 5's approval
challenge, with its own purpose string, so none of the three can pass as another.

### Which rpcs

Read from `proto/ahto/identity/v1/identity.proto` (the `needs` option on each).

| Rpc | Step-up when | Why |
|---|---|---|
| `GrantRole` (`:198`, `NEED_ADMIN`) | the grants named include `network.admin` (the `role` or `grants` field) | grants admin |
| `CreateInvite` (`:167`, `NEED_ADMIN`) | the invite carries `network.admin` | the same grant through the front door |
| `Revoke` (`:226`, `NEED_ADMIN`) | the target is `person_id` | removes a person (credential, workload and invite targets stay as they are) |
| `SetNetworkPolicy` (`:244`, `NEED_ADMIN`) | always | changes policy |

A new proto option on the rpc, `(ahto.options.v1.step_up)`, beside `needs`, marks the rpc;
a small predicate per rpc decides whether this request is dangerous. The authorize hook reads
the option, as RFC 0047 does for `needs`, and a test fails for an rpc that is not listed on
purpose. Not included: `RevokeRole`, `RekeyCA`, the guardian calls, `UpdateSettings` (the
approvals of this RFC or a later change cover them).

### The calls and the challenge

Three calls, so a client never has to marshal the request the way the server does.

1. `PrepareStepUp(method, request)`: `NEED_SESSION`. The gateway checks the caller could make
   that call, computes the digest, stores it with the person and a fresh nonce, and returns
   `challenge` (32 bytes), `summary` (plain words: "Give admin to Alex"), `expires_at` (2 minutes).
2. `ConfirmStepUp(assertion)`: `NEED_SESSION`, own origin and cookie session (the rules of
   #1588 and #1590), same person as the prepare. The assertion is a WebAuthn assertion whose
   client data challenge is `challenge`. The gateway looks the entry up by that challenge,
   runs the factored check (type `webauthn.get`, the origin, the relying party, user presence
   and verification, the signature against a live passkey of that person, the counter) and marks the entry confirmed.
3. The dangerous call itself, with `step_up { challenge }` added to its request. The gateway
   recomputes the digest from the request it received (deterministic marshal, `step_up`
   cleared), requires a confirmed, unexpired entry of the same person, method and digest, and
   spends it. A second use, another person, another method or any changed argument is refused.

`challenge` = `SHA-256("ahto/stepup/v1\n" + network fingerprint + "\n" + full method name + "\n"
+ person id + "\n" + lowercase hex of the request digest + "\n" + lowercase hex of the nonce)`.
The digest is `SHA-256` of the deterministic marshal of the request without `step_up`. The nonce
is a spent-once value of the existing challenge store (`challenged`), so a challenge never
repeats. The sign-in challenge is the raw nonce and the approval challenge of step 5 is a
digest with another purpose string, so a step-up assertion cannot sign in and the reverse.
The session is not part of the digest on purpose: the person is, so an assertion made in a
browser can serve a call made by the terminal app (below).

A passkey has no trusted display, so the tap is blind to a page that lies about `summary`
(RFC 0050 states the same limit for approvals). The digest still binds the action: the page
cannot get a tap for one request and use it for another.

### A client with no passkey

The call is refused `permission_denied` with the ErrorInfo reason `step_up_required` and
metadata `method`, and `passkey` set to `none` (the person has no live passkey) or `available`.
This covers a person with only a device key, an agent credential, and the node-key owner
session that `ahto mcp-headers` signs in (which is the point: a process that reads the key
file cannot tap). Where the network has no passkey policy, or the setting
`step_up` is `off`, the rpcs behave as today. The setting is `off` by default for a network
that exists and the owner turns it on; a new network may default to `on` (open question 1).
The first admin cannot lock out the network by turning it on without a passkey: the setting
change is itself a step-up call and so refused for a person with no passkey.

### How the terminal app triggers it

A native app cannot run WebAuthn for the gateway's relying party id (a loopback host name, or
the gateway's host) without a web view on that origin: the platform asks for an associated
domain the gateway does not own. What is possible:

- **Relay through the browser page (proposed).** The app calls `PrepareStepUp` with its own
  session, prints the summary and opens or shows the gateway's page `/step-up` for that
  `challenge`; the owner, signed in there, taps; the page calls `ConfirmStepUp`; the app polls
  the entry's state (`GetStepUp(challenge)`, own person) and then makes the call with
  `step_up { challenge }`. The same three calls serve the browser's own writes, which call
  prepare and confirm themselves.
- **A web view of the gateway's page inside the app.** Possible, with the same page; it costs
  an embedded browser and is not needed.
- **Platform keys in the app** (a Secure Enclave key as a device key) prove the key, not a
  tap, and a WebAuthn assertion is not what they sign; they are not a step-up here.

The page for `/step-up` is a UI-lane task; the backend is ahto.

### Journal

Ids and hashes only. `step_up.confirm` (actor person and credential of the confirming
session, target the method name and the first 8 bytes of the digest, hex), `step_up.use`
(written with the action, same target), `step_up.expire` (node scope). A refusal is the existing
`call.denied` with its reason. The action's own entry (`role.grant`, `person.revoke`,
`policy.set`) is unchanged and its time sits beside `step_up.use`. No summary text, no
assertion, no credential id of the passkey beyond the actor.

### Tests (for the build)

A step-up assertion fails as a sign-in and a sign-in fails as a step-up; a changed argument,
another person, a used or expired entry and a foreign origin are each refused; a person with no
passkey gets `step_up_required` with `passkey: none`; the node-key session is refused; the
counter moves; with `step_up` off the four rpcs behave as before.

### Open questions

1. Default of `step_up` for a new network: `on` (recommended) or `off`.
2. Add `RevokeRole` of admin and `RekeyCA` to the list now, or leave them to the approvals of this RFC?
3. A person with only a device key and no passkey: refuse (proposed) or allow a fresh sign-in within 5 minutes as the weaker step-up?

## Decision, 2026-12-13: no approval from the web page

Approving a co-signed action from the web page (the UI a gateway serves) is not done and not supported.

**Reason.** The page is served by the gateway. A compromised gateway can show one text and have the passkey sign another: the passkey has no trusted display, so the approval is blind signing of the summary hash (see "Keys: custody and the phone" and finding 11). Approving is only meaningful where the client rebuilds the text itself from the exact bytes being signed.

**The three points.**

1. **Where approvals happen.** Only in native clients that rebuild the text from the signed bytes: the ahto mobile app (passkey, Face ID) and Term on the Mac, plus the CLI (`ahto approvals sign`) and the offline key (`--print`, `--signature`), as before. Step 5 is the native phone app; no step approves from a page. The Approvals page lists, shows and may cancel; it has no approve control.
2. **Question 7 is answered** (2026-12-13): a passkey or Face ID approval is allowed only in such a native client; the web page may not approve, for class D or class W.
3. **How the rule is enforced, and what is not claimed.** The server cannot tell a native client's `KindApprove` from another client's: both are a valid signature by a live holder key over the payload, and `apply` checks that, not which program produced it. So refusing approve entries by origin is **not** claimed and not possible. The rule rests on two things: the product ships no web approve path (no button, no page call, no UI code that signs), and the gateway refuses the approving calls when they are made with a web UI session, that is a cookie session issued by the gateway's own page. The calls covered are `SignQuorumRequest` when it carries an approval for an action request (the one signing call of the surface, which writes `KindApprove`), its REST form under `/v1/identity/approvals`, and the same call reached through any other surface (gRPC, JSON-RPC, GraphQL, WebSocket, MCP) with a cookie session. A native client calls with its own credential session or signs offline and submits the entry. A person who lifts a cookie out of the page and replays it is refused the same way, and one who signs with a key outside the page is the CLI or an offline key, which is allowed. What this does not stop: a gateway that is itself compromised can still write entries or ignore its own refusal on that node, but it cannot produce a holder's signature, and holders only sign in clients that show the true text.

**Built later, not here.** The refusal of approving calls under a web UI session, with a test per call above (a cookie session is refused with `permission_denied`, a credential session and an offline entry pass), belongs to step 3 or step 5. This change is design only.

## Decision, 2026-12-14: co-signing on the Mac and the phone, and through every API

**Two native clients.** Co-signing is supported in Term on the Mac (Touch ID) and in the ahto mobile app (Face ID). The holder key stays in the device's secure chip (Secure Enclave) and is released only by Touch ID or Face ID after a person's click. A Mac reuses Term's Secure Enclave person key with domain separation, so there is one enrolment per device. This extends "Decision, 2026-12-13: no approval from the web page"; the web page still does not approve.

**Every surface carries the calls.** MCP, REST and gRPC, and the other surfaces the gateway serves, carry every co-sign call. The names are proposed for the build step:

| Call | Purpose |
|---|---|
| `RequestCoSign` | open a request for a marked action |
| `ListCoSigns` | list requests (a filter `holder = me` shows those the caller can sign) |
| `GetCoSign` | one request: canonical payload bytes (base64), `summary_hash`, `k`, `n`, holders, signatures (signer and time), requester, created and expires |
| `WatchCoSigns` | a stream of changes, like `WatchJoinRequests` |
| `CancelCoSign` | cancel; the requester or an admin |
| `SubmitCoSignature` | submit a holder's signature; the gateway checks that the signer is a current holder, is not the requester, and that the bytes match the request. The gateway never signs |

**Agents.** An agent may request, list and show. It never produces a holder signature: the key is released only by a person's Touch ID or Face ID.

**Signed bytes and rendering.** The signed bytes start with a fixed domain prefix (for example `ahto-cosign-v1`), and each marked rpc has a typed, versioned schema. A client renders the text itself from the bytes it signs, as in step 5; the gateway's text is never what is signed.

**One person counts once.** A person who holds both a Mac key and a phone key counts as one approval. The RFC already counts distinct persons: see "The request kind and the approval kind" and "The holder set and the threshold, as log state".

**Open for the build step.**

- The expiry length of a request.
- A `DeclineCoSign` call (a holder says no, so the requester sees it sooner than at expiry).
- Showing the requester's agent identity beside the person (recommended: yes).

## Phase 2 step 2: built (2026-12-14)

Built as the plan's step 2, in one PR (branch `feat/cosign-step2-log`), with no gate: nothing in the log or the gateway is blocked by an approval. Study 0108 has the findings and the numbers.

**Built.**
- Three kinds in `src/p2p/logv2.go`, behind `cosignReader = 9` (`ReaderVersion` is now 9, `VerifyVersion` 6, `fieldCount` extended; never non-critical): `KindHolders` (27, F0 the SHA-256 hashes of the holders' tagged credential keys, `Arg` k, written by the CA alone), `KindAction` (28, F0 the requester's tagged credential key, F1 the 32-byte operation digest, expiry within 24 h) and `KindApprove` (29, F0 the action id, F1 the holder's key, F2 the holder's own signature).
- The rules are in `src/p2p/cosign.go`, checked in `state.apply`, so on every replay: the signature is `VerifyDomain(key, "ahto-approve-v1", payload, sig)`, the one existing verifier (Ed25519, P-256, ML-DSA-65); the key's hash is in the holder set; the key is a live credential at the entry's log time; its person is not the requester's and has not approved; the action is open on log time; the payload is the bytes built when the action opened, so the bytes signed are the bytes the log holds. A new holder set voids every open action. At most 16 actions are open and 4 per requester. A refused entry is not stored; the cheap checks run before the signature, so a refused entry costs 0 allocations.
- One shared count: `countIn` (distinct members among signers) and `majority` (n/2 < k <= n) in `src/p2p/quorum.go`, used by the guardian quorum (`Quorum.complete`, `CheckGuardians`) and by the holders (`Action.Count`, `checkHolders`). Expiry filtering of the open list is one generic `liveAt` for both request kinds.
- State: `Snapshot.Cosign()` (holder hashes, k, digest, open actions with their approvers), a checkpoint trailer written only once a holder set exists (the bytes of every state without one, and `checkpointVersion`, are unchanged), audit names `holders.set`, `cosign.request`, `cosign.approve`.
- Spec: `atlas/specs/CoSign.tla` with two cfgs, `mise run spec:check CoSign` (Java present).

**Differences from the plan, stated.**
1. `KindApprovalUsed` is not built: use is what the gate consumes, so it comes with step 3.
2. `KindAction` is its own list (`Action`), not a `Quorum` in `quorumKinds`: its caps and fields differ from the guardian request (per-person cap, requester person, operation digest). The shared parts are the count, the majority rule and the expiry filter.
3. The first set is written by the CA alone and needs `KindMinReader` 9, which production refuses (`maxReader` stays 7), so nothing can be opened in production. The guardians' delayed path and the holders' own changes are step 4.
4. The entry is signed by an admin who carries the holder's signature, as a guardian's `KindQuorumSign` is; the holder's own key signs the payload. A passkey assertion is step 5. The fold of `signQuorum`, `signRekey` and `Service.RekeyCA` onto `VerifyKey` is not done: it changes guardian checks that this step does not need, and stays listed.

**Not proven.** No network, no live gateway, no multi-node run; replay equality is shown on a replica and a decoded checkpoint in tests.

### Step 2, G3 rules added (2026-12-14)

The owner approved study 0107's G3 rules (act-after window D: 60 s for class D, 15 min for class W, floor 30 s, fail closed everywhere) and asked for them inside step 2's existing kinds, with no new field. They are in `src/p2p/cosign.go` (`ActWindowD`, `ActWindowW`, `ActWindowFloor`, `Action.done`, `state.voidActions`, `state.cancelAction`), reached from `KindQuorumCancel` in `quorum.go` and from the two revoke kinds in `snapshot.go`.

Step 2 has no used entry and no method table, so the rules are stated on what exists: an action is **complete** when its k-th approval lands (`Times[k-1]`, no new state), and **void** means it leaves the open list, so nothing counts and a later entry cannot use it.

| Pair | Rule in step 2 | Test |
|---|---|---|
| approve and approve | order-free: the count is the number of distinct approvers, who completes does not matter | `TestCosignApproveOrderFree` (pins an existing property) |
| approve and cancel | a cancel (`KindQuorumCancel` naming the action id, written by an admin) drops the action before or after k; an approval of it is refused; the id is a hash, so it never reopens | `TestCosignCancelIsFinal` (new) |
| approve and expire | fails closed: an approval stamped at or after the expiry is refused, so a delay can only lose an approval | `TestCosignApproveOrderFree`, `TestCosignExpiry` (pins existing) |
| holder-set change | voids every open action at any time (stronger than the window) | `TestCosignHolderChangeVoids` (pins existing) |
| revoke of a counted approver's credential or person | within the window after k the action is void; a revoke of someone who did not approve, a revoke before k and one at or after the window end leave it | `TestCosignRevokeVoidsWithinWindow` (new) |

**One window in step 2.** The class (D or W) comes from the method table, which arrives with the gate. An action here holds only an opaque operation digest, so `apply` uses the longest window, 15 minutes: more entries void an action, never fewer. The constants for both classes and the floor are exported for step 3.

**Revocation, one rule.** An approver revoked before k still counts in step 2 (a stored approval is a fact of the log, as `LiveWhenApproved` says); a revoke of a counted approver within the window after k voids the action; and step 3's used entry re-checks that every counted approver is live at that entry, which is kept (the lines under "A lost or stolen key" and the threat tables say the same).

**Waits for step 3 (`KindApprovalUsed`, not added).** The window measured from the used entry's time rather than from k; the per-class D; the executor acting only when its clock and newest head are at or past `U.time + D`; a used entry re-checking that every counted approver is still live (an approver revoked before k, in the same second or earlier, still counts in step 2, a stored approval being a fact of the log, as the spec's `LiveWhenApproved` says); a cancel by a holder or the requester (step 2's cancel is an admin's entry, as `KindQuorumCancel` is); and the cancel being a no-op after the window of a used action.

**Cost.** Apply of cold kinds only. `voidActions` returns at once when no action is open; the credential hash is taken only then; nothing on `authorize`. `BenchmarkAuthorizeV2` 47 ns/op, 0 allocs, equal to main; `BenchmarkApplyApproveV2` unchanged (study 0108). Spec: `CoSign.tla` has `Cancel`, a revoke that voids within `Win`, and the invariants `VoidedWithinWindow` and `CountIsOrderFree`; both cfgs pass, and a run with the void switched off violates `VoidedWithinWindow`.

## Phase 2 step 2, the binding (2026-12-14)

Implements the binding above: the request is an entry authored by the caller. `KindAction` now has four fields, F0 the requester's tagged credential key, F1 the operation digest, F2 the executor, F3 the requester's own signature under `ahto-request-v1` of `u8 len(network) | network | u64 expires | operation digest` (`RequestMessage`, `src/p2p/cosign.go`). `openAction` checks it last, after the cheap gates, with `VerifyDomain`, as `approveAction` does. `ActionPayload` takes the requester's key hash and the executor, and `actionVersion` is 2. `Action.Executor` is stored in the checkpoint's co-sign trailer (written only once a holder set exists; nothing in production has one). Tests: `TestCosignRequestIsSignedByRequester` (no, garbled, other-person, other-network, other-expiry, other-operation, lifted and other-domain signatures refused; a valid one accepted with a payload naming the requester and the executor; the requester's own approval counts for nothing), `TestSigningDomainsArePrefixFree` (extended). Bench `BenchmarkApplyActionV2` (new): the requester's signature check is now the cost of an accepted request, as an approval's is. The revocation lines above are made consistent in the same change.
