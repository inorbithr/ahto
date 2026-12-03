---
kind: rfc
number: 36
title: Formal specs for the p2p protocols, checked with TLC
status: draft
date: 2026-12-01
public: false
summary: "Every RFC that adds or changes a protocol between nodes gets a TLA+ spec of its safety properties, and of liveness where it matters, before its code. Specs live in atlas/specs as a .tla and small-constant .cfg files; the RFC links its spec, and a spec changes in the same PR as its protocol. `mise run spec:check [name]` runs TLC from one pinned, SHA-256-checked tla2tools.jar cached outside the repo; it is opt-in and in no default gate. TLC is bounded model checking, not proof. A window the code leaves open is a property in the spec with a cfg that expects it violated. Every counterexample TLC finds in a kept property becomes a Go regression test. The first spec is the v1 membership log, sync and gater."
---

# Formal specs for the p2p protocols, checked with TLC

## Asked (owner, 2026-12-01)

Add formal specification to ahto: TLA+ specs for the protocols, written before their code,
with a check that is opt-in and costs nothing to anyone who does not run it. The maintainer
agreed to the shape: a clone of its own, an opt-in `spec:check` task, one pull request.

## What exists (read 2026-12-01, main at 1e7013e)

- **Protocols between nodes, all in `src/p2p`.** The v1 membership log (`members.go`), its
  sync over the `members` stream (`node.go`, `sync.go`), the connection gater (`gater.go`),
  the v2 log with guardians and quorums (`logv2.go`, `snapshot.go`, `quorum.go`), and the
  authority group with leases and co-signing (`src/p2p/authority`). RFC 0008 names the
  network, RFC 0014 the v2 log and recovery, RFC 0030 agent dispatch to a peer, RFC 0034
  organizations and what a node shares with each.
- **One model already exists, in Go.** `TestModelLeases` (`src/p2p/authority/model_test.go`,
  RFC 0014) explores the lease protocol, the sequencer and rekeys: every interleaving to depth
  5, then seeded random walks, checked against the revocation bounds with the real
  `leaseHolds`. `TestModelCatchesBrokenRules` breaks five rules one at a time and each is
  caught. Study 0023 reports its numbers. It runs real code, so it finds code bugs a spec
  cannot; it covers a depth, not every state, and only leases.
- **No TLA+ anywhere.** No `.tla` file, no TLC task, no spec named in an RFC.
- **Go tests of the v1 log** (`src/p2p/members_test.go`): `TestLog` (forged entries, forks,
  gaps, a stranger's key), `TestMembers` (a revoked member is cut off on a live network),
  `TestPolicyLogDecides` (the gater's decision for live, revoked, unlisted and disabled
  peers). No test covered a delegated key until this RFC's chunk 1.

Sources (checked 2026-12-01):

- Leslie Lamport, *The TLA+ Home Page*, https://lamport.azurewebsites.net/tla/tla.html: the
  language, TLC, the TLA+ proof system (TLAPS).
- tlaplus/tlaplus releases, https://github.com/tlaplus/tlaplus/releases: v1.7.4 (published
  2024-08-05) is the newest release not marked pre-release; v1.8.0 is a pre-release published
  2026-11-28.
- Hillel Wayne, *Learn TLA+*, https://learntla.com/: invariants, temporal properties,
  fairness, and reading TLC's error traces.
- Chris Newcombe, Tim Rath, Fan Zhang, Bogdan Munteanu, Marc Brooker, Michael Deardeuff,
  "How Amazon Web Services Uses Formal Methods", *Communications of the ACM* 58(4), April
  2015, https://doi.org/10.1145/2699417: TLA+ specs of production protocols found subtle
  bugs that tests and reviews had missed, with small models checked by TLC.

## Decision

1. **A protocol RFC gets a spec before its code.** Any RFC that adds or changes what nodes
   send each other, or what a node decides from it, writes a TLA+ spec of its safety
   properties first, and of liveness where a property has to happen eventually (a revoke
   takes effect, a lease ends). The RFC names the spec and each property in its text.
2. **The spec changes with the protocol.** A pull request that changes a protocol's
   behaviour changes its spec in the same PR, and `spec:check` passes on it.
3. **Specs live in `atlas/specs/`.** One `<Name>.tla` per protocol, one or more
   `<Name>[.<case>].cfg` beside it, each with constants small enough that TLC finishes in
   under a minute on one worker.
