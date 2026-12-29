---
kind: rfc
number: 14
title: Enterprise identity and membership log v2
status: proposed
date: 2026-11-26
public: false
summary: "People sign in to an ahto network with a device key or a passkey and stay signed in. A Raft group of 3 or 5 nodes orders a binary, signed membership log (v2) of persons, credentials, workloads, grants and policy; every call is checked against it, default deny. Session profiles, audit export, post-quantum transport, attestation roots and ML-DSA-65 log keys, and a proof plan. RFC 0008 is v1."
---

# Enterprise identity and membership log v2

RFC 0008 is v1: one CA signs a JSON membership log of nodes, and the gateway has no
sign-in. This RFC is v2. It adds people, sessions and a fault-tolerant authority, and it
replaces the JSON log with a binary one. RFC 0008 stays accepted for what it built.

## Asked (owner, 2026-11-26)

PRD 0001 lists authentication on the gateway as out of scope. The owner's requests of
2026-11-26 in this R&D work change that scope:

- A design for P2P sign-in and teams (study 0004, "P2P sign-in and teams").
- "Make it completely enterprise." Study 0004 listed what was missing; this RFC closes each
  gap.
- "Sessions must never log the user out."
- Protocols stay lightweight: a simple binary format, zero-copy, no allocations on the hot
  path, proven with pprof.
- Unify first; every line must be worth managing.

**Scope.** Identity and sessions apply only on members networks and only to callers that are
not on loopback. A local gateway on loopback stays as PRD 0001 has it: no sign-in, and its
calls never wait on the lease. Whether a caller is on loopback is decided from the socket
peer (`r.RemoteAddr`), never from the `Host` header, which the caller chooses; the `Host`
and `Origin` check stays as the DNS-rebinding defence. Behind a local reverse proxy every
caller looks local, so when `allow_remote` is true no caller is exempt from sign-in,
loopback included. Standard sign-in (passwords, accounts at a provider) is out of scope
under PRD 0001: members networks have key-based identity only.

## What exists (read 2026-11-26)

- `src/p2p/members.go`: the v1 log. JSON lines, hash-chained, each entry signed over
  `ahto/members/v1\n` plus a JSON re-marshal. Actions: genesis, admit, revoke, delegate,
  undelegate. Roles `member`, `bootstrap`, `relay`, `client` are transport labels.
- `src/p2p/sync.go`: the log syncs over `/ahto/<id>/members/1.0.0`.
- `src/p2p/gater.go`: `Policy.Allowed` checks only that a peer is live (superseded: the gater
  now follows the v2 log, see "Built: the transport gater follows the v2 log"). On this base an
  enabled `peers:` entry still lets a peer in before the log is read; the unify branch
  (`p2p-unify`, not merged into this base) makes the log alone decide. Chunk b depends on
  it (c7000be).
- `src/p2p/node.go`: TCP offered Noise before TLS. Changed by chunk a, below.
- `src/protocol`: no sign-in. `Gateway.guard` is a loopback Host and Origin check that
  `allow_remote` turns off. `public` and `denied_rpcs` apply to the whole server.
  `protocol.Policy{Allow, Deny}` matches method globs with `Allows()`. `Gateway.Invoke` is
  the single call path.
- `src/source/page.go`: the one paging helper (ADR 0004); chunk d1 moved it to `src/internal/paging` so `ListSessions` uses it too.
- `proto/ahto/base/v1`: `WatchStatus` streams the gateway's status to the UI.

## What we found (researched 2026-11-26)

- **Session limits.** NIST SP 800-63B-4, AAL2 reauthentication: the overall timeout
  "SHOULD be no more than 24 hours" and the inactivity timeout "SHOULD be no more than 1
  hour"; after inactivity, one factor plus the session secret may reauthenticate
  (pages.nist.gov/800-63-4/sp800-63b/aal, final 2025-08-01, checked 2026-11-26). A 30-day
  sliding session is fine for one person's own use and wrong for a company.
- **Authority outage.** Tailscale keeps existing connections and cached firewall rules when
  its coordination server is down; new devices, key refresh and revocation stop
  (tailscale.com/docs/reference/coordination-server-down, checked 2026-11-26). That is the
  model for the optional "serve last verified" mode.
- **Post-quantum key exchange.** Go's `crypto/tls` prefers X25519MLKEM768 by default since
  Go 1.24 (go.dev/issue/67061; `GODEBUG tlsmlkem=0` turns it off). In Go 1.27.4 the default
  order is X25519MLKEM768, SecP256r1MLKEM768, SecP384r1MLKEM1024, then classical curves
  (`crypto/tls/defaults.go`; MLKEM1024 alone is off by default). go-libp2p v0.52.0 sets only `MinVersion: TLS13`
  (`p2p/security/tls/crypto.go`), so its TLS uses that default. Its QUIC transport uses the
  same TLS identity, so QUIC connections were already post-quantum; only TCP, which
  offered Noise first, was not.
- **Domain separation under FIPS.** Go's `crypto/ed25519` refuses Ed25519ctx in FIPS
  140-only mode (Go 1.27.4 source); plain Ed25519 is allowed. So the domain goes into the
  signed bytes as a fixed tag, not into an Ed25519 context.
- **Raft libraries.**
  - `github.com/hashicorp/raft` v1.8.0 (2026-09-16), MPL-2.0, about 11,000 lines without
    tests. It runs the whole loop: `NewRaft(config, fsm, logs, stable, snapshots,
    transport)`, `Apply`, `Barrier`, `VerifyLeader`, `AddVoter`, `RemoveServer`,
    `LeadershipTransfer`. Its `StreamLayer` is a listener plus a dialer, so it runs over a
    libp2p stream. Dependencies: go-hclog, go-metrics, go-msgpack/v2.
  - `go.etcd.io/raft/v3` v3.7.0 (2026-06-03), Apache-2.0, about the same size. Its README:
    "minimalistic design philosophy by only implementing the core raft algorithm". We would
    write the transport, storage, timers and the Ready loop ourselves.
- **Prior design.** Study 0004 (2026-11-26) worked out leases, epoch certificates, guardian
  quorums, checkpoints and sign-in over three review rounds. This RFC takes its decisions
  and changes two: one signature per entry (see Log v2) and a group in place of one
  sequencer.

## Decision

- The membership log is the account system. No usernames and passwords in the gateway, and
  no outside identity server in the path.
- A Raft group orders the log: 3 or 5 nodes for a company, 1 node for personal use. We use
  `hashicorp/raft`. It brings the leader loop, membership changes and snapshots we would
  otherwise write ourselves on top of etcd's raft, at the same size. It is MPL-2.0; we use
  it unmodified as a module (see Risks).
- Raft's log, stable store and snapshots are our own small append-only file store. Chosen
  because it adds no dependency: no bbolt, no new database. Reversible: it sits behind
  Raft's store interfaces.
- One signature per entry, the author's (changed from v1 by study 0004). The group binds the
  order through the head it signs in every lease answer and every checkpoint. The guarantee
  is the same as a second, leader signature on each entry, because a peer trusts only a head
  signed by the group; verifying an entry costs one signature check instead of two.
- Log v2 is a fixed binary format, signed over the exact bytes, parsed without copying.
- Network-wide rules are signed policy entries in the log, so every node agrees. Node-local
  things (is this node in the authority group, where audit files go) are
  config.
- Every remote call is checked against the log, default deny on method and resource.
- Sessions slide and survive restarts. Losing the authority shows "reconnecting" and never
  signs anyone out.
- One proto, `ahto.identity.v1.IdentityService`, is the contract the UI builds against.

## Design

### Words

| Word | Meaning |
|---|---|
| Person | A human, a stable ID. Has app roles. |
| Credential | A key a person signs in with: a device key or a passkey. |
| Workload | A service principal, such as a build node. Never a person. |
| Admission | A peer allowed at the transport. Built from live device credentials and workloads; no entry kind of its own. |
| Session | A signed-in browser or client on one node. Local to that node, never in the log. |
| Authority | The Raft group that orders the log and answers leases. |
| Guardians | k of n keys that sign epoch certificates, guardian changes and rekeys. 3 of 4 by default. |
| Epoch certificate | {network, epoch, group keys, not_after}, signed by the guardians. |

App roles (`admin`, `member`; `owner` is the CA holder) are kept apart from transport roles
(`member`, `bootstrap`, `relay`, `client`).

### Log v2

Every entry is one frame. Integers are big-endian.

```
u32   length      bytes after this field
[8]   tag         "ahto-lg2": the domain, part of the signed bytes
u8    version     2
u8    kind        below 0x80: critical; 0x80 and up: may be skipped
u64   seq         position in the log, from 0
u64   time        unix milliseconds, set by the author
u64   expires     unix milliseconds, 0 for never
[32]  prev        SHA-256 of the previous frame
[32]  author      fingerprint of the signing key
...   body        kind-specific fields, each u16 length + bytes
u8    key_type    1 ed25519, 2 P-256
[64]  signature   over every byte from tag to key_type
```

- **Domain separation.** Every signed object starts with its own 8-byte tag: `ahto-lg2`
  (entry), `ahto-lse` (lease answer), `ahto-ckp` (checkpoint), `ahto-epc` (epoch
  certificate), `ahto-reh` (rehearsal). The sign-in text starts with `ahto/signin/v2\n` (v1 until 2026-11-30, before it named the audience; RFC 0030).
  No two prefixes match, so no signature is valid in two places. Ed25519 is plain
  (allowed under FIPS); P-256 is ECDSA over SHA-256, with r and s as 32 bytes each.
- **Zero-copy parse.** `Parse(b) (Entry, error)` returns subslices of `b`. Verify hashes or
  signs the same subslice; nothing is re-encoded.
- **One signature per entry: the author's** (see Decision). The author proposes with its
  current `seq` and `prev`. The leader commits it only if they match its head, else answers
  with the new head and the author's node re-signs (no user action; writes are rare). The
  order is signed by the group over (epoch, seq, head hash) in every lease answer and every
  checkpoint. A node applies an entry only once a group-signed head covers it. Verifying an
  entry is one signature check.
- **Kinds** (all critical; the skippable range is reserved):
  - `genesis`: network id, CA key, guardian set and threshold, first policy; optional v1
    migration certificate.
  - `epoch`: an epoch certificate with k guardian signatures and a signer bitmap.
  - `guardians`: a new guardian set, signed by the current quorum.
  - `rekey`: a new CA key, signed by the guardian quorum (built 2026-12-03: see "A guardian-quorum CA rekey" below).
  - `person`: a person ID, optional name hash, the invite it came from.
  - `credential`: person, kind, key type, public key, transport role (device keys only),
    AAGUID (passkeys).
  - `workload`: peer ID, transport role, owning person.
  - `grant`: principal, role, resource glob.
  - `invite`: token hash, role, expiry. The token is 256 bits from `crypto/rand`; only its
    hash is logged. An invite has no note field.
  - `revoke`: the hash of the entry it ends (a person, credential, workload, grant or
    invite). A revoke names one generation, so a later re-admission is untouched.
  - `policy`: session profile, outage mode and minutes, epoch lifetime T (at most 7 days; a
    larger value is refused), names setting.
  - `reader`: the minimum reader version. A node below it authorizes nothing.
  - `checkpoint`: every 1,000 entries, signed by the group: epoch, seq, head hash, and the
    hash of the full authorization snapshot.
- An unknown critical kind stops the node from authorizing; it is never skipped.
- A node keeps a high-water mark (epoch, seq, head) written with temp, fsync, rename, and
  refuses anything older.
- **Hot path.** The per-call check reads an atomic pointer to an immutable snapshot
  (principal to person, roles, grants, live). A revoke builds a new snapshot, swaps it in
  and closes the revoked streams.
- **Sync.** `/ahto/<id>/members/2.0.0` carries frames. A node speaks both versions during
  the move; v1 stays read-only once a network has migrated.
- **v1 to v2.** The v1 CA signs {v1 genesis hash, v2 genesis hash}; one successor only.
  Every live v1 admit becomes a workload in the v2 genesis. The CA holder becomes the owner
  person.

### Authority group

- Raft over libp2p: a `StreamLayer` on `/ahto/<id>/authority/1.0.0`, open only to the
  group's keys in the current epoch certificate. The leader is the sequencer.
- The FSM applies v2 frames to the membership log. A Raft snapshot is a checkpoint
  position. Raft's stores are ours: `raft.LogStore`, `StableStore` and `SnapshotStore` on an
  append-only file of length-prefixed records, reusing log v2's atomic `writeFile`.
- The epoch certificate names the group, not one key. A failover inside the group needs no
  new certificate. Group changes (`AddVoter`, `RemoveServer`) need a new certificate.
- **Leases.** Each node sends `renew(nonce)` every L/2, L = 10 s. The leader calls
  `Barrier`, then signs {`ahto-lse`, network, epoch, seq, head hash, nonce}. The node
  renews only if the nonce is its own and unused, it has applied that head, and the head
  extends its history. The lease runs from the node's own suspend-aware clock
  (`CLOCK_BOOTTIME`, `mach_continuous_time`) at the time it sent the nonce, so a laptop
  that wakes is expired. No lease survives a restart. A lease is clipped to the
  certificate's not_after.
- Raft's default timeouts elect a new leader in a few seconds, inside the L/2 margin, so a
  failover costs no node its lease. Measured in chunk e: elected in 1.86–2.68 s, no survivor
  ever unleased.
- **Epoch certificates** last T = 24 h by default, set per network in
  `NetworkPolicy.epoch_lifetime`, at most 7 days. Guardians' nodes co-sign the renewal when online if it
  matches their per-epoch lock. The Team page warns at T/2.
- **Revocation bounds**, clocks within rate ρ and wall clocks within ε = 5 min:
  - a node that reaches the group: at once;
  - a node that loses contact: L / (1 − ρ), about 10 s;
  - a node cut off with a superseded or stolen group: T + ε.
- **Outage policy** (a policy entry, per network):
  - `fail_closed` (the default in both profiles): without a lease, remote calls stop.
  - `serve_last_verified`: remote calls go on against the last verified snapshot for up to N
    minutes (1 to 60, default 15), then stop. Revokes made meanwhile wait for the lease to
    return.
- Personal use: a group of 1, the owner's node. The same code; Raft with one voter.

### Authorization

- `Gateway.Invoke` gets a principal (person or workload, credential, session) and checks the
  snapshot for the method and its resource. Default deny: with no grant, nothing is allowed.
  Today an empty `rpcs.allow` allows everything; v2 reverses that.
- A grant is {principal, role, resource glob}. `admin` may call every method. `member` may
  call read methods (`NO_SIDE_EFFECTS`) and manage its own sessions and credentials. The
  resource is the request's `repo` field where there is one; a method without one matches
  only grants with an empty resource.
- The method and resource globs reuse `protocol.Policy.Allows()`; no second matcher.
- `public: true` is unchanged: no sign-in, read-only methods of other services. It never
  opens `IdentityService`: only `CreateSignInChallenge`, `VerifySignIn` and `AcceptInvite`
  are callable without a session, a fixed list in the gateway; default deny covers the rest.

### Sessions

- Sign-in: `CreateSignInChallenge` gives a 32-byte nonce (once, 5 min, bound to the
  network fingerprint and the origin). The node keeps no state per challenge, so a caller
  without a session cannot use anything up: the nonce is 8 random bytes, the expiry (8) and
  an HMAC-SHA-256 with a node secret over the fingerprint, the origin, the random bytes and
  the expiry, cut to 16 bytes. Only a sign-in that succeeds records its nonce, until it
  expires, so each nonce counts once. The secret is made at each start and kept only in
  memory, with the spent nonces, so a restart voids every challenge. A device key signs `ahto/signin/v2\n
  <fingerprint>\n<nonce>\n<origin>\n<audience>`, the audience being the peer id of the node that made the challenge, which it refuses any other id for; a passkey answers with a full WebAuthn assertion with
  user verification required (UV flag checked); the local UI uses the one-time code `ahto
  ui` puts after `#`. The code only attaches the owner identity to a caller already seen
  on loopback; it never decides whether a caller is on loopback, it cannot
  reauthenticate a session, and it is refused whenever `allow_remote` is true.
- Adding a credential proves possession with its own text, so a sign-in signature cannot
  be replayed as one. `AddCredential` and `AcceptInvite` carry a device key's signature
  over, in order: the tag `ahto-poc` (8 bytes), the network fingerprint (32), the nonce
  (32), the key type (1: 1 ed25519, 2 P-256), the public key as stored in the credential
  entry. A passkey's registration challenge is the nonce, with user verification required.
- The session secret is 32 random bytes in an HttpOnly, SameSite=Strict cookie (Secure
  over TLS); gRPC clients get it as `ahto-session` metadata. It never appears in a
  message. The node stores its SHA-256 beside the credential it came from, so a restart, an
  upgrade or waking from sleep keeps it. `Session.id` is that SHA-256 (hex): a public
  handle that `ListSessions` shows and `RevokeSession` takes, useless as a secret.
- Reauthentication (a `VerifySignIn` with the session present) accepts only a credential of
  that session's own person; any other credential is refused, so one person cannot renew
  another's session.
- Two profiles, a policy entry:
  - `personal` (default): 30 days idle, no absolute limit. The cookie is rewritten at most
    once a day.
  - `enterprise`: 24 h absolute from sign-in, 1 h idle, per NIST AAL2. A session idle past
    the hour is kept but refused (`Unauthenticated`, `needs_reauth` set) until a
    reauthentication with the key that signed it in: one passkey or Touch ID tap, never a
    full sign-in, and it never extends the 24 h. Another key, even of the same person, is
    refused (built in d2).
  - The last policy entry names the profile; anything but `enterprise` is `personal`. The
    log's idle value, when set, replaces the profile's idle limit.
- Losing the lease pauses remote calls and the UI shows "reconnecting"; the same session
  carries on when the lease returns. Calls on loopback to one's own node never wait on the
  lease.
- A session ends on sign-out, a revoke of its person or credential, its profile's limits, or
  a compromise rekey (which revokes every session). Because every call reads the snapshot, a
  long session costs no revocation speed.

### Recovery

From study 0004: recovery needs a guardian set that survives one lost guardian (k < n) and
one compromised (2k − n > 1, so two quorums share an honest guardian), 3 of 4 at least, and
a rehearsal that passed under that set (`p2p.RecoveryReady`). A new set clears the last
rehearsal, which proved the old one. `ahto p2p ca init` founds the network with this node as
the one guardian and prints what recovery still needs; `--wait` then waits at the running
gateway until the rule holds, and `ahto p2p guardian list` shows the same recovery line. Each guardian keeps a durable
lock per epoch and refuses a second digest; a guardian rebuilds the digest itself from the
exact tagged bytes in the `QuorumRequest` and never signs a digest it was handed; two digests signed by one guardian are kept as
proof. A rehearsal signs under `ahto-reh` with a throwaway successor key, which real
verification never accepts. Compromise recovery re-signs or drops everything made under the
old key and revokes every session.

### Audit (chunk g)

- The log is the audit trail for network-wide changes. Each node adds its own sign-in and
  session events. Events say who, what, outcome; never request content.
- `ListAuditEvents` pages per ADR 0004. `ExportAuditEvents` streams a range in order (SSE
  over HTTP, one JSON object per event).
- A node can also copy the events to JSON-lines files for a SIEM shipper, one
  `<YYYY-MM-DD>.jsonl` a UTC day in `audit.dir`, with a retention setting for those files
  and the node's own journal. The newest file of each is never removed, and the log itself
  is never trimmed.

### Hardware keys (chunk h)

Node and device keys in the Secure Enclave or a TPM (P-256, key type 2), and an AAGUID
allow-list policy that can refuse synced passkeys. The key-type tag leaves room for ML-DSA
signatures later.

### The contract

`proto/ahto/identity/v1/identity.proto`, `IdentityService`. Writes go through the
authority and answer `UNAVAILABLE` without a lease; reads answer from this node's snapshot.

| Group | RPCs |
|---|---|
| Sign-in | `CreateSignInChallenge`, `VerifySignIn` (also the reauth tap) |
| Sessions | `GetSession`, `ListSessions`, `RevokeSession`, `SignOut` |
| Authority | `GetAuthorityStatus` |
| People and keys | `ListPersons`, `GetPerson`, `ListCredentials`, `AddCredential`, `ListWorkloads`, `AdmitWorkload` |
| Invites | `CreateInvite`, `ListInvites`, `AcceptInvite` |
| Roles | `GrantRole`, `RevokeRole` |
| Revoke | `Revoke` (person, credential, workload or invite) |
| Policy | `GetNetworkPolicy`, `SetNetworkPolicy` (session profile, outage mode, names) |
| Guardians | `ListGuardians`, `SetGuardians`, `StartRecoveryRehearsal`, `SignQuorumRequest` |
| Audit | `ListAuditEvents`, `ExportAuditEvents` |

- One `QuorumRequest` message and one `SignQuorumRequest` RPC serve both guardian changes
  and rehearsals: completing a rehearsal is signing its request.
- `AdmitWorkload` writes a `workload` entry: admins only, default deny. v1 admits migrate
  in as workloads.
- `RevokeRequest.reason` is kept in the log and the audit trail, so it must not carry names
  or personal data.
- `RevokeSession` is separate from `Revoke`: a session is local to its node and needs no
  authority.
- Requests have no `network` field yet; the first build allows one network (RFC 0008).
  Adding it later, empty meaning the only network, breaks nothing.
- Chunk d adds the authority status to `base.v1.WatchStatusResponse` and serves
  `GetAuthorityStatus`, so the UI keeps one live stream for "reconnecting". Chunk c5 built
  the status it reads (`Lease.Status`).

## Configuration

Network-wide rules live in the log. Node-local settings, per network in `p2p.networks`:

```yaml
p2p:
  networks:
    - id: acme
      authority:
        member: false              # this node is in the network's authority group
        voters: []                 # peer IDs of the group's first voters; default this node
        dir: ""                    # in p2p.dir: Raft's log, stable store, snapshots and
                                   # sessions; default <id>.authority
      audit:
        dir: ""                    # in p2p.dir: one <day>.jsonl a UTC day for a SIEM
                                   # shipper; empty: off
        retention: 8760h           # audit files older than this are removed
```

- Validation refuses to start, naming the field, when:
  - `authority.member` is set and this node's key is not in the current epoch certificate;
  - `audit.retention` is under 24 h.
- `networks` is a list, so these come from YAML, as in RFC 0008.

## Docs

- `docs/p2p.md`: people, sessions and profiles, the authority group and what to do when it
  is down, guardians and rehearsal, migrating from v1.
- `docs/gateway.md`: the identity service and default deny.
- This RFC gets a "Built" section after each chunk.
- PRD 0001: done on 2026-11-26. Its out-of-scope entry now names this RFC for members
  networks and keeps the loopback gateway without sign-in.

## Chunks, each with its grouped tests

Landing order: `p2p-unify`, then `log-v2`, then `identity-contract`. Chunk b depends on
`p2p-unify` (c7000be).

a. **Post-quantum transport.** Built, see below.

b. **Log v2 and objects.**
   - Build: the frame, `Parse`, verify, the kinds, the snapshot, the high-water mark, v1 to
     v2 migration, sync 2.0.0, one key loader for ed25519 and P-256.
   - Tests: a round trip of every kind; a flipped byte, a wrong prev, a wrong tag and a
     signature from another domain are each refused; an unknown critical kind stops
     authorization; a node below the reader version authorizes nothing; an older checkpoint
     is refused; a v1 log migrates and keeps its admits; a fuzz test of `Parse`.
   - Benchmarks (`-benchmem`, pprof): parse under 1 µs and 0 allocs; one verify about 50 µs;
     the per-call check under 100 ns and 0 allocs; 100,000 entries from a checkpoint under
     100 ms and under 10 MB; benchstat against the v1 JSON log.

c. **Authority group.**
   - Build: Raft over libp2p, the FSM, the file-backed stores, leases, epoch certificates and
     their renewal, the outage policy, the authority status as a Go struct.
   - Tests: 3 nodes elect a leader and commit; killing the leader keeps every lease; a
     partitioned minority cannot commit and its nodes stop remote calls after L; a woken
     laptop is expired; `serve_last_verified` stops after N minutes; a group of 1 works.
   - Benchmarks: commit latency on 3 nodes; failover time; lease answers per second.

d. **Sessions and sign-in RPCs.**
   - Build: `IdentityService` in the gateway, the principal in `Invoke`, default deny,
     session store, profiles, the one-time code, WebAuthn verify, `GetAuthorityStatus` and
     the authority status in `WatchStatus`.
   - Tests: sign in with a device key and with a passkey; a replayed nonce and a wrong
     origin are refused; a session survives a restart; `enterprise` asks for the tap after
     1 h idle and keeps the session; a revoke cuts an open session at once; with no lease
     the session stays and loopback calls still work; a member cannot call a write method.

e. **Proof.**
   - A Go model test of the sequencer, leases and rekey that explores interleavings and
     checks the revocation bounds; partition tests on real machines; the 100,000-entry
     benchmarks with pprof profiles kept in the repo; an outside review of the
     cryptography before any outside organization uses it.

f. Dropped (PRD 0001). The letters of the later chunks stay as they are.

g. **Audit export.** Tests: events page per ADR 0004; export streams a range in order;
   no event carries request content; retention removes old files only.

h. **Hardware keys.** Tests: a P-256 key from the Secure Enclave signs entries; the AAGUID
   policy refuses an unlisted authenticator and a synced passkey when set.
   Built, see below.

i. **Attestation, revocation, ML-DSA.** Tests: a passkey binds only through a chain to a
   named root; a policy change ends the sessions of passkeys it refuses; an ML-DSA-65 key
   signs entries once the network is at reader 3. Built, see below.

## Built: chunk a (2026-11-26)

On branch `pq-transport`, commit e2eeaf3, "feat(p2p): offer TLS 1.3 before Noise for
post-quantum key exchange", under review.

- `src/p2p/node.go` offers TLS before Noise. TCP connections between ahto peers now
  negotiate X25519MLKEM768. QUIC already did (see What we found).
- `TestTLSKeyExchange` pins the negotiated group to X25519MLKEM768; `TestPSK` asserts
  `/tls/1.0.0`; `BenchmarkHandshake` measures both.
- Handshake cost over the PSK on loopback, `-benchmem`, Apple M4 Pro, 3 runs:

| Security | Time | Memory | Allocations |
|---|---|---|---|
| Noise | 2.4–4.0 ms/op | ~106 kB/op | ~1,555/op |
| TLS 1.3 | 3.1–3.9 ms/op | ~241 kB/op | ~2,385/op |

  Time is within noise. TLS costs about 135 kB and 830 allocations more, once per
  connection.

## Built: chunk c1 (2026-11-26)

On branch `raft-group`, stacked on `log-v2`. Four commits: "refactor(p2p): shared frame
helpers; LogV2 Encode and Restore", "feat(authority): file-backed Raft log, stable and
snapshot stores", "feat(authority): FSM over the membership log" and "feat(authority): a
group of one voter". Not yet reviewed. The libp2p StreamLayer, the leases and the 3-node
failover are chunk c2.

- `hashicorp/raft` v1.8.0 is the only new direct dependency. Its six indirect ones come
  from `go mod tidy`: go-hclog, go-metrics, go-msgpack/v2, go-immutable-radix, golang-lru
  and fatih/color.
- `src/p2p/frame.go` holds the one u32 length frame (`AppendFrame`, `NextFrame`,
  `ReadFrame`). `LogV2`'s loader now uses it, and so do the new stores. `LogV2` gains
  `Encode`, the byte form `Save` writes, and `Restore`, which loads and verifies it into a
  new log and swaps that log in whole, so a failed `Restore` changes nothing.
- `src/p2p/authority/store.go` is Raft's log and stable store, in two files:
  - `raft.log` holds framed records. Each batch is written once and synced once. A
    record is `u32 crc`, `u64 index`, `u64 term`, `u8 type`, `u32 data length`, the data
    and the extensions; `crc` is the CRC-32C (Castagnoli, `hash/crc32`) of every byte
    after it. The checksum lives in the record, not in the frame: `LogV2` entries are
    signed and hash-chained, and every other framed file is written whole through
    `atomicfile.File`, so only this append-only file can tear.
  - On open, the store reads up to the first bad record: cut short, zero-filled, or
    with a checksum that does not match. If no good record starts anywhere after it,
    that tail is a write that was never acknowledged, and the file is truncated there
    and synced. A good record after a bad one is damage, and the open fails, naming
    both offsets. A gap in the indexes is also an error.
  - `DeleteRange` handles a prefix (after a snapshot), a suffix (on a conflict) or the
    whole log. It rewrites the file through `atomicfile.WriteIn`.
  - `raft.stable` holds the term and vote. It is rewritten whole on every `Set`.
  - After a failed write, the store refuses all further writes.
- `src/p2p/authority/snapshots.go` is the snapshot store:
  - Each snapshot is one `atomicfile.Create` file whose first frame is the JSON metadata.
  - The newest two are kept.
  - `List` skips a snapshot that does not open, as Raft's `FileSnapshotStore` does, so
    Raft falls back to an older one.
  - On open, leftover `.tmp` files are removed.
  - `Close` is idempotent, because Raft closes a sink again after `Persist`. A `Close`
    after `Cancel` does nothing.
- `src/p2p/authority/fsm.go`:
  - `Apply` sends a committed frame through `LogV2.Append` and returns its error as the
    response. The error is deterministic, so every voter gets the same one.
  - `Snapshot` and `Restore` use the same bytes as `Save` and the loader.
- `src/p2p/authority/group.go` opens one node's group. It bootstraps on first start, lets
  a later start find its existing state and keeps the snapshots in their own directory.
  - `TestGroupOfOneRestart` runs on `raft.NewInmemTransport`. The node elects itself,
    applies the four frames that grant a node, snapshots halfway and compacts.
  - After a restart, the snapshot restore plus the log replay rebuild the same log, and
    the grant authorizes.
- `Authorize` is unchanged: lock-free and 0-alloc. `BenchmarkAuthorizeV2`, Apple M4 Pro,
  5 runs:

| When | Time | Memory | Allocations |
|---|---|---|---|
| Before (base `log-v2`) | 12.2–22.6 ns/op | 0 B/op | 0/op |
| After | 12.2–12.3 ns/op | 0 B/op | 0/op |

  The 22.6 ns before was the first, warm-up run; the other four were 12.2–17.1.

Known costs, accepted for one membership log:
- `FSM.Snapshot` encodes the whole log under its lock, which is O(n).
- Compaction rewrites the log file.
- The logs held in memory are bounded by `TrailingLogs`.

Duplicates found and left for a follow-up:
- Temp-file-plus-rename writers that bypass `adapters.AtomicFile` in `cas`, `settings`,
  `filelist`, `syncer/schedule`, `query/find`, `advisory/fetch` and `function/service`.
- Raft's own `FileSnapshotStore`, which we do not use.

## Built: chunk c2 (2026-11-26)

On branch `raft-c2`, stacked on chunk c1 (7b8a178). Two commits: "feat(authority): Raft
stream layer over libp2p, open to voters only" (f2ee6a6) and "feat(authority): leases on a
suspend-aware clock" (c924e1e). Not yet reviewed. No new dependency: `golang.org/x/sys`,
already pulled in by libp2p, moved from indirect to direct.

- `src/p2p/authority/transport.go` is Raft's `StreamLayer` on libp2p, used with Raft's
  `NetworkTransport`:
  - It listens on `/ahto/<network>/authority/1.0.0` through libp2p's `gostream`, on the
    node's own host, so the gater still admits the connection first.
  - `Accept` resets the stream of any peer that is not a voter before Raft reads a byte.
  - The voter set is a function, `Voters(ids...)` for now. The epoch certificate
    replaces it in the next chunk without touching the layer.
  - Raft's server IDs and addresses are the peer IDs in their text form.
  - `Open` now takes the voters and bootstraps with them. Every voter bootstraps with the
    same list.
- `src/p2p/authority/lease.go` is the lease:
  - Every L/2 (L is `LeaseTerm`, 10 s, and can be set), a voter sends `renew` with a fresh
    16-byte nonce on `/ahto/<network>/lease/1.0.0`. It retries every L/16 after a failure.
  - The leader runs a `Barrier`, then signs, with its Ed25519 node key, `ahto-lse`, the
    version, the epoch, the seq, the head at that seq, the nonce and the network.
  - The request and the answer are each one frame from `frame.go`. The answer is checked
    as received: the fields are read in place and the signature is verified over the
    received bytes, with nothing re-encoded.
  - A voter takes an answer only for its own nonce, its network and epoch, and a head it
    has itself applied at that seq. The seq must not be behind one it took before. A
    leader that is the voter answers itself without a stream.
  - The lease lasts until L after the nonce was sent, on the node's own clock.
  - `Leased()` is one atomic load and a clock read, with no lock.
  - A lease starts empty, so none survives a restart.
- `src/p2p/authority/clock*.go` holds `Boottime`:
  - On Linux it reads `CLOCK_BOOTTIME`. On Darwin it reads `CLOCK_MONOTONIC`, which is
    `mach_continuous_time` and keeps counting through sleep. Go's own monotonic clock
    stops during sleep.
  - A failed read returns the end of time, so no lease holds.
  - The lease takes its clock as a function, so a test can jump it.
- `LogV2.HeadAt(n)` returns the head after the first n entries. The leader signs it, and
  the voter compares it with its own.
- Tests run on real libp2p hosts over TCP on loopback, with no mocks. They use L = 2 s and
  150 ms Raft timeouts. All pass with `-count=3` and with `-race`.
  - **Three nodes** elect a leader and commit, and every node applies the same log. A
    group of one commits too.
  - **Failover**: the leader is killed. For 1.5 L afterwards, every survivor keeps its
    lease, and a new leader is up after 399 ms, within L/2 = 1 s.
  - **Partition**: the leader is cut off from both others through the peer lists. It
    cannot commit. The other two elect a leader and commit. L after the cut, the old
    leader holds no lease and the other two still do.
  - **Woken laptop**: a node's clock jumps L + 1 s. It holds no lease at once, and holds
    one again after its next renewal.
  - **Non-voter**: a peer the gater admits but that is not a voter gets a reset on both
    the authority protocol and the lease protocol. A voter's stream stays open.
  - **Forged or replayed answer**: an answer is refused if a byte is flipped, if another
    key signed it, if it is replayed against a fresh nonce, if it names another network
    or epoch, or if it is short. An answer the leader really signed is also refused if
    its head is not this node's head at that seq, or if its seq is behind one already
    taken.

Benchmarks, Apple M4 Pro, 3 runs each:

| Benchmark | Time | Memory | Allocations |
|---|---|---|---|
| `BenchmarkVerifyAnswer`: one lease answer checked | 35.2–50.1 µs/op | 0 B/op | 0/op |
| `BenchmarkCommit3`: one entry committed by 3 voters on loopback | 11.3–12.4 ms/op | 22–34 KB/op | 287–297/op |
| A group of one (measured once, not kept as a benchmark) | 3.76–3.82 ms/op | 2.1 KB/op | 27/op |

- `VerifyAnswer` allocates nothing, the Ed25519 verify included. It runs while the
  benchmark's own group keeps electing and renewing, so the time is noisy.
- The commit time is mostly `fsync`. Go's `File.Sync` on Darwin is `F_FULLFSYNC`, and the
  c1 store syncs every batch. A group of one is 3.8 ms on the same disk. The 3-voter
  `Apply` is sequential, so it waits for the leader's sync and a follower's sync in turn.

Known costs, accepted:
- Each renewal is a `Barrier`, which is one Raft log entry. With n voters, that is n
  entries every L/2.
- The voter waits for its own apply by polling `HeadAt` every millisecond, for up to L/4.
- The epoch is 0 until there are epoch certificates.
- The lease is not yet clipped to the certificate's not_after.
- The lease runs on its own protocol beside Raft's. That keeps Raft's transport
  unchanged.
- `Boottime` is defined for Linux and Darwin only, the two platforms that are built.

Duplicates found and left for a follow-up:
- `Protocol` and `LeaseProtocol` repeat the `"/ahto/" + id + ...` shape of
  `p2p.MembersProtocol`. One helper for the protocol IDs would serve all three.
- The test cluster setup in `transport_test.go` repeats `testSettings`, `keyFor` and
  `start` from `src/p2p/p2p_test.go`. They live in another package's tests, so they cannot
  be shared without an exported test helper.
- `LogV2.Head()` is `HeadAt(Len())`.
- From c1, still open: the temp-file writers that bypass `adapters.AtomicFile`, and Raft's
  `FileSnapshotStore`.

Next chunk:
- Epoch certificates, the voter set taken from them, and the lease clipped to their
  not_after.
- The `serve_last_verified` outage policy.
- Authority status in `WatchStatus`.
- ~~The failover time with Raft's default timeouts is measured in chunk e.~~ Done in chunk e:
  elected in 1.86–2.68 s, every survivor leased throughout (`TestLeaseFailoverDefaults`).

## Built: chunk c3 (2026-11-26)

On branch `raft-c3`, stacked on chunk c2 (992f7ab). Five commits built it:
"feat(p2p): epoch certificates signed by k of n guardians from genesis" (7f8003b),
"feat(authority): sign an entry into the log through the group" (afcf2f4),
"feat(authority): the voter set and lease epoch from the current certificate" (d6b727f),
"feat(authority): guardians co-sign one certificate body per epoch" (61d85ab) and
"docs(rfc): RFC 0014 built: chunk c3" (67da8a9). The review fixes follow in
"Review fixes" below. No new dependency.

- `src/p2p/epoch.go` is the epoch certificate:
  - The layout is `ahto-epc`, version, epoch, not_after (unix seconds), the network, n
    Ed25519 group keys, a 32-bit signer bitmap, and one signature per set bit in bit order.
  - `ParseCert` reads the fields in place. `VerifyCert` checks the network, that at least
    k bits are set, that no bit names a guardian past n, that nothing trails, and every
    signature over the body exactly as received. Nothing is re-encoded.
  - Bit i is guardian i of the genesis, so one guardian cannot count twice.
  - The genesis now carries the guardians' keys (field 1) and k (its argument). The c2
    genesis without them is refused.
  - `Cert.Next` is the renewal body: epoch + 1, the same network and keys, not_after =
    now + T. T is 24 h by default; a T past 7 days is refused.
  - `Cert.Holds(id)` compares a peer ID with the group keys without decoding it.