4. **`mise run spec:check [name]` runs them.** Java 11 or newer and one tla2tools.jar, pinned
   by version and SHA-256, cached in the user's cache directory, never committed. No default
   gate runs it (`ci`, `check`, `test` and CI stay as they are).
5. **TLC is bounded model checking, not proof.** A pass means no reachable state of that
   model, at those constants, breaks a property. TLAPS (proofs) or Apalache (symbolic
   checking) may come later for a spec whose bounds are not convincing; neither is part of
   this RFC.
6. **A window is a property too.** When the code does not keep something one would expect,
   the spec states it as a property, and a cfg whose first line is
   `\* expect: violated <Name>` shows TLC breaking it. The check fails if that window
   closes unnoticed, so closing it updates the spec on purpose.
7. **Counterexamples become Go tests.** Every trace TLC finds against a kept property, from
   a real defect or a mutation that shows the property bites, is checked against the Go
   tests. A trace no test covers becomes one.

Why TLA+ and TLC, not more Go models: a spec states the protocol before code exists, so the
RFC's review can argue about it; TLC checks every state of a small model, where a Go model
reaches a depth. Both are kept: the Go model of leases stays, and a spec does not replace a
test that runs the real code.

Why opt-in: the check needs a JVM and a 2.3 MB jar, and a spec run is slower than unit tests.
Nobody who does not change a protocol should pay for it.

## Design

### Layout and the check

```text
atlas/specs/
  MembershipLog.tla              the module: constants, state, actions, properties
  MembershipLog.cfg              the properties the code keeps
  MembershipLog.bootstrap.cfg    the same with a pinned bootstrap peer
  MembershipLog.stale.cfg        \* expect: violated RevokedEverywhereAtOnce
  ...
scripts/spec-check.sh            what `mise run spec:check` runs
```

`scripts/spec-check.sh [-v] [name]`:

- fetches `tla2tools.jar` of the pinned version once, checks its SHA-256 and keeps it in
  the user's cache directory (`~/Library/Caches/ahto/tla` on macOS,
  `$XDG_CACHE_HOME/ahto/tla` elsewhere); a mismatch deletes the download and stops;
- runs TLC once per cfg (`-workers 1`), on a copy of the specs in a temporary directory so
  no trace or state files land in the repository;
- a cfg passes when TLC reports no error, or, for an `expect` cfg, exactly that property
  violated; the script prints one line per cfg with the state counts and the time, the full
  TLC output for a failure, and exits non-zero if any cfg failed;
- `name` is a spec (`MembershipLog`) or one cfg (`MembershipLog.file`); `-v` prints TLC's
  output for every run.

### The first spec: `MembershipLog`

It models the v1 membership log and what reads it, at the level of the code:

- `Log.Append` and `Log.Merge` (`members.go`): an entry is the same, a fork, a bad entry, a
  gap or new, decided by the hash chain and the signer;
- `Node.Sync` and `handleSync` (`node.go`): each side sends the entries the other lacks,
  from one before its head, and merges what it gets; `saveLog` merges the log file and
  writes it back;
- the CLI's `p2p sign` writing an entry into a node's log file, and SIGHUP reloading it;
- the gater (`gater.go`, `Policy.Allowed`): a peer the log names is allowed while live; a
  peer it does not name, only when pinned as bootstrap;
- `Node.enforce`, from a log change or the tick: close every peer the log no longer allows.

It abstracts: signatures and hashes are perfect; there is no time or expiry, and the tick is
weak fairness on `Enforce`; one sync is one atomic step; roles, names, the network id, the
disabled list and the v2 log are out.

Constants of `MembershipLog.cfg`: two nodes, one peer, one delegate key, the CA, logs of up
to three entries. TLC (v1.7.4, one worker) visits 257,305 states, 47,136 distinct, in about
11 s. The bootstrap cfg: 563,761 states, 94,870 distinct, about 20 s.

Properties the code keeps, all checked by `MembershipLog.cfg` and
`MembershipLog.bootstrap.cfg`:

| Property | What it says |
| --- | --- |
| `TypeOK` | Every variable has the shape the spec says. |
| `SignedByAdmin` | Every entry of every copy is signed by the CA or by a key the CA delegated in the entries before it; only the CA delegates; genesis is first and only first. Stated without the spec's own validity check, so a change to that check shows. |
| `GaterAdmission` | A node is connected to a peer only while its own log entitles the peer (named, last entry an admit) or the peer is pinned and unnamed, or while an enforce is due after its log grew. |
| `NoSilentSync` | A sync that both sides report as clean never leaves their logs forked. |
| `RevokeTakesEffect` | A peer the log stops entitling is disconnected, unless a later entry entitles it again (a leads-to property, under the tick's fairness). |

Each kept property was shown to bite by a mutation (`docs/specs.md` lists them): drop the
revoke check in the gater, the admin check in validity, or the fork report in append, or
remove the tick's fairness, and TLC reports a counterexample within seconds.

### What the first spec found

Four windows when it was built (`forkclass` was closed on 2026-12-03, and a fifth cfg, `nowalk`, now shows why its fix needs the walk back), each a property with a cfg that expects it violated. Whether to close one is
a protocol decision for its own RFC; this RFC changes no protocol code.

| Window cfg | Property TLC breaks |
| --- | --- |
| `MembershipLog.stale.cfg` | `RevokedEverywhereAtOnce`: a node that has not synced still serves a peer another node revoked. |
| `MembershipLog.fork.cfg` | `NoFork`: two admins signing into different copies fork the log, and nothing merges it. |
| `MembershipLog.file.cfg` | `NoSilentFileDrop`: an entry signed into a node's file can be replaced when the node saves after a sync. |
| `MembershipLog.forkclass.cfg` | `ForksAlwaysIncident`: kept since 2026-12-03, no longer a window (known window 4). |
| `MembershipLog.nowalk.cfg` | `ForksAlwaysIncident`: the forkclass model without the walk back. A kept window, expected violated: it proves the fix needs the walk back. |

The counterexample to the mutated gater (Sign a revoke, Reload, Enforce, Connect) is the case
`TestPolicyLogDecides` already asserts. `SignedByAdmin` had no Go test for a delegated key:
chunk 1 adds `TestDelegatedKeySigns`.

### Reading and using a trace

`docs/specs.md` is the how-to: when a change needs a spec, how to run one, how to read TLC's
"The behavior up to this point is" trace state by state, and how to turn it into a Go test
(the actions name the Go functions; the test drives them in the trace's order and asserts
the property).

## Chunks, each with its grouped tests

1. **This RFC, the check and the first spec.**
   - Build: `atlas/specs/MembershipLog.tla` and its six cfgs, `scripts/spec-check.sh`, the
     `spec:check` task, `docs/specs.md`, and pointers in `AGENTS.md`, `atlas/README.md` and
     the docs sidebar; `TestDelegatedKeySigns`.
   - Tests: `mise run spec:check` passes all six runs; each mutation above fails the
     expected cfg; `TestDelegatedKeySigns` fails when `apply` keeps an undelegated key.
   - **Built (2026-12-01):** as above. All six runs take under a minute on one worker.
2. **Invite and join (RFC 0034, chunk 3).** The invite's checks and the first sync after a
   join: a node that joins never trusts a log whose genesis the fingerprint does not name.
   - **Built (2026-12-02, issue #286):** `InviteJoin`; see the last section.
3. **Data out (RFC 0034, chunk 5, with RFC 0008 chunk 5).** Announce, serve, fetch and
   dispatch with the share list: nothing leaves for a repository the node does not share, in
   every interleaving with a share removed by reload. Written before that code.
   - **Built (2026-12-03, issue #286):** `DataOut`; see the last section.
4. **Dispatch (RFC 0030).** A run is accepted, run and answered at most once per request,
   and a peer that loses its admission mid-run gets no result.
5. **The v2 log and quorums (RFC 0014).** Guardian quorums, `adminAt` and recovery. Leases
   and co-signing keep the Go model as their check; a spec of them is written only if that
   model's depth stops being convincing. The first spec of this chunk is the guardian
   quorum: opening, cancelling and closing a quorum, and the epoch certificates it signs
   (`openQuorum`, `cancelQuorum` and `live` in `src/p2p/quorum.go`; `VerifyCert`, `Next`
   and `Renewal` in `src/p2p/epoch.go`).
   - **Built (2026-12-03, issue #286):** `LogV2` for `adminAt`, delegation and recovery; see the last section.
   - **Built (2026-12-02):** `atlas/specs/GuardianQuorum.tla` with two kept cfgs and three
     windows. The main cfg (three keys, a set of two with k = 2, one request open) checks
     12 invariants and `ChangesOnlyByQuorum` over 544,227 distinct states in about 1m40s;
     `twoopen` (two requests open) checks the invariants in about 1m30s. Each kept
     invariant fails when the rule behind it is broken (`docs/specs.md`).
   - **Found:** three windows, each a cfg that expects its invariant violated.
     - `renewlock`: `Renewal` is the same body only while it is asked before not_after plus
       a day. A guardian that signed a renewal that was not installed refuses the later one,
       so with more than n − k guardians locked, the epoch is renewed only by a set change.
       A liveness limit, not a safety one. `TestGuardianRefusesLaterRenewal` pins it in the
       code, and RFC 0014 now states it beside "a retry gets the same bytes".
     - `stalecert`: after a set change, the cert in force is signed by the set it replaced
       until the next epoch. The code marks it stale; the spec keeps that (`StaleIffChanged`).
     - `twobodies`: the old set signs one renewal and the new set a later one, so one epoch
       has two bodies with k signatures each, from different sets. Within one set, two
       bodies are never both signed by k (`OneBodyPerEpochPerSet`).
   - **Not changed:** the code. Whether guardians should accept a later renewal step for
     the same epoch is a proposal for RFC 0014, not part of this chunk.
6. **The spec check in CI (proposed; waits on the owner's go, not built).**
   - Design: a workflow of its own, `.github/workflows/tla.yml`, apart from `ci.yml`. It
     runs on pull requests and on main, only when a path under `atlas/specs/` or `src/p2p/`
     changes, and runs `scripts/spec-check.sh`. The runner's JDK runs TLC, and the jar is
     cached under a key made of its pinned SHA-256, so a cached jar is still checked before
     it runs. Each cfg gets 120 s; a cfg that runs longer fails the job.
   - It is not a required check at first, so a run that is skipped (a PR that touches
     neither path) never blocks a merge or `ahto-release.sh`. It stays out of `mise run
     ci`, `check` and `test`, which keep needing no Java.
   - Tests: a PR that changes only `atlas/specs/` runs it and passes; a PR that changes
     neither path does not run it; a cfg with a broken invariant fails the job and shows the
     trace.
   - When it has passed on main for a while, a later decision may make it required for PRs
     that touch those paths.

## Risks

- **A spec drifts from the code.** A spec is a second description and can say something the
  code does not do. Each action names the Go function it models, the mutations show each
  property can fail, and a protocol PR changes its spec in the same PR.
- **Small constants miss a bug.** Two nodes and three entries cover the interleavings of the
  sync and gater rules, not scale. The spec says its bounds; a bound that matters gets a cfg
  of its own.
- **The jar or the release changes.** The version and the SHA-256 are pinned; a mismatch
  stops the check rather than running another binary.
- **Nobody runs an opt-in check.** The protocol RFC names its spec and the PR shows the
  `spec:check` output; a reviewer asks for it. Chunk 6, once it is approved, runs it on
  every PR that touches a spec or `src/p2p`.

## Not in this plan

- TLAPS proofs and Apalache.
- Running `spec:check` in `mise run ci`, `check` or `test`, or as a required check. The
  workflow in chunk 6 runs it on its own and is not required.
- Closing the windows the first spec found; each is a protocol change with its own RFC.
- Specs of the v2 log, leases and co-signing (chunk 5 above), data out and dispatch (chunks 3 and 4; dispatch is built, see the last section; data out and the v2 log are built, see the last section).
- PlusCal; the specs are plain TLA+.

## Built: chunk 6 (2026-12-02)

`.github/workflows/tla.yml` runs `scripts/spec-check.sh` as designed above: on pull requests
and main, for `atlas/specs/**`, `src/p2p/**`, the script and the workflow, with 120 s per cfg
(`SPEC_CHECK_TIMEOUT`) and the jar cached. It is not required. The decision and its proof are
in ADR 0038.

## Built: invite and join, chunk 2 (2026-12-02, issue #286)

**Asked.** Issue #286: model the remaining protocols as specs. This pull request takes one,
invite and join. Data out, dispatch and the v2 log stay open.

**What `InviteJoin` covers** (`atlas/specs/InviteJoin.tla`, read against main at 0ab08ce):

- `p2pInvite` (`cli/p2p_invite.go`): the CA signs an invite over `ahto/p2p-invite/v1\n`;
  at most 168 h; no invite for a psk network or for a network without bootstrap peers.
- `openInvite`: the signature verifies under the key of the genesis the invite carries, the
  invite has not expired, and the genesis hash equals the fingerprint handed over out of band.
  A hostile party can send a changed invite, one signed with its own key, or a genuine
  signature on other content; the model offers all three.
- `p2pJoin`: refuses a network already in the settings file, then writes the settings, the
  one-entry log and the key, in that order; a crash may stop it between any two writes.
- The first sync (`node.New`, `Sync`, `Log.check`): a missing log file is an empty log that
  fills from the bootstrap peers; a bootstrap peer serves only a prefix of the real log, and
  only to a node the log admits; a hostile one serves its own log. `Log.check` makes the
  genesis name the CA key of the config.

Kept (6 invariants, plus `PskOnlyToAdmittedNode`): a join happens only on a verified invite; the
TTL is bounded; the writes go in order; an invite alone gives no log beyond the genesis
before the admin admits the peer id; a joined node's log is rooted in its CA key and holds
no entry signed by anyone else.

**Windows found** (each has a cfg that expects it violated, so closing one fails its cfg):

1. `InviteUsedOnce` (closed 2026-12-03, issue #361; now in `InviteJoin.cfg`): an invite was a
   bearer token. Now an invite carries an id, `admit --invite` writes it into the log, and
   the log refuses a second node under it. A join alone still writes nothing the admin
   sees; the spend is at admit (RFC 0008, "an invite admits one node").
2. `PskOnlyToAdmittedNode` (closed 2026-12-03, issue #374; now in `InviteJoin.cfg`, with `InviteJoin.unbound.cfg` as the window): the invite carried the psk, so a leaked invite gave it away. Now the psk is wrapped to the joiner's node key and handed over only after `admit --grant`; the window is a grant that opens on any node. Binding and freshness (2026-12-03): `GrantOpenedFresh` (in `InviteJoin.cfg`, window `InviteJoin.nocheck.cfg`) says a grant opened was unexpired and the node's own log showed no revoke; the window drops those checks.
3. `HalfJoinRecoverable` (closed 2026-12-02, issue #362; now in `InviteJoin.cfg`): a join that stopped after the settings
   write cannot be run again, because `p2pJoin` refuses a network the settings file names;
   the settings must be edited by hand.
4. `FingerprintPinned` (closed 2026-12-02, issue #363; now in `InviteJoin.cfg`, with a second genesis of the same CA key):
   the fingerprint is checked once, in `openInvite`, and not saved. A node with no log file
   takes any genesis the config's CA key signs. The attacker needs that key, so this is
   defence in depth, not a way in.

**Drift.** This RFC's chunk 2 text said a node "never trusts a log whose genesis the
fingerprint does not name". The code pins the CA key, not the genesis hash. The text is now
accurate: the fingerprint is an input to `openInvite` only.

**Proof.** `mise run spec:check InviteJoin`: the kept cfg, 78,259 states generated, 22,039
distinct, 2 to 6 s on one worker; the four windows each finish in about a second. Mutations
on a copy: dropping the signature check, the expiry check or the fingerprint check breaks
`JoinedOnVerifiedInvite`; dropping the CA test in `Log.Merge` breaks `JoinedLogRooted`;
dropping the TTL bound breaks `InviteTTLBounded`. Dropping the per-entry signer test does
not break anything: the model's hostile peer serves only whole logs rooted in a bad genesis,
so that check is covered by `MembershipLog`, not here. The Go side already tests the
refusals (`TestOpenInvite`, `TestP2PInviteRefuses`, `TestP2PJoinRefusesWhereItCannotSave`);
no Go change was needed.

**Left.** Data out, dispatch and the v2 log (#286). Closing the windows above needs a
protocol change each: a use record for invites, psk invites (#282), a join that can resume,
a saved fingerprint.

## Built: a join that resumes and a pinned genesis (2026-12-02, issues #362, #363)

**Asked.** Close two windows the invite and join spec found: `p2pJoin` refused a network
already in the settings, so a join that crashed after the settings write was stuck (#362);
and the invite's fingerprint was checked once in `openInvite` and never saved, so a node with
no log file took any genesis the CA key signed (#363). Both cfgs move into the main one.

**Found** (main at e7ebec3a, 2026-12-02). `cli/p2p_invite.go` `p2pJoin` returned "in network
already" when `cfg.P2P.Networks` held the id, before the log and key writes.
`src/p2p/members.go` `Log.check` compared the genesis key to the config's CA only, and
`LoadLog` (called by `node.New`, `openLog` and `p2p ca init`) had no fingerprint to check.
`Log.Fingerprint` already is the genesis hash, so no second derivation was needed. No
duplicate of the settings save or the log load was found; the join already reuses
`saveNetwork` and `openLog` shares `LoadLog` with the node.

**Decided.**
- The fingerprint is saved as `p2p.networks[].fingerprint` by the same `saveNetwork` call
  that saves the CA. `Log.Pin` sets it on the log and `Log.check` refuses a genesis whose
  hash differs; `LoadLog` takes it as an argument so the three loads (node, admin tools,
  `ca init`, which passes the settings' value) all check it. Empty means no pin, so networks
  written by hand or joined before this change keep working.
- A network in the settings with no log file, or no key, is a half join. `join` then checks
  that the invite's CA, and the settings' fingerprint when it has one, match, skips the
  settings write, writes a missing or empty log (never one with entries) and makes the key.
  A network with both is refused as before. The psk file is written again only when it is
  missing.
- A half join from before this change has no saved fingerprint. Finishing it saved none at
  first (#383); since 2026-12-02 it does: with an empty fingerprint in the settings, join
  writes the invite's after the CA check (`pinNetworkFingerprint`, sharing the saved-file
  edit with `saveNetwork` through `editNetworks`), so the node pins its genesis from then on.
  Test: `TestP2PJoinHalfJoinSavesTheFingerprint`. The spec is unchanged: it already models
  the pinned state, and an unpinned old node is outside the model.

**Built.** `Network.Fingerprint`, `Log.Pin`, `LoadLog(..., fingerprint)`, `checkHalfJoin` and
the resume path in `p2pJoin`; the spec: `RerunAllowed` accepts a node with the settings and
no log file, `Acceptable` requires the genesis the fingerprint names; `InviteJoin.halfjoin.cfg`
and `InviteJoin.genesis.cfg` are gone and both properties are in `InviteJoin.cfg`.

**Tests.** `TestLogPinsTheGenesis` (src/p2p), `TestP2PJoinFinishesAHalfJoin` and
`TestP2PJoinHalfJoinRefusesAnotherNetworkCA` (cli); `mise run spec:check InviteJoin`: the main
cfg passes with both properties (87,859 states, 22,885 distinct), the two remaining windows
(`twice`, `psk`) are violated as expected.

## Built: dispatch, chunk 4 (2026-12-02, issue #286)

**Asked.** Issue #286: model the remaining protocols. This pull request takes dispatch.
Data out and the v2 log stay open.

**Found** (main at dfc7697c). Data out has no code yet: `Shares` has one caller,
`agent.Server.Dispatch` (`src/p2p/shares.go` says the repository paths of RFC 0008 chunk 5
will ask it too), so there is nothing to model data out against. Dispatch has the share check,
`hold`, the heartbeat `Recheck` and the patch, all in `src/agent/dispatch.go` and `sandboxed.go`.

**Decided.** One spec, `Dispatch`, for the state-dependent checks only: admission, the share
list (swapped whole by a reload) and the live runs. Refusals that depend on the request alone
(egress hosts, provider, lease, URL form) stay Go tests. Time is not modelled; a fair
heartbeat stands for it.

**Built.** `atlas/specs/Dispatch.tla`, `Dispatch.cfg` and `Dispatch.cap.cfg` (kept, 20,287
and 10,425 states, a second each), and three windows: `unshare`, `revoke`, `rerun`. Meaning of
each property and the mutations that break them: `docs/specs.md`. The runner globs the cfgs,
so `scripts/spec-check.sh` needed no change.

**Gaps found against the code** (not papered over; each cfg expects its violation):
1. `FetchOnlyShared`: the share list is asked once, before the fetch (#390).
2. `NoResultAfterRevoke`: `Recheck` runs on the heartbeat only; a patch before the next
   beat reaches a revoked caller (#391).
3. `PatchOncePerRequest`: the caller run id dedupes only while live. By design, no issue.

**Left.** Data out (after RFC 0008 chunk 5 has code) and the v2 log with `adminAt` and
recovery (#286).

## Built: data out and the v2 log, chunks 3 and 5 (2026-12-03, issue #286)

**Asked.** Issue #286: model the two remaining protocols, data out and the v2 membership log
(`adminAt` and recovery), with one cfg per known window.

**Found** (main at 2026-12-03).
- Data out has two real streams today. The members log is sent by `handleSync`
  (`src/p2p/node.go:349`, registered at :233); it has no per-stream `Allowed` check, and the
  gater cuts a revoked peer in `enforce` (:496) and `cutIfDenied` (:510). The authority stream
  is gated by `voter` (`src/p2p/authority/transport.go:43`) and ended by `cut` (:58), which has
  one caller, `lease.go:200`.
- Repository serving has no Go yet (RFC 0008 chunk 5). `Shares.Allows` (`src/p2p/shares.go:105`)
  has one caller, `src/agent/dispatch.go:362`.
- The v2 log: `adminAt` (`src/p2p/snapshot.go:527`) counts flips before an index; `apply`
  (:633) checks time and signer; the genesis fixes the CA (:663); `Delegate` and `Undelegate`
  (:695-708) are CA-only; `LogV2.append` (:1167) splits a fork from a bad entry (:1182). `CheckGuardians` and `RecoveryReady` differed
  (handled in #442 at the proposer and the signer, see below), and `RecoveryReady` has one non-test caller, `cli/p2p_guardian.go:174`.
- No entry kind changes the CA after the genesis, although RFC 0014 "Recovery" speaks of
  re-signing after a compromise.

**Decided.** Two specs, one cfg set each, bounded to finish in seconds. A shared module,
`Common.tla`, now holds `IsPrefix`, `Comparable` and `DelegatedAt`; `MembershipLog` and
`LogV2` both extend it, so the three operators exist once. `RepoOnlyShared` is a design rule
for code not yet written and cites no Go. The v2 main cfg uses a log of three entries, two
times and two nodes (306,009 states, about 5 s); a log of four takes about a minute and was
dropped to keep CI well inside its 120 s limit.

**Built.** `atlas/specs/Common.tla`, `DataOut.tla` with `DataOut.cfg` and three windows
(`revoke`, `unnamed`, `voter`), and `LogV2.tla` with `LogV2.cfg`, `LogV2.guardians.cfg` and
two windows (`forkclass`, `carekey`) and the kept `recovery` cfg (a window until #442). Meaning of each property and its
mutation: `docs/specs.md`. Mutations that fail as expected: dropping the `shared` guard in
`ServeRepo` breaks `RepoOnlyShared`; `<=` for `<` in `AdminAt` breaks `ClassifiedByIndex`.

**Known windows** (each open one has a cfg that expects its violation; the model checks the property, it does
not describe an attack):
1. `NoLogAfterRevoke` (`DataOut.revoke`): closed on 2026-12-03 (#446). `handleSync` wraps the
   stream in `src/internal/peerconn`, which asks `Policy.Allowed` on every read and write; the
   model now checks the property and the cfg expects it to hold.
2. `LogOnlyToNamed` (`DataOut.unnamed`): by design for a bootstrap node.
3. `NoAuthAfterRemoval` (`DataOut.voter`): closed on 2026-12-03 (#446). The authority stream
   uses the same wrapper with `voter` as the check; the cfg expects the property to hold.
4. `ForkAlwaysIncident` (`LogV2.forkclass`, `MembershipLog.forkclass`): fixed on 2026-12-03,
   no longer a window, in both logs through one rule, `classify` and `sameBranch`
   (`src/p2p/members.go`), with one timeline type, `flips`, for the admin of a key at an index.
   A differing entry is judged only when its signature verifies and it chains on the entry we
   hold before it (`sameBranch`, which compares `Prev`): the signer must have been an admin at
   that index in our own log, otherwise it is a bad entry. An entry that chains elsewhere is
   neither: it is `ErrDiverged`, "cannot tell", logged at debug and not an accusation, so a key
   we never named cannot make a node log an incident. The v1 sync then walks back (`walkBack`
   in `src/p2p/node.go`): it syncs again announcing a shorter length and head (1, 2, 4 entries
   back), the sender sends from the entry before the announced length, as an old peer already
   does, and the first divergent entry chains on ours and is classified. Without the walk the
   longer side's first entry could be signed by a key delegated only on its own branch and the
   fork would stay hidden; `TestSyncFindsHiddenFork` fails on the earlier code, and
   `MembershipLog.nowalk` (`Walk <- NoWalk`) is expected violated while `MembershipLog.forkclass`
   holds. One walk runs per peer at a time (a trigger that finds one running is dropped), so a
   peer that keeps sending diverged syncs cannot make a node open streams without bound. v2 has no
   network sync in the tree, so it only classifies. An honest peer is never
   called malicious: a mixed-version pair gets the same walk.
5. `NewSetRecoverable` (`LogV2.recovery`): was a window; kept since #442 (see below): honest guardians do not complete a weak set.
6. `CompromisedCAReplaced` (`LogV2.carekey`): the model has no entry that replaces the CA
   after the genesis; tracked in #441.

The state checkpoint in `src/p2p/checkpoint.go` holds no entry. `KindCheckpoint` (`src/p2p/snapshot.go:808`) is a CA-signed entry whose `apply` only checks the length of its state hash; it changes neither the admin timeline nor the CA, so `LogV2` leaves it out.

**Left.** The repository-serving code of RFC 0008 chunk 5 must keep `RepoOnlyShared` and its
spec must follow it. Leases and co-signing keep the Go model as their check.

## Built: a guardian set recovery cannot use is refused where one node chooses (2026-12-03, issue #442)

**Asked.** The log took any guardian set `CheckGuardians` accepts (1 to 32 distinct Ed25519
keys, `n/2 < k <= n`), while `RecoveryReady` refuses `k >= n` and `2k - n <= 1`. A 2 of 3 or
3 of 3 set could become authoritative and then never be recoverable.

**Found.** The model window `NewSetRecoverable` (`LogV2.recovery`) reproduced it. In the code
the two rules lived in two places: `CheckGuardians` in `openQuorum`, and an inline n and k
test inside `RecoveryReady`, asked by the CLI alone. A rehearsal uses one throwaway key with
`k = 1`, so it cannot take the stricter rule. A set changes only when the old guardians sign
it (`signQuorum`), so a weak set is an administrator mistake, not an attacker path.

**First attempt, withdrawn (draft #456 at 928024e5).** It made `openQuorum` refuse a weak
set and bumped `VerifyVersion` to 2. Review found that `openQuorum` runs in replicated apply
(`src/p2p/snapshot.go:909`, reached from `LogV2.append` :1207 and from the authority FSM,
`src/p2p/authority/fsm.go:25`) and in load, `Restore` and `startSigned`. A stricter apply check
is not safe to ship: an old weak entry stops a member from starting, a changed `VerifyVersion`
splits nodes that hold a signed checkpoint (they skip replay) from those that replay, and in a
mixed cluster a new follower rejects an entry the old leader committed, so Raft forks. A
cancelled or expired weak request never changed the set, yet replay would still reject it.

**Decided.** Apply and replay must not reject anything they accepted before, so `openQuorum`
stays on `CheckGuardians` and `VerifyVersion` stays 1. A weak set is refused only where one
node chooses, which cannot fork: when it is proposed (`identity.SetGuardians`, through
`CheckNewGuardians`) and when a guardian signs (`Quorum.Signable`, asked inside
`Guardian.SignQuorum`, the one function every signing path calls). A request for a weak set can still be opened by an old node, but
it cannot complete while guardians refuse to sign. The rule is one function, `RecoverableSet`,
folded from the inline test in `RecoveryReady`. A node that loads or applies a log whose
current set fails it warns once per set in its log (k of n, cannot recover, rotate it), from
`LogV2.publish`, so an old weak set stays readable. No new entry kind is needed. A CA-signed
cut-over entry that replaces a weak set without the old guardians would work, and is a
follow-up.

**Built.** `RecoverableSet`, `CheckNewGuardians` and `Quorum.Signable` (`src/p2p/quorum.go`),
the warning (`warnWeakSet`), the `SignQuorum` refusal (`src/p2p/authority/guardian.go`) and the
`SetGuardians` call. Tests: `TestGuardianChangeMustRecover` (the log still opens weak
requests; signing and proposing refuse them), `TestWeakGuardianSetWarns` (a weak-set log
loads and warns), the weak cases in `TestGuardianSignQuorum` (fail without the check), and the weak cases in `TestSetGuardiansRefused`. `LogV2.tla`
may start weak, takes any `CheckGuardians` set in the log, and lets a change complete only
under `Recoverable`, modelling honest guardians who refuse to sign a weak set;
`NewSetRecoverable` is `~weak`, and `LogV2.recovery.cfg` expects a pass (12529 states).
With the `Recoverable` conjunct removed, `mise run spec:check LogV2.recovery` reports the
invariant violated.