- A certificate enters the log as a `KindEpoch` entry. It is applied only when it verifies
  against the genesis guardians, is exactly the next epoch, is proposed by one of the
  keys it names, and its not_after is after the entry's own time and no further than
  7 days + ε past it. The bounds use the entry's time, so every replay decides alike. A
  restore rebuilds it.
- `Group.Add` signs a draft against the current head and applies it through Raft, so a
  node can propose a certificate.
- The voter set is the current certificate, read through the log's snapshot pointer, for
  both the authority and the lease protocol. Before the first certificate it is the
  bootstrap list. `Voters(ids...)` is deleted; `Listen` takes the log and the bootstrap
  IDs.
- The lease:
  - A lease answer carries the leader's certificate epoch, and a voter takes only its own.
  - Each lease keeps the epoch and the leader it was taken under (review fixes below).
  - `Leased()` is the c2 check plus `wall clock + ε < not_after` of the current
    certificate, with ε = 5 min.
- Clocks: the lease term still runs on the suspend-aware monotonic clock. not_after is
  an absolute time that every node has to agree on, so only the wall clock can compare
  against it. Adding ε means a node whose clock is up to ε slow still stops by the true
  not_after; a fast node stops up to ε early. Both reads are lock-free, and the check
  allocates nothing.
- `src/p2p/authority/guardian.go` is the guardian:
  - `Sign(body, now)` reads the fields from the tagged body and signs the body it encodes
    from them. It never signs a digest or bytes it cannot read.
  - It refuses another network, epoch 0, and a not_after already past or further than
    7 days + ε.
  - The first body for an epoch is locked in the file `epoch-<n>`, created exclusively
    through `atomicfile.WriteOnce` before the signature leaves. The same body signs again.
  - A different body for the same epoch is saved as `epoch-<n>.conflict-<hash prefix>`
    and refused with `ErrConflict`, also after a restart. The lock file and the conflict
    files together are the proof.
  - Chunk c4 (below) serves `Sign` to the group's voters over libp2p.

Tests, all on real libp2p hosts as in c2, all pass with `-count=3` and `-race -count=2`:
- k of n verifies. Refused: k − 1 signatures, a forged signature, a duplicate signer, a
  bit past n, the wrong network, a trailing byte, no signers, and every truncation.
- A `KindEpoch` entry is refused for epoch 2 first, from a key outside the group, from the
  CA, already past not_after, past T max, or with 2 of 4 guardians; epoch 1 again is
  refused once installed.
- A guardian refuses a second body for an epoch, keeps it as proof, and still refuses it
  after a restart, while the first signs again.
- A bootstrap voter that the certificate leaves out gets a reset on both protocols; a
  member it names does not.
- A lease answer from before a new epoch is refused; a fresh one is taken.
- With not_after inside ε, every node of a 3-node group stops holding a lease within
  2 L, while the leader still answers.
- Renewing a 3-node group to epoch 2, signed by three guardians from the current body,
  keeps every lease held for 1.5 L, and every lease then carries the new not_after.
- A group of one installs a certificate and leases under it. The c2 tests pass.

Benchmarks, Apple M4 Pro, 3 runs each:

| Benchmark | Time | Memory | Allocations |
|---|---|---|---|
| `BenchmarkVerifyCert`: 3 of 4 guardian signatures | 81.3–82.4 µs/op | 0 B/op | 0/op |
| `BenchmarkCertHolds`: a peer ID against 3 keys | 3.0–4.2 ns/op | 0 B/op | 0/op |
| `BenchmarkVoter`: the layer's voter check | 5.6–8.5 ns/op | 0 B/op | 0/op |
| `BenchmarkLeased`: monotonic term and wall clock | 83–166 ns/op | 0 B/op | 0/op |

`Leased` is two clock reads; it runs while the benchmark's group keeps renewing, so the
time is noisy.

Known costs and risks, accepted:
- At epoch 0 the bootstrap voters hold leases with no not_after.
- A certificate must fit a log field (1024 bytes): 22 group keys with 4 guardian
  signatures, 24 with 3.
- `Group.Add` signs and then applies. Two proposals at once can meet a moved head; the
  loser gets `ErrGap` or `ErrBadEntry` and signs again.
- During a renewal, an answer from the other epoch is refused and costs one L/16 retry.
- The answer's epoch and seq are not read in one atomic step. A race costs a retry.
- A differing `KindEpoch` entry at the same position is reported as `ErrBadEntry`, not
  `ErrFork`.

Three risks of this list were fixed in chunk c4: raft's configuration now follows the
certificate, an entry's time is bounded, and a renewal body is a function of the current
certificate.

### Review fixes (2026-11-26)

Eight commits after review:
- "fix(p2p): a genesis needs a guardian quorum of 2k > n and distinct keys" (d848d2b).
  Two quorums of k share a guardian only when 2k > n, so a genesis with k <= n/2 or one
  guardian key twice is refused.
- "fix(authority): a guardian locks an epoch exclusively and keeps every conflict"
  (5b14efa). The lock is created through a hard link of the synced temporary file
  (`atomicfile.WriteOnce`), which fails when the name exists, so two guardian processes on
  one directory cannot both lock an epoch. Each refused body is kept as
  `epoch-<n>.conflict-<hash prefix>`.
- "fix(authority): a certificate that removes a voter cuts its authority streams"
  (33c1e40). Each lease round resets the streams of peers the certificate no longer
  names, and `Dial` refuses a non-voter.
- "fix(authority): a lease holds only under its epoch, its leader and this node"
  (3bd4f6f) and "style(authority): gofmt the lease fields" (5393311). A lease is one
  atomic grant: term end, epoch and leader. `Leased` holds while the certificate is that
  epoch or the next (so a renewal keeps leases) and names both the leader and this node.
  A renewal refuses a leader the certificate does not name.
- "refactor(p2p): one not_after window and one peer ID key reader" (22c9207).
  `Cert.Fresh` is the window the guardian signs and the log installs; `p2p.IDKey` reads
  the key in a peer ID for `Holds` and the lease renewal.
- "refactor(authority): split the commit of a sealed entry out of Group.Add" (ad5a1d0)
  and "test(authority): commits survive a leader change and lease tests run on the clock
  seam" (a13ca51). The tests failed under load with "leadership lost while committing
  log". They now follow the new leader and resend: a frame is a no-op when already there,
  and a certificate is proposed again only if the new leader, after a barrier, lacks it.
  The woken laptop test renews by hand, and the partition test waits on the member's own
  clock instead of a sleep. Four parallel `-race` processes ran 96 of these runs clean.
  At ten, elections themselves miss the 5 s bound, also at cluster start.

Benchmarks after the fixes: `VerifyCert` 81.2–81.4 µs, `CertHolds` 2.9 ns, `Voter`
6.0 ns, `Leased` 73–74 ns; all 0 B and 0 allocations.

Duplicates folded: the test cert helper builds on `certBody`; the not_after window
(`Cert.Fresh`); the peer ID key reader (`p2p.IDKey`). Left: `testGuardians` exists in both
the `p2p` and the `authority` test packages, which cannot share test code; `testBody` and
`certBody`, and the inline signing in the `authority` test `cert` beside `cosign`, for
the same reason.

### Built: chunk c4 (2026-11-26)

Four commits on top of c3:
- "fix(p2p): a renewal body is a function of the current certificate" (09e7816).
  `Cert.Next(t)` is the next epoch, the same network and keys, ending t (24 h when 0) after
  the current not_after. It reads no clock, so a retried renewal is the same bytes and a
  guardian that locked them signs again. The c3 plan to persist one body per epoch is not
  needed. A group change is a new body through `NewCert` with the new keys.
- "fix(p2p): an entry's time is no earlier than the previous entry's" (b58d17c). The log
  refuses an entry dated before the last taken one, so a backdated entry can no longer
  commit a certificate that expired before the log's time. `Group.Add` refuses a time past
  now + ε; the apply cannot read a clock and stay deterministic, so only the proposer
  checks the upper bound. `Seal` dates an entry max(now, last), so one dated slightly ahead
  does not block the next.
- "feat(authority): guardians co-sign a renewal over libp2p" (3c95b49).
  `src/p2p/authority/cosign.go`, protocol `/ahto/<network>/cosign`, one round per stream,
  each message one frame:
  - Request: `u8 version | certificate body`, at most 1025 bytes. Answer: `u8 status |
    [64] signature` when the status is 0; statuses 1–5 are `ErrConflict`, `ErrNetwork`,
    `ErrWindow`, `p2p.ErrCert` and `ErrRenewal`; 6 is a guardian that failed.
  - `Guardian.Serve(layer)` answers only the voters of the layer's group (`Layer.voter`,
    the one voter check) and resets every other stream, so a non-voter learns nothing.
    Every stream has a 5 s deadline.
  - Over this protocol a guardian signs only `Next(0)` of the certificate its own node has
    installed, byte for byte, and refuses anything else with `ErrRenewal` before it takes
    the epoch lock. Review fix: without it, one voter could get k guardians to sign a
    certificate naming a group of its own keys, and could lock an epoch with a body no
    other voter proposes. A group change or another lifetime is signed by each
    guardian's owner through `Guardian.Sign`, never automatically (`TestCosign`: fails
    without the check, a one-key group is signed).
  - `Layer.Cosign(body, guardians, timeout)` asks every guardian at once under one
    deadline, verifies each signature against the genesis key (`Snapshot.Guardians`) and
    assembles the certificate with `SignedCert` as soon as k verify.
  - Parsing the request and the answer is a slice of the frame (`BenchmarkCosignParse`).
- "feat(authority): raft's configuration follows the certificate" (897e2d6). Once per
  heartbeat timeout the leader reads raft's committed configuration and makes one change
  toward the installed certificate's group: it adds the first key raft lacks, else removes
  the first server the certificate does not name. Adding first keeps the quorum's size
  during a swap. Each step reads the configuration again, so it is idempotent and resumes
  after a failover. `Open` with no voters joins when the leader adds it instead of
  bootstrapping. `p2p.KeyID` is the inverse of `p2p.IDKey`.

Tests, on real libp2p hosts, each failing before its change:
- `TestCertNext` and `TestRenewalKeepsLeases`: a retried renewal is the same body, and
  every guardian that locked it signs again.
- `TestEpochEntry`: an epoch entry dated an hour back, whose certificate expired before
  the previous entry's time, is refused. `TestGroupAddCert`: an entry past now + ε is
  refused, and one dated a minute ahead does not block the next.
- `TestCosign`: the leader of a 5-voter group collects 3 of 4 signatures with one
  guardian's node killed, a retry is signed again, the certificate verifies and installs;
  a second body for the same epoch comes back as `ErrConflict` through the RPC; the same
  client code on a node outside the voter set gets its stream reset and no signature
  (with the voter check removed it gets one).
- `TestCertConfig`: a 3-node group renewed to a certificate that drops one voter and adds a
  new node ends with raft's configuration equal to the certificate's group.

Benchmarks, Apple M4 Pro, 3 runs each, before (c3 review fixes) and after:

| Benchmark | Before | After | Memory | Allocations |
|---|---|---|---|---|
| `BenchmarkVerifyCert` | 80.9 µs/op | 81.2–81.6 µs/op | 0 B/op | 0/op |
| `BenchmarkCertHolds` | 2.90 ns/op | 2.93–2.95 ns/op | 0 B/op | 0/op |
| `BenchmarkVoter` | 6.1 ns/op | 6.5–7.2 ns/op | 0 B/op | 0/op |
| `BenchmarkLeased` | 72 ns/op | 77–123 ns/op | 0 B/op | 0/op |
| `BenchmarkCosignParse` (new) | | 1.8–2.6 ns/op | 0 B/op | 0/op |

`Voter` and `Leased` run beside a live group; their spread is that group's background
work, not the check.

Known costs and risks, accepted:
- A certificate that expired before it was renewed cannot be renewed with `Next`: the
  body would end in the past. Recovery is a new body through `NewCert` signed by k
  guardians, which is the same act as a group change.
- An entry dated ahead within ε moves the log's time forward; every later entry carries at
  least that time.
- libp2p refuses a stream to its own host, so a guardian on the proposer's own node is not
  asked; the proposer needs k guardians on other nodes. Signing in process is a later
  change. Superseded in c5: `Cosign` asks the guardian in its own process in place.
- A guardian serves only on a node that runs the group's layer, because it checks voters
  against the log. A guardian on a phone or a node outside the group needs the log
  replicated to it or a voter list pushed to it. Partly superseded in c5: the leader reaches
  a guardian outside the group, which still needs a copy of the log.
- The leader reconciles one change per heartbeat timeout; a swap of m keys takes about
  2m timeouts. Adding a node that cannot be reached to a group of one or two stalls the
  change until raft steps the leader down.
- Nothing yet calls `Cosign` on a schedule: the leader does not renew on its own before
  not_after. Superseded in c5.
- An `epoch-<n>` lock stays on the guardian's disk after epoch n + 1 installs. It is
  harmless: every epoch has its own file, and a guardian signs only epochs it is asked.

Duplicates: none new. Left as in c3: `testGuardians` in both test packages, `testBody`
and `certBody`, and the inline signing in the `authority` test `cert` beside the guardian.
The test cluster's per-member start is now one `member.open`, shared with the joining
node.

Next chunk:
- The leader renews before not_after on its own: `Next`, `Cosign`, `Group.Add`.
- A guardian in the proposer's process, and guardians outside the group.
- The `serve_last_verified` outage policy and authority status in `WatchStatus`.

## Built: chunk c5 (2026-11-26)

Four commits on top of c4:
- "fix(authority): closing a group or a lease twice does nothing" (e210639).
  `Group.Close` and `Lease.Close` panicked on a second call, and a group closed its store
  twice. Each now shuts down once.
- "feat(p2p): the outage policy is a field of the policy entry" (fd89c3c). A policy entry
  carries F1, one byte of outage minutes: 0 is `fail_closed`, 1 to 60 is
  `serve_last_verified` for that many minutes (`p2p.MaxOutage`). A larger value or a missing
  byte is refused. `Snapshot.Outage()` reads it; no policy and no snapshot are
  `fail_closed`. The default of 15 minutes belongs to `SetNetworkPolicy` (chunk d); the
  entry always names its minutes. Log v2 is not on main, so the format changes in place.
- "feat(authority): serve the last verified log for the outage policy's minutes"
  (381b02e).
  - `Lease.Serving()` holds while the node is leased and, under `serve_last_verified`, for
    the policy's minutes past the end of its last lease. It keeps every check of
    `Leased()`, so nothing is served past not_after less ε. Both are one lock-free
    predicate on the Boottime clock.
  - `Lease.Status()` returns a `Status`: the state (`leased`, `reconnecting`,
    `serving_last_verified`, `off`), the lease end, the last verified time, the serve-until
    time, the epoch, not_after, the log head and the outage policy.
- "feat(authority): the leader renews the certificate before not_after on its own"
  (3dcdf8c).
  - On each tick of `Group.run`, the leader renews once now + ε reaches not_after − T/2.
    It builds `Cert.Next(0)`, collects k guardian signatures through `Cosign`, and adds the
    epoch entry with `Group.Add`, signed by its node key. A failure retries on the next
    tick with the same body, which every guardian that locked it signs again.
  - `Group.Renew(layer, guardian)` turns it on. The guardian is the one in this process,
    or nil.
  - `Cosign` takes that guardian and asks it in place, because libp2p opens no stream to
    its own host. It goes through the same checks as `Serve`: the renewal check and
    `Guardian.Sign` are now one `Guardian.renew`. Every answer, local or remote, goes
    through the same verification.
  - A guardian outside the group is reached at the peer of its key (`p2p.KeyID`).

Decisions:
- The status is a Go struct now. The RPCs that carry it, `GetAuthorityStatus` and the
  authority status in `WatchStatus`, come with `IdentityService` in chunk d. There is no
  proto change in c5.
- The renewal runs in `Group.run`, the loop that already follows the certificate, not in
  `Lease.run`. Only the leader proposes, and `Group.run` already knows when it leads. No
  new goroutine.
- A local guardian is a parameter of `Cosign`, not a second code path. A switch picks
  in place or over a stream.

Tests, on real libp2p hosts, each failing before its change, each passing 20 runs in a row:
- `TestCloseTwice`: a second `Close` of a lease and a group returns at once (panicked
  before).
- `TestPolicyOutage`: F1 sets the outage minutes; 61, 255, a missing byte and two bytes are
  refused and leave the policy as it was; no policy and no snapshot are `fail_closed`.
- `TestLeaseServing`: past the lease term, `fail_closed` stops serving and reports
  `reconnecting`. `serve_last_verified` for 1 minute goes on serving and reports
  `serving_last_verified` until the minute ends, then stops. The status fields match the
  log.
- `TestLeaderRenews`: 3 voters and one node outside the group; 3 guardians with k = 2,
  on the leader's node, one other voter and the outside node. The certificate is due at
  once. While only the leader's own guardian answers, the leader tries (a guardian locks
  epoch 2) and gets no certificate. Once the outside guardian serves, epoch 2 installs on
  every voter with not_after 24 h later, signed in process by the leader's guardian and
  over a stream by the outside one. Renewal then stops: no
  guardian locks epoch 3. It fails without the hook in `Group.run`, and fails without the
  in-process guardian.

Benchmarks, Apple M4 Pro, 3 runs each, before (c4) and after:

| Benchmark | Before | After | Memory | Allocations |
|---|---|---|---|---|
| `BenchmarkVerifyCert` | 81.2–81.6 µs/op | 80.7–107.5 µs/op | 0 B/op | 0/op |
| `BenchmarkCertHolds` | 2.93–2.95 ns/op | 2.94–4.77 ns/op | 0 B/op | 0/op |
| `BenchmarkVoter` | 6.5–7.2 ns/op | 6.2–6.8 ns/op | 0 B/op | 0/op |
| `BenchmarkLeased/Leased` | 77–123 ns/op | 73–95 ns/op | 0 B/op | 0/op |
| `BenchmarkLeased/Serving` (new) | | 73–96 ns/op | 0 B/op | 0/op |
| `BenchmarkCosignParse` | 1.8–2.6 ns/op | 1.8–1.9 ns/op | 0 B/op | 0/op |

c5 does not change `VerifyCert` or `CertHolds`. The high end of each is the first run,
which shared the machine with other builds; the other two runs match c4. `Serving` costs
what `Leased` costs.

Known costs and risks, accepted:
- Nothing replicates the log to a guardian outside the group. It needs a copy to check
  the renewal against; the test restores one by hand.
- The renewal runs inside `Group.run`. A slow round, up to 5 s for `Cosign` and 5 s for
  the entry, delays the next configuration step by as much. Both are once a day.
- A certificate that expired before it was renewed still cannot be renewed with `Next`
  (as in c4).
- Renewal runs only after `Group.Renew`. No production code opens a group yet, so the
  wiring comes with it.
- While renewal is due, each tick builds a slice of guardian peers. It is not a hot path.
- A guardian signs in process only when its own node leads. To sign for another leader it
  must also `Serve`.
- Under `serve_last_verified`, a revoke made during an outage waits for the lease to
  return, as designed. The status says `serving_last_verified` so the UI can show it.

Duplicates:
- Folded: the renewal check and `Guardian.Sign` into `Guardian.renew`; the test
  `nodeKey` into `hostKey`; the test `cert` into `certBy`, which takes the signers;
  `frames` and `genesis` take the guardian keys and threshold; `install`'s wait into
  `installed`.
- Left: `testGuardians` in both test packages, and `testBody` beside `certBody` (as in
  c4). The lease holds the node key as a libp2p key for signing lease requests, and the
  renewer holds the same key as an Ed25519 key for signing log entries. They are two views
  of one key for two signers.

Next chunk:
- Log sync to nodes outside the group, so an outside guardian and a phone verify against
  the current log.
- `IdentityService` (chunk d), with `GetAuthorityStatus` and the authority status in
  `WatchStatus`, read from `Lease.Status`.
- The production wiring: open the group, call `Group.Renew` with the node's guardian, and
  gate remote calls on `Lease.Serving`.

## Built: chunk d1 (2026-11-27)

On branch `raft-d`, on top of c5 (cd55a02). Chunk d is split in two: d1 is device-key
sign-in, sessions, default deny and the authority status; d2 is passkeys and the rest.
Ten commits:
- "feat(p2p): a grant names a resource glob" (e8f9405). A grant entry carries a glob after
  its roles: empty is network-wide, anything else holds only for the resources it matches.
  An ungrant takes back only what that glob was given. `Snapshot.Credential` returns the
  network-wide roles and the scoped ones beside them.
- "feat(identity): a file-backed session store" (5ba1edd). The new package
  `src/identity`. A session is the SHA-256 of a 32-byte secret, the person, the credential
  it signed in with, the client, and when it was made and last used. The store is a
  copy-on-write map behind an atomic pointer: a lookup takes no lock. It is written whole
  with `atomicfile.WriteIn` on a sign-in or a revoke, and last use is written at most once
  a day. Thirty idle days end a session (the personal profile), or the log's idle value.
- "feat(identity): device-key sign-in with a stateless nonce" (722f712).
  `CreateSignInChallenge` returns 32 bytes: 8 random, the expiry, and 16 bytes of an HMAC
  over the network fingerprint, the caller's origin, the random part and the expiry, keyed
  by a node secret. Nothing is stored until it is used.
  `VerifySignIn` checks the HMAC, five minutes, the origin, a signature by a live
  credential over `ahto/signin/v2`, the fingerprint, the nonce, the origin and its own peer id as the audience, then spends
  the nonce once and opens the session. The gateway alone puts the secret in the response.
  With a session present, only that session's person may sign in again. Passkeys and the
  one-time code answer `Unimplemented`.
- "feat(identity): session RPCs" (8012a4d). `GetSession`, `ListSessions` (paged per ADR
  0004), `RevokeSession` and `SignOut`. An ended session is gone for every later call.
- "refactor: one paging package for source and identity" (0f8361e). The page helper moved
  from `src/source/page.go` to `src/internal/paging`, so both services page with one rule.
- "feat(protocol): the gateway hands each call's principal to an authorizer" (764c868).
  `Invoke` builds a `Caller`: the SHA-256 of the session secret from the
  `ahto-session` header, else the `ahto_session` cookie, and whether the call came over
  loopback. It hands the caller, the method and the request to `Options.Authorize` before
  the backend sees the call. A refusal never reaches the backend. The secret a sign-in sets
  goes out as an `HttpOnly`, `SameSite=Strict`, `Path=/` cookie (`Secure` over TLS). Sign-out
  clears it. The MCP read-only hint is now `protocol.ReadOnly`, the one test of a read.
- "feat(identity): default-deny authorization of every gateway call" (637f305).
  `identity.Service.Authorize` is that authorizer:
  - With identity off (no v2 log), every call passes and the gateway's loopback rule stays.
  - A remote call needs `Lease.Serving()`, else `Unavailable`. A loopback call never waits
    on the lease.
  - Without a session only `CreateSignInChallenge`, `VerifySignIn` and `AcceptInvite`
    pass. With `public: true` the public reads pass too, but never `IdentityService`.
  - A session whose credential the log revoked ends at once.
  - `GetSession` and `SignOut` need only the session.
  - Roles are the grant's network-wide roles, plus each scoped grant whose glob matches the
    request's `repo` (`Policy.Allows`). Admin may call everything. Member may call every
    read, and in `IdentityService` only its own: no other person's id, only its own
    sessions to revoke, and `AddCredential`. Everything else is `PermissionDenied`.
- "feat(identity): the authority status in GetAuthorityStatus and WatchStatus" (878b579).
  `GetAuthorityStatus` answers from `Lease.Status()`: `OFF` without a v2 log,
  `RECONNECTING` before the first lease, else the lease state, its times to the second, the
  epoch, the certificate's end, the log head and the outage mode.
  `base.v1.WatchStatusResponse` gains `authority`, the same message, and the status is sent
  again when it changes. `protocol.Options.Authority` wires it in. `mise run proto`
  regenerated `src/pb`; `ui/` is unchanged.
- "fix: lint findings of chunk d1" (a74001a). The gateway session test reads and closes
  each reply in one helper; the two gosec findings are suppressed at their lines with the
  reason (see Known costs and risks).
- "fix(identity): the challenge key lives for one boot". The HMAC key was a file written
  once while spent nonces lived only in memory, so a restart within five minutes accepted
  a captured sign-in again. The key is now 32 random bytes made when the service starts,
  never on disk: a restart voids every open challenge and every spent one with it, and a
  client asks again. `signin.key` is gone.

Decisions:
- The sign-in nonce is stateless: an HMAC under a node secret, not a table of open
  challenges. Anyone may ask for one without filling memory; only a used nonce is kept,
  until it expires. The secret lives for one boot, so the spent set in memory is
  complete: no challenge outlives the memory that records its use.
- The node keeps the hash of a session secret, never the secret. A copied session file
  signs nobody in.
- Authorization is one function the gateway calls with the caller, not a middleware per
  transport. REST, gRPC-Web, WebSocket and MCP all pass through `Invoke`.
- A scoped grant reads the request's `repo` field, the one resource name the read RPCs share.
  No registry of resource fields until a second one exists.
- Roles are two bits, admin and member, as the method table names them.

Tests, each failing before its change, the new ones passing 20 runs in a row under `-race`:
- `TestScopedGrant`: an empty glob is network-wide, `acme/*` holds only for what it
  matches, and an ungrant of one glob leaves the others.
- `TestStoreSurvivesRestart`, `TestStoreIdleEnds`, `TestStoreTouchOncePerDay`,
  `TestStoreOfNewestFirst`: a session outlives the node; 30 idle days end it and a day less
  does not; calls within a day do not write the file; a person's sessions list newest first.
- `TestSignIn`: a device key signs a challenge in, the node keeps only the hash, and the
  challenge works once. `TestSignInRefused`: another origin, a key from another network,
  a changed nonce byte and an expired challenge are each refused, and none of them spends
  the challenge. `TestChallengeLivesOneBoot`: after a restart on the same folder, a
  challenge left open is refused, a sign-in's exact answer replayed is refused, and a fresh
  challenge signs in.
  `TestSignInRace` (added 2026-11-30): 16 answers to one challenge sent at once sign in
  exactly once and leave one session. With `spend`'s lock released between the check and
  the record of a nonce, all 16 sign in and the test fails.
  `TestReauthSamePersonOnly`: with a session, another person's key is refused.
  `TestSignInNotServed`: passkeys and codes answer `Unimplemented`; a node without a log
  refuses sign-in.
- `TestSessionRPCs`: a person reads, lists, revokes and signs out of their sessions.
- `TestAuthorizeCaller`: the authorizer sees the session from the header first, else the
  cookie, hashed, and loopback; a refusal never reaches the backend.
- `TestAuthorize`, one row per rule: anonymous and unknown sessions; member reads, its own
  and another's sessions and credentials; revoke of its own and another's session;
  `AdmitWorkload` refused; sign-out; admin; a grant without a role; a scoped glob matching
  and not matching the request's repo; public mode; the lease off for a remote caller while
  loopback passes; a revoked credential ending its session; 31 idle days; identity off.
- `TestGatewaySession`, over REST: challenge, sign-in, the cookie's flags, a call with it,
  401 without it, sign-out clearing it and the old cookie refused.
- `TestAuthorityStatus`: the full mapping over the wire, a leased `fail_closed` node, and
  `OFF` with identity off. `TestWatchStatus` now also sees the authority in the first
  message and a new message when the lease turns to `RECONNECTING`.

Benchmarks, Apple M4 Pro, 3 runs each:

| Benchmark | Time | Memory | Allocations |
|---|---|---|---|
| `BenchmarkAuthorize` (a member's read: session, grant, roles) | 28.5–32.8 ns/op | 0 B/op | 0/op |
| `BenchmarkSessionGet` | 10.2–12.5 ns/op | 0 B/op | 0/op |

The pprof CPU profile of `BenchmarkAuthorize` is map lookups and memory compares
(`memequal`, the session map, `Snapshot.Credential`); it has no lock and no `mallocgc`.
The allocation profile shows only the benchmark's setup. The check stays well under the
100 ns of chunk b.

Known costs and risks, accepted:
- No production code opens a v2 log or a lease yet, so identity is off in the CLI and the
  gateway keeps its loopback rule. The wiring comes with the group's.
- With identity on, a loopback caller without a session gets only sign-in and the public
  reads until the one-time code of `ahto ui` (d2).
- A reverse proxy on the same host makes every caller loopback, which skips the lease gate.
  Run a proxy with identity on only once the gateway reads a trusted forwarded address.
- MQTT has no caller yet; with identity on it is anonymous.
- WebSocket and MCP cannot set a cookie after their response has started. They sign in
  with the header.
- The cookie lives 400 days (the browser maximum); the node enforces the idle limit.
- `Origin` is empty for clients that are not browsers; the challenge binds that empty
  origin.
- `WatchStatus` sends again each time a lease renews, because the lease end moves.
- The authority status lists no authority nodes; `Lease.Status` has none yet.
- The gateway's guard and `FullMethod()` allocate per call, as before d1. The new check
  does not.
- `GetAuthorityStatus` needs a session, and a remote caller without a lease gets
  `Unavailable`, not the status.
- The session cookie sets `Secure` only over TLS, because a loopback gateway serves plain
  HTTP. gosec G124 is suppressed at that line with the reason, as is G705 on the
  event-stream write, which sends protojson, not HTML. Both were flagged once the guard
  put the caller in the request context; the write itself predates d1.
- A Windows build of the whole module needs cgo for DuckDB, and the repo builds only
  linux and darwin. With `CGO_ENABLED=0` for windows/amd64, the 46 packages that do not
  import DuckDB build, every package d1 touches among them except `src/source`, which
  imports DuckDB.

Duplicates:
- Folded: the page helper into `src/internal/paging`; the MCP read-only test into
  `protocol.ReadOnly`, shared with authorization; the key check in `p2p` into one
  `VerifyKey`.
- Left: `settings.go`, `cas`, the syncer, `filelist` and `function` each rename a temp file
  by hand instead of `adapters.WriteAtomic`. `p2p.writeFile` is unexported, so identity uses
  `adapters.WriteAtomic` and `adapters.WriteOnce`.

Next chunk (d2):
- Passkeys: WebAuthn registration and sign-in.
- The `enterprise` profile: the tap after 1 h idle that keeps the session.
- The one-time code that `ahto ui` prints for the first browser.
- The remaining admin RPCs: invites, roles, guardians, the network policy and audit.
- The production wiring of the log, the lease and `Options.Authority` in the CLI.

## Built: chunk d2 (2026-11-27)

On branch `raft-d2`, on top of d1 (c3110e1). Passkeys and the admin RPCs move to d3, so d2
is the production wiring, the first browser's code and the enterprise profile. Three
commits and a lint fix:
- "feat(cli): wire identity, the authority group and its lease into serve" (874f905). A
  network with `authority.member: true` makes the node a voter of its authority group:
  `ahto serve` opens the v2 log, the Raft group over libp2p (`authority.voters`, this node
  alone by default, read once on an empty folder), the lease and the identity service, all
  in `authority.dir` (`<id>.authority` by default). The gateway serves `IdentityService`,
  authorizes every call with it, and `GetAuthorityStatus` reports the lease. `serve` starts
  P2P before the gateway now, because the gateway needs the node's identity. Without
  `authority.member` nothing changes: identity is off and the loopback rule is all there
  is.
- "feat(identity): the one-time code of ahto ui" (a47eee7). `ahto ui` signs the gateway's
  challenge with the node key over loopback and prints a code and the address to open. The
  new open RPC `CreateOneTimeCode` (`POST /v1/identity/signin/code`) mints it for the node's
  own key only; the `one_time_code` proof of `VerifySignIn` redeems it into a session of
  that key's person. The code is 40 random bits in base32, in memory only, for five
  minutes, compared in constant time, never logged. Any redeem spends it, right or wrong,
  and a new code replaces the last. Minting and redeeming are loopback only, a redeem with
  a session present is refused, and a gateway with `protocol.allow_remote` mints none. The
  mint signature is the ordinary sign-in signature and shares its spent-nonce set, so one
  challenge serves once.
- "feat(identity): the enterprise session profile" (0ff73d1). The last `KindPolicy` entry
  names the network's profile (F0, `Snapshot.Profile`). `enterprise` gives a session 24 h
  from sign-in and 1 h idle; anything else is `personal`, 30 days idle and no absolute end.
  The log's idle seconds still replace the profile's idle limit. Under `enterprise` a
  session idle past its limit is kept but stale: `Authorize` refuses its calls with
  `Unauthenticated`, except `GetSession` (which shows `needs_reauth`) and `SignOut`, until
  a `VerifySignIn` signed by the very key the session signed in with. That keeps the
  session id and moves its last use; another key, even the same person's, gets
  `PermissionDenied`. A reauth never extends the 24 h. Last use is written at most every
  twelfth of the idle limit: 5 minutes under `enterprise`, a day under `personal`.
- "fix(cli): close every response body ahto ui and its tests read" (a8003ae). golangci's
  `bodyclose` and `errcheck` flagged the first two commits: the test helpers handed open
  responses to their callers, and `postProto` deferred an unchecked `Close`. The helpers
  now return a reply read whole (which also drops a nil `Request` dereference on a failing
  recorder reply).

Decisions and why:
- Same key, not same person, for an enterprise reauth (the brief). A second device of the
  same person signs in on its own; it does not revive a session another device left idle.
- A stale session is kept, not ended, so the UI can show "tap to continue" on the same
  session (`needs_reauth`) and a reauth keeps the id that `ListSessions` shows.
- `errReauth` and `errNoSession` are both `Unauthenticated`; the UI tells them apart
  through `GetSession`, which a stale session may still call.
- The profile is the smallest change to `KindPolicy`: F0 was free and the snapshot already
  applied the entry. The log does not check the name (a test uses "team"); d3's
  `SetNetworkPolicy` maps `SessionProfile` to the names and validates them.
- At boot the store drops sessions with the profile the snapshot has then. If the log has
  not caught up, that is looser, never stricter, and every call checks the real limits.
- The one-time code lives in memory only: a restart voids it, which is what a five-minute
  code wants.
- The node key, converted once by the new `p2p.Ed25519`, is the only key that mints a
  code; the authority group's host key uses the same conversion.

Tests, each fails without its change (checked by removing the refusal, the life check, the
same-key check, the reauth touch and the profile):
- `TestServeSignIn` (cli): `serve`'s own wiring on a group of one; a remote call without a
  session is refused, a signed-in one passes, a credential revoke ends the session.
- `TestUICode` (cli), `TestOneTimeCode`, and `TestAuthorize` rows for a local and a remote
  mint and redeem.
- `TestStoreEnterprise`: live at 59 minutes, stale but kept after an hour, a restart keeps
  the stale one and drops one past its life, a reauth touch revives it, and used every 30
  minutes it still ends at 24 h.
- `TestEnterpriseProfile`: the sign-in's `expires_at` and `idle_expires_at`; at 1 h 1 s a
  call is `Unauthenticated`, `GetSession` shows `needs_reauth`, the person's other key is
  refused, the same key keeps the session id; at 24 h it ends; a personal policy gives
  back 30 days idle.
- `TestPolicyOutage` checks the profile the snapshot keeps.

Benchmarks, Apple M4 Pro, 3 runs each (d1: 28.5–32.8 ns and 10.2–12.5 ns):

| Benchmark | Time | Memory | Allocations |
|---|---|---|---|
| `BenchmarkAuthorize` | 30.4–30.7 ns/op | 0 B/op | 0/op |
| `BenchmarkSessionGet` | 11.1–11.2 ns/op | 0 B/op | 0/op |

The profile check adds an atomic snapshot read and two compares; the hot path still takes
no lock and allocates nothing.

Gates, run one after another on the final tree (`mise exec`, Go 1.27.4):
- `mise run fmt:check`, `mise run vet`: clean.
- `mise run test` (`go test -race -count=1 -shuffle=on ./...`): exit 0, 38 packages ok.
- `go test -race -count=20` on the packages d2 touches: `./src/identity/` (25.7 s),
  `./src/p2p/` (140.6 s) and `./src/protocol/` (26.6 s) ok; `./cli/` with `-timeout 30m`
  ok (728.7 s; one race run is about 36 s, so twenty pass Go's 10 minute default, which is
  why a first run without the flag timed out). After the lint fix, the changed cli tests
  again ×20 under race: ok.
- `./src/p2p/authority/` under `-race -count=20` is flaky under that load, and on d1 too:
  d2 saw `TestCertVoterSet` ("reset" from a voter) and `TestCosign` ("epoch 1 not
  installed"); the d1 head (c3110e1) run the same way failed `TestLeaseWokenLaptop` and
  `TestLeaseNotAfter` ("no lease"). The two d2 failures pass ×20 under race alone (55.6 s)
  and the package passes in `mise run test`. d2 changes nothing there but the host key's
  type (`p2p.Ed25519`). These are multi-node Raft timing tests; a fix is its own item.
- `mise run lint` (golangci): 0 issues, after a8003ae.
- `mise run secrets` (gitleaks): no leaks.
- `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./src/identity/ ./src/p2p/...
  ./src/protocol/...`: ok.

Known costs and risks, accepted:
- No production code writes a v2 genesis yet, so `authority.member` opens an empty log with
  no credentials: the node key must be a credential in the log before `ahto ui` works.
  Joining and epoch certificates are d3.
- `authority.voters` is read on first boot only; changing it later does nothing.
- With identity on, loopback callers need a session too, except the open sign-in methods.
- The web UI does not read the `#code` fragment yet (no change under `ui/` in d2); the code
  is typed. The code is case-sensitive.
- `mcp-tools` does not list the identity tools.
- Profile names are not validated until d3's `SetNetworkPolicy`.

Duplicates:
- Folded: the node key to ed25519 conversion into `p2p.Ed25519` (identity and the
  authority host key); the throttled touch of a lookup and the forced touch of a reauth
  into one `store.touch`.
- Left: the identity `protocol.Local` literal is in `cli/settings.go` and the test gateway;
  the cli test `seed()` mirrors the `src/identity` fixture; `members.PublicCA` takes the raw
  key for another use; d1's list of hand-written temp-file renames instead of
  `adapters.WriteAtomic` stands.

Follow-up in d2 (2026-11-27), from the review of the first d2 report:
- The gateway says who may call, in one place (`protocol.access`): `llms.txt`, the
  discovery page and the OpenAPI description keep "There is no authentication" with
  identity off; with it on (`Options.Authorize` set) they say a call needs a session, how
  to get one (`identity.CreateSignInChallenge`, `identity.VerifySignIn`) and how to send it
  (the `ahto_session` cookie or the `ahto-session` header), and that MQTT carries none.
  The OpenAPI document then has `components.securitySchemes` (apiKey in that header and in
  that cookie) and a top-level `security` that also allows none, for the sign-in calls.
  `TestDiscoveryAccess` checks off, on, and on in public mode. The public-mode sentence,
  written twice (`llms.txt` and the page), is now that one function.
- A non-loopback `protocol.listen` without `protocol.allow_remote` is refused on a member
  of an authority too: default deny, and `allow_remote` stays the one switch that opens the
  network, with identity on or off. `TestProtocolSection` checks a plain and a member
  config; the gateway's `New` validates again after a `--listen` flag.
- MQTT already takes the gateway's one path: every call goes through `Gateway.Call` and
  `Invoke`, so `Options.Authorize` sees it with no Caller, as a remote caller without a
  session. With identity on only the open sign-in calls (and, in public mode, reads) pass;
  everything else is refused, from loopback MQTT clients too. `TestMQTTAuthorize` proves
  it (it fails, checked, when `Invoke` skips Authorize for a nil Caller), and
  `TestAuthorize` has rows for a nil Caller with and without the lease. The comments in
  `mqtt.go` now say so; no code change. The MQTT test client is one helper (`mqttClient`)
  instead of two copies.
- Benchmarks after: `BenchmarkAuthorize` 33.4 ns/op, `BenchmarkSessionGet` 12.0 ns/op,
  0 B/op and 0 allocs/op each.
- Left: the comment "There is no sign-in." in the `settings.v1`, `function.v1` and
  `security.v1` protos (and the code generated from them) is stale with identity on; it
  changes with their next regeneration.

Next chunks:
- d4: the admin RPCs for roles, revoking (an open invite too), the network policy (with the
  profile mapped and validated), the names policy that `display_name` waits for, and the
  audit reads. Built 2026-11-27, see "Built: chunk d4".
- d4b: guardians and the quorum: `ListGuardians`, `SetGuardians`,
  `StartRecoveryRehearsal` and `SignQuorumRequest`. Built 2026-11-27, see "Built: chunk
  d4b".
- d5: passkeys, meaning WebAuthn registration and sign-in, and the tap that a stale
  enterprise session takes. Built 2026-11-27, see "Built: chunk d5".
- The UI (the `#code` fragment, the reauth prompt, accepting an invite) is its own change
  under `ui/`.

## Built: chunk d3 (2026-11-27)

Branch `raft-d3`, built on d2 (f02de3c).

**Asked.** A fresh node is set up for identity with no test-only seed:
- one node founds an authority network;
- its owner signs in through `ahto ui` with the node's key;
- the owner invites a second person, who joins and signs in;
- nothing is set up by hand.

The scope had three parts: a production genesis writer, invites and joining, and checking
session profile names. Roles, guardians, network policy and audit are d4, passkeys are d5,
and `ui/` is out of scope.

Four commits:

- **"feat(p2p): refuse a policy entry naming an unknown session profile" (a0463a8).**
  - Found: any profile name other than `enterprise` was accepted and read as `personal`, so
    a typo quietly weakened an enterprise network.
  - Built: a policy entry now names `personal` or `enterprise`, and the log refuses
    anything else. The names are `p2p` constants that `identity` reads.
  - Test: `TestPolicyOutage` failed before (`policy [team 15]: <nil>`).

- **"feat(identity): ca init founds the authority network" (dc9c711).**
  - `authority.Found` is now the one genesis writer. It writes, in the order the log checks
    them: genesis, delegation, v1 workloads, person, credential, grant, policy, first
    certificate. The identity fixture and the authority tests found their networks through
    it, so their two hand-written genesis builders are gone.
  - `ahto p2p ca init` on an authority member writes the founding log once:
    - this node is the one guardian (k = 1);
    - the node key is delegated as admin;
    - the v1 log's live members become workloads;
    - the person `owner` has the node key as credential and the admin role;
    - the policy is `personal`;
    - epoch 1 is issued for `authority.voters`.
    A second run changes no byte. A founding signed by another CA is refused.
  - The group commits the founding log once, as leader, and the node serves its own
    guardian. A fresh node therefore signs in through `ahto ui` with no seed.
  - Found: a certificate that lapsed while the group was down could never be renewed. The
    renewal is the next lifetime after the old end, and that window was already in the
    past.
  - Fix: `Cert.Renewal` now gives the next whole lifetime past the old end that is still
    ahead of now. A retry gets the same bytes, and the leader and the guardian both check
    it.
  - Limit (found 2026-12-02 by `GuardianQuorum.tla`, RFC 0036 chunk 5): the same bytes hold
    only while the retry falls in the same lifetime step past the old end. Once now reaches
    not_after + 24 h, `Renewal(now)` is a new body, and a guardian that signed the earlier
    one refuses it (`ErrConflict`). When more than n − k guardians are locked that way, the
    epoch cannot be renewed by retrying; a guardian set change, which needs no renewal,
    recovers it. `TestGuardianRefusesLaterRenewal` pins the limit. This is a liveness limit,
    not a safety one: no two bodies of one epoch are ever both signed by k guardians of one
    set.
  - Tests, each failing before:
    - `TestCAInitFounds` (no founding: "the v1 member as a workload");
    - `TestFoundLapsedRenews` (`not_after outside the signing window`);
    - `TestCertRenewal`;
    - `TestUICode` and `TestServeSignIn`, now on a node founded by `ca init`.

- **"feat(identity): invites admit a person with one credential, once" (46e49be).**
  - Two new log kinds:
    - `KindInvite` (16) holds the token's SHA-256, the person who made the invite, the role
      bits and the expiry.
    - `KindJoin` (17) holds that hash, a new person id and a tagged device key. In one entry
      it creates the person, binds the credential with the invite's roles and spends the
      invite.
  - The snapshot refuses a join on an unknown, used or expired invite, and on a key bound
    before, even one since revoked. The join entry's hash is the binding's admission, so
    `KindRevokeCredential` revokes a joined key like any other.
  - `CreateInvite`:
    - admin only, through `Authorize`;
    - the token is 256 bits from `crypto/rand`, base64url, and appears in that answer only;
    - the default life is 7 days, and the cap is 30.
  - `ListInvites`: admin only, oldest first, paged.
  - `AcceptInvite` is open, as sign-in is. It takes:
    - the token;
    - a challenge of this node;
    - a new Ed25519 or P-256 device key, with a signature over `PossessionText` (SHA-256 of
      "ahto-poc", the fingerprint, the nonce and the tagged key).
    A sign-in signature cannot stand in for the proof, because sign-in text never starts
    with that tag. The join is committed through the group with the node's admin key, and
    the joiner is signed in at once.
  - `TestServeSignIn` now runs the whole path end to end: `ca init`, owner sign-in, invite,
    a device joins, signs in again, is revoked, and gets 401.
  - Tests, each checked to fail before by reverting or mutating its code:
    - `TestInviteJoin`, in `p2p`: a mutation that never records `UsedBy` let a used invite
      read as open;
    - `TestInvite`: the round, refusals and expiry; it did not build without the
      implementation;
    - `TestInviteAuthorize`: with the admin rule reverted, it got `<nil>` where it wanted
      `PermissionDenied`;
    - `TestInviteNotLogged`: slog and zerolog both go to one buffer; a mutation that logged
      the token gave "the token is in the logs";
    - `TestServeSignIn`: without the writer wired in, it got `400 failed_precondition`.

- **"refactor(p2p,identity): one key encoding, one identity Local, the node key written once
  atomically" (5a131ab).** The duplicates folded:
  - `members.PublicCA` encoded the key itself. It now goes through `p2p.Ed25519`, so a nil
    key is an error instead of a panic.
  - The identity `protocol.Local` literal was written in both `cli/settings.go` and the test
    gateway. It is now `Service.Local()`.
  - `LoadKey` wrote the node key with `O_EXCL` and then a plain write, so a second process
    could read a half-written key. It now writes through `atomicfile.WriteOnce` (atomic,
    fsynced, mode 0600).
  - Test: `TestKey` now starts 16 `LoadKey` calls at once on a missing key and checks
    `PublicCA(nil)` and a secp256k1 key. Before, it panicked on `PublicCA(nil)`, and in 5
    of 200 runs a start read a half-written key (`required field ... Type not set`).

**Decided, and why** (the narrowest secure choice where the brief was open):
- The proto has no USED state, so a used invite shows `STATE_EXPIRED` with
  `used_by_person_id` set.
- Unknown, used, expired and malformed tokens all get one `Unauthenticated` message, so the
  answer reveals nothing about the token.
- An invite admits a person, not a voter. A join with a transport role is `Unimplemented`,
  because the guardian's renewal signs only same-key renewals and a voter join changes the
  group.
- Invites are signed with the node's key, which is admin on the node that founded the
  network. Another node answers `FailedPrecondition` (it writes no log) or `Unavailable`
  (not the leader); there is no leader forwarding yet. A joiner uses the founding node's
  gateway.
- `display_name` is not stored until the names policy (d4).
- An invite cannot be revoked before d4. Until then it lapses with its ttl (30 days at
  most).
- A join refuses a key bound before, even a revoked one, so a revoked device never returns
  through an invite.
- The token is never logged: only its hash enters the log, and `TestInviteNotLogged` proves
  it.
- Inaccuracy found: `Group.Add`'s doc named `ErrGap` for a lost race, but the race returns
  `ErrFork`. The doc is corrected, and the writer retries both, three times.

**Duplicates found and not folded** (outside this change; each writes a temp file and
renames it by hand instead of using `adapters.WriteAtomic`):
- `src/cas/cas.go`
- `src/settings/settings.go`
- `src/function/service.go`
- `src/filelist/filelist.go`
- `src/syncer/schedule.go`
- `src/advisory/fetch.go` (two)
- `src/query/find.go`
- `cli/cas.go` uses `os.WriteFile`

**Numbers.**
- Race: `-race -count=20` on `cli`, `identity` and `p2p/...`: every package passed except
  one run of `TestLeaseFailover` (a new leader after 1.011 s, want within 1 s). That test
  measures real time and missed under a host load of 16; run alone, `-race -count=40`, it
  passed every time. d3 does not touch elections: the founding commit runs only when the
  group has a founding log, which the lease tests never set.
- Gates, run one after another: `fmt:check`, `vet`, `test` (38 packages), `lint` (0 issues)
  and `secrets` all pass.
- Benchmarks, base f02de3c → d3, run interleaved, median of 6 (`-benchmem`, darwin/arm64,
  host load 16):
  - `BenchmarkAuthorize`: 30.8 → 31.4 ns/op, 0 B/op and 0 allocs/op;
  - `BenchmarkSessionGet`: 11.5 → 11.6 ns/op, 0 B/op and 0 allocs/op.

**Left open:**
- Accepting an invite has no CLI or UI yet; it is the REST and gRPC call only.
- v1 members admitted after the founding are not carried into the v2 log.
- If `Save` fails after epoch 1 is locked, the guardian refuses a different epoch-1 body
  until that file is removed.
- A locked renewal body blocks the guardian for that epoch.
- Admin writes made while the network is being founded can fork; callers retry.

## Built: chunk d4 (2026-11-27)

Branch `raft-d4`, built on d3 (a4b6253).

**Asked.** The admin RPCs that d3 left open, all of them written to the log:
- `GrantRole` and `RevokeRole`, admin only, where the last admin never loses admin;
- `Revoke` with one target: a person, a credential, a workload or an open invite. A
  revoked person or credential loses its open sessions on its next call. The reason is
  kept, short and free of personal data;
- `GetNetworkPolicy` and `SetNetworkPolicy`, with the profile and the outage minutes
  checked by the one existing check;
- the names policy that `display_name` waited for;
- `ListAuditEvents` and `ExportAuditEvents`, built from the log's entries and admin only.

Guardians and the quorum (`ListGuardians`, `SetGuardians`, `StartRecoveryRehearsal`,
`SignQuorumRequest`) moved to d4b, built 2026-11-27 (see "Built: chunk d4b"). Passkeys are
d5. `ui/` is out of scope.

**Found** (read 2026-11-27):
- Every admin write already goes through `Group.Add`
  (`src/p2p/authority/group.go:227`), and the snapshot already holds grants, bound keys
  and invites. The new RPCs only add log kinds and read the snapshot; they need no store.
- An entry named its signer, which is the node key, not the person who asked. The audit
  trail could not say who did something.
- The policy check (a known profile, an outage from 0 to `MaxOutage`) was written inline
  in the snapshot's apply. `SetNetworkPolicy` needed the same check.
- `ListInvites` was the only admin-only read, as a name test inside `Authorize`.
- `AuditEvent` in the proto had no field for a revoke's reason.

Commits (each test failed on the base with the text given, and passes after):
- **"feat(p2p): entries name their actor and a note, and an open invite can be revoked"
  (fbc08d0).**
  - Built: two optional fields on every v2 entry, read by `EntryV2.Actor()` and
    `EntryV2.Note()` (`src/p2p/logv2.go:117`, `:120`). The actor is the credential key
    that asked, and the note is at most `MaxNote` (200) bytes. The apply refuses an actor
    that is not a key, and a longer note (`src/p2p/snapshot.go:326`). Kind 18,
    `KindRevokeInvite` (`src/p2p/logv2.go:48`), closes an open invite.
  - Before: `vet: src/p2p/snapshot_test.go:553:44: undefined: KindRevokeInvite`.
- **"feat(identity): grant and revoke roles through the log" (6c093d9).**
  - Built: `src/identity/roles.go`. A role maps to a set of bits and back. The principal
    is a person id, a credential key or a workload's peer id. Revoking admin from the
    last live admin credential is `FailedPrecondition` (`lastAdmin`, `:62`; moved into
    the apply by df58970). `Group.Add` now returns the entry it wrote, so an RPC can
    answer with what was written.
  - Before: `roles_test.go:36: rpc error: code = Unimplemented desc = method GrantRole
    not implemented`.
- **"feat(identity): revoke a person, a credential, a workload or an open invite"
  (88521c1).**
  - Built: `src/identity/revoke.go`. The `oneof` target maps to one log kind each. The
    reason goes into the entry's note after `text(reason, MaxNote)` (`:19`): valid UTF-8
    with no control characters. A revoked invite reads `STATE_REVOKED`. Sessions end
    because `Authorize` already reads a live grant from the snapshot on every call
    (`src/identity/authorize.go:68`). `TestRevoke` proves the next call is
    `Unauthenticated` and the session is dropped.
  - Before: `revoke_test.go:39: rpc error: code = Unimplemented desc = method Revoke not
    implemented`.
- **"feat(identity): read and set the network policy through the log" (e1a73d3).**
  - Built: `p2p.CheckPolicy` (`src/p2p/snapshot.go:141`) is the one check, used by the
    apply and by `SetNetworkPolicy`. Then `src/identity/policy.go`:
    - Get maps the profile to F0 or F1. The idle and absolute lifetimes come from the
      same `limits()` the sessions use.
    - Set: `FAIL_CLOSED` writes 0 minutes. `SERVE_LAST_VERIFIED` writes the given
      minutes, or 15 when none are given. Minutes without `SERVE_LAST_VERIFIED` are
      `InvalidArgument`. An unspecified field keeps its value.
  - Before: `policy_test.go:25: rpc error: code = Unimplemented desc = method
    GetNetworkPolicy not implemented`.
- **"feat(identity): a display name is short UTF-8 text with no control characters"
  (6554de3).**
  - Built: `AcceptInvite` checks `text(display_name, 64)` before the challenge
    (`src/identity/invites.go:157`).
  - Before: `invites_test.go:278: "aaaa…(65)": rpc error: code = Unauthenticated desc =
    the challenge is not for this network and origin, want InvalidArgument`. The same
    failure for a name with a newline and for one with U+0085.
- **"feat(identity): list and export audit events from the membership log" (85753a6).**
  - Built: `src/identity/audit.go`. Every log entry becomes one event: who (the actor's
    person and credential, else the signer), what (an action such as `role.grant`,
    `invite.revoke`, `policy.set`, and a target id), when (the entry's time), the
    outcome, the entry's sequence number and hash, and the reason.
    - `List` is newest first and filters on action, person and a `[since, until)` time
      range. It pages through `src/internal/paging` with the same 50/200 page sizes as
      `ListInvites`.
    - `Export` streams the same events oldest first.
    - `adminRead` (`src/identity/authorize.go:104`) is now the one fixed list of
      admin-only reads: `ListInvites` and both audit RPCs.
    - The proto adds `AuditEvent.reason` (field 10).
  - Before: `audit_test.go:42: rpc error: code = Unimplemented desc = method
    ListAuditEvents not implemented`; `authorize_test.go:124: member audit: "p1" <nil>;
    want "" PermissionDenied`, and the same for the export.

- **"fix(p2p): the last admin is kept when an entry applies, not only in the RPC"
  (df58970).**
  - Built: `lastAdmin` moved from `src/identity` into the log's state
    (`src/p2p/snapshot.go`), and the apply calls it for an ungrant, a person revoke and a
    credential revoke. An entry that would take admin from the last live admin
    credential is refused with `p2p.ErrLastAdmin` (wrapped in `ErrBadEntry`), and
    `Service.write` maps it to the same `FailedPrecondition` as before. `RoleAdmin` is
    now `p2p.RoleAdmin`, bit 0, the one bit the log itself guards. The RPC pre-checks are
    gone, so there is one check, in one place.
  - Before: `TestLastAdminAtApply` builds two drafts against the same snapshot (two
    admins, each revoking the other) and commits both:
    `roles_test.go:116: got <nil>, want FailedPrecondition`, for both the person revoke
    and the role revoke.
- **"fix(p2p): an ungrant takes back only the grant it names" (9ccffca).**
  - Built: `KindUngrant` names the grant entry by its hash in F1, not a glob and role
    bits. Each principal keeps its grants by hash (a join keeps its invite's roles the
    same way), and its roles on a glob are the union of the grants left on that glob. An
    ungrant of a hash the principal does not hold is refused. `RevokeRole` writes the
    grant's hash.
  - Before: `TestRevokeRoleTakesOneGrant` (p2 already a member; grant member, grant
    admin, revoke the member grant; grant admin again, revoke the first admin grant):
    `roles_test.go:150: after revoking 8768c707… p2 holds 1, want 3` (the earlier member
    grant was cleared). With that line relaxed, the admin case fails as well:
    `roles_test.go:152: after revoking d2dc7afc… p2 holds 0, want 3`. In `p2p`:
    `snapshot_test.go:173: ungrant "acme/*": <nil>, want ErrBadEntry`.

Every new RPC goes through `Authorize` and has rows in its table: a member is denied on
the writes and on the audit reads, and an admin passes. `GetNetworkPolicy` is open to
every signed-in member.

**Decided, and why** (the narrowest secure choice where the brief was open):
- **Names policy.** A display name is at most 64 bytes of valid UTF-8 with no Unicode
  control characters (category Cc: C0, DEL and C1, so no newline, tab or NEL).
  - It is checked and then dropped, not stored. The log is append-only and replicated, so
    a name written there could never be erased (GDPR Art. 17). Names wait for a store
    that can forget them.
  - Format characters (category Cf, for example the bidi override U+202E) are allowed,
    because joiners and other scripts need them. Every surface that shows a name must
    isolate it (`<bdi>` or U+2068…U+2069). This is an open item, not a decision.
  - 64 bytes holds about 21 characters of a three-byte script (Chinese, Japanese,
    Korean), still a full name.
- The revoke reason uses the same `text()`, with a limit of 200 bytes, and is kept in the
  log. Its proto field says it must not carry personal data. The server cannot enforce
  that, so it caps the length and the characters.
- Audit events never carry names, invite tokens or request content. An invite is named by
  its token's hash, which is already its public id. `TestAuditEvents` checks that no event
  contains the token, its hash in hex, or a person's name.
- The audit reads are admin only: they show other people's invites and actions. A
  member's own activity view can come later as a filtered read.
- d4 writes only network events with `OUTCOME_OK`: a refused call writes nothing to the
  log. A node's own sign-in, session and denied events (`SCOPE_NODE`) are chunk g, as
  "Audit (chunk g)" plans.
- **The last admin is kept at apply, by rejecting the entry.** Raft orders two writes
  built against the same snapshot, but only the apply sees the state the second one
  meets. A refused entry is not appended and changes nothing, the rule every other
  apply check follows, so the second revoke gets `FailedPrecondition`. A no-op entry was
  the other choice; it would put an entry in the log and the audit that did nothing.
- **An ungrant names its grant.** Clearing bits by glob also took bits that another
  grant still gives. Naming the grant's hash makes `RevokeRole` undo exactly one
  `GrantRole`, and revoking a grant twice is refused. This changes the v2 entry format
  in place; v2 has not shipped, so no reader exists to break.
- `names` and `epoch_lifetime` in `SetNetworkPolicy` answer `Unimplemented`. Nothing
  enforces them yet, and accepting them would look like a setting that works.

**Duplicates folded:**
- the policy check (snapshot apply and `SetNetworkPolicy`) into `p2p.CheckPolicy`;
- the text check (revoke reason and display name) into `text()`;
- the admin-only reads into `adminRead`;
- `principalID` is the inverse of `principal`, both in `src/identity`;
- the last-admin check: one `lastAdmin`, in the log's state, called from the apply. The
  RPC copy is gone.

**Duplicates left:** the founding policy draft (`src/p2p/authority/found.go:80`) builds
the same `KindPolicy` draft as `SetNetworkPolicy` without a shared constructor. The apply
checks both with `CheckPolicy`, so nothing is unchecked; a constructor for two callers was
not worth it.

**Numbers.**
- Race: `-race -count=10` on `cli`, `identity`, `p2p` and `p2p/authority`: every package
  passed, `TestLeaseFailover` included (host load 9 to 14).
- Gates, run one after another: `fmt:check`, `vet`, `test` (38 packages) and `secrets`
  passed. `lint` found one issue in the new test (`err == io.EOF`, errorlint). It was fixed
  in that commit, and `lint` then reported 0 issues.
- Benchmarks, base a4b6253 → d4, run interleaved, median of 6 (`-benchmem`, darwin/arm64,
  host load 11 to 14):
  - `BenchmarkAuthorize`: 31.4 → 32.6 ns/op (the fastest runs: 30.9 → 30.5), 0 B/op and
    0 allocs/op;
  - `BenchmarkSessionGet`: 11.5 → 11.4 ns/op, 0 B/op and 0 allocs/op.
- After the two fixes (df58970, 9ccffca), run again in series on 2026-11-27, host load 22
  to 24:
  - race, `-race -count=10` on the same four packages: every package passed,
    `TestLeaseFailover` included;
  - gates `fmt:check`, `vet`, `test` (38 packages), `lint` (0 issues) and `secrets`: all
    passed;
  - benchmarks, base a4b6253 → 9ccffca, interleaved, median of 6: `BenchmarkAuthorize`
    33.2 → 32.4 ns/op (fastest 30.7 → 30.7), `BenchmarkSessionGet` 12.0 → 12.6 ns/op
    (fastest 11.2 → 11.2), 0 B/op and 0 allocs/op for both. The apply changed;
    `Authorize` and the session read did not, and the fastest runs match.

**Left open:**
- Display names are not stored, and there is no name directory. Cf characters are
  allowed, so the UI must isolate names.
- The audit and `find` helpers walk the whole log on every admin call, O(n). That is fine
  for a membership log, but an index belongs with chunk g.
- Offset paging over a newest-first list shifts when new entries arrive, the same as
  `ListInvites`.
- Granting a role to an unknown principal is `FailedPrecondition`, not `NotFound`.
- `lastAdmin` counts live admin credentials, so a person whose credentials are all
  revoked does not count.
- The v2 entry format gained two fields without a reader version bump. v2 has not shipped,
  so no reader exists to break.
- Invalid UTF-8 sent over REST JSON is stopped only by `text()`. gRPC refuses it before
  the handler.

## Built: chunk d4b (2026-11-27)

Branch `raft-d4b`, built on d4 (0c5a63a).

**Asked.** The four guardian RPCs that d4 left answering `Unimplemented`:
- `ListGuardians`, an admin-only read: the guardians, the threshold k, the last rehearsal
  and the open requests;
- `SetGuardians`, admin only: a new set applies only once k of the guardians in force have
  signed it;
- `StartRecoveryRehearsal`, admin only: the guardians sign a throwaway successor, which
  passes at k and changes nothing else;
- `SignQuorumRequest`: one guardian's signature, checked against the set in force; the
  k-th takes effect through the log.

A guardian signs a canonical payload it can read (network, kind, request id, the new set),
never a digest it is handed. Every rule lives in the log's apply and has a test that failed
first.

**Found** (read 2026-11-27):
- The guardian set already lived in the snapshot: the genesis entry names it and its k, and
  the apply checked them inline (`src/p2p/snapshot.go:399` at 0c5a63a: 1 to 32 distinct
  keys, 2k > n). `Snapshot.Guardians()` (`:96`) gave the keys and k, and nothing could
  change them after the genesis.
- A certificate already has the shape a quorum payload needs: a fixed tag, a version, the
  network and the keys, signed by each guardian over bytes it parses itself
  (`src/p2p/epoch.go:19`, `Guardian.Sign` at `src/p2p/authority/guardian.go:46`). `ahto-reh`
  for rehearsals was named in "Recovery" but not built.
- The next certificate is verified against the guardians in the snapshot
  (`src/p2p/snapshot.go:410`), and the cosign layer asks the guardians the snapshot names
  (`src/p2p/authority/cosign.go:118`, `group.go:142`). A changed set therefore signs every
  epoch after the change with no further code.
- Writes already go `Service.write` (`src/identity/invites.go:54`) → `Group.Add`
  (`src/p2p/authority/group.go:227`), and a refused apply comes back wrapped in
  `ErrBadEntry` (`src/p2p/snapshot.go:677`).
- Two copies of the same code: the free-text check was `text()` in `src/identity/revoke.go:19`
  and the guardian rule was inline in the genesis apply; `hasKey` (`src/p2p/epoch.go:192`)
  answered only yes or no, where the quorum needs the guardian's position.

Commits (each test failed on its base with the text given, and passes after):
- **"refactor(p2p): one free-text check for the log and identity" (b6e658f).**
  - Built: `p2p.Text` (`src/p2p/logv2.go:102`) replaces `identity.text()`. The revoke reason,
    the display name and now a guardian's label use the one check.
  - Before: `vet: src/p2p/logv2_test.go:220:13: undefined: Text`.
- **"feat(p2p): guardian quorum requests apply through the log" (592632e).**
  - Built: `src/p2p/quorum.go`, with three kinds in `src/p2p/logv2.go:51`:
    - `KindGuardians` (19): F0 the keys, F1 the labels joined by newlines, arg k, an
      expiry required. `KindRehearsal` (20): the same, without labels. `KindQuorumSign`
      (21): F0 the request id, F1 the guardian's key, F2 its signature. All three take the
      actor and note fields as every v2 entry does.
    - `CheckGuardians` (`:92`) is the one guardian rule, used by the genesis, by a request
      and by `SetGuardians`.
    - `Quorum.Payload` (`:106`) and `ParseQuorum` (`:132`) write and read the signed bytes:
      `[8] "ahto-grd" | "ahto-reh" | u8 version | [32] id | u64 expires | u8 len, network |
      u8 k | u8 n | n x ([32] key | u8 len, label)`. The id is the SHA-256 of the entry
      that opened the request.
    - `openQuorum` (`:185`) and `signQuorum` (`:229`) check everything before changing
      anything. The k-th signature of the set in force applies a change (new keys, k and
      labels, and every open request dropped, `:266`) or records a rehearsal's entry time.
    - `Snapshot.Recovery()` holds the labels, each guardian's last signature, the last
      rehearsal and the open requests. `hasKey` became `keyIndex`.
  - Before: `TestQuorumRequestRules`: `quorum_test.go:88: a long label: <nil>, want a refused
    quorum entry`, and the same for no expiry, past 7 days, k of 0, k past n, k at half, a
    control character, a labelled rehearsal, no keys, a short key, a duplicate key and too
    few labels; `quorum_test.go:105: 0 requests open, want 2`. `TestQuorumChange`,
    `TestQuorumRehearsal` and `TestQuorumExpiry`: `request … is not open`.
- **"feat(authority): a guardian signs quorum requests it can read" (cf55a96).**
  - Built: `Guardian.SignQuorum` (`src/p2p/authority/guardian.go:89`). It parses the
    payload, refuses another network, an expiry already past or more than `MaxQuorumAge`
    plus `WallSkew` away, and a set or labels the log would refuse, then signs the payload
    it encodes itself.
  - Before: `src/p2p/authority/guardian_test.go:196:16: g.SignQuorum undefined`. The test
    also refuses a SHA-256 digest of a valid payload and a certificate body.
- **"feat(identity): guardian sets, rehearsals and quorum signatures" (3a109ce).**
  - Built: `src/identity/guardians.go`:
    - `ListGuardians` (`:27`) reads the snapshot and shows an expired request as
      `STATE_EXPIRED`;
    - `SetGuardians` (`:54`) checks each key is Ed25519 and 32 bytes, each label with
      `p2p.Text`, and the set with `CheckGuardians`, all `InvalidArgument`, then writes
      `KindGuardians`;
    - `StartRecoveryRehearsal` (`:91`) generates a fresh Ed25519 key, drops its private
      half and writes `KindRehearsal` with k 1;
    - `SignQuorumRequest` (`:111`) checks the id, the fingerprint and the signature's
      length, and writes `KindQuorumSign`. The answer is `STATE_DONE` when the request
      left the log with that write.
    - A refusal from the apply is a `p2p.QuorumError`. `Service.write` maps it to
      `FailedPrecondition` with the log's reason (`src/identity/invites.go:72`).
    - `ListGuardians` joined `adminRead` (`src/identity/authorize.go:111`).
      `SignQuorumRequest` is open to any signed-in session (`:79`); without a session it
      is `Unauthenticated`.
    - The audit names the new kinds `guardians.propose`, `rehearsal.start` (target: the
      request id) and `quorum.sign` (target: the request it signs)
      (`src/identity/audit.go:155`).
  - Before: `guardians_test.go:80: got <nil>, want PermissionDenied` (a member reading
    `ListGuardians`); `guardians_test.go:116: no guardians: rpc error: code = Unimplemented
    desc = method SetGuardians not implemented, want InvalidArgument`, and the same for the
    other 11 refused sets.

`TestGuardianQuorum` runs the whole round through the RPCs: list the founding set, parse
the payload, a first signature from a member's session (`STATE_OPEN`), a second signature
from the same guardian and one from a stranger (`FailedPrecondition`), six malformed calls
(`InvalidArgument`), a rehearsal to k (`STATE_DONE`, `last_rehearsal_at` set, nothing else
changed), a change that applies and voids a second one, an expired request
(`STATE_EXPIRED`, its signature refused), and the audit's counts and actors.

**Decided, and why:**
- **k is a strict majority: n/2 < k ≤ n.** The brief asked 1 ≤ k ≤ n. Any two quorums
  then share a guardian, so two changes, or two certificates of one epoch, cannot both be
  signed by honest guardians who each sign once. It is the genesis rule, now checked in one
  place for every set.
- **n is at most 32.** A certificate's signer bitmap is 32 bits (`src/p2p/epoch.go:30`),
  and 32 keys plus their labels fit one 1024-byte log field.
- **A label is at most 31 bytes of `p2p.Text`,** so 32 labels and their separators fit one
  field.
- **A request expires at most 7 days after its entry's time.** That is long enough for
  guardians who keep their keys offline, and short enough that a set which has moved on
  does not sign a forgotten request months later. Expiry is checked against the entry's
  time, never a node's clock, so every replica decides alike.
- **At most 8 unexpired requests are open.** The snapshot stays bounded and applying a
  signature stays a short scan.
- **A change voids every open request,** rehearsals included. Each was signed for the old
  set; none may apply under the new one.
- **The payload carries the labels.** A guardian sees and signs the names it is asked to
  install, so labels cannot be swapped under its signature.
- **Domain separation:** the id is the hash of the opening entry, so a signature counts for
  one request only; the payload names the network; and the tags `ahto-grd` and `ahto-reh`
  differ from a certificate's `ahto-epc` and from a log entry's signing context.
- **A guardian signs no lock.** A certificate signature takes a durable lock per epoch
  because two certificates of one epoch would split the network. A quorum signature does
  not: the log orders the requests, one signature per guardian and request counts, and the
  first change to reach k voids the rest.
- **`SignQuorumRequest` is open to any signed-in session.** The signature is the authority:
  a guardian need not be a member or hold any role. A stale session must reauthenticate, as
  on every call.
- **A rehearsal's key is generated and dropped,** with k 1 and no labels, so a passed
  rehearsal can never install anything.
- **A guardian's id is its fingerprint,** hex of the key tagged as the log keeps it: the
  same as a credential's id.

**Duplicates folded:**
- the free-text check (`identity.text()`) into `p2p.Text`;
- the guardian rule (inline in the genesis apply) into `p2p.CheckGuardians`;
- `hasKey` into `keyIndex`, which answers the position;
- the guardian fingerprint helper in the identity test into `guardianID`.

**Duplicates left:** none. `testGuardians` and `guardian()` are folded into
`src/p2p/p2ptest` (`Guardians(n)`, `Guardian(i)`), used by the p2p, authority and identity
tests (see "Follow-up" below).

**Numbers.**
- Benchmarks, base 0c5a63a → d4b (3a109ce), run interleaved, median of 6 (`-benchmem`,
  darwin/arm64):
  - `BenchmarkAuthorize`: 31.56 → 31.12 ns/op (fastest 30.98 → 30.65), 0 B/op and 0
    allocs/op;
  - `BenchmarkSessionGet`: 11.75 → 11.65 ns/op (fastest 11.53 → 11.38), 0 B/op and 0
    allocs/op.

  Every one of the 24 runs allocated nothing. `Authorize` gained one name test for
  `SignQuorumRequest`, after the stale check.
- Gates on 3a109ce, run one after another: `mise run fmt:check`, `vet`, `test` (every
  package ok, `-race -shuffle=on`), `lint` (0 issues) and `secrets` (no leaks) all pass;
  `go test -race -count=10 ./src/identity/ ./src/p2p/...` passes (identity 19 s, p2p 75 s,
  authority 266 s).

**Follow-up (2026-11-27): the five open points are closed.** One commit each, on 0dbc9fe:
- Weak keys (96867e9): guardian sets, admin delegations and credentials refuse Ed25519 keys
  of small order or not in canonical form (`filippo.io/edwards25519` v1.2.0).
- Expiries compare as unsigned (cb7d128): a time past 2^63 no longer wraps.
- Proof of key possession (25a8598): a guardian new to the set must sign the request that
  adds it; a rehearsal takes in-force guardians only.
- Cancel, sweep and the true outcome (b773ed9, one commit because the hunks interleave):
  `KindQuorumCancel = 22` and `CancelQuorumRequest`, admin only, written as an admin entry
  (no guardian signs a cancel; `STATE_CANCELLED = 5`). Expired requests leave the log on the
  next apply, `ListGuardians` hides them, and `SignQuorumRequest` reports the state the
  request really reached. A refused entry changes nothing: `live()` is computed on a local
  slice and assigned only on success.
- Re-certify at once (52783ad): `Snapshot.CertStale` is set after a guardian change (only
  when epoch > 0) and cleared when an epoch installs; `Group.renew` renews at once when it
  is set; `GetAuthorityStatus` reports `certificate_superseded`.
- Guardian command line (89e8964): `ahto p2p guardian list|set|rehearse|sign|cancel`. It
  works on the gateway's own machine over loopback with the node owner's sign-in; `sign
  --print --payload` works offline. There is no `--expires`: the server fixes it at
  `MaxQuorumAge` (7 days).
- Tests share one guardians helper (b4c604a).

**Benchmarks, base 0dbc9fe against d4b HEAD** (`go test -run x -bench ... -benchmem
./src/p2p/`, darwin/arm64, five interleaved runs, median; the host was shared and noisy, so
ns/op differences of either sign are within the noise):
- allocations are equal on the hot paths: `VerifyCert`, `CertHolds`, `ParseVerifyV2` and
  `AuthorizeV2` 0 B/op and 0 allocs/op in both; `LoadV2_10k` 7,657,749 against 7,658,965
  B/op; `Handshake` noise 106,669 against 107,238 B/op and tls 237,696 against 239,781
  B/op (about 0.5 to 0.9 percent, the new key checks at connect).
- medians base then new, ns/op: AuthorizeV2 40.3 then 42.4; CertHolds 6.7 then 8.6;
  ParseVerifyV2 51,750 then 59,951; VerifyCert 229,748 then 211,224; LoadV2_10k 174.5 ms
  then 145.4 ms; Handshake noise 5.48 ms then 3.11 ms and tls 3.78 ms then 4.33 ms. The
  fastest runs overlap (AuthorizeV2 26.6 then 19.3), so no regression is claimed or ruled out
  at the nanosecond scale.
- Gate on b4c604a: `gofmt -l src cli`, `go vet ./src/... ./cli/` clean; `mise exec -- go
  test ./src/... ./cli/...` passes in every package.

**Left open:**
- ~~`ahto p2p ca init` does not yet wait for a passed rehearsal as "Recovery" says.~~
  Fixed in d6: `ca init --wait` and the recovery rule.
- The guardian command line works only on the gateway's own machine (loopback sign-in).
- No identity-level test of `certificate_superseded` yet; the authority test covers the flag.

## Built: chunk d5 (2026-11-27)

Branch `raft-d5`, built on d4b (0dbc9fe).

**Asked.** Passkeys, the last proof d4 and d4b left answering `Unimplemented`:
- `VerifySignIn` with a `WebAuthnAssertion`;
- `AddCredential` and `AcceptInvite` with a `WebAuthnRegistration`;
- the enterprise tap: a stale session is renewed only by the very credential it signed in
  with, and its 24 h life is never extended. The d2 rule is reused, not forked.

Verified to WebAuthn Level 3 (https://www.w3.org/TR/webauthn-3/, read 2026-11-27) with no
WebAuthn library. Every rule has a test that failed first, and a software authenticator in
the tests drives the real ceremonies.

**Found** (read 2026-11-27):
- The proto already carries everything a ceremony needs. `rp_id` sits on the challenge
  (`proto/ahto/identity/v1/identity.proto:252`). The assertion (`:280`) has the credential
  id, client data, authenticator data, signature and `user_handle` (`:285`). The
  registration (`:515`) has the client data and attestation object. So the proto is
  unchanged.
- At 0dbc9fe, `VerifySignIn` answered "passkey sign-in is not served yet"
  (`src/identity/service.go:223`). `AcceptInvite` answered "passkey registration is not
  served yet" (`src/identity/invites.go:173`). `AddCredential` had a rule in `Authorize`
  (`src/identity/authorize.go:101`: a member may add their own) and no handler.
- The d2 rule was already one line: `stale && !bytes.Equal(key, cur.cred)` in
  `VerifySignIn` (`src/identity/service.go:234` at 0dbc9fe). It compares the tagged key a
  session was opened with. A passkey yields a tagged key too, so the same line is the tap.
  The renewal keeps the session's start, and `enterpriseLife` (24 h,
  `src/identity/store.go:27`) is measured from it.
- The log bound a credential as F0 person and F1 key (`KindCredential`, and F1/F2 of
  `KindJoin`, `src/p2p/logv2.go:36`, `:49` at 0dbc9fe). A passkey id or an AAGUID had no
  field, and nothing mapped a credential id to its key.
- The invite's device-key check lived inline in `AcceptInvite`
  (`src/identity/invites.go:183` at 0dbc9fe). Three tests had their own copy of reading the
  session secret from a header.
- A P-256 log signature is r||s, 64 bytes (`p2p.VerifyKey`). A WebAuthn ES256 signature is
  ASN.1 DER (§6.5.5 Signature Formats for Packed Attestation, FIDO U2F Attestation, and
  Assertion Signatures).

Commits (each test failed on its base with the text given, and passes after):
- **"feat(p2p): passkey id, AAGUID and backup flags in credential and join entries (RFC
  0014)" (233ae98).**
  - Built:
    - `KindCredential` gains F2, the passkey id, and F3, its AAGUID. Both are empty for a
      device key. Its arg carries the BE and BS flags. `KindJoin` gains the same as F3, F4
      and its arg (`src/p2p/logv2.go:36`, `:49`), and `maxFields` is 5 + 2 (`:81`).
    - `Snapshot.Passkey(id)` (`src/p2p/snapshot.go:225`) maps a credential id to its key
      and AAGUID, and keeps revoked ones so an id is never bound twice.
    - One `state.bind` (`:610`) applies both kinds.
  - Before: `src/p2p/snapshot_test.go:107:55: s.Passkey undefined (type *Snapshot has no
    field or method Passkey)`.
- **"test(identity): one helper reads the session secret a header sets (RFC 0014)"
  (90c01b8).**
  - Built: `setSession` (`src/identity/fixture_test.go:145`) replaces three copies, in
    `code_test.go`, `fixture_test.go` and `invites_test.go`.
  - Before: none. This is a refactor of tests; they pass before and after.
- **"feat(identity): passkey sign-in and registration (RFC 0014)" (1273f34).**
  - Built: `src/identity/webauthn.go`:
    - `clientData` (`:194`) checks four things:
      - `type` is exactly `webauthn.create` or `webauthn.get`;
      - `challenge` is unpadded base64url equal to the nonce, which `challenged` then
        checks and `spend` uses once;
      - `origin` is exact;
      - `crossOrigin` true is refused.

      This follows §7.1 Registering a New Credential and §7.2 Verifying an
      Authentication Assertion.
    - `parseAuthData` (`:88`) reads the layout of §6.1 Authenticator Data. On a
      registration it requires AT and reads the AAGUID, an id of 1 to 1023 bytes (§6.5.1
      Attested Credential Data) and the COSE key. It refuses trailing bytes unless ED is set
      and they are exactly one CBOR map. It refuses AT on an assertion.
    - `check` (`:177`) wants the rpIdHash of the origin's host (`rpID`, `:220`). It wants UP
      and UV both set, and it refuses BS without BE (§6.1.3 Credential Backup State).
    - `coseKey` (`:129`) accepts ES256 (-7, P-256, the point checked on the curve) and EdDSA
      (-8, Ed25519) only (§5.8.5 Cryptographic Algorithm Identifier). It answers RS256 and
      every other algorithm `InvalidArgument` "COSE algorithm N is refused". Each key
      becomes the log's tagged key.
    - `attestation` (`:159`) reads `fmt`, `attStmt` and `authData` (§6.5 Attestation). For
      "none" it requires an empty statement. For any other format it ignores the statement
      and keeps the AAGUID (§6.5.2 Attestation Statement Formats; trust is open, see chunk h).
    - `signed` (`:231`) checks the assertion over authData || SHA-256(clientDataJSON). It
      takes ES256 as DER (`ecdsa.VerifyASN1`) and EdDSA as raw.
    - `Service.assert` (`:259`) runs the sign-in. It looks up the id
      (`Snapshot.Passkey`). It checks that `user_handle`, when present, equals the person.
      It then checks the client data, authData and signature, and last the counter
      (`counted`, `:307`).
    - `Service.credential` (`:358`) is the one check of a new credential, a device key or a
      passkey. `AcceptInvite` and `AddCredential` share it.
  - `VerifySignIn` switches on the proof: key, passkey or code
    (`src/identity/service.go:218`). The d2 line stays as it was, with "key" in its message
    now "credential" (`:244`).
  - `AddCredential` (`src/identity/invites.go:218`) works as follows:
    - it needs the caller's own session, a label (checked by `p2p.Text`) and a fresh nonce;
    - it writes `KindCredential` with the session's credential as actor;
    - it answers the `Credential`: the id and fingerprint hex of the tagged key, the kind,
      and the AAGUID as a UUID.
  - `go.mod` adds `github.com/fxamacker/cbor/v2` v2.10.0. Its one dependency is
    `github.com/x448/float16` v0.8.4.
  - Tests in `src/identity/passkey_test.go`:
    - `TestPasskey` (`:201`) runs ES256 and EdDSA: join, sign in, replay, add a second
      passkey, add it twice, revoke it.
    - `TestPasskeyAssertionRefused` (`:255`) and `TestPasskeyRegistrationRefused` (`:308`)
      have one row per rule above.
    - `TestPasskeyCounter` (`:365`) covers the counter, including across a restart and a
      synced passkey at 0.
    - `TestPasskeyEnterpriseTap` (`:398`) covers the tap.
    - `TestP256SignatureForm` (`:467`) checks that each path refuses the other's form: DER
      at the log, r||s at the passkey.
    - `FuzzWebAuthn` (`:498`) is the fuzz test.
  - Before, recorded by applying the test on the base:
    - without the `go.mod` change: `src/identity/passkey_test.go:21:2: cannot find module
      providing package github.com/fxamacker/cbor/v2: import lookup disabled by
      -mod=readonly`;
    - with it but without the code: `vet: src/identity/passkey_test.go:52:46: undefined:
      flagUP`;
    - at 0dbc9fe the ceremonies themselves answered `Unimplemented`, as above.

**Decided and why:**
- **The API credential id is hex of the tagged key,** the same as a device key's and a
  guardian's. A passkey's WebAuthn id is a separate value. It is kept in the log (F2) and
  is what an assertion names, as raw bytes in unpadded base64url, but the API names
  credentials by key, so revoking stays one rule.
- **The user handle is the person id's bytes.** A joining person's id is
  `joinID(nonce)`, the first 16 bytes of SHA-256 over a fixed tag and the nonce, in hex
  (`src/identity/invites.go:54`). So the browser can be given `user.id` before the person
  exists. An assertion's `user_handle`, when present, must equal the person the id is
  bound to. When absent, the id alone decides, as §7.2 allows for a non-discoverable
  credential.
- **Signature counters are per node** (`signcounts.json`). The rule of §6.1.1 Signature
  Counter Considerations applies: once either count is not zero, the new one must be
  greater, and a synced passkey that always says 0 passes. The counter is not in the log
  because every sign-in would then be a log write, and nodes would race on one counter. A
  clone is caught per node, not across nodes. A registration stores its first count best
  effort: a lost one only lets the next sign-in set it.
- **Attestation:** "none" is accepted with an empty statement only. Other formats are
  accepted without verifying the statement, and the AAGUID is kept in the log. Which
  authenticators an enterprise trusts is a policy over AAGUIDs and roots, and that is chunk
  h. Rejecting packed or TPM attestation now would refuse most security keys.
- **The rp id is the origin's host, and the node picks the origin.** `CreateSignInChallenge`
  sets it, and a non-web origin gets none.
  - The origin comes from the browser's `Origin` header. With `protocol.allow_remote` the
    gateway no longer checks that header, so a request could name any host as its relying
    party. WebAuthn wants the relying party to check the origin against what it expects
    (§7.1 step 9, §7.2 step 13), and an rp id must be a host the relying party owns
    (§5.1.3 step 7).
  - So passkeys are used only from a loopback origin or one listed in `protocol.origins`
    (`scheme://host[:port]`, checked at load). Any other origin gets `PermissionDenied`
    "passkeys are not used from this origin; list it in protocol.origins", and its
    challenge carries no rp id (`relyingParty`, `src/identity/webauthn.go`).
  - Proof: `TestPasskeyOrigin`, where an assertion from an unlisted origin, made for that
    origin's own host, is refused, a loopback origin gets its host, and a listed one gets
    its own. `TestSettings` refuses an origin with a path and one without a scheme.
- **BE and BS are recorded** in the entry's arg, so a later policy can refuse synced
  passkeys for an admin. BS without BE is refused as malformed.
- **CBOR is decoded with `fxamacker/cbor` v2.10.0, strictly** (`cborDec`,
  `src/identity/webauthn.go:56`). It refuses duplicate keys, indefinite lengths and tags,
  and allows 4 levels and 16 entries; each input is capped at 16 KiB before parsing.
  - The library is fuzzed upstream and used by Kubernetes for its CBOR serializer. It pulls
    in one small module, `x448/float16`, and no generated code or reflection-heavy
    framework.
  - A WebAuthn library (go-webauthn) would bring its own session model, JWT and metadata
    dependencies for the few hundred lines this needs, and would hide the checks this RFC
    has to state.
  - Writing a CBOR decoder for attacker input is the riskier choice.
- **Proto unchanged.** No field was missing.
- **`AddCredential` on a stale session is refused** by `Authorize`, as every call but the
  reauth is: adding a credential is not a way to renew.

**Duplicates folded:**
- the invite's device-key check and the new passkey check into `Service.credential`, which
  `AcceptInvite` and `AddCredential` share;
- the credential and join bindings into `state.bind` (`src/p2p/snapshot.go:610`);
- three copies of the session-secret read in the tests into `setSession`;
- the d2 tap: no second rule, the passkey path reuses `stale && !bytes.Equal(key,
  cur.cred)`.

**Duplicates left:** the P-256 parse in `signed` (DER) and in `p2p.VerifyKey` (r||s). The
forms differ by design and each path must refuse the other's. A shared helper would need a
mode flag for two callers.

**Numbers.**
- Benchmarks, base 0dbc9fe → d5 (1273f34), run interleaved, median of 6 (`-benchmem`,
  darwin/arm64):
  - `BenchmarkAuthorize`: 34.72 → 40.63 ns/op (fastest 33.33 → 32.27), 0 B/op and 0
    allocs/op;
  - `BenchmarkSessionGet`: 13.61 → 12.87 ns/op (fastest 12.67 → 11.88), 0 B/op and 0
    allocs/op.

  Every one of the 48 runs (two passes of 24) allocated nothing. The host ran at a load of
  21 to 27 on 14 cores, so the medians move by up to 50% between runs: the first pass gave
  `Authorize` 51.70 → 40.90 and `SessionGet` 15.17 → 17.05. The fastest runs agree with
  d4b's 31.12 and 11.65. Neither benchmark's code changed: `authorize.go` and `store.go`
  are the same at 0dbc9fe and 1273f34, so the passkey path adds nothing to a call.
- Fuzz: `FuzzWebAuthn` ran 76 s: 2,074,554 executions and 343 new interesting inputs (350
  in the corpus), with no failure. Every refusal it reached was `InvalidArgument`, and
  every accepted input was well formed.
- Gates on 1273f34, run one after another: `mise run fmt:check`, `vet`, `test` (every
  package ok, `-race -shuffle=on`), `lint` (0 issues) and `secrets` (no leaks) all pass.

**Left open:**
- ~~**Ed25519 under COSE alg -19** is not accepted yet, only -8.~~ Fixed in d6.
- **The counter is per node,** so a clone used against two nodes is caught by neither
  until it reuses a count on one.
- ~~**The counter file is rewritten whole, under the service lock, on every sign-in that
  moves it.**~~ Fixed in d6: an append-only log of fixed records.
- **`tokenBinding` in the client data is ignored.** No browser sends it, and §5.8.1
  keeps the member reserved only, expecting no use in Level 3.
- ~~**An AAGUID policy**~~ built in chunk h. **Attestation trust** is still open: see
  chunk h, Left open.
- ~~**`ListCredentials` is not served.**~~ Fixed in d6.
- **`assert` moves the counter before `VerifySignIn` checks the person and the tap.** A
  sign-in refused there still uses up its count, which is harmless because a count only
  moves forward.
- **A `joinID` collision** would be refused by the log as a duplicate person. It is
  negligible at 128 bits.
- **The UI** (the browser's `navigator.credentials` calls) is its own change under `ui/`.

### Review fixes (2026-11-27)

ahto's review of the d4b range passed it with five low findings and held d5 on four.
All nine are fixed on `raft-d5`, and each fix has a test.

**d4b (pass, low findings):**
- **A time or expiry past the largest int64.** The state keeps signed unix seconds, so
  a uint64 `Time` or `Expires` above `math.MaxInt64` would wrap. `state.apply` now
  refuses such an entry, for every kind. The separate check in `openQuorum` is gone,
  because apply covers it (`TestTimeRange`; `TestQuorumExpiry` still refuses a signature
  at 2^63, now through apply).
- **Invite expiry** is the same case and is covered by the same check.
- **Weak group keys in an epoch certificate.** `VerifyCert` now refuses a certificate
  that names a non-canonical or small-order Ed25519 key, after the signatures check
  out. `BenchmarkVerifyCert` stays at 0 B/op and 0 allocs/op (`TestCertVerify`, "weak
  group key").
- **Undelegate needs only a well-formed key.** A new admin key must be strong. Taking
  one away needs only a well-formed key, so a weak key that an older log admitted can
  still be removed (`TestWeakKeysRefused`).
- **`ahto p2p guardian sign` shows what it signs.** The command parses the payload,
  refuses a payload whose request id is not the one named, and prints the request to
  stderr before it signs: the kind (guardian change or rehearsal), id, network, K of N,
  expiry, and each key with its label (`TestP2PGuardianCommands`).

**d5 (hold):**
- **A remote caller's loopback Origin.** `callerOf` drops an Origin of localhost or
  127.0.0.1 when the connection is not from loopback. A remote client can then not
  run a passkey ceremony bound to this machine's own pages (`TestCallerOrigin`).
- **AddCredential needs a fresh sign-in.** A session records when it last proved its
  key, as `proved`, at sign-in and at each reauth. It is kept in memory only. Adding a
  credential more than `freshProof` (5 minutes) later is `Unauthenticated` until the
  person reauthenticates (`TestAddCredentialFresh`).
- **Passkey keys must be strong.** `coseKey` checks the key with `p2p.SigningKey`, which
  refuses an off-curve P-256 point and a small-order or non-canonical Ed25519 key
  (`TestPasskeyRegistrationRefused`, "off the curve" and "small order").
- **The log bounds a passkey id.** `bind` refuses an id longer than `p2p.MaxPasskeyID`
  (1023 bytes, WebAuthn L3 §6.5.1). The log can then not be made to hold a larger id
  for good, whatever a relying party checks (`TestPasskeyBinding`).

**Unified.** `p2p.SigningKey` is now the one rule for a key that signs: Delegate,
credentials, passkeys, and Undelegate's well-formed check. The P-256 point check is
`p2p.P256Key`, which `signed` reuses. `p2p.MaxPasskeyID` replaces the identity
package's own `maxCredID`.

## Built: chunk d6 (2026-11-27)

The follow-ups that d4b and d5 left open, in six commits on `raft-d6`, each with its test.

- **List credentials** (682e196). `ListCredentials` serves the live credentials, ordered
  by key and paged (50 by default, 200 at most): a person's own, or for an admin anyone's or
  the whole network's. The gateway lets only an admin name another person. The log keeps no
  label or times for a credential, so those fields stay empty. `TestListCredentials`.
- **Fully specified COSE algorithms** (4a795ba). Registration accepts ESP256 (-9) and
  Ed25519 (-19) beside the polymorphic ES256 (-7) and EdDSA (-8) (RFC 9864, 2025), and still
  refuses a key whose type does not match its algorithm. `TestPasskey` runs all four;
  `TestPasskeyRegistrationRefused` adds a P-256 key named -19.
- **Append-only signature counters** (d09b30e). The counters are a log of 40-byte records
  (CRC-32C, SHA-256 of the key, count): a sign-in that moves a count appends one record and
  syncs once, whatever the number of passkeys. The last record of a key wins, a torn tail is
  cut on open, the file is compacted atomically once it holds more than twice the live
  records plus 64, and the old JSON file moves in once and is removed. `TestCounters`.
- **Several one-time codes at once** (ff6a067). The gateway holds the four newest codes, so a
  second sign-in started before the first is redeemed no longer voids it. A right code is
  spent; a wrong one spends every code, so guessing stays one try per issue.
  `TestOneTimeCode`.
- **The recovery rule** (c554582). `p2p.RecoveryReady(n, k, rehearsed)` says why a guardian
  set cannot yet recover the network, or nil once it can (see "Recovery"); a guardian change
  clears the recorded rehearsal. `TestRecoveryReady`, and the quorum test checks the reset.
- **`ca init --wait` and the recovery line** (2b1e21c). `ca init` prints what recovery
  still needs; `--wait` polls the running gateway until the rule holds. `guardian list`
  shows `recovery: ready` or the reason, in text and JSON. Records and the wait now write to
  the command's own writer, not the root's. `TestP2PGuardianCommands` runs the wait to
  ready; `TestCAInitFounds` checks the printed steps and that `--wait`
  with no node running waits quietly until it is stopped.
- Gates on 2b1e21c, run one after another: `mise run fmt:check`, `vet`, `lint`, `secrets`
  and `test` (every package, `-race -shuffle=on`) all pass.

**Left open:**
- **A cloned passkey used against two nodes** is still caught by neither until it reuses a
  count on one: the counters are per node, by design, since moving them through the log
  would put every sign-in on the Raft path.
- The counter log and the authority's framed log are two append-only formats; folding the
  counters onto the framed log is a candidate for unification.

## Built: chunk e (2026-11-27)

The proof chunk: the lease rule checked by a model, failover measured with Raft's default
timeouts, and the log measured and made cheaper at 100,000 entries. It is in seven commits
on `raft-e`, each with its test. The numbers and profiles are in
[study 0023](../studies/0023-membership-log-at-100k-and-failover-measured.md).

- **One lease rule** (ca8e380). The transport and the lease made the same voter check, and
  now share one function. The lease rule is `leaseHolds` on its own, so the model below
  runs the exact rule a node runs. `Leased` and `Serving` are proven at 0 allocs a call.
- **A model test of leases, the sequencer and rekey** (f9dc486). `TestModelLeases` runs
  three nodes with drifting lease clocks (ρ = 1%) and wall clocks skewed by ±`WallSkew`.
  The run covers partitions, failover, revokes, reissues and an attacker who holds an old
  group key. It checks every state to depth 5 and 600 random walks of 400 steps (1,232,158
  states in 0.38 s), with the real `leaseHolds` on real certificates. A node is never
  leased:
  - without itself in the certificate;
  - at or past not_after;
  - past its term;
  - past r + L/(1−ρ) after a revoke;
  - behind the log it renewed against.

  `TestModelCatchesBrokenRules` breaks five rules one at a time, and each is caught at the
  bound it crosses.
- **Benchmarks at 100,000 entries** (b9fd3c2). `AppendV2_100k`, `EncodeV2_100k`,
  `AuthorizeV2_100k` and `LoadV2_100k` run against a fixture with one key per person, so
  `Load` verifies a real signature per entry rather than a cached one.
- **Incremental snapshots** (6a70de7). Before this, a snapshot after one entry
  rebuilt every map, so an append at 100,000 entries cost a full copy. Now each snapshot
  map is a layered copy-on-write map:
  - The keys changed since the last fold sit in a small top layer, over a base that every
    later snapshot shares and nothing writes.
  - The two layers fold once the top outgrows max(64, √base). That keeps an append O(√n)
    amortized, and a read at most two lookups.

  The state marks what each entry changes. A change to a principal also marks the nodes and
  credential keys bound to it, through back-references built once at the first snapshot.
  A replay therefore marks nothing and allocates nothing for marks, and a []byte key is
  converted only once a mark map exists. `Encode` sizes its buffer once.
  - `TestLayeredFolds`: 5,000 changes. No earlier value changes after later ones are made,
    and the top stays within the fold bound.
  - `TestSnapshotIncremental`: 3,000 random entries of the 11 kinds that change a snapshot
    map, refused ones included. After every entry, the snapshot equals a full rebuild.
  - Benchstat, six interleaved runs against b9fd3c2: an append at 100,000 entries went
    from 6.7 ms and 8.9 MB to 31 µs and 547 B (−99.5%), and `Encode` from 7.0 to 1.5 ms
    (−79%). `Authorize` went from 17 to 21 ns (+20–28%, still 0 allocs), which is the
    price of the second lookup. `Load` did not change significantly (646 ms, p = 0.09),
    and its memory rose 3.7%.
- **Failover with Raft's default timeouts** (1625094). `TestLeaseFailoverDefaults`
  runs three voters over libp2p on loopback, with Raft's defaults (1 s heartbeat and
  election timeouts) and `LeaseTerm` L = 10 s. It kills the leader three times. Each time:
  - a new leader was elected after 1.86, 2.16 and 2.68 s, inside L/2;
  - every survivor held a lease from the new leader after 4.99, 4.99 and 5.01 s, which is
    its own L/2 renewal schedule;
  - no survivor was unleased at any moment.

  The test takes about 37 s, so `-short` skips it. `TestLeaseFailover` keeps the fast
  version (L = 2 s) in every run.
- **A race in a d6 test** (b1663f2). The full gate found one in
  `TestP2PGuardianCommands`. Its recovery waiter ran in the test root's context, so
  urfave made that root its parent and ran its `Before`, which sets up the global logger,
  while the rehearse and sign commands ran theirs. The waiter now gets the settings and
  nothing else. Production runs `Before` once and is unchanged.
- Gates on b1663f2 with these docs, run one after another: `mise run fmt:check`, `vet`,
  `lint`, `secrets` and `test` (every package, `-race -shuffle=on`) all pass, and so does
  `keel-check`.

**Left open:**
- **A fast load from a checkpoint.** `LoadV2_100k` is 646 ms against the 100 ms target.
  In its profile, ed25519 verification (one signature per entry, already spread over
  every core) is half of all samples and 73% of the parse-and-verify workers. Returning
  memory to the OS (`madvise`) is another quarter. Meeting the target means trusting a
  group-signed checkpoint head: check one group signature and the hash chain, and verify
  each signature only for the entries after it. That changes what a node checks at start,
  so it gets its own chunk.
  Its memory is 84.5 MiB against the 10 MB target. The study breaks it down by
  allocation site.
- **Partition and failover tests on real machines.** The loopback tests above use real
  timeouts but one host. Nothing separate is available to run them on, and the public demo
  is off limits for experiments.
- **The outside cryptographic review** of the formats and the lease rule is still to be
  arranged.
- `lastAdmin` walks a person's credentials, O(creds), on each admin change. This is fine at
  today's sizes, but it is the one check whose cost grows with the log.

## Built: chunk g (2026-11-28)

Audit export: a node's own events next to the network's, an index so a page costs its
rows and not the log, a copy for a SIEM, and a retention for the files. It is in four
commits on `raft-g`, each with its test. The numbers and profiles are in
[study 0024](../studies/0024-audit-index-at-100k-and-the-siem-mirror.md).

- **A node audit journal** (60e6c74). Sign-ins, reauths, failed proofs, denied calls,
  session revokes and sign-outs go to `audit/<YYYY-MM-DD>.log`, one JSON line an event,
  synced per line, as `SCOPE_NODE` events. This is what d4 left to chunk g.
  - A line holds who, what, on what, the outcome and the reason, never a request's
    content. `TestJournal` checks that no nonce, signature or session secret reaches a file.
  - Each line carries the SHA-256 of the line before. A line changed or taken out breaks
    the chain. The chain is not signed, so it shows tampering only by someone who cannot
    rewrite every later line.
  - A torn last line is cut at start, and the sequence and chain go on from the last whole
    line (`TestJournalTornTail`).
  - Past 100 events a second the journal counts, and writes one `audit.suppressed` event
    with the count when the second ends or at close (`TestJournalRate`).
  - `ListAuditEvents` and `ExportAuditEvents` merge the journal with the log by time. On a
    tie the node event comes first: a sign-in before the change it let through.
- **Benchmarks at 100,000 entries** (8f4f155). `ListAuditEvents_100k`,
  `ListAuditEventsPerson_100k` and `ExportAuditEventsHour_100k` run against a 100,000-entry
  log.
- **An audit index** (a2afa00). Before this, every list or export parsed and verified the
  whole log. Now the network rows and the journal rows are kept in memory, each oldest
  first, and each call reads only what was appended since the last.
  - The network index keeps the head it read up to. When the log's head at that count
    differs (a restore), it starts over. The journal index starts over when a file before
    the one it reads was removed.
  - A row holds its time, action and person, and where the event is: the log's own entry,
    or the journal file and offset. A page builds events only for its own rows; a node
    row is read back with one `ReadAt`.
  - A time range is two binary searches.
  - `TestAuditIndex` compares every list and export with one built from scratch, over
    random logs, journals, filters, ranges and pages, after appends, a restored log, a
    removed journal file and a restart.
  - Benchstat, six interleaved runs against 8f4f155, all p = 0.002:

    | Benchmark | Time | Memory | Allocations |
    |---|---|---|---|
    | `ListAuditEvents_100k` | 56.0 ms → 438 µs (−99.2%) | 71.7 MiB → 95.7 KiB | 716k → 907 |
    | `ListAuditEventsPerson_100k` | 49.7 ms → 513 µs (−99.0%) | 65.8 MiB → 89.2 KiB | 716k → 887 |
    | `ExportAuditEventsHour_100k` | 52.3 ms → 652 µs (−98.8%) | 66.2 MiB → 790 KiB | 723k → 11.0k |

  This resolves the d4 note that the audit helper walks the whole log on every admin call.
- **A SIEM mirror and a retention** (d2a1301). `p2p.audit.dir` turns on a copy of every
  network and node event to one `<day>.jsonl` a UTC day in that folder, as protojson with
  the proto field names, for a shipper such as Vector or Fluent Bit to read.
  - A pass runs at start (a folder it cannot make fails the start), then every second, and
    once more at close. It copies the events after its watermark, writes in blocks of up
    to 1 MiB, syncs, then moves the watermark in `mirror.pos` with a write and a rename.
  - A crash between the sync and the rename copies a few events twice. A shipper drops
    them by `entry_hash`, which is the SHA-256 of the entry or line.
  - `p2p.audit.retention` (default 8760 h, one year; under 24 h is refused) removes journal
    and copy files whose whole day is past it, once a UTC day. It never removes the newest
    file of either, and never trims the membership log.
  - The first error of a run of failed passes is journaled as `audit.mirror`.
  - `TestAuditMirror` checks every event is copied once across restarts and days, each
    scope in order. `TestAuditRetention` checks what is removed and what is kept.
    `TestAuditMirrorBadDir` checks a bad folder fails the start.
  - `docs/configuration.md` documents both keys.
- Gates on d2a1301, run one after another: `mise run fmt:check`, `vet`, `lint`, `secrets`
  and `test` (every package, `-race -shuffle=on`) all pass, and so does `keel-check`.

**Left open:**
- **The mirror delivers at least once, not exactly once.** A shipper deduplicates by
  `entry_hash`. Exactly once would need the watermark and the data in one write, which a
  plain file cannot give.
- **Offset paging still shifts** when new events arrive, the same as `ListInvites`. A
  cursor on (time, scope, seq) would fix it, and the index now makes that cheap.
- **The journal chain is unsigned.** Signing each line with the node key, or the chain
  head at each day's end, would let a reader prove the file came from the node.
- **`find` still walks the log** on the admin calls that use it, O(n). It is not on the
  audit path.
- **A member's own activity view** is a filtered read and comes later.

## Built: chunk h (2026-11-28)

Hardware keys and an authenticators policy: a key the process never holds signs log
entries, and a network can say which authenticators its passkeys come from and refuse
synced ones. It is in four commits on `raft-h`, each with its test. What was found and
why attestation is not verified is in
[study 0025](../studies/0025-hardware-keys-and-the-authenticators-policy.md).

- **Entries signed through `crypto.Signer` alone** (9370c06). `seal` no longer looks at
  the private key's type. An ed25519 signer signs the digest as the message; a P-256
  signer returns ASN.1 DER, which becomes the entry's r‖s with the low s. A key in the
  Secure Enclave, a TPM or a PKCS #11 token, which only offers `Public` and `Sign`, now
  signs as a key in memory does.
  - `TestV2HardwareSigner` signs entries with a key that has only `Public` and `Sign`, once
    returning low s and once its high-s twin. Every entry carries low s, and a replica
    takes them all. A signer that returns an empty DER seals nothing.
- **An authenticators entry** (143f09c). Kind 23, `KindAuthenticators`. F0 is up to
  `p2p.MaxAuthenticators` (64) AAGUIDs of 16 bytes, empty for any; `Arg` is
  `p2p.RefuseSynced` or 0. The last one wins.
  - The snapshot refuses a passkey entry from an unlisted AAGUID, or one backed up (BS)
    while `RefuseSynced` is set. A device key binds either way.
  - `Snapshot.Authenticators` reads the policy; `Snapshot.AdmitPasskey(aaguid, flags)`
    checks one passkey against it, 0 allocations.
  - `TestAuthenticators` checks the bind rule for listed, unlisted, synced and device keys,
    an empty list allowing any, a malformed entry refused, and `AdmitPasskey` at 0
    allocations.
- **Sign-in and registration check it** (2ba8823). `AddCredential` for a passkey and every
  passkey sign-in ask `AdmitPasskey` with the BE and BS bits of that ceremony's
  authenticator data, because the policy can change after a passkey bound and a passkey
  can sync after it bound. A refusal is `PERMISSION_DENIED` and does not move the
  counter.
  - `TestPasskeyAuthenticators`: an unlisted passkey is refused at sign-in and at
    registration; a listed one signs in; the same one is refused once it reports BS; an
    empty list lets every one back, and its sign-in then shows the refused count did not
    stick.
- **The network policy reads and sets it** (f3f057b). `NetworkPolicy.authenticators`
  (field 8) holds `aaguids` as UUID strings and `refuse_synced`.
  - `SetNetworkPolicy` writes an authenticators entry only when they change; the same list
    in another case writes nothing. A request that sets only the profile keeps them.
  - A list over 64 or a string that is not a UUID is `INVALID_ARGUMENT`.
  - A policy that would refuse the caller's own passkey is `FAILED_PRECONDITION`, so an
    admin cannot lock themselves out by a typo. An admin signed in with a device key is
    not bound by it.
  - The change is audited as `policy.authenticators`.
  - `TestNetworkPolicyAuthenticators` covers each of these.
- **Attestation is not verified** (webauthn.go doc comment). Only the `none` format is
  checked (an empty statement). For `packed`, `tpm` and the others the AAGUID is the one
  the authenticator states. Verifying a `packed` signature without trust anchors proves
  only that the authenticator holds the key it reports, not who made it, so it is left
  out rather than shown as a guarantee. The policy is therefore an allow-list against
  mistakes and ordinary authenticators, not against a modified one. Study 0025 has the
  spec sections and the reasoning.
- Gates on the chunk h docs commit, run one after another: `mise run fmt:check`, `vet`,
  `lint`, `secrets` and `test`, then `keel-check`.

**Left open:**
- **Attestation trust.** Done in chunk i for `packed`; `tpm` and enterprise attestation
  are still open. Admin-supplied trust anchors (a vendor's root, or roots taken
  from the FIDO Metadata Service) would let `packed` and `tpm` statements be verified, so
  an AAGUID is proved by a certificate chain. Enterprise attestation (WebAuthn L3
  `enterprise` conveyance) would let a network tie a passkey to a device it issued.
- **The BS flag is the authenticator's own word**, like the AAGUID, until attestation is
  verified. Done in chunk i where roots are named: the attestation signs both.
- **A policy change does not revoke passkeys that bound before it**; sign-in refuses them,
  and an admin revokes them as any credential. Done in chunk i.
- **The node does not load its own key from the Secure Enclave or a TPM yet.** The log
  takes any `crypto.Signer`, so what is left is a loader: CryptoKit on macOS needs cgo,
  a TPM needs a TPM 2.0 library. Both are a dependency decision of their own.
- **No screen for the policy yet**; the console's identity pages are ahto-ui's.
- **ML-DSA signatures** still wait; the key-type tag leaves room for them. Done in
  chunk i.

## Built: chunk i (2026-11-29)

This chunk closes three items chunk h left open. A policy change now ends the sessions of
passkeys it refuses. A network can name the roots that a passkey's attestation must chain
to. Log keys can be ML-DSA-65. It is three commits on `raft-i`, each with its test. Study
0025 has the sources.

- **A policy change ends the sessions it now refuses** (4583132).
  - A credential grant counts only while its passkey passes the current authenticators
    entry. So an entry that refuses a passkey that is already bound ends that session at
    its next call. Nobody revokes anything by hand.
  - Sign-in checks the signature, then the policy against both the flags the passkey
    registered with and the flags of this ceremony, then liveness.
  - The log refuses an entry that would leave no usable admin, with `ErrLastAdmin`.
  - `TestAuthenticatorsReachBound`: refusing the only admin's synced passkey is refused
    with `ErrLastAdmin`, and the passkey keeps its grant. Once the admin has a device key,
    the test walks the policy through refuse synced, allow, list another AAGUID, list its
    own and list another again. The passkey's grant stops and starts with each entry, the
    device key always counts, and the check allocates nothing. A replayed log agrees, and
    revoking the last usable admin key is refused with `ErrLastAdmin`.
  - `TestPasskeyRefusedEndsSession` signs in with a synced passkey and then refuses
    synced passkeys. The open session's next call is Unauthenticated. A later policy that
    allows them again does not bring the session back; a new sign-in works.
- **Attestation roots** (9c2d875). Kind 24 is `KindAttestation`.
  - F0 to F4 are the DER public keys (SubjectPublicKeyInfo) of up to five roots. With
    none, attestation is not required.
  - While roots are named, registration takes only a `packed` statement with an `x5c`
    chain (WebAuthn L3 §8.2). The verifier checks the leaf's requirements (§8.2.1):
    version 3, OU "Authenticator Attestation", not a CA, and the AAGUID extension, when
    present, not critical and equal to the authenticator's. It checks every
    certificate's validity at the call's time and each signature up to a named root.
  - The statement's signature over the authenticator data and the client data hash is
    checked with ES256/384/512, RS256 or EdDSA.
  - Self attestation, `none` and every other format are refused with PermissionDenied.
    The error tells the client to create the passkey with attestation `direct`.
  - The credential keeps the root's tag (`RootTag`, a hash of the key) in its arg. Sign-in
    and the policy then admit only passkeys whose tag is still a named root. Removing a
    root stops those passkeys' grants through the same check as above. Clearing the roots lets unattested
    passkeys in again.
  - `SetNetworkPolicy` takes `authenticators.attestation_roots` and refuses a set that
    would refuse the caller's own passkey. It writes one entry, audited as
    `policy.attestation`. `CreateSignInChallenge` answers `attestation_required`, so a
    client knows to ask for `direct`.
  - `TestAttestationRoots` (p2p) refuses a root that is not DER, an arg, and an arg with
    no roots. Named roots survive a later authenticators entry. An unattested credential
    and one tagged with another root are refused, and admitting a passkey allocates
    nothing. A replay keeps the root, and clearing the roots lets an unattested passkey
    bind.
  - `TestPasskeyAttestation` (identity) covers the whole path. A member's session cannot
    set roots, and an admin's device key can. A plain passkey is then refused. A passkey
    attested through an intermediate binds with the root's tag and signs in. A leaf the
    root signs directly also binds. These are refused: no attestation, another root, a
    broken chain, a missing intermediate, an expired leaf, another AAGUID, no OU, a
    certificate that is not DER (InvalidArgument), and a bad signature
    (Unauthenticated). Clearing the roots lets the plain passkey sign in again.
- **ML-DSA-65 keys** (f17386e). Key type 3 is ML-DSA-65 (FIPS 204) from Go 1.27's
  `crypto/mldsa`, with a 1952-byte public key and a 3309-byte signature.
  - A delegate, a device key or the CA may hold one. Guardians and the epoch signer stay
    Ed25519, and passkeys stay P-256 or Ed25519.
  - An entry is wide when an ML-DSA key signs it or when a field is over 1024 bytes. An
    ML-DSA key in a field is 1953 bytes.
  - A reader older than version 3 fails closed on a wide entry, so its load or live apply
    would stall there. The log therefore refuses a wide entry until `KindMinReader 3` has
    stopped those readers.
  - A genesis whose CA is ML-DSA is wide from the start, so it sets reader 3 by itself.
  - `KEY_TYPE_ML_DSA_65` device keys join and sign in once the network is at reader 3.
    Before that the service answers FailedPrecondition.
  - `TestV2MLDSA`: before reader 3, a wide entry is refused. After it, an ML-DSA delegate
    signs entries and a replica takes them all. Every flipped byte is refused, a short
    signature does not parse, and a 64-byte signature does not verify against an ML-DSA
    key.
  - `TestV2MLDSAGenesis`: an ML-DSA CA founds a network that starts at reader 3, and a
    wide entry after it is accepted.
  - `TestDeviceKeyMLDSA`: an ML-DSA device key is refused with FailedPrecondition, then
    joins and signs in after the admin raises the reader.
  - `FuzzParseV2` is seeded with an ML-DSA entry and a wide field.
  - Benchmarks (benchstat, n=6, Apple M4 Pro):

    | Benchmark | Before | After | Allocations |
    |---|---|---|---|
    | ParseVerifyV2 | 27.86 µs | 27.43 µs (~) | 0 |
    | AuthorizeV2 | 20.73 ns | 21.01 ns (~) | 0 |
    | LoadV2_10k | | no change beyond its ±50% noise | 27.14k, unchanged |
    | ParseVerifyMLDSA | | 88.6 µs | 1 (3 KiB) |

    The one allocation of an ML-DSA verify is the parsed public key that
    `mldsa.NewPublicKey` returns. It is small next to the 89 µs, and the Ed25519 and P-256
    paths still allocate nothing.
- Gates on each commit, run one after another: `mise run fmt:check`, `vet`, `lint`,
  `secrets`, `test` and `proto:check`, then `keel-check`.

**Left open:**
- **The node does not load its own key from the Secure Enclave or a TPM yet.** This
  carries over from chunk h. It is still a dependency decision: CryptoKit needs cgo, and
  a TPM needs a TPM 2.0 library.
- **No console screen yet.** ahto-ui has the brief: the AAGUID list, refusing synced
  passkeys, uploading DER roots, asking for attestation `direct` when
  `attestation_required` is set, and that ML-DSA device keys need reader 3.
- **Only `packed` with `x5c`.** `tpm`, `android-key`, `apple` and enterprise attestation
  (§5.4.7) are refused while roots are named. Synced platform passkeys usually send
  `none`, so in practice an attested passkey is a security key.
- **No revocation lists.** The verifier checks validity dates, but it reads no CRL and no
  FIDO Metadata Service status. An admin removes a root to stop its passkeys.
- **One allocation per ML-DSA verify.** Removing it needs a parse into memory the caller
  owns, which `crypto/mldsa` does not offer.

## Built: the transport gater follows the v2 log (2026-11-30)

Before this, the connection gater read only the v1 log, the `peers:` list and the bootstrap
pins. A peer the v2 log revoked could still open a libp2p connection until the v1 log said the
same, and an open connection stayed up until the next enforce tick. The gater now follows the
v2 log. One commit on `gater-v2`, with its tests.

- **The v2 log decides the peers it names.** `Policy.Allowed` asks the current v2 snapshot
  first, through `Snapshot.Admits(id) (live, named bool)`. A peer the log names is decided by
  the log alone, even against a v1 admit or a bootstrap pin. A peer it does not name, and a
  log blocked on a newer reader version, fall back to the v1 log, the enabled `peers:` entries
  and the bootstrap pins, in that order. (Since 2026-12-23 a removal or an end already read
  stays when the log is blocked; see the section of that date.) Self is always allowed and a disabled entry never.
- **A revoke closes open connections at once.** `LogV2.OnChange` registers one hook, and
  every snapshot publish (append, load, restore) calls it. `Node.Follow(log)` puts the log in
  the node's policy and hooks a non-blocking kick into the enforce loop, so a revoke closes
  the peer's connections without waiting for `EnforceEvery`.
- **Wiring.** `cli/identity.go` calls `nd.Follow(log)` where an authority member opens its
  v2 log. `SetPeers` keeps the v2 log in the policy it rebuilds.
- **Tests.**
  - `TestPolicyFollowsV2`: a v2 revoke beats a live v1 admit and a bootstrap pin; without the
    v2 log the v1 admit decides; a peer the v2 log does not name falls back; a missing and a
    blocked snapshot name nobody.
  - `TestFollowRevokeCloses`: a server that follows the v2 log lets in a peer the log admits;
    after the revoke the connection closes within a tenth of `EnforceEvery`, and the redial is
    refused. With the publish hook removed the test fails ("a revoked peer stayed connected"),
    so it proves the hook, not the tick.

This supersedes the note under "What exists" that `Policy.Allowed` checks only that a peer is
live in the v1 log.

## Risks

- The log, leases and quorums are our own security code. Keep them small, fuzz the parser,
  model-test the protocol and get an outside review (chunk e) before outside use.
- A Raft dependency of about 11,000 lines. It is the most used Go Raft; we pin it and read
  its release notes with each update.
- Licence: `hashicorp/raft` v1.8.0 (2026-09-16) is MPL-2.0 (GitHub API, checked
  2026-11-26). We use it unmodified as a Go module; MPL-2.0 §3.3 allows that inside a larger
  Apache-2.0 work. Fixes go upstream; we never fork or copy its files. An outside legal
  review comes before the first enterprise customer.
- Too few guardians online within T stops remote calls network-wide. The Team page warns at
  T/2; T is a policy value.
- `serve_last_verified` trades revocation speed for availability for up to N minutes. It is
  off by default, N is at most 60, and the UI says so when it is on.
- Restoring a whole node from an old backup is not detected locally; the fresh lease at
  startup catches it.
- `enterprise` asks for a tap every hour of idle time, with the key that signed the session
  in; without a passkey or Touch ID that is a full sign-in. The Team page says so before the
  profile is switched.

## Not in this plan

- Usernames and passwords.
- Company sign-in and provisioning (OIDC, SCIM): PRD 0001 keeps standard sign-in out of scope. Sign-in with Google or GitHub (the OIDC half) is taken up by RFC 0059 (2026-12-16); SCIM stays out.
- More than one network per node (the contract leaves room).
- Names beyond the `names` policy value (the name directory is study 0004's later phase).
- ML-DSA for guardians, the epoch signer and passkeys (chunk i covers delegates, device
  keys and the CA).

## Amendment 2026-11-27: flaky authority tests, one product cause

`go test -race -count=20 ./src/p2p/authority/` failed on TestCertVoterSet, TestCosign,
TestLeaseNotAfter and TestLeaseWokenLaptop. Each passed alone. Measured before the change on a
loaded host (about 100 runs of the five tests): TestCertVoterSet 2, TestLeaseNotAfter 1 (and 3
more with the debug build), TestCosign "epoch 1 not installed" 2 and a stale-leader failure 10.

- Dial backoff (a product bug, TestCosign "not installed" and the "no lease" family). Raft's
  log of a voter that never heard from the leader shows its first dial failing with `tls:
  received unexpected handshake message of type *tls.clientHelloMsg when waiting for
  *tls.serverHelloMsg`: two voters dialed each other at the same moment (TCP simultaneous
  open). go-libp2p then keeps the voter in dial backoff, 5 s after one failure and
  `5 s + 1 s * n^2` after n, up to 5 min (go-libp2p v0.52.0, `p2p/net/swarm/swarm_dial.go`,
  `BackoffBase`, `BackoffCoef`, `BackoffMax`). Every stream to that voter fails at once with a
  backoff error: Raft's retries, the lease renewals and the co-sign. `Layer.redial` clears the
  voter's backoff before each of the three dial sites. `network.WithForceDirectDial` was not
  used: it drops relayed addresses. Each caller is paced by its own retry (Raft backs off, the
  lease retries every L/16), so a dead voter costs no more dials than before the backoff
  existed. TestDialAfterFailure leaves the backoff a failed dial leaves; it fails without the fix.
- TestCertVoterSet (a test timing assumption): the probe waited 500 ms, the same as the quarter
  of the 2 s test term the lease handler waits for a request, so the handler's reset could win.
  The probe now waits an eighth of the term.
- TestCosign and TestLeaseNotAfter (test assumptions): one read the epoch of the node that led
  at install time, though propose returns once a voter holds the certificate; the other asked
  that node for a lease answer after the lead could have moved. They wait with `installed` and
  `follows`.
- TestLeaseFailover (lease lost 1.97 s after the leader dies, against a 2 s limit) fails only
  when the host is overloaded; it measures real time by design and is left as it is.

## Amendment 2026-11-29: main merged into the branch

Asked by ahto's maintainer (2026-11-29): merge main into the branch, resolve the conflicts,
regenerate `src/pb` and run the gates, so the owner can choose one PR or one per chunk.

- 24 files conflicted. Main had renamed the Go module, so every import and `go_package` moved
  to the new path; none of the old path is left.
- `cli/settings.go` keeps main's task service and web app, and adds this RFC's member wiring
  (authorize, authority, the members service). stdio is handled before p2p, through the
  gateway, so a stdio session takes the same path as every other caller.
- Main brought two rules this work now meets: every top-level command has a help category
  (`ahto ui` is in Serve), and every rpc input field has a comment, because the comment is
  what a model reads in a tool's schema. That came to 46 fields in `identity.proto`, each
  checked against the code that reads it: `DeviceKey.public_key` is the raw key for its type
  (32 bytes for Ed25519, the 65-byte uncompressed point for P-256), guardians are Ed25519 only,
  `KeySignature.credential_id` is hex, and passkey ids are base64url.
- Main's `internal/atomicfile.Write` duplicates `adapters.WriteAtomic`, which also fsyncs the
  directory. `p2p/members.go` keeps the fsyncing helper. A follow-up folds the two into one,
  with the directory fsync.
- Every gate passes on the merged tree: fmt:check, vet, lint, secrets, the full `-race` test
  run and proto:check.

## Built: one atomic file writer (2026-11-30)

The duplicate lists in c1, d1 and the review above, and the follow-up named in the
2026-11-29 amendment, are closed here. The names `adapters.AtomicFile`,
`adapters.WriteAtomic` and `adapters.WriteOnce` in earlier sections now read as
`atomicfile.File`, `atomicfile.WriteIn` and `atomicfile.WriteOnce`.

- One package, `src/internal/atomicfile`, holds every durable file write: by path
  (`Write`, `WriteFunc`) or inside an `*os.Root` (`File`, `Create`, `WriteIn`, `WriteOnce`,
  `SyncDir`). `src/adapters/atomic.go` is gone, and so is the path writer it duplicated.
- The path API opens a root on the file's folder and runs the same code as the root API,
  so every write now syncs the file, renames it and syncs the folder. Before, the path
  writer skipped the folder sync, so a rename could be lost on a power cut.
- The temporary name is `.<name>.<random>.tmp`, opened exclusive with mode 0600. Two
  writers of one name never share it, and the recovery sweeps in `lake` and
  `p2p/authority`, which remove names ending in `.tmp`, still match.
- Folded callers: `settings`, `filelist`, `syncer/schedule`, `query/find` and
  `function/runs` (already on the path writer; they gain the folder sync),
  `advisory/fetch` (its body and its metadata, which used a fixed `.part` name),
  `p2p/members` (its own fsyncing helper), and the lake, Parquet writer, identity store,
  node key and authority store and snapshots, which used `adapters`.
- Left, on purpose:
  - `src/cas/cas.go` stages a blob under a temporary name and learns its final name only
    after hashing it, so a write-to-a-known-name helper does not fit.
  - `src/function/service.go` swaps a whole folder, not a file.
  - Raft's `FileSnapshotStore` stays unused; snapshots go through `atomicfile.Create`.
- Tests in `src/internal/atomicfile`: replace and refuse (`TestWrite`, `TestWriteOnce`),
  the hidden name while writing and a second finish refused (`TestFile`), and two
  concurrent writers of one name, one of which wins whole (`TestWriteInConcurrent`).

## Built: persons from the log (2026-11-30)

Asked: the UI's sign-in, built against main at `4f685dc` with `authority.member` on, found
that `GetPerson` and `ListPersons` answered unimplemented, and that `VerifySignIn`,
`GetSession` and the redeem path returned a person with only its id: no display name, no
owner flag, no grants and state unspecified, even for the node owner.

Found: the service had no view of a person at all. It read grants from the snapshot per
credential, and the audit index (`netIndex` in `src/identity/audit.go`) already read the log
once, appending only new entries.

Decided and built:

- **One index.** `netIndex` now also keeps the persons (`src/identity/persons.go`). Its
  `read` follows `apply` for `KindPerson`, `KindJoin`, `KindInvite`, `KindGrant`,
  `KindUngrant` and `KindRevokePerson`, so a request reads only the entries appended since
  the last one, never the whole log. A new head starts it over, as before.
- **A person's fields.**
  - `grants`: one per live grant, its id the hex hash of the entry that made it, role admin
    or member, resource the glob (empty is network-wide). A join's grant is the join entry.
  - `state`: active; revoked once a revoke names the person's admission; expired after the
    admission's `expires`.
  - `owner`: the first person the log admits, while they are live. That is the person the
    network was founded with (the CLI's founding, `cli/p2p_members.go`, names them `owner`). It reads the same on
    every node and needs no node key.
  - `display_name`: the name in the person's `KindPerson` entry when it differs from the id.
    Founding writes the id as the name and a join writes none, so today it is empty and a
    client shows the id.
  - `created_at`: the admission entry's time.
- **Where it is used.** `VerifySignIn`, the redeem path, `GetSession` and `AcceptInvite`
  answer with this person, or the bare id if the log does not name them.
- **`ListPersons` and `GetPerson`.** Both need a session. An admin (admin network-wide on
  the session's credential) lists everyone in admission order, revoked persons only with
  `include_revoked`, paged by the one paging rule (50 by default, 200 at most). Anyone else
  lists and reads only themselves. Another person's id is NotFound to a non-admin, so ids
  cannot be probed.
- **Test.** `TestPersons` covers the owner and grants on sign-in and on `GetSession`, admin
  listing and paging with a revoked person, member visibility, NotFound and the empty id.

## Built: a pipelined load (2026-11-30)

- **What.** `load` (the path behind `Restore` and `LoadLogV2`) verifies and applies at
  once: workers parse, verify and hash blocks of 256 entries on every core while the
  loader applies finished blocks in log order. Each entry is parsed once; at most two
  blocks a worker are in flight, so memory is bounded.
- **Semantics.** The first bad entry in log order is the error. A failed `Restore` still
  leaves the log as it was.
- **Measured** (study 0023): 100k entries 1316 → 861 ms (−34.6%, p=0.000) on a busy
  14-core host; 10k 114 → 94 ms (−17.7%, p=0.000) pinned to 4 cores; allocations flat.
- **Test.** `TestLoadBlocks`, with four mutations each caught.
- **Left open.** A load under 100 ms and 10 MB at 100k still needs a node to skip entries
  a group-signed checkpoint covers. That design is its own chunk.


## Built: the verified marker (2026-11-30)

- **Decision (owner, 2026-11-30).** Step 1, a local verified marker, is agreed on one
  condition: the node is never blind to anything new. Six conditions came with it; each is
  built and tested as follows.
  1. *Only bytes this node verified itself are skipped.* The trust covers the snapshot this
     node wrote, and only its start. `Group.start` hands it to the Restore inside
     `raft.NewRaft` and clears it once `NewRaft` returns, and `Restore` takes it with a
     swap, so it is used once. Raft log entries replayed after the snapshot, every later
     append, and every InstallSnapshot or Restore from the leader are checked in full.
     Tests: a forged entry appended after the marker is refused and the real one applies; a
     Restore after the start takes nothing on trust; a group with this node's secret and
     marker but no snapshot drops the trust after the start, and a later install is checked
     in full.
  2. *A change inside the covered prefix falls back to a full verify.* The skip holds only
     when entry N-1 of the loaded log hashes to the marker's head, and since each entry
     carries the hash of the one before, that binds the whole prefix. A trusted load that
     fails is run again with no trust, so the error is the one a full check gives, at the
     bad entry. Tests (`TestRestoreTrust`): a flipped byte, a reordered prefix and a
     truncated prefix each give the full check's error; a marker index past the end of the
     log, a log shorter than the marker and a head for another log each give a full check
     and the same log; a snapshot with a byte changed inside the marked part fails the open.
  3. *A marker copied from another node, or written without the key, is ignored.* The MAC
     key is a secret only this node holds, and the MAC covers the node id and the network.
     Tests: a marker copied into another node's group dir, one read under another node id
     or network, and one with any of its 76 bytes flipped are each ignored.
  4. *New code means a full check.* The MAC covers `p2p.VerifyVersion`, the version of the
     log format and verify rules, bumped whenever those change. A marker of another version
     is ignored, so the first start after such an upgrade checks everything, and its next
     snapshot writes a marker of the new version. Tests: an old version's marker is
     ignored, the same marker relabelled as the current version fails its MAC, and the
     start after it checks every entry and writes a current marker.
  5. *A hardware node key has no bytes to derive from.* The MAC key is not derived from the
     node key. It is a random 32-byte secret in `verified.key`, mode 0600, written
     atomically in the group dir, and made again when it is missing or the wrong size. One
     code path serves a software key and a hardware key alike, and `authority.Open` keeps
     its signature. A dir that cannot keep the secret gives no marker, logged, and a full
     check on every start. Tests: the secret's mode, a wrong-size secret replaced (which
     voids the old marker), and a read-only dir.
  6. *A skipped check is never silent.* Each start logs "verified marker used" with the
     entries skipped, or "verified marker ignored, checking every signature" with the
     reason (none stored, its size, a failed MAC, another verifier version, or a newest
     snapshot that does not hold the marked log). Tests assert each message.
- **Format.** `verified` is 76 bytes: the verifier version (4), N (8), the head at N (32)
  and an HMAC-SHA256 (32) over the version, N, the head, the network and the node id. It is
  written only after the snapshot sink closes; a failed write costs one full check on the
  next start. Load's workers also check each entry's signing key in parallel (`keyMark`),
  so the serial apply no longer decodes those points.
- **Threat note.** Someone who can write the group dir as the node's user can read the
  secret and forge a marker. That is the same reach a software node key already has (a
  same-user 0600 file), so the marker adds no new way in. With a hardware key the marker
  is weaker than the key itself: such an attacker can make the node skip checks of its own
  stored snapshot, not sign entries. Entries from the leader are never covered.
- **Measured** (study 0023): restoring 100k entries takes 1,217 → 99.7 ms
  (−91.8%, p=0.000), and 10k takes 108.7 → 8.1 ms (−92.5%). Memory and
  allocations are unchanged (67.27 MiB and 270.2k allocations at 100k).
- **Mutations.** Twelve were each caught: a skip without the head check, no bound on the
  marker index, no full rerun, trust kept after a Restore, trust kept after the start, the
  MAC not checked, the verifier version or the node id left out of the MAC, the version
  check dropped, a wrong-size secret kept, and the ignored or used marker not logged.
- **Left open.** Memory at 100k is 67 MiB against the 10 MB target. The state checkpoint
  (step 2) is only built if a busy host still misses 100 ms.

## Built: a smaller restored log (2026-11-30)

- **What was measured.** The 67 MiB in the marker's numbers is what a restore of 100k
  entries allocates on the way (`B/op`). What a node keeps after it is less: a new
  `retained-B` metric on `BenchmarkRestoreV2` reads the heap after a GC before and after
  one restore, and measured 54.3 MiB at 100k, the snapshot the entries are read from
  included. Besides that snapshot, a heap profile of the kept log put most of it in three
  places: a grants map per principal (about 500 bytes even for one grant), a second array
  of raw entries built by the load and then copied into the log, and a passkey record held
  by value in every binding.
- **What changed.**
  1. A principal's grants are a slice, not a map keyed by grant hash. A principal has a
     few grants, so the slice is smaller and a scan is as fast. Ungrant finds the grant by
     hash, checks the last-admin rule on the union without it, and deletes it from the
     slice. Two grants on one glob stay separate: removing one keeps the other's roles.
  2. The load frames the file into one array of raw entries sized by a first count, and
     the log keeps that array: each entry's `Raw` is appended at its own index, so nothing
     is copied. A worker reads only its own block, and an index is written only after its
     block is received, so the array is never read and written at once.
  3. A binding holds its passkey by pointer, nil for a device key. A device binding stays
     in the 96-byte size class; a passkey binding is still checked against the passkey
     policy whenever it is used.
- **Measured** (study 0023): at 100k the kept heap is 54.28 → 42.05 MiB (−22.5%), the
  allocations on the way 67.27 → 32.91 MiB (−51.1%) and 270.2k → 245.7k allocations
  (−9.1%), all p=0.000. A full restore is 1,355 → 924 ms (−31.8%, p=0.001) and a marked
  one 116 → 75 ms (−35.2%, p=0.007). Race tests pass for `p2p` and `authority`.
- **Mutations.** Three were each caught: the grant union ignoring the grant it skips and
  ignoring the glob (`TestScopedGrant`), and a passkey binding used without the policy
  check (`TestAuthenticatorsReachBound`).
- **Left open.** 42 MiB is still above the 10 MB target. About 18.6 MiB of it is the
  snapshot the signed entries are read from, which the log keeps to serve them, and about
  23 MiB is the state: principals and bindings, the snapshot layer's maps (about 6 MB,
  copies of the credential and peer maps) and the entry headers. The target needs both the
  state checkpoint (step 2, built 2026-12-02 in "A state checkpoint", which does not shrink the heap), where a node keeps the derived state and reads old entries from
  disk when asked, and a smaller state, starting with the layer's copies.

## Addendum 2026-12-01: v1 stays, the gater reads both through one view

Checked which code still reads the v1 log: every members network uses it for the gossip
sync (`/ahto/<network>/members/1.0.0`, JSON entries), invites, the admin commands, member
dialing and status; v2 exists only for authority members and is founded from v1. So v1 is
not read-only history and is not retired here. Decided: the gater asks one small view
(`memberView.admits`) that both logs satisfy, v2 first, then v1, with the same answers and
names as before. Liveness rules are left apart: v1 compares times (`Member.Live`), v2
compares whole seconds and also honours a blocked snapshot, so a v1 expiry inside a second
differs; one helper would change one of them. Test: `TestMemberViewBothLogs`.

## A state checkpoint (2026-12-02, issue 274)

**The problem.** A restart that has the verified marker still applies every entry: it
decodes each one, runs its rule and builds the state. Measured now (M4 Pro, benchtime 3x,
100,000 entries, `BenchmarkRestoreV2_100k`):

| | time | kept heap | allocs |
|---|---|---|---|
| full check (`trust=full`) | 555 ms | 44.1 MB | 245,751 |
| marker (`trust=marked`) | 51 ms | 44.1 MB | 245,746 |

The kept heap is about 44 MB: half is the entries' raw bytes (20 MB of file plus 2.4 MB of
slice headers), half is the derived state.

**Options.**
1. *Signed checkpoint entry.* The group signs a `KindCheckpoint` entry whose hash commits
   to the canonical state. Any node can trust it without having verified the prefix, even
   after an install from the leader. It changes the protocol and the entry kinds, so it is
   its own chunk (follow-up).
2. *Local checkpoint bound to the marker.* A canonical encoding of the state, written
   beside the marker at each snapshot, used only for the prefix this node already verified.
   No protocol change.
3. *Put it inside the snapshot file.* One file, but the Raft snapshot is also what the
   leader sends. A follower would take a state from the network with no entry check.
   Refused.

**Choice: option 2.** It fits the trust model that exists. The marker already says "this
node verified N entries with head H". The checkpoint is the state after those entries and
is never trusted on its own:
- Format: `ahCP`, version, N, head, SHA-256 of the body, body. The body is the state with
  maps in key order and principals numbered by first use, so equal states give equal
  bytes. Derivable data (back references, dirty marks, the snapshot layers) is left out.
- Stored: file `checkpoint` in the group dir, under a MAC with the same secret, verifier
  version, network and node id as the marker. A copied or relabelled file fails the MAC.
- Written: with the marker, after the snapshot is stored (`fileForm.Persist`), from the
  same lock as the snapshot bytes (`LogV2.EncodeAll`), so N and head match the entries.
  A failed write costs only the next start's apply.
- Used: only in a start that has a marker. `Restore` checks, in order: the trust covers
  N, entry N-1 hashes to the checkpoint head, the body sum matches and every field decodes
  (counts are bounded by the bytes left, an unknown or trailing byte refuses). Then the
  first N entries are only framed and hashed, not applied, and the entries after N are
  verified and applied as before. Any failure is logged and the whole log is applied, so a
  checkpoint can change the time of a start and never its answer.
- A snapshot installed later from the leader takes neither trust nor checkpoint.

**Built.** `src/p2p/checkpoint.go` (encode, decode, seal, parse), `LogV2.EncodeAll`,
`CheckpointNext`, `Started`, the restore path in `snapshot.go`, and the file, MAC and
logging in `authority/marker.go`, `fsm.go`, `group.go`.

**Results** (same run as the table):

| | time | kept heap | allocs |
|---|---|---|---|
| marker | 51 ms | 44.1 MB | 245,746 |
| marker and checkpoint | 34 ms | 45.0 MB | 342,366 |

A restart on the checkpoint is 1.5x faster than on the marker alone and applies none of
the 100,000 entries. The checkpoint is 5.8 MB; encoding it at each snapshot costs 29 ms
and 64 MB of transient allocation. The kept heap does not fall, it grows 0.9 MB: the
entries' raw bytes are still held in memory.

**Tests.** `TestCheckpointSkipsApplying` (count of entries applied after a restart, and
equal state and answers to a full replay, including later entries), `TestCheckpointFallsBack`
(a changed, cut, wrongly numbered, wrong-head or wrong-trust checkpoint, and a body with a
fixed-up sum and a changed field, each falls back to a full replay with the same result),
`TestCheckpointRestart` (the file, its MAC, version and node binding, and the log line).

**Not met.** The 10 MB heap target. The raws are half the heap and need to live on disk,
read when a peer asks for an entry: that is the next chunk. A signed `KindCheckpoint`
(option 1) is the second follow-up, for nodes with no marker.

## Raw entries on disk (2026-12-03, issue 404)

**Asked.** Keep the log's raw entries out of the heap. They were half of the 44 MB kept
heap at 100,000 entries (20 MB of bytes, 2.4 MB of slice headers).

**Found.** Every reader of the raws goes through a few methods: `Since`, `HeadAt`,
`SnapshotAt`, `Encode`, `append` (duplicate check) and `take`. So the store can change
behind them. A Raft snapshot file cannot be the store: Raft keeps only the newest
snapshot and prunes the rest, so an offset into it can go stale.

**Decided.** The log owns a small spill file, `entries`, in the group dir.
- One type, `entries` (`logv2_store.go`), with two modes: memory (as before, and for a
  log that was never spilled) and file (framed entries as in the snapshot, plus an
  in-memory list of frame offsets, about 8 bytes per entry).
- The file is a cache, not a record. `Restore` rewrites it, and Raft replay refills it
  at start. It carries no trust: entries read back are the ones this node already held.
- `Group.Open` spills, `Group.Close` brings the entries back into memory (`LogV2.Close`),
  so a log reused after a close still works.
- A read error is never a short log: `EncodeAll` returns it, so `Persist` cannot write a
  snapshot with entries missing. Plain readers (`Since`, `Encode`) answer empty and log.
- `take` adds the entry, applies it, and pops it again if the apply fails.
- `Encode`, `EncodeTrust` and `Save` are now one `encode`.

**Results** (M4 Pro, benchtime 3x, 100,000 entries, `BenchmarkRestoreV2_100k`, new
`store=mem|file` dimension):

| mode | store | time | kept heap |
|---|---|---|---|
| marker | mem | 39 ms | 44.1 MB |
| marker | file | 46 ms | 42.5 MB |
| checkpoint | mem | 26 ms | 45.0 MB |
| checkpoint | file | 40 ms | 23.4 MB |

With a checkpoint the kept heap falls by 21.6 MB, about half. A restart is 14 ms slower,
the cost of writing the file. With a marker only, the heap barely falls: the applied
state keeps slices into the entry bytes, so the snapshot stays alive. That is the
"smaller state" follow-up, and also what keeps the 10 MB target out of reach: the
state is the other half.

**Tests.** `TestSpillMatchesMemory` (every reader, duplicate, fork, refused entry,
restore, checkpoint restore, close, against a memory log), `TestSpillUnreadable` (a cut
file is an error, not a short log).

## A smaller derived state (2026-12-03, issue 423)

**Asked.** The other half of the heap: with entries on disk (issue 404) the derived state
is what is left of the 10 MB target of issue 274 at 100,000 entries.

**Found** (`BenchmarkRestoreV2_100k`, store=file, `retained-B`, 2026-12-03):

- The state kept subslices (`e.F[...]`) of the restored snapshot bytes: the genesis CA
  and guardians, and the epoch cert's network, keys and body. One small slice kept the
  whole snapshot alive, which is why a marker restore kept 42.5 MB.
- The snapshot copied a 72 B `Grant` per binding (peers and credentials), each with its
  own roles and scopes.
- The `binding.who` string was a second copy of the person id.

**Decided and built.**

- Those slices are cloned (`bytes.Clone`) where the state takes them, so the snapshot
  bytes are freed after restore. The wire format is unchanged.
- A binding holds a 24 B `held` (expiry, transport roles, live flag, and a pointer to a
  per-person `view` of person, roles and scopes). All of a person's bindings share one
  `view`; `held.grant()` rebuilds the `Grant` for a reader.
- The principal carries its own `id`; `binding.who` is gone.
- The two walkers of the log in `identity` (`Service.find` and `netIndex.read`) are one
  `walkLog` that yields the raw bytes, hash and parse. The walk in
  `p2p/authority/group.go` reads a different thing (a group's own entries) and stays.

**Second pass (2026-12-03, issue 439).** The same benchmark, same machine, again:

- `binding` fields are ordered to remove padding (80 B to 72 B objects, which fell in a
  smaller size class).
- A principal holds its first peer and first credential inline (`peer0`, `cred0`) and the
  rest, and its scoped roles, in an optional `extra`. The generic `backrefs` slab is gone.
  The common person has one peer and one credential, so no map or slice is allocated.
- `view.scoped` is a pointer to a slice, so a person with no scopes pays 8 B, not 24 B.
- The strings the maps are keyed by (person ids, peer ids, credential keys) are packed in
  64 KB chunks (`keys` in `src/p2p/keys.go`). A 38 B id used to take a 48 B size class.
  No second interning helper existed in `src/p2p`, so this is the only one.
- Wire and disk formats are unchanged; behaviour is unchanged.

**Results** (M4 Pro, benchtime 3x, 100,000 entries, store=file, 2026-12-03):

| mode | before issue 423 | after 423 (PR 440) | after 439 |
|---|---|---|---|
| marker | 42.5 MB | 20.05 MB | 17.00 MB |
| checkpoint | 23.4 MB | 20.24 MB | 17.00 MB |

**Not met.** The target is 10 MB; the gap is about 7 MB. What is left is about 650 B per
person (25,000 persons in 100,000 entries): Go map slots and swiss-table control bytes for
the four maps (who, peers, creds, and their `layered` tops), one `binding` and one
`principal` object per row, the `held` layers (3 to 4 MB) and the entries offset index
(0.77 MB). A fixed-size-key slab for the bindings alone would save about 3 MB, because the
maps still need a key. Reaching 10 MB needs a persistent state (the snapshot shares the
state's maps instead of layering copies of them) with person-indexed views, which touches
consensus code and `snapshot.go` construction. Decided: ship the measured gain and open
that as its own follow-up.

**Third pass (2026-12-03, issue 458).** Asked: reach 10 MB with a persistent state.

Found (heap profile of the restored log, `store=file`, 100,000 entries, 24,000 persons):

- Per person the state holds about 500 B at the floor: its `who`, `peers` and `creds` map
  slots (about 40 B each), one `principal` (128 B), two `binding` (64 B each), the packed
  key strings (about 70 B) and the entries offset index. That is about 12 MB with no
  snapshot copy at all.
- The snapshot copy (`layered` bases of `held`, plus one `view` per person) is 3.5 to
  4.5 MB of the 17 MB. A persistent state that shares the maps removes it, and no more.
- The rest cannot go without changing a format. `binding.adm` and `principal.adm` are the
  32 B hash of the admitting entry, and a revoke names it; `roleGrant.h` is the same for a
  grant. The checkpoint stores them in full, so a shorter in-memory form cannot write the
  checkpoint back. `principal` is 128 B, one size class above 112 only if three more fields
  move out, and `binding` is 64 B with a 32 B hash in it.
- So sharing maps alone reaches about 12.5 MB; 10 MB also needs a slab of fixed-size person
  and binding records (no per-row object, one key table), which is a new state, not a cut.

Decided and built (safe cut only): the entry-file offsets are 4 bytes an entry, not 8
(`offsets` in `src/p2p/logv2_store.go`: one int64 per 1024 frames and a uint32 distance
from it; a block is at most 1024 x (4 + maxEntry), far under 4 GiB). Nothing else was
changed; wire and disk formats are unchanged.

Results (`BenchmarkRestoreV2_100k`, store=file, `-count=5`, 2026-12-03): 17.00 MB to
16.60 MB in every mode. ns/op is unchanged within noise (full 375 to 435 ms before, 337 to
399 ms after; marked 36 to 42 ms before, 34 to 51 ms after).

Not met: 10 MB. The remaining 6.6 MB is the follow-up issue (a slab state with shared maps).

**Fourth pass (2026-12-03, issue 485).** Asked: the slab state, from 16.6 MB toward 10 MB.

Found (code read, benchmark, 2026-12-03):

- A snapshot cannot share the state's maps today. The state writes its `binding` and
  `principal` objects in place, and every binding reaches its person through a `*principal`.
  A snapshot that shares them must read a frozen version, so three things change together:
  a binding names its person by key (not by pointer), `who` becomes a `layered` map too, and
  a record is copied to the top before it is first written after a snapshot (an epoch mark).
  That is the whole slab state; it also moves `checkpoint.go` (it walks the maps and the
  pointers) and `lastAdmin`. Done alone it saves the 3.6 MB snapshot copy, so about 12.9 MB;
  the person and binding records in slabs with one key table are what take it from there to
  10 MB. It is too large and too risky to land as one cut beside other work in
  `snapshot.go`, so it stays open as the follow-up.
- Safe first step found on the way: the base of a `layered` map is never written after it is
  made, so it does not need to be a hash map. For the nodes and credentials it is now a
  sorted slice of key and `held` (40 B a binding, binary search), where a Go map slot costs
  about twice that after the control bytes and the spare slots. `layered.base` is a small
  `store` interface with a map and a sorted-slice implementation; the fold of the sorted one
  is a merge. `layered`, `layer`, `getString` stay the one mechanism (no second map type).

Results (`BenchmarkRestoreV2_100k`, store=file, `-count=3`, 2026-12-03): 16.60 MB to 15.42 MB
in every mode. ns/op in the full mode is unchanged within noise (423 to 429 ms before, 423 to
461 ms after); the marked mode rebuilds the first snapshot with a sort and is a few ms slower.
Wire and disk formats and every consensus result are unchanged (`TestSnapshotIncremental`
checks the incremental snapshot against a full rebuild after every entry).

Not met: 10 MB. Still open as the slab-state issue, with the plan above.

**Fourth pass, steps 1 and 2 (2026-12-03, issues 488 and 485).** Asked: the plan above, in
three steps. (1) A binding names its person by key and generation, not by pointer. (2) `who`,
`peers` and `creds` become `layered` maps the snapshot shares, copy on write. (3) Fixed-size
slab records with one key table. Keep the wire and disk formats, the 32 B hashes, and the
checkpoint bytes. Issue 485 asks for under 12 MB at 100,000 entries.

Decided: steps 1 and 2 land together, because neither works alone (a shared map of
pointers still sees the state's writes). Step 3 is its own follow-up issue.

Built (`src/p2p/layered.go`, `snapshot.go`, `checkpoint.go`):

- `layered` gets writers: `set` copies `top` first when the last snapshot holds it
  (`shared`), and `share` hands the snapshot the same `top` and base, folding `top` into a
  new base once it outgrows `max(64, √base)`. The old `next`, `layer` and `layerSorted`
  builders and the `dirty` set are gone: one path builds every snapshot.
- The state's maps hold values, not pointers: `who` is `layered[string, principal]`, `peers`
  and `creds` are `layered[..., binding]`, all on sorted-slice bases. A `binding` holds the
  person's key (the same interned string) and its `gen`. A principal replaced under its key
  (a re-admit) moves to `old`, by `gen`, where only its old bindings still find it.
- `held`, `view`, `peer0`, `cred0` and `extra` are gone. A `Grant` is built when it is read
  (`Snapshot.grant`), from the binding and its principal, and allocates nothing.
- `Authorize` and `AuthorizeCredential` do not build a `Grant`: `allows` reads the roles,
  the live flags and the expiry straight off the two records, cheap checks first.
- The checkpoint encoder walks the same maps in the same order (`inOrder`) and numbers the
  principals by first sight, so its bytes are unchanged. The decoder builds the sorted bases
  directly (keys must arrive in order, or it refuses), reads keys without a second copy
  (`raw`), and shares one interned string between a person and the bindings that name it.

Results (`BenchmarkRestoreV2_100k`, M4 Pro, `-count=3`, same machine before and after,
2026-12-03):

| mode | before | after |
|---|---|---|
| retained, store=file, full and marked | 15.42 MB | 11.42 MB |
| retained, store=file, checkpoint | 15.41 MB | 11.03 MB |
| retained, store=mem | 37.40 MB | 33.41 MB |
| restore checkpoint, store=file | 32 to 36 ms, 293k allocs | 14 to 16 ms, 24k allocs |
| restore full, store=file | 381 to 444 ms, 172k allocs | 351 to 416 ms, 53k allocs |
| encode-state | 28 to 32 ms, 73k allocs | 23 to 24 ms, 261 allocs |
| checkpoint size | 5,804,390 B | 5,804,390 B, same bytes |

Costs: `Authorize` at 100,000 entries is two binary searches (the binding, then its person)
where it was one: 82 ns before, 106 to 129 ns after, still 0 allocs. An append after a
snapshot copies the small `top` (12.4 KB to 34.6 KB an append). A full replay allocates
more in passing (25.3 MB to 44.6 MB), from the folds; none of it is retained.

Proof: the state encoding and every `Lookup` and `Credential` of four random 2,500-entry logs
hash the same on main and on this branch. `TestCheckpointBytesPinned` (new) keeps that
in the suite: it pins the SHA-256 of the checkpoint of a fixed log
(`src/p2p/testdata/checkpoint-pinned.v2`, every kind that changes the state), and the
same test passes on main's code unchanged. `TestSnapshotIncremental` keeps every snapshot
and checks at the end that none changed after later writes. `FuzzDecodeState` (new) checks
that a decoded checkpoint encodes back to the same bytes.

Met: issue 485 (under 12 MB). Not met: 10 MB. The last 1 to 1.4 MB is step 3, the
slab records with one key table, open as its own issue.

## Signed checkpoint entry (2026-12-03, issue 405)

Asked: a node with no marker of its own (a new member, a wiped disk) still replays and
verifies the whole log. Let the log carry a signed commitment to the state, so such a node
can start from the state and verify only the tail.

Found: the checkpoint file (issue 274) is bound by a node-local MAC, so it helps only the
node that wrote it. A log entry is signed and chained, so every node can check it. A
delegated admin's rights depend on state, so only the CA key can be proven without state.

Decided:
- New entry kind `KindCheckpoint` (11). F0 is the SHA-256 of the checkpoint body. Its prev
  is the head of the N entries before it, so N is the entry's own index.
- It is trusted only when `l.ca` signed it. A delegate's checkpoint is applied as a plain
  entry and never used to start.
- The entries before it must form a hash chain (each Prev equals the hash of the one
  before). The signature then covers the whole prefix by hash.
- The node keeps the signed body in `signed-checkpoint`, with no MAC: the entry signature
  binds it. A missing, cut, changed or mismatched file means a full apply.
- One type: the same `Checkpoint` and `decodeState` as issue 274. `SignedNext`, `OnSigned`
  and `CheckpointDraft` are the only new surface.

Built: `startSigned` in `src/p2p/snapshot.go`, `signedFile` read and write in
`src/p2p/authority/marker.go`, wired in `group.go`. Tests: `TestSignedCheckpoint*` and
`TestOnSigned` in `src/p2p`, `TestSignedCheckpointRestart` in `authority` (restart with no
marker starts from N; a changed or cut file falls back to a full apply).

Not covered (issue 274 stays open for it): who issues the CA-signed checkpoint on a
schedule (the CA key is usually offline; the node's write key is a delegate), and carrying
the signed body inside a leader-installed snapshot.

## Signed checkpoint: schedule and snapshot carry (2026-12-03, issues 425 and 426)

Asked: (425) nothing issued the CA-signed `KindCheckpoint` entry; (426) a node that gets its
log from a leader-installed snapshot did not receive the signed body, so it replayed in full.

Found: the group's leader loop (`Group.run`, a `tick.Until` every heartbeat) already issues
the certificate renewal with a held key, so the schedule belongs there, not in a new
scheduler. The CA key is usually offline and a node's write key is a delegate, so only a
process that holds the CA key can issue one. The snapshot is the log's framed entries and
nothing else; the signed body lived only in the `signed-checkpoint` file of the node that
appended the entry.

Decided and built:
- `LogV2.CheckpointAge` is the entries taken since the last CA-signed checkpoint entry (all of
  them when none is known: a log started from a marker or a state checkpoint knows no earlier
  one, so its leader issues one extra checkpoint after such a start).
- `Group.Checkpoints(caKey, every)` makes the leader append one when the age reaches `every`;
  `Group.Checkpoint(caKey, timeout)` is the one-shot an admin command holding the CA key
  calls. Both are `CheckpointDraft` plus `Group.Add`. A fork is retried on the next tick.
- The snapshot keeps its entries as they were and carries the signed body after them: body,
  its length as a u32, the tag `ahSignedCP1`. A snapshot without the tag reads as before.
  `FSM.Snapshot` reads the body from the signed file; `FSM.Restore` strips it, hands it to
  `SignedNext`, and keeps the file only when the log did start from it. The trailer holds no
  trust: the CA's entry and the hash chain bind the body, as for the file.
- No `ahto` command calls `Checkpoint` yet; that wiring is a follow-up.

Tests: `TestCheckpointSchedule` (no checkpoint before the interval, one at it, none again
with no entries, none with the schedule off), `TestSnapshotCarriesSignedCheckpoint` (a
follower installs the snapshot, starts from the state, keeps the file; a plain snapshot still
splits as before). `TestSignedCheckpointRestart` now takes its snapshot with no signed file,
since a carried body would otherwise hide the file fallback it tests.

## Signed checkpoint: the admin command (2026-12-03, issue 443)

Asked: wire `Group.Checkpoint` to a CA-key admin command, `ahto p2p ca checkpoint`, and a
CA-holder run mode that sets the schedule (issue 274 follow-up).

Found: the CA key is on the admin machine, and the signature must be made where the key is.
The CLI already reaches the running gateway over loopback as the owner (`openGateway`,
`ownerSession`, `callProto`), and `p2p.LoadKey` with `CAKeyPath` already loads the key. The
group already has the one-shot and the schedule (`Group.Checkpoint`, `Group.Checkpoints`).

Decided and built:
- Setting `authority.checkpoint_every` runs the node as the CA holder. `authorityMember`
  loads the CA key (`caHolder` in `cli/identity.go`), checks it against the config's `ca`,
  and calls `Group.Checkpoints`. If the config names no `ca`, the log learns it from the key,
  so it counts the checkpoints it signs.
- New admin RPC `CheckpointLog` (`POST /v1/identity/checkpoint`). The service holds a
  `Checkpointer` and the CA signer; a node without them answers FailedPrecondition. It retries
  a fork or gap three times, then answers Unavailable. Admin only, as every write.
- `ahto p2p ca checkpoint` posts to it and prints the log length.
- The API catalog grows by one (139).

Tests: `TestCheckpointLog` (`src/identity`), `TestP2PCACheckpoint` (`cli`: refused without the
key; with it, the log grows by one and its checkpoint age is zero).

Not covered: a flow where the CA key stays on a machine apart from every gateway (sign a
draft offline, submit it); the python, rust and ts SDKs, which need the BSR to regenerate.

## A guardian-quorum CA rekey (2026-12-03, issue 441)

Status: design only. No Go code changes with this section.

### Asked

The log sets the network CA in the genesis entry only (`src/p2p/snapshot.go:733`,
`src/p2p/members.go:429` for v1). No later kind replaces it. The kinds list above names a
`rekey` kind and "Recovery" says compromise recovery re-signs what the old key made, but no
such kind exists. If the CA key is lost or leaked, the network has no way forward.
Decide between (A) a quorum entry that installs a new CA and (B) "recovery means a new
network", and write the chosen design.

### Found (read 2026-12-03, origin/main ae1d136d)

- No CA replacement code exists. `KindGenesis` is the only kind that writes `state.ca`
  (`snapshot.go:733`). The kind table stops at `KindAttestation` = 24 (`logv2.go:64`).
  `atlas/specs/LogV2.carekey.cfg` already records the gap as the property
  `CompromisedCAReplaced`, expected violated (`LogV2.tla`, last property).
- The quorum machinery to extend is built. `KindGuardians` and `KindRehearsal` open a request
  (`quorum.go:265`), `KindQuorumSign` carries one guardian signature (`quorum.go:329`), and
  `complete` decides when k signed (`quorum.go:385`). The log checks every rule at apply, so
  a replay decides alike. The admin RPCs (`SetGuardians`, `SignQuorumRequest`,
  `identity/guardians.go:59`, `:171`) and `ahto p2p guardian sign` already move a request
  from open to applied. Rehearsal and `RecoveryReady` (`quorum.go:175`) already prove the
  guardians can sign.
- The CA is used as a fixed pin in four places that a rekey must change:
  the delegate check (`snapshot.go:763`), the checkpoint signer test
  (`snapshot.go:1320`, `:1350`, `:1575`, all `bytes.Equal(e.Signer, l.ca)`),
  `decodeState` (`checkpoint.go:316`, a state whose CA differs from the pin is dropped),
  and the invite and join path, which pins the genesis CA and the genesis hash
  (`cli/p2p_invite.go:133`, `:313`).
- An unknown critical kind is refused by apply (`snapshot.go:711`, `errCritical`), and
  `take` removes the entry (`snapshot.go:1337`). The Raft FSM returns that error and
  moves on (`authority/fsm.go:25`). The refusal is only for that entry: the node keeps its
  head and keeps appending. A node does not stop on it. A log whose `KindMinReader` is above
  `ReaderVersion` sets `blocked` (`snapshot.go:633`), and `blocked` only makes the node
  authorize nothing (`snapshot.go:289`, `:295`, `:306`). It does not stop appends: `apply`
  never reads it (`snapshot.go:701` is the only reader gate in `apply`, and it covers wide
  entries). Nothing exchanges reader versions between nodes: `KindMinReader` (`snapshot.go:869`)
  is the only place the minimum reader is recorded, in the log itself. Wide keys already use
  this gate (`snapshot.go:701`, `mldsaReader`, `logv2.go:95`).
- The hole this leaves: a node below the minimum reader refuses the rekey entry and stays at
  the entry before it. With a leaked old CA key, an attacker can hand that node a different
  entry at the same index, signed by the old CA. `append` takes it (`snapshot.go:1280`
  through `take`, `:1337`), because the node still sees the old CA as admin. That node
  forks. The design below closes it with a fence.
- v1 to v2 migration needs the old CA to sign a certificate (RFC 0014, "v1 to v2"). Option B
  cannot carry people over with a lost or leaked CA key, because that key is what signs the
  successor.

### Recommendation: option A

Rotate the CA by guardian quorum. Reasons:

1. The guardian set exists to authorize exactly this event; the code to open, sign, expire
   and complete a quorum request is built and tested (`quorum.go:265` to `:382`). A rekey is a
   third quorum kind, not a new protocol.
2. Option B throws away every person, credential, grant, workload and the fingerprint every
   joined node pinned (`cli/p2p_invite.go:243`), and cannot use the v1 to v2 certificate
   without the old key. For a lost key that is a re-enrolment of the whole network.
3. The window in `LogV2.carekey.cfg` is a known, modelled gap, and the RFC already promises
   the entry. Documenting B would reverse the RFC instead of finishing it.
4. B stays available as the last resort when the guardians are lost too (a new genesis, as
   `ahto p2p ca init` does today). This design adds no tooling for it beyond what exists.

### Entry format

New kinds, both critical and both gated by reader version 4:

- `KindRekey` = 25 opens the request. F0 = the new CA key in the tagged form `KeyV2` writes
  (`fieldCount` 1, plus the optional actor and note). The entry expires: `Expires` is after
  `Time` and at most `MaxQuorumAge` (7 days) after it, as for the other quorum kinds. It
  changes no state by itself. One `Quorum` type serves it, with `Kind = KindRekey` and `Keys`
  holding the one tagged key (`K` is unused), so there is one struct and one expiry rule for
  all three kinds. `Quorum` also gets one field for the proof below.
- `KindRekeyProof` = 26 carries the proof of possession: F0 = the request id, F1 = the new
  key's signature. A signature of ML-DSA-65 is 3309 bytes, so the entry is a wide entry and
  the existing wide path (`e.wide`, `snapshot.go:701`) applies to it.

Neither kind may carry `FlagNonCritical`: `apply` refuses both when the flag is set (see
the fence, rule 3 below), so an old reader cannot skip one and keep appending while a new
node applies it.

The signed payload gets a third tag, `ahto-rkc`, with the layout of `Payload`
(`quorum.go:186`): tag, version, request id (the hash of the opening entry), expiry, network
length and name, then a u16 key length and the new key. The key length is u16, not u8: an
ML-DSA-65 key with its tag is 1953 bytes. The tag differs from every other tag, so a
signature of one request counts for no other.

Two kinds of signature, over the same payload:

- k guardians of the set in force sign it, as `KindQuorumSign` carries today (Ed25519, a 32
  byte key). `signQuorum` (`quorum.go:329`) takes only that key and is not changed for this.
  `KindQuorumSign` on a rekey request is the guardians' path and nothing else.
- The new CA key signs the payload in a `KindRekeyProof` entry. This is the proof of
  possession. It is not squeezed into `signQuorum`, whose guardian key is 32 bytes. The log
  verifies it with `VerifyKey` (`logv2.go:365`) over the SHA-256 of the payload, the same
  verifier that checks entry signatures (`logv2.go:356`) and device-key sign-in, so P-256 and
  ML-DSA-65 work and there is no second verifier. The payload binds the network, the request
  id and the expiry, so the proof cannot be replayed on another network, request or time.
  One proof per request, and none after the request expires.

The new key must differ from the CA in force and from every earlier CA. The state keeps the
list of CAs it has had (`s.cas`, genesis first) and `apply` refuses a `KindRekey` whose key
is in it, so a rotation cannot return to a key that leaked.

One open rekey at most, in its own slot outside `maxOpen` (`quorum.go:295`, `:56`):

- A leaked CA can open requests, and `maxOpen` = 8 requests for 7 days could crowd out the
  guardians. A rekey does not count against `maxOpen`, and there is only one slot for it.
- A `KindRekey` opened while one is open and unexpired is refused, unless a guardian of the
  set in force authored it and the open one was opened by an admin. Then it replaces the open
  one at once, with its signatures and proof dropped. So the CA can hold the slot for no
  longer than it takes a guardian to write one entry, and it cannot take the slot back.
- A guardian-opened rekey cannot be cancelled by an admin. `KindQuorumCancel` (kind 22, an
  admin entry, `quorum.go:315`) names a request by id; `apply` refuses it when the request
  is a rekey that a guardian opened. A leaked CA could otherwise cancel the guardians'
  request every time they open one. Only the guardian set ends it: it completes, it expires
  (7 days), or a guardian-authored rekey replaces it under the next rule. An admin may still
  cancel a rekey an admin opened. `CancelQuorumRequest` (`identity/guardians.go:222`) and
  `ahto p2p guardian cancel` return the apply error for a guardian-opened rekey.
- One guardian cannot keep replacing another's rekey. A guardian-opened rekey is replaced by
  another guardian-authored one, but each guardian key may open at most one rekey in the
  period between two completed rotations. The state keeps the set of guardian keys that have
  opened one (cleared when a rekey completes, carried in the checkpoint). With n guardians
  and threshold k, a set that can recover has at least k honest guardians, and k is more
  than n/2, so the dishonest ones spend their one open each and the honest ones hold the last
  open. The
  total number of replacements is bounded by n, so the guardians cannot be kept from a
  completed request by replacement alone.
  This bound costs liveness only. A guardian whose own request expires after 7 days cannot
  open another until a rotation completes. Starvation is not possible: guardian sets need
  n/2 < k (`src/p2p/quorum.go:104`), so dishonest opens number at most n-k, fewer than the
  honest k. An entry that would be a second open by the same
  guardian is refused, and a rekey opened by an admin does not use this set.

### Who signs the entries

The apply check at `snapshot.go:704` lets the CA or a delegate author entries, plus the
genesis and the epoch kind. If the CA is lost, delegates may remain; if it is leaked, an
attacker may hold it. Neither case must decide the outcome, so the quorum decides. The
exceptions to that line, for a rekey request only:

- A `KindRekey` entry is authored by an admin or by a guardian of the set in force.
- A `KindQuorumSign` entry on a rekey request is authored by an admin or by the guardian
  whose key it carries.
- A `KindRekeyProof` entry is authored by an admin, by a guardian, or by the new CA key.

All checks read state (`s.guardians`, the open request), so a replay decides alike. This
lets a network recover when the CA and every delegate are gone and only the guardians act.
A leaked CA key can still open a request, but it cannot complete one: completion needs k
guardian signatures, which the leaked key cannot make, a guardian replaces its request, and
the CA can neither cancel nor replace a guardian's.
The existing per-epoch guardian lock and rule that a guardian rebuilds the digest itself
(RFC 0014, "Recovery") apply unchanged.

`ahto p2p ca rekey` reuses the guardian flow and its code. It opens the request through the
same `propose` path the guardian change uses (`identity/guardians.go:246`). Each guardian then
runs `ahto p2p guardian sign` (`cli/p2p_guardian.go:275`), which reads the request's payload,
checks it names that request (`:339` to `:344`) and signs it (`:366`), and the same RPC
`SignQuorumRequest` (`identity/guardians.go:171`) submits it. `ca rekey --prove KEYFILE`
signs the payload with the new key and submits the proof. No second sign command is added.

### How apply decides, so a mixed-version group cannot fork

Rule: the entry kind is gated by reader version, as the wide keys are, and a node that cannot
read the log stops appending.

1. `ReaderVersion` becomes 4 and `rekeyReader = 4` joins `mldsaReader` (`logv2.go:85`,
   `:95`). `apply` refuses `KindRekey` and `KindRekeyProof` unless `s.minReader >=
   rekeyReader`, with the same error shape as `snapshot.go:701`. `VerifyVersion` goes from 1
   to 2 (`logv2.go:92`), so a verified marker from before is ignored once.
2. The rekey can only open after a `KindMinReader` entry raising the minimum reader to 4 is
   in the log (`snapshot.go:869`: `s.minReader = max(s.minReader, e.Arg)`). Nodes do not
   exchange reader versions, so the tool cannot ask peers; the log is the only record, and
   `apply` is the only guard. `ahto p2p ca rekey` reads the snapshot's `minReader` and says
   "write KindMinReader 4 first" when it is below 4, which saves a refused entry. Writing it
   is admin-only, so it is done at upgrade time, not at the incident: with no admin left it
   cannot be written, and then only a new network (option B) remains.
3. The fence, and why there is no `halted` flag. A node below the minimum reader refuses
   every further append and serves no authority until it is upgraded:
   - In `state.apply` (`snapshot.go:701` region, before the signer check at `:704`), refuse
     with a new `errStale` when `s.minReader > readerVersion`. This covers append, replay and
     a checkpoint load alike, and is durable, because `minReader` is in the state the
     checkpoint carries. The `KindMinReader` entry itself still applies, since the test reads
     the state before it.
   - `apply` refuses a `KindMinReader` whose argument is above `maxReader`, the newest
     version the code names (4 in this change). Without that, a leaked CA could write
     `KindMinReader` 99 and fence every node, guardians included. `maxReader` rises only in
     the release that reads the new version, and rule 6 applies to that release too.
     A release that raises `maxReader` must follow rule 6: every node runs the new reader
     before the higher `KindMinReader` is written, or nodes still on the older `maxReader`
     refuse the entry and fork.
   - `Snapshot.blocked` (`snapshot.go:633`) is set by the same test, so the node authorizes
     nothing.
   - `readerVersion` is a field of the log that defaults to `ReaderVersion`, so a test can
     build a node that reads as version 3 (test 5).
   - Decided: no in-memory `halted` flag. A `halted` flag was considered, set when `take`
     (`snapshot.go:1337`) met an unknown critical kind. It lets a leaked CA stop every node:
     an admin-signed entry of kind 99 passes the signer check at `:704`, reaches
     `errCritical` (`:711`), and the Raft FSM re-applies it on restart
     (`authority/fsm.go:25`), so the halt would be permanent and would block the guardians'
     recovery rekey. The durable `minReader` gate does the same job without that lever:
     only a version the code names can set it, an unknown kind sets nothing, and a node on
     the new code knows kinds 25 and 26. The alternative, halting only for kinds a known
     newer reader defines (gated by `KindMinReader`), would add a second table to keep in
     step with the gate for no gain. An unknown critical kind stays what it is today: that
     one entry is refused, the node keeps its head and keeps appending.
   - `apply` refuses `KindRekey` and `KindRekeyProof` when `FlagNonCritical` is set. The
     unknown-kind path (`snapshot.go:708`, the `FlagNonCritical` branch that returns nil
     before the `errCritical` return at `:711`) lets a reader that does not know a kind skip
     an entry that carries the flag, and keep appending. A new node would apply the same entry
     as a rekey, so the two would hold different states at the same index: a fork. The flag
     is never legal on these two kinds.
4. What protects whom, said plainly. For an old node, safety rests on `errCritical` (it
   refuses the rekey entry and never applies a different CA) plus this fence (it appends
   nothing after that, so an old-CA entry at the open-rekey index is refused, not taken). The
   reader gate in rule 1 protects new nodes: it makes a rekey impossible before `minReader`
   is 4, so no new node applies a rekey that an old node would read differently. Neither half
   alone is enough: without the fence a leaked old CA forks an old node; without the gate a
   rekey could land while old nodes still authorize.
5. A node on the new code decides every rekey from log content alone: the entry's time, the
   request, the signers and `minReader`. No wall clock, no config, no peer state enters
   apply, so every new voter reaches the same state at the same index.
6. Rollout. Shipped reader-3 nodes have no fence and no `halted` flag. Their code only sets
   `blocked` (`snapshot.go:633`) when `KindMinReader` is above 3. So every node must run the
   code that has the fence (the release with `ReaderVersion` 4) before `KindMinReader` 4 is
   written. The order is: upgrade every voter and node, write `KindMinReader` 4, then rekey
   when needed. Writing `KindMinReader` 4 is the explicit moment old nodes stop. A node left
   on reader 3 after that is blocked, so it authorizes nothing, and it refuses the rekey entry
   with `errCritical`. It still appends: a shipped binary cannot be given the fence. A leaked
   old CA can therefore hand it a different entry at the rekey index and fork it. That node
   serves no one, but it must be upgraded or removed before it is trusted again.

### What a completed rekey does

The k-th guardian signature, once the new key has signed too, applies it at the index `r` of
that `KindQuorumSign` entry:

- `s.ca` becomes the new key, and the old one stays in `s.cas`. The state also keeps the
  genesis CA as `s.genesisCA`, because the pin a node was configured with is the genesis key
  (`checkpoint.go:316`, `cli/p2p_invite.go:312`) and the fingerprint is the genesis hash, so
  neither changes and no joined node is re-pinned. `decodeState` compares the pin to
  `genesisCA`, and the checkpoint signer tests (`snapshot.go:1320`, `:1350`, `:1575`) compare
  with `s.ca`, not `l.ca`. `LogV2.ca` stays the pin from config.
- The checkpoint encoding (`checkpoint.go:146` writes `s.ca`) carries these new fields: the
  genesis CA, the list of earlier CAs, the rekey index `r` and the current CA, and the open
  rekey with its proof flag. Without them `decodeState` (`checkpoint.go:311`) could not tell
  a rotated state from a pin mismatch, and the session check could not read `r`. A checkpoint
  format version goes with it, so an old reader drops it, as the wide-key reader gate does.
- The old CA stops being an admin from entry `r + 1` on: `s.admins[oldCA].set(r, false)`. The
  new CA becomes an admin the same way (`snapshot.go:734`, `:769`).
- Every delegation ends at `r`. A leaked CA may have delegated keys the network does not
  know about, so none is trusted. The new CA re-delegates the honest ones
  (`ahto p2p ca rekey --redelegate` lists the keys that were admins and writes the delegate
  entries once the new CA key is in hand).
- Every open quorum request is voided, as a guardian change does (`quorum.go:374`), and the
  last rehearsal is kept (the guardians did not change).
- Every session made before `r` is ended, as "Recovery" says compromise recovery must. The
  snapshot carries the rekey index and a session older than it fails the session check.
- `s.certStale` is not set: the guardians, and so the epoch certificate, are unchanged.

### Entries signed by the old CA after the rotation index

Refused. `s.admins[oldCA].at(i)` is false for every `i > r` (`members.go:391`; `set` at `members.go:403`), so `apply`
fails at `snapshot.go:704` with "the signer is not the CA or a key it delegated". This
holds on a live append and on a replay alike, so a node that was offline during the rekey
gets the same answer. The fork classification already reads each branch's own admin timeline
(`append`, `snapshot.go:1280`, and #453), so an old-CA entry competing for an index
after `r` is `ErrBadEntry`, not `ErrFork`: its signer was not an admin at that index. An old
branch that kept the old CA before `r` is still a fork at those indices, as today.

Entries the old CA signed at or before `r` stay valid. The log cannot tell which of them a
leaked key made. The guardians can name the start of the compromise in the note of the
rekey request (free text, 200 bytes, `MaxNote`), and `ahto p2p ca rekey` prints every entry
after the note's time that the old CA or a delegate signed, so the new CA revokes or
accepts each by hand. Automatic retroactive removal is not part of this design: it would
let a replay change the meaning of entries already applied.

### TLA+ property in LogV2.tla

`LogV2.tla` (RFC 0036, "the v2 log") needs these changes:

- An entry kind `rekey` in `Entries`, with the new key as `subj`.
- A variable `ca[n]` per node, the CA in force (start `CA`).
- A boolean `quorum`, set by an action that stands for the completed request (k guardian
  signatures and the new key's proof). `GuardianQuorum.tla` stays the model of the quorum
  protocol itself. `Rekey(n, newCA)` fires only when `quorum` is set and `newCA` is not in
  the nodes' history of CAs.
- In `Rekey`, a `SetAdmin` loop: it flips the old CA's admin flag at the entry index, flips
  the new CA on, and loops over every delegate key to flip each off (`fl` per delegate),
  which is "ends every delegation". The existing `SetAdmin` action flips one key, so the
  loop is the new part.
- `Compromise` sets a flag `leaked` on the key in force.
- `OldCAFenced`: for every node and every index `i` after a rekey at index `r`, no entry in
  the log is signed by a key that was the CA before `r` (and is not the CA now), and no entry
  is signed by a delegate delegated before `r`.
- `RekeyNeedsQuorum`: a rekey entry in a log implies the quorum flag was set before it.
- `RekeyConverges`, a two-node property: for every pair of nodes `m` and `n` whose logs have
  a common prefix of length `p` that includes a rekey entry, if both then hold the same next
  entries (the same sequence from index `p` on), then `ca[m] = ca[n]` and `fl[m] = fl[n]`
  for every key. It is the determinism the mixed-version rule relies on.
- `CompromisedCAReplaced` changes meaning and moves to a passing config. In
  `LogV2.carekey.cfg`: a leaked CA with a guardian quorum is replaced, and the property
  `leaked => ca # CA \/ no quorum yet`. Keep a second cfg, `LogV2.rekeyearly.cfg`, with the
  fence removed (apply does not clear the old CA's admin flips), expecting `OldCAFenced`
  violated, so the property is shown to bite.
- `Cancel(q)` in `GuardianQuorum.tla` (the model of `cancelQuorum`) gets a guard: it does not
  apply to a rekey a guardian opened. The spec does not model a rekey request yet, so the
  build step must first add one before this guard can apply. The properties that follow stay as they are.
- `ClassifiedByIndex` and `ForkAlwaysIncident` stay as they are; the rekey adds no new
  classification, only a new flip.

### Tests that must fail before the fix

All in `src/p2p` unless named. Each runs against the unchanged code and fails, because the
kind does not exist (an unknown critical kind) or the CA stays fixed.

1. `TestRekeyQuorum`: open a rekey, k guardians sign and the new key signs; the snapshot's
   CA is the new key. Before: the open entry is `errCritical`.
2. `TestRekeyNeedsAll`: k minus one guardian signatures, or no proof from the new key, or a
   non-guardian signer: refused, state unchanged.
3. `TestRekeyFencesOldCA`: an entry signed by the old CA at index `r + 1`, and one signed by
   a prior delegate, are refused on append and on a full replay with the same error, and the
   same log loaded from a signed checkpoint gives the same state.
4. `TestRekeyGuardianAuthored`: with no admin key left, a guardian can open and sign a
   rekey; a stranger cannot.
5. `TestRekeyReaderGate`: apply refuses `KindRekey` while `minReader` is below 4; after
   `KindMinReader` 4 it is accepted. The old reader is a second `LogV2` built with
   `readerVersion` set to 3 and a kind table without kinds 25 and 26 (the two test hooks of
   the fence). It applies `KindMinReader` 4, so `blocked` is true. It then refuses the
   rekey entry with `errCritical` and keeps its head. The test then hands it an entry at that
   same index, signed by the old CA, validly: it must be refused with `errStale`, and the head
   and state must not change. Before the fence that entry is appended. A restart of the old
   reader from a checkpoint after `KindMinReader` 4 refuses it the same way. This models a
   node of the new code that reads as version 3. It does not model a shipped reader-3 binary:
   that binary has no fence and still appends, as rule 6 says.
6. `TestRekeyCheckpointAndPin`: a state checkpoint and a signed checkpoint taken after a
   rekey restore on a node whose config pins the genesis CA; the CA-signed checkpoint is
   signed by the new key and the old key's is not trusted (`decodeState`,
   `startSigned`, `snapshot.go:1575`).
7. `TestRekeyForkClass`: an old-CA entry at an index after `r` is `ErrBadEntry`, at an index
   before it `ErrFork`.
8. `TestRekeyVoidsSessions` in `src/identity`: a session made before `r` fails after it. It
   reads `r` from the snapshot, which `decodeState` restores from the checkpoint (see "What a
   completed rekey does"), and the test also loads the state from a checkpoint.
9. `TestRekeyCLI` in `cli`: `ahto p2p ca rekey` opens the request, `guardian sign` signs it,
   `ca rekey --prove` submits the proof, `ca checkpoint` then works with the new key.
10. `TestRekeyProof`: a proof by another key, over another network, another request id or an
    expired request is refused. P-256 and ML-DSA-65 new keys both verify, through
    `VerifyKey`. A new key equal to the CA in force or to an earlier CA is refused.
11. `TestRekeyOneOpen`: a CA-opened rekey holds the slot; a second CA-opened one is refused; a
    guardian-opened one replaces it and drops its signatures; the CA cannot replace the
    guardian's. An admin `KindQuorumCancel` naming a guardian-opened rekey is refused, and
    the request is still open; the same cancel naming an admin-opened rekey applies. A second
    guardian-opened rekey from the same guardian in one period is refused, and a rekey from a
    different guardian replaces it. With `maxOpen` guardian-change requests open, a guardian
    can still open a rekey. Before: the eighth request refuses it.
12. `TestRekeyNonCritical`: `KindRekey` and `KindRekeyProof` with `FlagNonCritical` set are
    refused by `apply`, on append and on replay. Before: an old reader's unknown-kind path
    skips the entry while a node that knows the kind applies it, and the two diverge.
13. `TestRekeyUnknownCriticalNoHalt`: with a leaked CA, an entry of unknown critical kind 99
    signed by the CA is refused with `errCritical`, the node keeps appending, and the
    guardians still open, sign and complete a rekey (also after a restart that replays the
    entry). `KindMinReader` 99 signed by the CA is refused. Against the unchanged
    code it fails because kinds 25 and 26 do not exist; it also guards against a `halted`
    flag, which kind 99 would set for good.
14. TLA+: `LogV2.carekey.cfg` passes with the new action; `LogV2.rekeyearly.cfg` fails with
    `OldCAFenced` violated.

Also verified, read 2026-12-03 on origin/main ae1d136d: #456 (`CheckNewGuardians`) has
merged, and `openQuorum` already uses it. #453 (fork classification by admin timeline in
`snapshot.go` and `members.go`) has merged (a214c1f3), and the cites above are read after
it. The build starts from that state. `VerifyVersion` is 1 on main, so this change takes it
to 2.

### Not covered

- Guardian set compromise at the same time as the CA: that is a guardian change
  (`KindGuardians`), which needs k honest guardians. With fewer, the path is a new network
  (option B), as today.
- Retroactive removal of entries the leaked key made before the rekey (see above).
- A `--from` index that would start distrust earlier than `r`.

### What was built (2026-12-03, issue 441)

Built: the log rule, the checkpoint fields, the audit names, the specs, the RPC, the CLI
(`ahto p2p ca rekey`, `--prove`, `--redelegate`) and the session void. Live run 2026-12-03
on loopback ports 18321 to 18330 only, never the shared gateway.

- `KindRekey` (25) and `KindRekeyProof` (26), `ReaderVersion` 4 (`rekeyReader`), `maxReader`.
  `apply` refuses both kinds below `minReader` 4 and with `FlagNonCritical`, and refuses
  `KindMinReader` above `maxReader`. A node that reads less than `minReader` refuses every
  append with `errStale`. There is no `halted` flag.
- `stepRekey` fences every admin off at the rekey index and sets the new CA. A key the log
  has had as CA is refused. An admin cannot cancel a guardian-opened rekey. A guardian key
  opens one rekey per rotation. All of it is decided from log content alone.
- The checkpoint carries the CA in force, the earlier CAs, the rekey index and the open
  rekey. `LogV2.ca` stays the genesis pin. `VerifyVersion` is 2.
- Audit names `ca.rekey` and `ca.rekey_proof` (`src/identity/audit.go`).
- Tests in `src/p2p/rekey_test.go`: `TestRekeyQuorum`, `TestRekeyNeedsAll`,
  `TestRekeyGuardianAuthored`, `TestRekeyOneOpen`, `TestRekeyNonCritical`,
  `TestRekeyReaderGate`, `TestRekeyCheckpointAndPin`, `TestRekeyProof`, `TestRekeyForkClass`
  and `TestRekeyUnknownCriticalNoHalt`.
- Specs: `LogV2.tla` has `rekey` entries, `ca[n]`, `quorum`, `Rekey(n,newCA)`, `leaked` and
  the invariants `OldCAFenced`, `RekeyNeedsQuorum` and `RekeyConverges`. `LogV2.carekey.cfg`
  passes and `LogV2.rekeyearly.cfg` expects `OldCAFenced` violated. `GuardianQuorum.tla`
  models the rekey request and the Cancel guard, with `GuardianQuorum.admincancel.cfg`
  expecting `AdminCannotCancelRekey` violated. `scripts/spec-check.sh` also reads a violated
  action property. All 28 spec runs pass (2026-12-03).

Deviations and edges, decided while building:

- `maxField` goes from 2048 to 4096, so a P-256 or ML-DSA-65 proof fits in an entry.
- A guardian-signed entry that competes with another is classified `ErrBadEntry`, not
  `ErrFork`, because the code classifies by admin timelines only. The spec models this.
- The spec's `quorum` names the key the quorum agreed on (or none), not a bare flag, so
  `RekeyConverges` is meaningful. A rekey in the spec may take the slot past `MaxLen`.

Second half (RPC, CLI, session void), same issue:

- One RPC, `RekeyCA` (`identity.v1`), reusing the quorum flow: status, open, cancel, prove and
  redelegate are fields of one request. It uses the guardian code paths (`openReq`,
  `SignQuorumRequest`, `CancelQuorumRequest`) and the offline-signing path that the
  checkpoint already had. `SignCheckpoint` and `CommitCheckpoint` became `SignOffline` and
  `Group.CommitSigned`, for the kinds in `OfflineKinds` (checkpoint, delegate, rekey proof);
  `CheckpointUnsigned` is folded into `Unsigned(signer, draft)`, which builds the body of any
  offline kind. The CLI `describeQuorum` takes the kind names from one table in `p2p`
  (`QuorumKindName`, over `quorumKinds`), with one block for the rekey's own detail, and the
  service `apiKinds` is a table too.
- `Snapshot.Rotation()` returns the CA in force, the entry index and time of the rekey, the
  minimum reader and the fence. `Quorum.CheckKeys` is the one key check; `SignQuorum` calls it.
- The rekey opens only after `minReader` is 4. The service's `openRekey` (`src/identity`)
  writes the `KindMinReader` entry itself when it is lower, on an admin's open; the CLI does
  not write it. A guardian cannot write that kind, so a guardian's open needs an admin's first
  open (or a `KindMinReader` write) to have come first, at upgrade time.
- Session void: `Service.session()` refuses any session created at or before the rekey
  entry's time (unix seconds), as Unauthenticated. The CLI waits one second after the rekey
  completes so a new sign-in is later than the entry. Admin identity grants survive a rekey,
  so an admin signs in again by one-time code.
- After the rekey the new CA signs delegates offline: `--redelegate` takes the signed
  delegate entries through the `signed` field of the request. The old admin keys are fenced
  and listed by the CLI.
- Bug found while building: `Quorum.Payload` tagged a rekey payload with the guardians tag,
  so `ParseQuorum` refused it ("not a quorum payload: label"). It now uses the rekey tag.
- Guardian open path (hold 1 of the review, 2026-12-03). The gateway checks the guardians'
  own proofs, not an admin session, for `RekeyCA` with `signer` and `signature` set
  (`rekeyByKey`, a sessionless predicate in `Authorize` that reads the log). A guardian drafts
  (`signer` set), signs offline with its own key and submits the signed entry; the new key
  proves itself the same way. `Group.CommitSigned` takes only the listed kinds
  (`OfflineKinds`: checkpoint, delegate, rekey proof, rekey, quorum sign). The admin open and
  the delegation stay admin-session only. `RekeyCA` and `CheckpointLog` are in `adminRead`, so a
  non-admin session is refused for draft and status. Over HTTP the gateway hands `Authorize` a
  dynamic message, so `rekeyRequest` converts it before reading. An admin cannot cancel a
  guardian-opened rekey (`TestRekeyByGuardians`); a guardian may replace another's open.
  The CLI: `ahto p2p ca rekey --guardian-key FILE --new-key FILE` opens, `--guardian-key FILE`
  alone signs, `--new-key FILE --prove` proves, all with no admin session.
- Members the leaked CA admitted before the rekey stay in the log: the rekey fences the old
  CA's later entries and delegations, not the earlier members. The existing revoke removes
  them, one by one.
- Tests added for the holds: `TestRekeyByGuardians`, `TestRekeyAdminGate`,
  `TestAuthorizeOldSessionAfterRekey` (`src/identity`; it fails with the `session()` call in
  `Authorize` reverted: the old session is accepted), `TestRekeyPayloadRoundTrip`
  (`src/p2p`; fails with the guardians tag) and the guardian flow at the end of `TestRekeyCLI`.
- Tests: `TestRekeyRotation` (`src/p2p`), `TestRekeyCA`, `TestRekeyCancel`,
  `TestRekeyRedelegate`, `TestRekeyVoidsSessions` (`src/identity`; the last fails without the
  `session()` check: got nil, want Unauthenticated) and `TestRekeyCLI` (`cli`: flag errors,
  status, open, guardian list and sign, `--prove`, rotation, `--redelegate`, wrong key).
- Live run, guardian path (2026-12-03, loopback port 18326, isolated dirs, never the shared
  gateway): 3 of 4 guardians; an admin's first open wrote minimum reader 4; guardian one then
  opened its own rekey (replacing it) with `--guardian-key`; an admin's cancel was refused
  ("a guardian opened this rekey; only the guardians' set ends it"); guardians one, two and
  three signed (3 of 3); the new key's `--prove` changed the CA (rekeyed at entry 18). No
  admin session was used after the first open. Open files under the user data directory: 0.
- Live run, admin path: a 3 of 4 guardian set, rekey opened by an admin (0 of 3), signed by three
  guardians, `--prove` printed "ca in force ... (rekeyed at entry 17)"; the old session
  went from 200 to 401 "sign in first"; the old admin key was refused a write; after
  `--redelegate` a new admin session and write worked. Open files under the user data
  directory: 0.
- Live run, three nodes (2026-12-03; issue 539; `mise run rekey:live`, `scripts/rekey-live.sh`):
  three real gateways on loopback formed one authority group (voters a, b and c, each with its
  own home and data dirs). A 3 of 4 guardian set was made, an admin on node a wrote an invite
  (nodes b and c showed it), node a opened the rekey, the three guardians signed with no
  session, node c was killed while the rekey was open, and `--prove` changed the CA (rekeyed at
  entry 20). Result: on nodes a, b and c the same CA at the same entry 20 and 23 entries; the
  old sessions on a, b and c all got 401; node a's old admin key signed in but its write was
  refused with a 400 ("the membership log refused the entry"), and on node b, which does not
  lead the log, the same write was a 503 ("this node may not lead it"; node c is down at that
  point by design, so it is not asked); after `--redelegate` the admin wrote
  again and node b and, after its restart, node c held the same two invites; node c came back
  from the stopped state to the same CA and entry. A guardian-signed entry dated ten minutes
  ahead was refused with a 400 on nodes a, b and c ("time ... is past now and 5m0s") and left each log
  as it was. After stopping the nodes, no listener on the test ports remained and the work
  dir (a `mktemp -d` dir; `REKEY_KEEP=1` keeps it and the nodes) was gone. The status and
  message checks were made exact after a review; a wrong expected status fails the run at that
  check (shown on 2026-12-03 by expecting 401 for the 400 and getting FAIL). Not proven live: the passkey path and a node on another machine
  (all three share one clock, so a clock skew between nodes is only covered by unit tests).
  The `AdmitWorkload` REST method answers 501 on this build (issue 564), so the admin write in
  the run is an invite. The sign-in on nodes b and c needs a small signer
  (`scripts/rekey-live`), because `ahto ui` signs only for its own gateway; it now calls the
  new `identity.SignInHTTP` (the HTTP form of `identity.SignIn`) and `p2p.LoadEd25519`, which
  `nodeKey` in `cli/ui.go` and `guardian sign` use as well. `ownerSession` and `mintCode` keep
  the one-time-code route. `guardian list -o json` drops the request payload (issue 565).
  After a second review (2026-12-03): a `REKEY_WORK` dir must be new or empty and the script
  never removes it (only the `mktemp -d` dir is removed; a refusal on a non-empty scratch dir
  left its file in place). `caHolder` now uses `p2p.LoadEd25519` and `p2p.FormatCA`, the same
  check as `p2p.PublicCA` without the second key derivation. `cli`'s `callProto` and
  `identity.postJSON` are one `identity.CallJSON` (1 MiB limit, session cookie, a typed
  `*identity.StatusError` that `cli` reads with `errors.As`), with a unit test; `cli` keeps a
  three-line `callProto` only to add the "is `ahto serve` running?" hint to a refused
  connection. The windows build of `./cli` already fails on main inside the duckdb bindings
  (`undefined: IdxT`), so only src/identity, src/p2p and scripts/rekey-live were built for
  windows and linux.

- Flake check (2026-12-03): `go test -race -count=100 -timeout 90m -run TestLeaseFailover ./src/p2p/authority/` passed 100 of 100 on main (origin/main at 00abed1b, 3848 s) and 100 of 100 on this branch (head 971f53cf, 3845 s), 0 failures each; a first run of 30 on this branch had one failure that no later run reproduced. The default 10 minute test timeout is too short for 100 runs under -race, so the first attempt timed out and was rerun with a longer one.
- Hold on a stalled rekey (2026-12-03): a leaked CA could date an entry two days ahead and
  the log, which takes no entry dated before the last, would then see a guardian's open rekey
  as expired and, since each guardian opens once per rotation, stall recovery. The wall
  clock bound (a time past now and `p2p.WallSkew` is refused) used to sit only in
  `Group.Add`; it now sits in `Group.commit`, which `Add`, `CommitSigned` and the founding
  log all pass, so no commit path skips it. `Group.commit` is the only way a v2 entry
  reaches the log: the one `raft.Apply` proposal is there, `FSM.Apply` only applies what the
  leader committed, and the peer sync (`exchange`, `Node.handleSync`) carries the v1
  `Log`, not `LogV2`, so it has no v2 ingress to bound. The check is deliberately not in
  `FSM.Apply`, `Restore` or file reload: those must apply what was already accepted the
  same way on every node, and an old log must still load. `Unsigned` stamps the time itself, so only a
  hand-sealed entry (the CA key holder) could carry a future time. Expiry of a guardian's
  rekey still reads the entry time, which is now at most `WallSkew` ahead of the wall clock
  at commit, so a CA entry can cut a request short by five minutes at most. `opened` is not
  reset when a rekey expires: the one-open-per-rotation rule is what stops one guardian
  from replacing the others' progress again and again, and any other guardian can open a
  new request. Test: `TestFutureEntryCannotExpireGuardianRekey` (fails when the check is
  removed from `commit`: the offline entry two days ahead is committed).
- `TestRekeyPayloadReplay`: a guardian's signature fails for another new key, another
  network, another request id (in the payload and in the entry) and after the expiry.
- `TestCheckpointV1FallsBackToReplay` with `testdata/checkpoint-pinned.v1`, the format 1
  bytes of the same pinned log (taken from main before the rekey fields; the body hashes to
  the old pin): a format 1 checkpoint is refused by `ParseCheckpoint`, and a restore with it
  applies every entry, loses none and ends in the full-apply state.
- Key files: `p2p.LoadKey` writes through `atomicfile.WriteOnce`; the file mode is 0600
  (`TestLoadKeyCreatesOwnerOnly`, `TestWriteOnce`), and a key readable by others is refused.
- `adminRead` also lists `RekeyCA` and `CheckpointLog`, which write; its comment says so.
- The checkpoint state bytes changed with the rekey fields (`checkpointVersion` 2), so the pin in `TestCheckpointBytesPinned` was retaken after merging the layered-state work.

Follow-ups:

- A multi-node cluster run.
- The python, rust and ts SDK packages (BSR regeneration).

Sources: this section, `src/p2p/snapshot.go` and `quorum.go` on origin/main 58c91b0c (read
2026-12-03), TLC 1.7.4 through `scripts/spec-check.sh`.

## Signed checkpoint: sign a draft offline (2026-12-03, issue 449)

Asked: keep the CA key off every gateway. The gateway prints a checkpoint draft, the CA
holder signs it on an offline machine, the gateway takes the signed entry.

Found: `LogV2.CheckpointDraft` already made the draft and `Group.Add` sealed and committed it
in one step with a key in the process. The signature covers the entry's bytes under the
network's domain prefix, and those bytes name the CA as signer, the index and the previous
hash. So the offline step needs only the unsigned bytes, the network id and the key file
(`p2p.LoadKey`, `CAKeyPath`). `domainV2.seal` already built those bytes; the admit and
invite flows sign in one place and have no draft step, so there was no pattern to reuse. The
`CheckpointLog` RPC, `openGateway` and `callProto` already carry the call.

Decided and built:
- One RPC, no new path: `CheckpointLogRequest` gains `draft` and `signed`, the response gains
  `draft`. Neither set is the old behavior (the node signs with the key it holds). `draft`
  and `signed` need no CA key, only a member of the authority group (`svc.Checkpoints` is now
  set on every member; `svc.CA` stays CA-holder only). Both set is InvalidArgument.
- `domainV2.seal` split into `body` (what is signed) and the signing. `LogV2.Unsigned`
  returns the body for the log's own state, with the CA from the genesis as signer.
  `p2p.SignCheckpoint(network, key, body)` signs it, and refuses any body that is not a
  checkpoint made for that key, so the offline tool signs nothing else.
- `Group.CommitCheckpoint` commits a signed entry through the group and refuses any other
  kind. A fork or gap (another entry took the index) is FailedPrecondition: take a new draft.
  A bad entry is InvalidArgument. The same entry again is harmless.
- CLI, base64 text so it moves by file or pipe: `ahto p2p ca checkpoint --draft` (gateway),
  `--sign FILE` (offline, no gateway, reads the config and the key file), `--submit FILE`
  (gateway). One of the three at a time.
- No new RPC, so the API catalog count is unchanged.

Tests: `TestOfflineCheckpoint` (`src/p2p`: signed from bytes, appended, stale draft is a
fork, wrong key and wrong kind refused), `TestOfflineCheckpointCommit` (`authority`),
`TestCheckpointLogOffline` (`src/identity`: codes), `TestP2PCACheckpoint` (`cli`: draft, sign,
submit end to end on a node with no CA key).

Not covered: the python, rust and ts SDKs (BSR regeneration); a draft is stale after any
entry, so a busy network may need a retry; the draft is not checked by the CA machine
beyond kind and key, since it cannot see the log (it signs what the gateway shows).

## Non-voters hold no lease (issue 495, 2026-12-03)

Asked: a node in the authority log but not in `authority.voters` answered remote calls with
"the network authority is not reachable; remote calls wait for its lease". The authority was
reachable. Seen on 2026-12-03 when a second host was admitted as a member of a network
founded with one voter.

Found: `lease.go` `renew` asks only a leader that is a voter, `handle` resets any stream from a
non-voter, and `leaseHolds` needs the node itself named in the certificate (or boot voters). So
a non-voter never leases, by design; only the error text was wrong.

Decided: non-voters stay lease-less (a lease is the voters' signed answer; widening it would
change the revocation bounds above). Their remote calls get their own error,
FailedPrecondition, naming `authority.voters`. A voter without a lease keeps the Unavailable
text. Loopback is unchanged.

Built: `Lease.Voter()` (the same `Layer.voter` check the lease protocol uses), added to
`identity.Lease`; `Authorize` returns `errNotVoter` before `errLease`. Test:
`TestAuthorizeNonVoter` (failed before). `docs/identity.md` states the rule.
Not done: letting a non-voter member hold a read lease; no demand yet.

Issue #499 (2026-12-03): the status path still said `RECONNECTING` for a node outside
`authority.voters`, which sends a person to the network when the fix is a config line.
Decided: a new enum value `LEASE_STATE_NOT_VOTER = 5`, not a new field. Adding a value to a
proto3 enum is wire compatible (an old client reads an unknown number), and the state is one
fact about the lease, so it belongs in `lease_state`, where the UI and `WatchStatus` already
look. Built: `Service.AuthorityStatus` returns `NOT_VOTER` from `Lease.Voter()`; `ahto p2p
status` prints a line naming `authority.voters` for that state. Tests:
`TestAuthorityStatus` (non-voter case), `TestP2PStatusNotVoter`. `mise run proto` and `mise run proto:sdk` regenerated
`sdk/go`, the descriptor and the python, rust and ts SDKs. The UI has no label for the value yet.

**Fourth pass, step 3 (2026-12-03, issue 505).** Asked: slab records with one key table, so
the 100,000-entry state retains 10 MB or less with `store=file`, and `Authorize` is back to
one search (82 ns, 0 allocs). Keep the wire and disk formats, the 32 B hashes and the
checkpoint bytes.

Built (`src/p2p/layered.go`, `snapshot.go`, `checkpoint.go`):

- `strStore`: the sorted base of `who`, `peers`, `creds` and `pass` is one key arena, one
  `uint32` offset per key and a parallel value slice, found by binary search. It replaces the
  slice of `{string, value}` records (16 B of string header per key).
- `slab`: the principals sit in a dense slab of 256-record chunks, indexed by gen. A
  principal now holds its key (`who`), so `who` maps a key to a gen only and a binding no
  longer carries the key.
- A binding holds its person's gen, so `Authorize` reads the person straight from the slab
  (`people.peek`, a pointer, no copy of the record) after the one search for the binding.
- `binding.transport` is a byte (the roles are four bits; the log already refuses more).
- The decoder hands the grant lists out of shared blocks (`grantArena`), exact size each.
- The checkpoint encoder numbers principals by first use as before; the decoder refuses a
  principal under two keys or a binding that names another key than its principal.

Results (`go test -tags=duckdb_arrow -run xxx -bench 'RestoreV2_100k/trust=checkpoint/store=file|AuthorizeV2_100k' -benchmem -count=5 ./p2p`, M4 Pro, 2026-12-03):

| measure | before | after |
|---|---|---|
| retained, store=file, checkpoint | 11,027,392 B | 9.51 MB (9,507,376 to 9,507,664 B) |
| Authorize at 100k | about 105 ns, 0 allocs | 57 to 63 ns, 0 allocs |
| checkpoint bytes | pinned | same (`TestCheckpointBytesPinned`) |

Both targets are met. `go test -race ./src/p2p/...` passes.

### Log: AdmitWorkload and ListWorkloads implemented (2026-12-03, issue 564)

Asked: the identity service advertised `AdmitWorkload` and `ListWorkloads` but nothing
implemented them, so REST answered 501 (seen on a local three-node run, 2026-12-03).

Found: this RFC specifies both (API table, "`AdmitWorkload` writes a `workload` entry:
admins only, default deny", and the test plan). The proto, the admit entry kind
(`KindAdmit` with no person), the audit action `workload.admit`, `Revoke` of a workload
and the authorize tests already existed. Only the two handlers were missing.

Decided: implement, do not remove the RPCs, because the RFC names them and the rest of
the stack depends on them. No second store or signer: `AdmitWorkload` writes through
`Service.write` (the same call as `Revoke` and `CreateInvite`) and reads through the
audit `netIndex`, which already folds persons, so workloads are one more map there.
`ListWorkloads` joins `adminRead` (admin session only), as `ListInvites` does, because a
workload list shows peer ids and who admitted them; ListPersons shows a non-admin only
themselves and a workload has no such self view.

Built: `src/identity/workloads.go`; `netIndex` tracks workload admits, grants, ungrants
and node revokes; a peer that is active cannot be admitted again (FAILED_PRECONDITION),
a revoked one can. The owner is the person behind the signing credential. Test:
`TestAdmitListWorkloads` (`src/identity`).

Review follow-up (2026-12-03, PR 570): an admit with no person rebinds a peer that is live
as a person's device (p2p apply, `KindAdmit`), so `AdmitWorkload` now also refuses
FAILED_PRECONDITION when the snapshot has the peer live. Tests: the person-peer case in
`TestAdmitListWorkloads` (fails with the guard removed) and the member-denied and
admin-allowed `ListWorkloads` rows in `TestAuthorize` (`authorize_test.go`). The check and
the write are not atomic: neither `Service.write` nor the snapshot offers a check under
the log's lock, so a person's admit committed between them could still be rebound. The
window is one admin call wide; closing it needs a precondition in p2p apply, which is
later work. Duplicates folded: `addGrant`, `dropGrant`, `grantsPB` and `stateOf` in
`persons.go` serve both persons and workloads; the two row types stay separate.

### Log: the workload admit precondition moves into p2p apply (2026-12-03, issue 571)

Asked: the `AdmitWorkload` check (peer already a workload, or live as a person's device)
read the snapshot in the handler and wrote through `Service.write`, so two admins admitting
one peer at once could both land, and the log itself accepted a second admit of a live peer.

Found: p2p apply (`state.apply`, `KindAdmit` with no person) rebinds any peer it is given.
The pinned checkpoint log (`testdata/checkpoint-pinned.v2`) holds re-admits of live
workloads, written before this rule, so a plain precondition made `TestCheckpointBytesPinned`
and `TestCheckpointV1FallsBackToReplay` fail with "bad membership entry 326": the same
change would have made older logs unreadable.

Decided: add the precondition to the existing apply switch, gated by a new reader version
(`admitReader` 5, the same mechanism as `rekeyReader` 4): apply refuses an admit with no
person for a peer whose binding is usable only once the log's `KindMinReader` is 5, so a
replay of an older log decides as it was written. `AdmitWorkload` writes `KindMinReader` 5
first when the log lacks it (the pattern of `openRekey`), so any log that admits a
workload from now on is guarded by the log. A revoked peer can be admitted again.
`VerifyVersion` is 3, so a verified marker from before is ignored once. The handler check
stays, only for its better error message and for the log below reader 5. Cost: the first
workload admit raises the minimum reader, so a node on older code stops authorizing from
that log until it is upgraded, as it does for the CA rekey. `LogV2.tla` does not model
admit, so no spec change.

Built: `src/p2p/snapshot.go`, `src/p2p/logv2.go`, `src/identity/workloads.go`. Test:
`TestApplyRefusesWorkloadAdmitOfLivePeer` (`src/p2p`): a double admit replays below reader
5; at reader 5 a second admit of a live workload and an admit of a person's device are
refused, the device stays bound, and an admit after a revoke is taken. It failed before the
change.

## guardian list -o json carries the request payload (issue 565, 2026-12-03)

Asked: `ahto p2p guardian list -o json` left out the payload of each open request, so a
script could not see what a request asks guardians to sign.

Found (origin/main 334ab696): `requestRow` in `cli/p2p_guardian.go` had no payload field,
although `guardian sign` reads `GetOpenRequests()[i].GetPayload()` from the same answer.
No helper for bytes in `-o json` rows exists in `cli/`; `encoding/json` writes a `[]byte`
as base64, which is what the issue asked for.

Decided: add `Payload []byte` (`json:"payload"`) to `requestRow`. The text table is unchanged.

Built: the field, and a check in `TestP2PGuardianCommands` that the JSON payload of an open
change parses back (`p2p.ParseQuorum`) to the request id. It failed before the field existed.

## publish on a CA node that is also the bootstrap (issue 739, 2026-12-04)

Asked: on a node that holds the CA key and is the running bootstrap, `p2p publish` fails
(`dial to self attempted`, or "no bootstrap" without `--to`), and the revoke stays unapplied
until the gateway gets SIGHUP, which neither the docs nor the error mention.

Found (origin/main 003127c4, read 2026-12-04): `publishLog` in `cli/p2p_members.go` dials
each target with a short-lived client node and never compares a target with this node's own
peer ID. SIGHUP does reload the log (docs/networking.md, "Add and remove members later").
`publishLog` is also what the gateway's PublishLog calls, so one fix serves the CLI and the
API.

Decided: no new reload channel. `publishLog` loads this node's key (without creating one),
drops targets with its own peer ID, and when none is left, or no target was given at all, fails
with `FailedPrecondition` and names SIGHUP (`errReloadLog`). With another target as well, it
publishes to that one. docs/networking.md says the same.

Built: `errReloadLog` and the self check in `publishLog`; `TestP2PMembersCommands` (the admit,
revoke and publish test in `cli/p2p_members_test.go`) now covers publish to its own address
(fails naming SIGHUP) and own plus another target (the other takes the log).

## The container image and P2PService status (issue 737, 2026-12-04)

Asked: `ahto p2p status` fails inside the container image with "the gateway has no method
/ahto.p2p.v1.P2PService/ListNetworks", also for a call on the container's own loopback.
The issue suggested serving `P2PService` to loopback callers when `allow_remote` is set, or
an admin listener.

Found (origin/main 003127c4 and later, read 2026-12-04): `cli/settings.go` adds
`ahto.p2p.v1.P2PService.*` to `protocol.rpcs.deny` when there is no identity and the
gateway is `public` or has `allow_remote`; the image sets `AHTO_PROTOCOL_ALLOW_REMOTE=true`
(`deploy/docker/Dockerfile`). This is the rule of this RFC's Scope: behind a local reverse
proxy, a sidecar or a port mapping every caller looks like loopback, so with `allow_remote`
no caller is exempt, loopback included. The suggested loopback exemption would undo it.
The gateway answers a denied method with a bare "no method" (`src/protocol/grpc.go`).

Decided: keep the rule. Fix only the message: `ahto p2p status` names `allow_remote` (or
`public`) and the two ways out, sign-in on, or `ahto p2p network`. docs/p2p.md says the
same. A way to read status in a container without sign-in is a product choice (options on
the issue: an admin listener bound to loopback that the image does not publish; a stricter
loopback test that also needs a loopback Host and no forwarding header; sign-in on by
default in the image), so the issue stays open.

Review (2026-12-04): the catalog answers Unimplemented for any missing method
(`src/protocol/grpc.go`), so the allow_remote cause is likely, not certain. Reworded to
"the peer probably does not serve ..." and the original error is wrapped with `%w`.

Built: `errP2PNotServed` in `cli/p2p_status.go` (a hint wrapped around the gateway's own
status), and a check in `TestP2PStatus` (a gateway with no P2PService returns the likely
allow_remote reason, and `errors.Is` and the Unimplemented code survive).


### Admin listener for P2PService in the container (issue 737, 2026-12-05)

Asked: build option 1 of the 2026-12-04 comment on issue 737: a way to read `ahto p2p status`
inside the container with no sign-in, without the loopback exemption this RFC's Scope rules out.

Found (origin/main 24c75b0b, read 2026-12-05): no loopback-only or admin listener existed for the
gateway. The only other loopback listener is the OTLP receiver (`--otlp-listen`, `cli/settings.go`),
which is a different protocol and is switched off under `allow_remote`, so it was not reusable.
A second `protocol.Gateway` over the same in-process `P2PService` is the smallest way: it brings
the catalog filter (`protocol.rpcs.allow`), the Host and peer guard and the gRPC passthrough with it.
`ahto p2p status` was the only CLI command that calls `P2PService` over the wire; the invite, join
and member commands call the same functions in process (`p2pOps`).

Decided: `protocol.admin_listen` (empty or `off`: none; the image sets `127.0.0.1:8081`). With
`allow_remote`, no sign-in and no `public`, `ahto serve` runs `protocol.NewAdmin`: a gateway on that
address that serves `P2PService` only (its catalog is `p2p.*`; `base.*` and the rest answer
Unimplemented), has no web app, never allows remote callers, and refuses a non-loopback address both
in `Settings.Validate` and in `NewAdmin`. A taken port costs only this listener (a warning). The CLI
asks it first when `allow_remote` is set and no `--gateway` is given, and falls back to the main
port when nothing listens there. The image and the Helm chart do not publish it: no `EXPOSE`, no
compose port, no containerPort, no Service port.

Why this does not weaken the rule: the rule exists because a proxy, a sidecar or a port mapping in
front of the main port makes every caller look local. Nothing sits in front of this listener: it is
not published, so a port mapping or Service cannot carry traffic to it, and only a process inside the
container's network namespace can open a connection to 127.0.0.1 there. Those are the people who can
run `docker exec` or `kubectl exec`, the same trust as the local admin of a gateway on loopback with
no `allow_remote`. The main port still denies `P2PService` to every caller. The residual risk is an
in-container proxy or sidecar that forwards to `127.0.0.1:8081`; docs/p2p.md says not to run one.
The listener serves the whole `P2PService`, writes included (create network, invite, admit); a
loopback caller of a gateway without `allow_remote` has the same reach. It carries no write token
because the CLI of an `allow_remote` gateway sends none (`resolveWriteToken`); the guard still
refuses a non-loopback peer, Host or Origin.

Built: `src/protocol/admin.go` (`NewAdmin`), `protocol.Settings.AdminListen` and its check,
`cli/p2p_admin.go` (`serveAdmin`, `withP2PGateway`), `AHTO_PROTOCOL_ADMIN_LISTEN` in the Dockerfile,
docs/p2p.md, docs/gateway.md and the chart README. Tests: `src/p2p/admin_test.go` (serves P2PService,
refuses base and every other service, refuses a remote peer and non-loopback addresses) and
`TestP2PStatusUsesAdminListener` in `cli/p2p_test.go`.

### Write token on the admin listener; sign-in default for shared clusters (issues 937 and 938, 2026-12-05)

Asked: (937) an optional write token for write calls on the admin listener above, for clusters that
run sidecars in the pod; (938) sign-in on by default in the Helm chart for shared clusters, so
`P2PService` is served on the main port to an admin (option 3 of the 2026-12-04 comment on 737).

Found (branch fix/737-container-p2p-admin-listener at cebe3bc3, read 2026-12-05): the gateway already
has one write token: `protocol.Settings.WriteToken`, checked in `Gateway.allowWrite` on every surface
in constant time, resolved by `resolveWriteToken` (config, then `AHTO_WRITE_TOKEN`, then a minted
file; empty when `allow_remote` is set unless the config names one), printed by `ahto write-token`
and sent by `callGateway`. `NewAdmin` simply did not pass it on. For 938: sign-in is not a switch.
It needs a members network (a CA), this node in the authority group and the network enabled in
`settings.yaml` on the data volume (docs/identity.md); `ahto p2p create` and `join` write those
files into the volume. A fresh install has none of it, and `deploy/helm/ahto/values.yaml` has no
identity value, so there is nothing to make default.

Decided: 937 is built on the existing token. `NewAdmin` takes the write token; `serveAdmin` passes
`resolveWriteToken(cfg, false)`, which under `allow_remote` is only an explicit
`protocol.write_token` or `AHTO_PROTOCOL_WRITE_TOKEN`, so it is off by default and #936's behaviour
holds. `withP2PGateway` sends the same token to the admin listener. Reads need none. 938 is not
changed in the chart: a default of sign-in would break every existing install (they have no
network) and founding a network is an owner decision (who is the first admin, who keeps the CA key
and the guardians). Proposal for the owner: (a) keep the documented path, `ahto p2p create` then
`ahto p2p join` in the pod, already in the chart README; (b) a chart value `identity.network` that,
when set, runs a pre-install Job founding the network on the data volume and prints the owner code,
off by default for existing installs; (c) flip it on by default only in a new chart major version,
with an upgrade note. Pick (a), (b) or (c) in the issue; 938 stays open.

Built: `NewAdmin` write token argument, `adminWriteToken` and the token header in
`cli/p2p_admin.go`, `TestAdminGatewayWriteToken` in `src/p2p/admin_test.go` (write without or with a
wrong token 403, with it passes, read passes, no token set changes nothing), docs/p2p.md and the chart
README.

## 2026-12-06: agent credential (ADR 0062, #1004)

A coding agent can sign in as a member of its own: a device key (`agent-key`) admitted
through the normal invite path (`CreateInvite` by the owner, `AcceptInvite` with a key
possession proof, `identity.JoinWithKey`). No new role or route. A member reads and is
refused invites and writes. A removed credential is not admitted again by the helper.

## 2026-12-08: simplified sign-in, one path (passkey + link)

Asked: sign-in must be simple and safe for a P2P network, with one way in for the owner,
another device, a teammate or anyone else. The current flow has too many choices. Decision:
**passkey + link**. One way in for everyone — owner, another of your own devices, a teammate,
anyone — and the machinery underneath is hidden, not removed.

Found: every primitive already exists (this RFC and ADR 0062) — the membership log, passkeys
(`src/identity/webauthn.go`), one-time codes (`ahto ui`, loopback-only), single-use sealed
invites (`CreateInvite`/`AcceptInvite`), device/agent keys, session profiles. Nothing new to
build at the protocol layer. The over-engineering is in what the human is shown: the sign-in
screen offers passkey **and** code as co-equal with a passkey button that is dead until one is
registered; the code needs a terminal command; the host must be `localhost`, never an IP
(`identity.ts` `passkeyHost` rejects IPs; `127.0.0.1` silently fails); "device key or passkey"
wording and session knobs leak out. So this is a UX/flow layer, not a redesign.

The one path (what the human sees):

- **You, first run** — `ahto ui` opens the browser **already signed in** as owner. The code
  stays an internal detail; you never type it. Planned, not built: on a second device or
  phone it shows a **QR** of a sign-in URL that device can reach (see Smoothed edges).
- **Anyone else (your other device, a teammate, "any other")** — one **invite link** (with a
  QR). Open it → **Create passkey** (Face ID / fingerprint) → in. Same screen and flow for
  everyone; the only difference is the grant the invite carries (RFC 0047).
- **Returning** — one primary action: **Sign in** (passkey). The code/QR is only an
  unobtrusive fallback ("no passkey yet?"), never a co-equal dead button.

Kept (safety unchanged): every sign-in is still a signed log entry; passkeys stay
phishing-resistant and origin-bound; invites stay single-use and sealed; the one-time code
stays loopback-only (minting and redeeming); device keys stay automatic for nodes/agents and are never shown to a
human. We remove steps and choices, not protections. A bare magic-link (link signs you in,
no passkey) was considered and rejected: a shared link is phishable/replayable, the wrong
weak option for a P2P net.

Smoothed edges: the `localhost`-vs-IP trap — the UI normalizes `127.0.0.1`→`localhost`
(or redirects) so a passkey is never silently refused; a phone cannot reach a loopback gateway,
and today the one-time code is minted and redeemed over loopback only, so a QR of it cannot
sign a phone in. Plan: the QR carries an origin the phone can open, and how the code may be
redeemed from there is an open security decision (not part of this change). The hosted HTTPS
path (demo) stays the zero-friction remote case.

Split by area (ADR 0012): **core/CLI** — `cli/ui.go` opens the browser
signed in and prints a QR; any `src/identity` origin normalization. **UI** —
`ui/app/src/views/signin.tsx` + `identity.ts`: one primary action, hide the dead passkey
button until one exists, the `127.0.0.1`→`localhost` fix, and the invite-accept screen = a
single "Create passkey". Quick wins first (dead button, IP trap); then QR + auto-open.
Build each as its own PR; this section is the shared contract.

### Build note (2026-12-08): `ahto ui` opens the local browser signed in

Built (`cli/ui.go`): `ahto ui` still mints the one-time code over loopback and prints
`code:` and `open:`. It now also opens that URL in the default browser, best effort: only
when stdout is a terminal, the process is not in a container (`/.dockerenv`) and, on Linux,
a display exists. A failed launch prints a note and exits 0, so `docker exec ahto ahto ui`
and CI stay print-only. `--print` never opens; `--url <origin>` swaps the origin in the
address. Reuse: the repo had no browser-open helper; the opener is ~15 lines of `os/exec`
(`open`, `xdg-open`, `rundll32`). Nothing in `src/identity` changed: loopback-only,
single-use, five-minute codes and passkey origin rules are as before.

Decided (2026-12-08): no QR in this change. The one-time code is minted and redeemed over
loopback only, so a QR of it could not sign a phone in. A phone signs in through an invite
link (`CreateInvite`/`AcceptInvite`, then a passkey), which is remote-safe; that is the
next item. Not done: the invite link QR, and the code being hidden from the print-out.

Built (2026-12-08, issue #1265): the invite link QR, as `ahto ui --phone`; see RFC 0047,
"Phone sign-in". Phone sign-in moves from planned to built on the server and CLI side; the
page that accepts the link is a UI follow-up.

Built (2026-12-08, issue #1280): the page that accepts the invite link. The web UI reads
`#invite=<token>`, strips it from the address, and shows one "Create passkey" that joins with
`AcceptInvite` and signs the person in; see PRD 0002, chunk 109. Not run live yet.

## 2026-12-12: names and emails for people, kept beside the log (proposed)

Status of this section: proposed, 2026-12-12. The rest of the RFC keeps its status. Design only:
no code, no spec text. It answers the names policy this RFC left open ("Names wait for a store
that can forget them", the decision under "Names policy") and the terminal app's change request
C4. Study 0092 holds the reading. Grants stay in RFC 0047.

### N1. The privacy problem, first

The membership log is signed and replicated to every node, and every node keeps it. Each entry
is hash-chained to the one before and signed, so nothing in it can be edited, deleted or
taken back without breaking verification on every node. Anything written into it is permanent,
on every node and in every backup of every node.

A person's name and email are personal data. GDPR Article 17 gives a person the right to have
them erased, and Article 16 the right to have them corrected. Neither is possible for a value
that was written into the log. Writing even a hash does not help: a name or an email is
guessable, so the hash is the data. Writing the value encrypted (and later deleting the key,
"crypto-shredding") is rejected below.

Rule: the log never holds a person's name, email, or any field that says who a person is. The
only thing in the log about a person is their opaque id, their keys and their grants. Personal
data sits beside the log, in a store that can forget.

### N2. What exists (origin/main b19b6b04, 2026-12-12)

- `KindPerson` has `F0` person id and `F1` name (`src/p2p/logv2.go:44`). Founding writes the id
  (or the label `owner`) as the name, and a join writes none (RFC 0014, "ListPersons and
  GetPerson"). So the log holds no human name today. The build checks this with one scan of a
  real log before it relies on it, and refuses to start a write path if it finds one.
- `AcceptInvite` checks `display_name` (64 bytes, no control characters) and drops it
  (`src/identity/invites.go:183`, `:224`).
- `Person.display_name` is in the API and is "empty where names are not shared"
  (`identity.proto:612-614`); the names policy is "not served yet" (`:1018-1020`).
- A per-node file store for sessions exists (`src/identity/store.go`), and an index of persons
  is rebuilt from the log (`src/identity/persons.go`). The directory below follows the first
  and reads the second.
- The audit log holds person ids, never names (`AuditEvent`, `identity.proto:1251-1287`).

### N3. Where the data lives: a person directory

A per-node store, one record per person id, outside the log and outside Raft.

| Field | Content | Limit |
|---|---|---|
| `person_id` | the opaque id the log already holds | as the log |
| `display_name` | the name shown | 64 bytes, the existing text check |
| `email` | optional | 254 bytes, one address, syntax checked only |
| `version` | a counter that only grows | |
| `author`, `sig` | who wrote it and their signature | |
| `erased` | true for a tombstone | |

No other field in v1 (minimisation, Article 5(1)(c)): no phone, no photo, no job title. The
store is a file or table in the node's data folder with the permissions of the sessions store
(owner only). Whether it is encrypted at rest is an open question (Q6).

A record is signed by its author's credential key, over the node's network id, the person id,
the version and the fields. A node accepts a record only if the signature verifies against a
credential the log shows live for that author, who must be the person themselves or hold
`network.admin`, and only if its version is higher than the one held. So replication needs no
trust in the peer that forwards it, and a record cannot be forged or rolled back by a node.

### N4. Who writes

- The person, for their own record: any live session, `SetMyProfile` (name, email). Changing
  the email needs the fresh proof of RFC 0050 C2, because an email may later be used to
  recover access; the name does not.
- An admin, for any person: `SetPersonProfile` with `person_id`, for a typo or at invite
  time. `network.admin`, audited (`profile.set`, ids only, never the values). A person's own
  later write wins by version.
- Nobody else. An agent or workload has no record.
- At invite time the invited person's name, if the inviter typed one, is held in the invite
  until `AcceptInvite`, then written once as the person's first record. It is not written into
  the `KindInvite` entry.

### N5. Who reads

The network has a names policy, a setting with three values: `off`, `members`, `admins`.
Default `members`. It holds no personal data, so it may be a log entry (a new field of
`KindPolicy`, with a reader bump); an alternative is a per-node setting, which the nodes
could disagree on (Q3).

| Field | The person | Another member | An admin |
|---|---|---|---|
| `display_name` | yes | per policy: `members` yes, `admins` and `off` no | yes unless `off` |
| `email` | yes | never | yes |
| `version`, `author` | yes | no | yes |

`off` means the node stores and serves no names; the terminal app shows ids. Reads are
`GetPerson` and `ListPersons`, already served: `display_name` is filled from the directory and
the new `email` field is empty unless the caller may read it. A name is never put in a
journal, an audit line, an error text, a log line or a metric.

### N6. How it replicates

By the existing p2p channel between admitted nodes, as a pull of records newer than a
version vector (person id to version), not as log entries. Each node holds the records its
policy allows:

- names: every node, when the policy is `members`; authority voters only when `admins`;
  none when `off`;
- emails: authority voters only. A non-voter never receives one, so an admin call that reads
  an email has to land on a voter (it already needs the lease for remote calls).

A node operator can read what the node stores; that is the existing trust boundary (the
operator holds the whole log). The directory does not widen it for email, and for names
only as far as the policy says. Writes are rate limited per person (ten a day) and a record is
at most 512 bytes, so the store cannot become a log of its own.

### N7. Removal, end to end

1. The person calls `EraseMyProfile` (a live session) or, if they can no longer sign in, asks
   an admin, who calls `ErasePersonProfile` with their id. An admin may erase for a revoked
   person: the person is the data subject, the operator the controller.
2. The call writes a tombstone: the same record with the fields empty, `erased` true, the
   version incremented, signed by the author.
3. Each node that applies it replaces the record's bytes in place and compacts the store at
   once (rewrite or vacuum, within a minute), so the old name and email are no longer in the
   file. A tombstone holds the person id, the version, the time and the signature, nothing
   personal.
4. A tombstone replicates like any record. A node that was offline gets it on its next sync,
   and refuses every older record for that id from then on, so a stale copy cannot bring the
   data back.
5. The session store: erasing keeps the person's membership. If the person also wants to leave
   the network, an admin revokes them (`KindRevokePerson`, RFC 0047), which ends their sessions;
   the two requests are separate.

What stays: in the log, the person id, the credential keys, the grants and revokes, and the
timestamps (the security record that must not be rewritten: who held access when). In the
audit journals, the same id. Nothing that says who the person is. The terminal app can still
show "person 7f3a91c2" in an old audit line. Whether an id with no mapping left is no longer
personal data is a legal question, not claimed here (Q8).

### N8. GDPR mapping

This is a design mapping, not legal advice; a legal review comes before the build merges (Q8).

| Article | Right or duty | How |
|---|---|---|
| 5(1)(c) | minimisation | name and an optional email only; nothing else |
| 5(1)(e) | storage limitation | a tombstone keeps no personal field; erase on request, and at revoke when the admin chooses |
| 15 | access | `GetPerson` for oneself returns the record; `ExportMyProfile` returns it as JSON |
| 16 | rectification | the person edits their own record; the new version wins everywhere |
| 17 | erasure | N7: erase the record on every node; only the opaque id stays |
| 19 | tell recipients | the tombstone is the notice to every node that holds the record |
| 20 | portability | the same JSON export |
| 25 | by design | the log cannot hold the data: no entry kind has a field for it |
| 32 | security | owner-only file, signed records, voters-only email, no value in a log line |

### N9. Backups

A backup of a node holds the record as it was. Erasure cannot reach a backup that is
offline. So:

- the log, which holds only ids, may be backed up and kept as long as the network needs;
- the directory is backed up apart from the log, and its backups are kept for a stated number
  of days (Q7) and then deleted;
- a node restored from a backup must pull the version vector and tombstones from a peer
  before it serves a name or an email; records older than a tombstone are dropped at that
  moment, so a restore never puts erased data back in front of a user;
- the owner is told in the docs that data in an old backup is held until the backup expires,
  and that a request received after a backup was taken is applied again on restore.

### N10. What the terminal app shows when a name is missing

A name can be missing because the policy is `off`, the person never set one, or they erased it.
The app shows the person's short id (the first eight characters) in the place of the name,
in the muted style it uses for ids, with the note "name not shared". It does not show an empty
row, "Unknown" or "Deleted user", and it never blocks an action: invite, revoke, grant and
group changes work from the id. Email absent shows "no email" to an admin and nothing to
anyone else. A name that contains bidi format characters is isolated, as RFC 0014 already
requires.

### N11. Alternatives rejected

- **A name in `KindPerson` or a new log field.** Permanent and replicated: it breaks Article 17
  by construction.
- **A hash of the name in the log.** A name is guessable, so a hash is still the data, and
  nothing is gained.
- **The name encrypted in the log, the key deleted on request (crypto-shredding).** The
  ciphertext stays on every node for ever and breaks if the algorithm does; it needs a key
  store with its own replication, backup and access rules, and whether regulators accept it is
  not settled. The directory is smaller than that machinery.
- **No names at all.** What RFC 0014 decided until now. It leaves the terminal app showing
  hashes to the people who run it, which is why this section exists.

### N12. Spec impact and migration

A protocol change changes its spec (AGENTS.md, RFC 0036). The directory is not the
membership log, so `MembershipLog.tla` and `LogV2.tla` change only for the names-policy field
of `KindPolicy`, if they model it (checked at build). A new small spec, `PersonDirectory.tla`
in `atlas/specs/`, models records with versions, tombstones and the pull between two or three
nodes. Invariants: a tombstone is never replaced by an older or equal version; after an erase
has reached a node, that node holds no field of the person; a record is accepted only with a
signature of the person or a live admin; a restore that has synced holds no erased data; and
the log's entries carry no personal field (the kinds are enumerated). Not written now.

Migration: an existing network has no name or email in its log (N2), so there is nothing to
purge, and nothing is lost. The directory starts empty; people and admins fill it. Nodes below
the new reader version ignore the directory and the policy field and show ids, which is the
behaviour today. The names policy field, if kept in the log, needs a `KindMinReader` bump with
the same fail-closed rule as grants.

### N13. Open owner questions

- Q1. Are emails needed at all in v1? Recommended: optional, admin and self read only; or
  leave them out until something uses them.
- Q2. Default names policy: `members` (recommended), `admins`, or `off`.
- Q3. The names policy as a log entry (recommended, all nodes agree) or a per-node setting.
- Q4. May an admin edit a person's name (recommended yes, audited, the person's own write
  wins), or only the person?
- Q5. Emails on authority voters only (recommended), or on every node.
- Q6. Encrypt the directory at rest in v1, or leave it to disk encryption.
- Q7. Backup retention for the directory: how many days (recommended 30).
- Q8. A legal review of the claim that an id with no mapping is not personal data, and of
  the mapping in N8, before the build merges.
- Q9. Does erase also revoke the person, or are they two actions (recommended: two).

## Ordering and checking the log against lying writers (proposed 2026-12-14)

Design only. No code until the owner approves. The reasoning, the code read (origin/main 6eec19da, 2026-12-14) and the costs are in Study 0107.

### Asked

The log is checked by every node and ordered by the voters of the authority group. Raft tolerates a writer that crashes, not one that lies. Five gaps: G1 censorship and delay, G2 a forked log, G3 the order of expire, cancel and used entries, G4 a hacked gateway doing a local destructive action, G5 k compromised holders.

### What the code shows

- A writer cannot forge an entry: every entry is signed by an admin key and every voter checks it (`src/p2p/snapshot.go:696`, `:1421`). It can drop or hold entries, order entries that raced, and show two voters two branches (with n = 2f + 1 voters, two majorities share one voter; if it is the liar, both branches commit).
- The writer already signs a head: the lease answer (`src/p2p/authority/lease.go:325`). It goes to one asking voter and is never compared with another voter's. There is no gossip of heads for the v2 log.
- The writer set is fixed by the epoch certificate and nothing builds a certificate with another key list (`src/p2p/epoch.go:144`, `src/p2p/authority/cosign.go:83`).
- No delay or veto exists in code, and the per-requester cap is in RFC 0050 only (`src/p2p/quorum.go:61` caps requests in all).
- `RemoveRepository` and `FunctionService.Remove` delete data at once (`src/crawl/identity.go:322`, `src/function/service.go:656`); the node's audit journal is local and unsigned (`src/identity/journal.go:34`).

### Decisions proposed

| Gap | Fix | Cost | Changes RFC 0050 step 2 kinds? |
|---|---|---|---|
| G1 | A draft goes to every voter, a follower forwards to the leader, the leader returns a signed receipt (a proof of censorship if the entry is not at the promised index), every voter that holds a draft which applies alerts holders after 20 s and may mute the leader's heartbeats for a back-off through the layer's gate; later, a guardian request that changes the writer set | n frames and one signature per write; one timer per pending draft; no cost per call | No. The writer-set request is a later quorum kind |
| G2 | Voters exchange their last lease answer on a `heads` stream; compare with `HeadAt`, verify the signature only on a mismatch; on proof the node drops its lease, ignores `serve_last_verified`, stops marked actions and alerts | 2 frames per voter pair per 5 s; no signature check and no allocation on the happy path; none on `authorize` | No |
| G3 | One act-after window D after a used entry: a cancel, a holder-set change or a revoke of a counted approver's credential within D voids the use; approve and approve is order-free; approve and cancel or expire fails closed; used and used is single use | one comparison in apply; the executor waits D once per destructive action | No new kind or field. Two apply rules inside step 2's kinds; cheapest to include in step 2 |
| G4 | One tombstone helper (rename, restore), a purge only with a matching used entry, the node's journal head and its count of marked actions signed and sent on the heads stream, an alert when actions exceed used entries | one rename in place of a recursive delete; disk held for the window; 40 bytes per round | No |
| G5 | Class W window (15 minutes floor), a notice to every holder when an approval or a use lands, per-requester caps written once, an alert on a holder's approval rate | n audit events and phone items per approval | No |

The window D is a constant per class (D: 60 s; W: 15 minutes; floor 30 s, a lease round plus a heads round) taken from the method table, so no request field is added.

### What stays unsolved

G1: a leader that is the only voter reached, or a majority of colluding voters; the guardians' path is the cure. G2: detection, not prevention; a partition that outlasts the lease finds the fork on meeting. G3: a leader that withholds a cancel for the whole window. G4: a root attacker rewrites the journal, counts and trash together; only an off-box copy helps. G5: k holders really compromised and not vetoed in time.

### Order

G2 first, after a TLA+ run of a leader that signs two heads; G3 into step 2's apply rules while step 2 is open; G4's tombstone helper and journal head; G1's receipt, forward and mute, then the writer-set request; G5's notice and rate alert.

## 2026-12-16: the gateway's own node key is not revoked by accident, and the command line can sign in with another owner key

Decided (ADR 0087, study 0119): `Revoke` refuses the credential that is the serving gateway's
own node key (reason `own_node_key`), `GetInfo.node_credential_id` names it, and the setting
`identity.owner_key_file` lets the command line sign in as the owner with another key the owner
bound. `ahto identity add-key --new-key <file>` makes that key and prints the possession proof
(`credential_id`, `nonce`, `signature`) an admin client passes to `AddCredential`. The command
line, not the gateway, says why a refused sign-in was refused, from the node's own entries file.
Steps: `docs/identity.md#locked-out-of-the-cli`.

## 2026-12-17: agent sign-in repair approved once on the owner's device (design, issue 1789)

Asked (issue 1789, with issue 1784 as its status half): when `ahto mcp-headers` is refused
because its key was revoked or is unknown, ahto repairs it with no command. The agent never
mints its own admit; the owner approves once on a device; the helper then rewrites itself as
`ahto setup` does since #1771. Checked on origin/main `9cf6949c` (2026-12-17). Docs only: no
code, no proto, no log field is added by this section. Study 0113 (section 2026-12-17, agent
sign-in repair) holds what was found; ADR 0062 (agent credential) and ADR 0087 are extended.

This is the RFC that owns agent sign-in: its section "2026-12-06: agent credential (ADR 0062)"
is where the agent key was introduced, and the code that admits it (`admitKey`, `JoinWithKey`)
is this RFC's invite path. RFC 0052 gets one new item kind (named below) and RFC 0050 is not
used (an admit by the owner is class A to C, never D).

### R1. What exists and what fails today

- `memberSessionOf` (`cli/mcpheaders.go`): a key file that exists but is refused returns "the
  gateway refused the agent credential ... delete that file to admit a new one". A key file that
  is missing is admitted at once by `admitKey`, which signs in as the owner (`localSession`),
  calls `CreateInvite` and then `JoinWithKey`. So the helper itself spends the owner's key.
- That is the failure of study 0113 (2026-12-17) and study 0119: `localSession` is the owner key,
  and the owner key is the one that was revoked, so neither path works, and the helper has
  nothing to say but a command.
- `ahto doctor` (`signinDoctor.fix`, `cli/signinpaths.go`), `ahto setup`'s repair (`refresh`,
  `cli/setup.go`, "its headers helper was refused") and the helper's own text (`errNoSignIn` and
  the refusal in `memberSessionOf`) name the same remedy in three wordings, and the code that
  rewrites the helper exists once, in `setup`. Duplicates, to be folded in step 1 below.

### R2. Decision: one request, one signature, filed by the helper, signed by the owner

When the helper's sign-in is refused with a typed reason (the gateway's single refusal of RFC
0047 is not enough alone: the reason comes from `signInOutcome` plus `logRevoke`/`keyRevoke`
on a machine that has the log, or from a new sign-in reason `agent_key_unknown` the gateway may
give to a key that signs in *with an agent request already filed*; no other caller learns which
keys are enrolled), it does, in this order and nothing else:

1. Makes a FRESH device key (`lockAgentKey` first, as today; mode 0600, never printed) and moves
   the refused key file aside. It never re-files a refused key.
2. Files ONE admit request on the gateway: `RequestAgentAdmit` (new, public rpc, no session,
   rate limited as R5, accepted only where R2a says). Its fields are the agent credential it
   replaces (`replaces`, the old key's fingerprint, required), the agent's own fresh public key (as `KeyV2`), the
   purpose (`agent helper for <path>`, the helper's path as the person knows it, the
   `headersHelper` entry or its file), the requesting host's label (`os.Hostname` as the
   helper's own claim, shown as "claims to be"), the role `member`, the agent grants
   (`identity.AgentGrants`, the same parse as `--agent-grants`), a TTL, a nonce from the gateway.
3. Prints one line to stderr and exits non-zero: "approval waiting: <code>, from <host>; approve
   it on your phone or in Ahto Term". It is the same text `doctor` prints (R8). No command to run.

The rules that make a request acceptable, and the rules the signer applies, are in R2a.

The helper writes nothing to the log, makes no invite, holds no invite token, and never signs
its own admit. The gateway holds the request in memory only (R5); nothing is written to the
membership log before the owner signs.

The owner's approval is one signature over the request digest: domain `ahto-admit-agent-v1`,
then the key's fingerprint (`identity.KeyFingerprint`), the role, the grants, the nonce and the
expiry, each length-prefixed as the other domains of this RFC are (a test keeps the domain no
prefix of another, as RFC 0052 step 1 does). The signer is a live owner credential on the log
with the grant for this kind of change. Altering the key, the grants, the nonce or the expiry
changes the digest, so the signature is refused. The gateway then writes the admit itself
(`KindJoin` and `KindCredential`, the same entries `JoinWithKey` makes) and the helper never
sees a token. The approval rpc is `ApproveAgentAdmit(request_id, credential_id, signature)`;
`DeclineAgentAdmit(request_id)` needs an owner session and no signature. Both are owner-class
and refused to a member session, so the agent's own session or key cannot call them (typed
refusal `not_offered`, which also keeps the item off a member's lists).

### R2a. Request rules (requirements)

1. **Revocation is final.** The gateway refuses `RequestAgentAdmit` for any fingerprint that is
   revoked on the log (typed `revoked`). On a refusal the helper always makes a fresh key and
   moves the old one aside. An agent credential that the owner revoked explicitly files no
   repair: the app shows "you revoked this agent at <time>". Repair covers the cascade case
   only, where the owner key was revoked and took the agent credential with it (Study 0113).
2. **The request names what it replaces, and the gateway verifies it.** The named credential
   must be an agent credential of this node on the log, revoked by that cascade (no
   `KindRevokeCredential` of its own), checked on the log. Nothing else qualifies: a credential the log does not
   show as this node's agent credential, or one not revoked by the cascade, is refused. The gateway shows it as VERIFIED: "replaces agent key <fp>, revoked
   <time>". A request with no prior credential is refused (`no_prior`); a first admit stays with
   `ahto setup`. A live credential is refused (`still_live`).
   There is one pending request per `replaces`. A second proven filing that names the same
   credential marks both "contested": neither can be signed from the phone, and the desktop
   shows them side by side. The admit entry records `replaces`, and the gateway refuses any
   later request that names an already-replaced credential (`already_replaced`).
3. **Proof of possession.** The request carries a signature by the agent's new private key,
   domain `ahto-admit-request-v1`, over the gateway's nonce and every field of the request.
   `WatchAgentAdmit`, `RenewAgentAdmit` and `GetAgentAdmit` also prove possession: each is
   signed by the key, or carries a filer secret kept apart from the digest nonce. The digest
   nonce goes to the phone, the audit row and the log, so it is never a secret. Dedupe counts
   only proven filings. The typed reasons are answered only to the key holder, after the proof;
   anyone else gets the one refusal.
4. **Where filing is accepted.** Only on loopback, the local socket and the `--helper-prefix`
   path. A gateway with `public` or `allow_remote` set refuses it, and any other remote
   listener refuses it with `not_offered`. `RequestAgentAdmit` stays under the rpc policy
   (`protocol.rpcs.deny`) and the public-mode deny list; a deny-all policy refuses it.
5. **Local corroboration.** Ahto Term on the machine that holds the helper reads
   `<key>.request` (in the owner's home, mode 0600), matches the request id and fingerprint, and
   marks the item "filed by the helper at <path> on this machine (verified)". An item without
   that mark is shown as unverified, is never at level `now`, and cannot be signed from the
   phone; the owner approves it at the desktop. The app takes the helper path from the agent's
   own config entry (the `headersHelper` entry it reads itself) and the fingerprint from the key
   file at that path; neither comes from the request, and `<key>.request` holds no key material.
6. **Grants are bounded on the server.** At filing the gateway refuses any role other than
   `member` and any grant outside the agent ceiling (read-only). The item shows the grants. The
   signer refuses a digest whose grants exceed the ceiling, enforced in code.
7. **Binding.** The digest includes the network id (genesis or CA) and the target gateway's node
   credential id. The signer fills both from its own pinned view of the gateway, never from the
   request.
8. **Budget.** The gateway has a budget of phone items per hour for this kind. Requests beyond
   it are listed silently in the app, with no push. Level `now` is only for corroborated
   requests (5).
9. **Labels.** The host label and the path are capped in length, printable characters only, with
   bidi and control characters (newlines included) stripped, confusables flagged, and each label
   shown as its own field marked unverified.
10. **Nonce and expiry.** The nonce is at least 128 bits from a CSPRNG. Approve refuses a
    request that has expired by the time the approve arrives, by the gateway's clock.

### R3. Where the owner sees it: reuse, no fourth mechanism

Three mechanisms exist (join requests: `AnnounceJoin`, `ListJoinRequests`, `WatchJoinRequests`,
`AdmitMember`, `DeclineJoinRequest`; phone requests behind Face ID, RFC 0052; the add-key two
step with a compare code, RFC 0047). Decided: the second carries the item and the first lends
its compare code; the third is not used (it needs the person at the machine that holds the
file, which is what fails here).

- Gateway side: `WatchAgentAdmits` (owner-class stream, whole list on each change, as
  `WatchJoinRequests` is) feeds the terminal app. It is one new stream, not a second table: the
  pending requests live in the one in-memory structure the join requests use for expiry,
  dedupe by key and wake-up, extended with a `kind` (`device` or `agent_admit`), so
  `ListJoinRequests` may list both for an admin tool and `device_kind` stays as it is.
- Phone: the terminal app, signed in as the owner, publishes a `PhoneItem` of kind
  `agent_admit` (RFC 0052 carries kinds as opaque strings; the app owns the list), level
  `now` only when corroborated (R2a 5), title "Replace a revoked agent key?", answers `approve` and `deny`, deadline = the request's expiry with `deadline_action` `deny`.
  The item and its detail keep two groups visibly apart. VERIFIED (checked by the gateway
  against the log): the credential it replaces, its fingerprint and revoke time, the new key's
  fingerprint, role and grants, the compare code. CLAIMED BY THE HELPER (unverified, R2a 9): the
  host label and the helper path. A claimed field is never in the title or the push line. The
  phone renders the fields from the canonical signed bytes. The detail's `canonical` bytes
  hold the digest fields of R2, so the phone's signed answer
  (RFC 0052, Face ID, P-256 answer key) covers `hash` of exactly this request.
- Desktop: the same item reaches the notifications of the terminal app on the Mac; a plain
  `ahto` client with no app lists it with `ahto identity requests` only if a later step adds it;
  this RFC does not require that command (the owner is not asked to run one).
- Who signs the digest. Two options, shown here neutrally with their conditions; the owner
  decides between them in an ask. Never a general owner credential for a phone.
  - **A: the terminal app signs.** It verifies the phone's answer and signs with its owner
    credential. Conditions: it signs only items it published itself; it recomputes the digest
    from its own copy and from the gateway's copy and refuses on any difference; it checks the
    answer against item id, hash, nonce and expiry, each used once; it is limited to kind
    `agent_admit`, role `member` and grants within the ceiling; it logs each use.
  - **B: the phone's Secure Enclave key is bound as a credential scoped by purpose to
    `agent_admit` only** (the `purpose` field of issue 1784), with Face ID per signature and no
    terminal app in the loop. B is valid only when all of these hold:
    1. The gateway enforces the scope at the signer check: a credential with purpose
       `agent_admit` is refused for every other kind of change, and on an admit it is refused
       unless the role is `member` and the grants are within the agent ceiling. Enforcement in
       the phone or the app does not count.
    2. The bind entry is signed by an existing live owner credential, after Face ID on the
       phone. The phone never binds itself.
    3. The credential can be revoked alone.
    4. The key is non-exportable, in the Secure Enclave, with biometry on each use.
    5. The phone renders what it signs from the canonical bytes.
  How they differ: A keeps the owner key on the Mac and works only while the app runs; it is
  limited by the app's code. B approves with the Mac off and adds one credential to the log; it
  is limited by the gateway's check, which is the stronger limit. In both options, an item
  without local corroboration (R2a 5) cannot be approved from the phone.
  In both, the gateway sees one signature and checks it against the log; the audit row
  (`ExportAuditEvents`, RFC 0052's event kind plus `agent_admit`) names the item, the
  credential id and the peer.

### R4. After the approval: one rewrite function

The helper watches its request (`WatchAgentAdmit(request_id)` with the nonce as its proof of
being the filer; a stream, not polling) and wakes at approve, decline or expiry. On approve it
signs in with its new key (`identity.SignIn`), calls `listLocalAgent` (so the credential it
replaced is dropped from the node's agent list, study 0115) and rewrites its helper entry.

The rewrite is the code `ahto setup` uses today (`refresh` and `handshakeHelper`: the new
helper must pass one `tools/list` before the old entry goes). Step 1 moves it, and the three
copies of the remedy text, into one function:

```go
// nextStep says what a refused sign-in needs next: an approval that is waiting (code, host,
// expiry), or the fallback command when no request can be filed (no gateway reachable, no
// device paired). doctor, setup's repair, errNoSignIn and memberSessionOf's refusal call it.
func nextStep(ctx context.Context, cfg Settings, p entryPath, reason signInReason) step
```

Only `nextStep` knows the wording. When it is run by the helper and the request is approved,
`repairHelper` (extracted from `agentSetup.refresh`) rewrites the entry; `ahto setup` and the
helper call that one function. A helper that is a `--helper-prefix` container entry rewrites
nothing itself (the file is on the host): it exits with the approval-waiting text, and the
next `ahto mcp-headers` run after the approval finds its key admitted and prints headers.
The entry text is not rewritten from inside the container: its helper command is unchanged and
works again once its key is admitted, and `ahto doctor` shows it live. A host helper rewrites
its own entry.

### R5. Rate limits, dedupe, expiry, deny

- One pending request per helper path: the key is `(fingerprint of the agent key)`, so a helper
  path has one key file, and a second filing with the same key returns the first request
  (idempotent, same code). Several helpers started at once make one request because
  `lockAgentKey` serialises them and the second finds the request id in a file beside the key
  (`<key>.request`, mode 0600, holds the id and nonce, no key material).
- Caps: at most 3 pending requests per source address, at most 16 pending in all; the 17th
  is refused `too_many_pending` and the helper reports it once. A request is filed at most once
  per key per 60 seconds; a refusal returns `retry_after`.
- Expiry: 5 minutes by default, renewable by the helper (`RenewAgentAdmit`, same nonce) up to
  30 minutes in all, so a person who is away is not woken by a request that will lapse before
  they look. After expiry the entry is dropped and the item is closed on every device.
- Deny and expiry end the request. The helper reports it once ("not approved: <reason>") and
  backs off: it files no new request for 10 minutes (a marker `<key>.denied` with the time,
  checked first, a stat and a read) and doubles that on each further denial up to 24 hours. A
  deny by the owner is also told to the gateway as a "decline for this key" held in memory for
  the same time, so a different helper path with the same key does not ask again. A person who
  wants to be asked sooner removes the marker file; the text does not say to.
- Memory: a request is a few hundred bytes; a request that is never answered is dropped at its
  expiry; goroutines of watchers end with the request (R9 soak).

### R6. Threats

| Threat | What it can do | What stops it |
| --- | --- | --- |
| A stolen helper file (the agent key at `agent-key`) | Signs in as the agent member, read-only, until revoked; cannot approve anything | Unchanged by this design: the file is already the credential. Revoke works as today. The new path adds nothing for it: a key that is already admitted needs no request, and one that is revoked is never re-filed: the helper makes a fresh key each time and the gateway refuses a revoked fingerprint (R2a 1). |
| A local process that files requests (malicious or noisy) | Floods the owner's phone, or files a request with a key it controls and a label that looks like the owner's agent | Filing is accepted only on loopback, the local socket and the helper-prefix path, never on a public or `allow_remote` gateway, so a gateway reachable from outside cannot flood the owner or fill the slots (R2a 4); a request must name a revoked agent credential of this node, checked on the log (R2a 2); proof of possession (R2a 3); caps, a phone-item budget and backoff (R5, R2a 8); an uncorroborated item is never at level `now` and cannot be signed from the phone (R2a 5); labels are sanitised and shown as unverified (R2a 9); nothing is admitted without the owner's signature; a denied key is silent for the backoff. The label is untrusted; the defense is the local corroboration of R2a 5, since the owner never sees the helper's stderr. |
| Replay of an approval | An old signature admits a key again | The digest binds key, grants, nonce, expiry; a nonce is single-use and kept in memory for the life of the request and then in the log entry (the admit entry carries the request nonce, so a replay after a restart hits "already admitted"); expiry is checked by the gateway's clock. |
| A request altered between filing and signing | A different key admitted under the owner's approval | The terminal app and the phone show the fields the digest covers and sign that digest; the gateway recomputes the digest from its stored request, never from the approver's copy. |
| An agent the owner revoked on purpose | Asks to come back | The gateway refuses the revoked fingerprint, and the app shows "you revoked this agent at <time>" (R2a 1). |
| Someone who has only the request id or the digest nonce | Watches, renews or reads a request | Every call after filing proves possession with the key or a filer secret apart from the nonce (R2a 3). |
| Grants or target changed at the signer | Approval for a wider role or another gateway | The gateway refuses a role other than member and grants above the ceiling at filing; the signer refuses them again and binds the network id and node credential id from its own pinned view (R2a 6, 7). |
| An approval by a non-owner, a member or a revoked owner key | Admit by the wrong signer | The gateway checks the signer against the log: live, owner role, grant for this kind of change (acceptance test 4 of issue 1789). |
| A request that names a different path than it is | The owner approves "agent helper for X" and it is another file | The path is a claim; the owner sees the fingerprint. After approval the helper's key is what is admitted and the helper writes its own entry only, so a wrong label can cost a wrong admit of a member with agent grants (read-only), never a write. Grants cannot exceed `AgentGrants` (a member's reads). |
| A phone answer relayed by a compromised gateway | A forged approve | RFC 0052: only the app verifies the phone's signature, over item id and hash, and the app then signs with the owner credential; a gateway cannot make either. |

An owner who approves without comparing is not defended (the same limit as RFC 0051 section 7).

### R7. Hot path

`ahto mcp-headers` on success must not get slower. The success path today is: read the session
cache, `GetSession`, print. The new code is reached only on a refusal: the helper reads
`<key>.denied` only after a refusal, never before the first sign-in attempt, and the request
file is read only after a refusal. Expected cost on success: zero added calls, zero added
allocations, zero added files read (a benchmark of the existing `headersWith` test fixture before
and after is a step-2 gate: ns/op, B/op, allocs/op equal within noise). On a refusal the cost is
one extra rpc (`RequestAgentAdmit`) plus one stream, once per backoff period. Gateway side:
`RequestAgentAdmit` is a public rpc, so it is outside `Authorize`; the checks are a map lookup
and a counter, no log read. `SessionError` (study 0113, 2026-12-17) stays at about 100 ns/op
and 0 allocs; the new `agent_unknown` reason adds no work to a session that is live.

### R8. Doctor and the unified step

`ahto doctor` asks the gateway whether a request for this key is open (`ListAgentAdmits` is
not needed: it reads `<key>.request`, then `GetAgentAdmit(id, nonce)`), and prints "approval
waiting (<code>, expires <time>)" instead of the setup line (issue 1789 test 7). `nextStep`
is the one function behind doctor, setup's repair, `errNoSignIn` and the refusal text. The
`ahto identity status -o json` of issue 1784 reports the same step in its `fix` field, so
status, doctor and the helper agree on every fixture (one function behind all three).

### R9. Build steps (each one PR, with its tests)

1. **One next step.** Extract `nextStep` and `repairHelper` from `signinDoctor.fix`,
   `agentSetup.refresh`, `errNoSignIn` and the refusal in `memberSessionOf`; typed
   `signInReason` replaces text matching in `signInOutcome`. No behaviour change; tests: the
   existing doctor, setup and mcp-headers tests unchanged plus a table test that every refusal
   reason gives one wording on all four callers.
2. **Gateway: the request.** Proto and server for `RequestAgentAdmit` (with the proof of possession, the `replaces` check, the revoked-fingerprint refusal, the role and grant ceiling, loopback and local socket only, subject to `protocol.rpcs.deny`), `WatchAgentAdmit`,
   `RenewAgentAdmit`, `GetAgentAdmit`, the in-memory table with caps, dedupe and expiry, the `agent_admit` kind
   beside the join requests, no log write; `proto`, `proto:sdk`, `proto:check`. Tests:
   a deny-all rpc policy refuses it, a public or `allow_remote` gateway refuses it, a revoked
   fingerprint, a live or missing prior credential, an unproven filing and a role or grant above
   the ceiling are refused, a 128-bit nonce, labels sanitised, dedupe by key, one pending request per `replaces`, a second proven filing for the same credential marks both contested, caps, budget, expiry, goroutines back to baseline under `-race`, no log head change
   (acceptance 2), benchmark of `headersWith` before and after (R7).
3. **Gateway: approve and decline.** `ApproveAgentAdmit`, `DeclineAgentAdmit`, the
   `ahto-admit-agent-v1` digest and domain test, the signer check against the log, the admit
   entry written by the gateway with the nonce, the network id and node credential id in the
   digest, approve refused after expiry, a contested request cannot be signed from the phone, the admit entry records `replaces` and a later request naming it is refused `already_replaced`. Tests: acceptance 4 and 5 (altered key,
   grants, nonce, expiry; replay; non-owner, member and revoked owner credential; the agent's
   own session gets `not_offered`).
4. **Helper: file, wait, rewrite.** `memberSessionOf` files the request on a typed refusal,
   waits on `WatchAgentAdmit`, signs in after approval, `listLocalAgent`, `repairHelper`;
   the `.request` and `.denied` files, backoff. Tests: acceptance 1, 3 and 6 (revoked
   credential approved; before approval no admit, no invite, no log write and exit non-zero;
   deny and expiry do not loop; several helpers make one request), soak under `-race`.
5. **Owner's device: the item.** The terminal app publishes the `agent_admit` item (RFC 0052
   kind, answers, deadline) with verified and claimed fields apart, the local corroboration mark
   and level `now` only when corroborated; the signer of option A or B as the owner decides; the
   desktop notification. Tests: the item carries fingerprint, host label and compare code; a deny
   closes it everywhere; audit row. Needs the terminal app's own PR (outside this repository).
6. **Doctor, status and docs.** `doctor` and `identity status` show "approval waiting";
   `docs/identity.md#locked-out-of-the-cli` starts with "approve on your device"; PRD 0017
   user story; ADR 0062 and 0087 amended. Test: doctor and status agree on every fixture
   (issue 1789 test 7, issue 1784 test 5).

### R10. Not proven, and open

- Not proven live: any of it; this section is a design. The terminal app's side (step 5) is not
  in this repository and is not read here.
- A gateway with `allow_remote` or `public` set (the demo included) gets no repair (R2a 4); the `ahto setup` line stays the fallback there.
- Decided by the owner, 2026-12-17: option B of R3. The phone's Secure Enclave key is bound as a credential scoped to `agent_admit` only, under all five conditions of R3 (the gateway enforces the scope at the signer check; the bind entry is signed by an existing live owner credential on the desktop after the owner compares the fingerprint the phone shows; it can be revoked alone; non-exportable with biometry on each use; the phone renders what it signs from the canonical bytes). This adds a purpose-scoped bind step at pairing (RFC 0052 pairing, issue 1784 `purpose`). Option A is not built.
- The reason `agent_key_unknown`: the gateway answers every refusal with one text on purpose
  (RFC 0047). A helper on a machine with no log copy (a container-only gateway reached by
  `--helper-prefix`) learns "refused" only; it still files the request, since filing leaks
  nothing (the request is the key it already holds). Whether the gateway should refuse a filing
  from a key that is live and fine (no repair needed) is decided as: it answers `already_live`.
- Container gateways: filing and watching run through the same loopback or `--helper-prefix`
  path as today; nothing new on the wire (issue 1789 item 6).

## 2026-12-21: a workload holds several transport roles, and an admin changes them

Diagram: art-3862288028aa307a152e

Asked: a public relay node needs the relay role beside member and bootstrap, and the admin API
(`AdmitWorkload`) took one `TransportRole` and wrote `1 << (role-1)`. Found (src/p2p/snapshot.go
`KindAdmit`, src/p2p/authority/found.go `admit()`): the log already keeps the roles as bits of
the admit entry's Arg, and a log founded from v1 already writes several; `Policy.relays` reads
the relay bit and `memberNode` the member bit (src/p2p/relay.go). Only the API could not write
more than one. The log also refuses an admit of a live peer (reader 5 on), so a role change is a
revoke of the admission and a new admit.

Decided: `AdmitWorkloadRequest.transport_roles` (repeated, field 4) is ORed with the old
`transport_role`; neither set stays member; client beside any other role is refused, as Policy
treats a client apart (it is no relay and no member node); an unspecified role in the list is
refused. The role change is `bool replace` (field 5) on the same call, not a new RPC: it shares
the admin check, the name and role validation and the response, and a second RPC would repeat
all of that. With replace the call writes the existing revoke draft for the workload (the one
`Revoke` uses) and then the admit with the new bits, the same name (a name in the call renames)
and the same expiry. The entries are two commits, so a failure of the second says the workload
is revoked and not admitted now. Role grants hang on the admission's hash, so the revoke ends
them; replace reads them before the revoke and writes each again after the admit (expired ones
are dropped), and a failed write names the grants not restored (2026-12-21).
Other peers see a brief revoke, so live connections to the node may drop. `Workload.transport_roles` lists every role; `transport_role`
stays the first. The command line is `ahto identity admit-workload` (`--role` repeated,
`--replace`): no command called `AdmitWorkload` before, and `ahto p2p admit` is the v1 file log's.

Built: src/identity/workloads.go, proto/ahto/identity/v1/identity.proto, cli/identity_workload.go,
docs/identity.md, docs/p2p.md, docs/commands.md. Not proven live: a real relay node reserving on a
node admitted this way.

## 2026-12-23: a removal already read stays when the log needs a newer reader

Diagram: art-56d061d6185d73b3e7bf (artifacts/diagrams/removed-node-stays-out-newer-log.json)

Asked: what a node on an older version does with a peer whose removal it has read, once an entry
raises the log's reader version above its own. Found: `Snapshot.Admits` and `transportRoles`
answered "not named" for every peer while the log was blocked, so the older rules (the v1 log,
the enabled `peers:` entries, the bootstrap pins) decided also about a peer the log had removed.

Decided: the part of the log read before it was blocked still counts for a removal. While the
log is blocked, a peer whose grant was removed or has run out is refused by name; every other
peer goes to the older rules as before, so a network with nodes on two versions stays connected.
"Neither removed nor run out" is one function, `Grant.countsAt`, used by the readable log and the
blocked one. A peer the log never names is unchanged.

The end of an admission is judged by the clock now, so an admission that ends after the log was
blocked is refused from that moment too.

Not covered, both ended by upgrading the older node:

- A removal written after the reader version was raised cannot be read by the older node.
- Neither can a new admission or a longer time. A node that was removed and admitted again, or
  whose time was extended, in an entry the older node cannot take is refused there, although it is
  a member. Before this change the older rules could let it in. Refusing is the safe side: the
  removal or the end was signed and read, and the later entry cannot be known.

Built: src/p2p/snapshot.go (`countsAt`, `AdmitsAt`, `Admits`, `transportRoles`). The gater, the
relay, the join service and `GetMember` read the answer through these. Proof:
src/p2p/rtfallback_test.go (`TestRemovedNodeStaysOutWhenLogIsBlocked`,
`TestRemovedNodeRedialWhenLogIsBlocked`, `TestRemovedNodeRolesWhenLogIsBlocked`,
`TestExpiredNodeStaysOutWhenLogIsBlocked`) and `BenchmarkPolicyAllowedV2`. Not proven live on two
nodes with different versions.

## 2026-12-29: a founding is brought up to date when its sign-in first runs

Diagram: art-11bdc0523a120e809fd1 (artifacts/diagrams/founding-up-to-date-at-first-sign-in.json)

Asked: the identity log and the member log name the same devices when sign-in begins.

Found: `foundNetwork` writes the founding once, with the live members of the member log at that moment. Sign-in runs
with it only from the next start of the gateway, and the member log can have new entries by then.

Decided: the first start with sign-in compares the two and adds what the founding lacks: a revocation for a workload
the member log names as removed or run out, an admission for one it has since. A workload it does not name stays, so a
member log that was lost or begun again takes nobody out. One that is not there, or that another CA began, changes
nothing and is named in the gateway's log.

It only adds entries, so the genesis, the fingerprint and every entry before stay. No entry is stamped before the
founding's last one, so a founding made while the clock was ahead does not keep the gateway from starting. The node key
signs, which the founding made its admin. Once the network's group has run, its own log counts and the file is not
touched. A founding this node did not write is left alone.

Built: `authority.Carry` (src/p2p/authority/found.go) and `freshFounding` (cli/p2p_members.go), called in
`p2pRuntime.apply` before the authority member starts. Proof: `TestCAInitFounds`.
