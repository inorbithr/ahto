# Formal specs

This page says when a change needs a TLA+ spec, how to check one, how to read what TLC
reports, and how to turn a counterexample into a Go test. The specs live in `atlas/specs/`;
RFC 0036 is the decision behind them.

```sh
mise run spec:check                     # every spec, every cfg
mise run spec:check MembershipLog       # one spec
mise run spec:check MembershipLog.file  # one cfg
scripts/spec-check.sh -v MembershipLog  # with TLC's full output
```

The check is opt-in: `check`, `ci` and `test` do not run it. The workflow `.github/workflows/tla.yml`
runs it on a pull request or a push to main that changes `atlas/specs/`, `src/p2p/` or the script,
with 120 s for each cfg (`SPEC_CHECK_TIMEOUT=120`); it is not a required check.
CI runs the same `scripts/spec-check.sh` that `mise run spec:check` wraps. It needs Java 11
or newer. The first run fetches TLC's `tla2tools.jar` (v1.7.4), checks its SHA-256 and keeps
it in your cache directory (`~/Library/Caches/ahto/tla` on macOS,
`$XDG_CACHE_HOME/ahto/tla` elsewhere); nothing is written into the repository.

## When to write a spec

Write or change a spec when a change adds or alters what nodes send each other, or what a
node decides from it: the membership log and its sync, the gater, invites and joins, leases,
co-signing, dispatch, or what a node shares. Write it with the RFC, before the code, and name
each property in the RFC's text. A pull request that changes a protocol's behaviour changes
its spec in the same PR and shows the `spec:check` output.

A spec states what must always hold (an invariant, such as "a node is connected only to
peers its log admits") and, where it matters, what must eventually happen (a revoked peer is
disconnected). Keep the constants small: two nodes, one peer and a log of three entries find
the interleavings that matter and finish in seconds.

## The files

| File | What it holds |
| --- | --- |
| `<Name>.tla` | The module: constants, state, one action per Go function it models, and the properties. |
| `<Name>.cfg` | The constants and the properties the code keeps. TLC must find no error. |
| `<Name>.<case>.cfg` | Another set of constants, or a window: a property the code does not keep. |

A window cfg starts with `\* expect: violated <Property>`; it passes only when TLC breaks
exactly that property. The windows record what the code leaves open on purpose or has not
closed yet. Closing one makes its cfg fail, so the spec changes with the code.

| Spec | Runs | What it models |
| --- | --- | --- |
| `MembershipLog` | 3 kept, 4 windows, about a minute | The v1 membership log, its sync and log file, and the gater (RFC 0036). |
| `GuardianQuorum` | 2 kept (12 invariants, 1 property), 3 windows, about three minutes | Guardian quorums and the epoch certificates they sign (RFC 0036, RFC 0014). |
| `InviteJoin` | 1 kept (11 invariants), 2 windows, under a minute | The invite, the join and the first sync after it (RFC 0036, RFC 0034). |
| `Dispatch` | 2 kept (3 invariants, 1 property), 3 windows, a few seconds | A run dispatched to a peer: the checks at accept, the fetch, the heartbeat recheck and the patch (RFC 0030, RFC 0034). |
| `DataOut` | 3 kept (4 invariants, 2 properties), 1 window (`DataOut.unnamed`), a few seconds | What leaves this node for a peer: the members log stream, the authority stream and, as a rule for code not yet written, repository serving (RFC 0034, RFC 0008). |
| `LogV2` | 3 kept (9 invariants), 2 windows, under 10 seconds | The v2 membership log: `adminAt`, delegation, the fork or bad-entry split, and guardian-set recovery (RFC 0014, RFC 0036). |
| `Grants` | 1 kept (9 invariants), 9 windows (each shows a rule's removal), under 30 seconds | Grants between member and admin: what a credential may call from the grants the log gives it, on a node built with grants and on an old one (RFC 0047). |
| `CoSign` | 3 kept (the second has the requester as a holder; the third, `CoSign.sso`, adds the suspension of RFC 0059), 2 windows, about one minute | Holders' approvals of one action on the v2 log: who counts, once, on log time, and what a new set voids; no gate yet (RFC 0050 step 2). Each invariant was shown to fail when its rule is dropped (the requester check, the signature check, the expiry check). With `Sso` it also models the suspension: a suspend never leaves fewer than k live holders (`SuspendKeepsFloor`, window `CoSign.nofloor`), a removal of an ordinary member is ungated and of an admin or holder is not (`OrdinaryMemberUngated`, `AdminRemovalGated`, window `CoSign.noclassd`), and nothing removes by waiting. |
| `SsoLink` | 1 kept (3 invariants), 1 window, a few seconds | One subject, one live person: a provider account links to at most one person that still stands (live or suspended), a removed person frees it, a person admitted again is a new person (RFC 0059 section 5, rules 1 to 3). |
| `LeaderFork` | 3 kept (6 invariants), 3 windows, about 15 seconds | A Raft leader that signs two heads, and the proposed heads stream that catches it: voters swap their last lease answer, a proof drops the lease, stops marked actions and mutes the leader (RFC 0014 "Ordering and checking the log against lying writers", Study 0107 G2). A model of a design: no code does it yet. |

## Reading a trace

When a property fails, TLC prints the shortest behaviour that reaches the bad state, one
state per step:

```text
Error: Invariant GaterAdmission is violated.
Error: The behavior up to this point is:
State 1: <Initial predicate>
/\ log = (n1 :> <<[act |-> "genesis", subj |-> ca, by |-> ca]>> @@ n2 :> ...)
/\ conn = (n1 :> {} @@ n2 :> {})
State 2: <Sign line 172, col 5 to line 175, col 79 of module MembershipLog>
/\ file = (n1 :> <<[act |-> "genesis", ...], [act |-> "revoke", subj |-> p1, by |-> ca]>> @@ ...)
State 3: <Reload line 180, ...>
State 4: <Enforce line 215, ...>
State 5: <Connect line 208, ...>
/\ conn = (n1 :> {p1} @@ n2 :> {})
```

- The first line names the property. "Temporal properties were violated" means a liveness
  property: the trace then ends in a loop ("Back to state N") that can repeat for ever
  without the good thing happening.
- Each `State N` names the action that led to it and where it is in the module. The action
  is the Go function to look at.
- The `/\ var = ...` lines are every variable after that step. A function prints as
  `n1 :> x @@ n2 :> y`: the value `x` for `n1` and `y` for `n2`. `<< ... >>` is a sequence,
  `[act |-> ...]` a record.
- Compare each state with the one before: only the variables the action changed differ.

The trace above is from a gater that ignored revocations: the CA signs a revoke of `p1`
into `n1`'s log file, `n1` reloads it and enforces, and `p1` can still connect to `n1`.

## From a trace to a Go test

Every counterexample TLC finds against a kept property becomes a Go test, unless one
already covers it:

1. Write the trace as steps of the real code: each action is the Go function its comment
   names (`Sign` is `p2pSign` in the CLI writing into the log file, `Reload` is the reload on
   SIGHUP, `Enforce` is `Node.enforce`, `Connect` is the gater).
2. Build the starting state with the test helpers of the package (`testCA`, `admit` and
   `randomID` in `src/p2p/members_test.go`) and drive the steps in the trace's order.
3. Assert the property at the state where TLC broke it.
4. Break the code the way the trace suggests and see the test fail, then restore it.

For the trace above, `TestPolicyLogDecides` already asserts that a revoked peer is refused.
`SignedByAdmin` had no test for a key the CA delegated, so `TestDelegatedKeySigns` covers it.

Each kept property of `MembershipLog` was shown to fail when the rule behind it is broken:

| Change to the spec | Caught by |
| --- | --- |
| The gater admits a named peer without checking it is live | `GaterAdmission` (exit 12) |
| An entry is valid without an admin's signature | `SignedByAdmin` (exit 12) |
| A fork is classed by whether the signer is an admin now, as before 2026-12-03 | `ForksAlwaysIncident` (exit 12, `forkclass`) |
| The sync does not walk back after a divergent entry (`MembershipLog.nowalk`) | `ForksAlwaysIncident` (exit 12, a kept window that proves the walk back is needed) |
| A sync reports a fork as nothing new | `NoSilentSync` (exit 12) |
| No fairness on `Enforce` (the tick never comes) | `RevokeTakesEffect` (exit 13) |

Each kept invariant of `GuardianQuorum` was shown to fail the same way. The first row needs
the `twoopen` cfg: with one request open at a time, no other request is left to clear.

| Change to the spec | Caught by |
| --- | --- |
| A completed change keeps the other open requests | `NoQuorumOutlivesSet` (exit 12, `twoopen`) |
| A request can be signed at its expiry | `NoSignAtOrAfterExpiry` (exit 12) |
| Opening a request allows one past the cap | `AtMostMaxOpen` (exit 12) |
| A change completes without a newcomer's signature | `ChangeHadQuorum` (exit 12) |
| A guardian signs a second body for an epoch | `LockOneBodyPerEpoch` (exit 12) |
| A completed change leaves the cert fresh | `StaleIffChanged` (exit 12) |
| A change completes on the proposed k, not the k in force | `ChangeHadQuorum` (exit 12) |
| A cert is installed with k − 1 signatures | `InstalledByQuorum` (exit 12) |

In the code, `TestGuardianRefusesLaterRenewal` fails when `Renewal` never moves its end past
`now`, the step the `renewlock` window turns on.

What each `Dispatch` property means:

| Property | Meaning | Kept or window |
| --- | --- | --- |
| `AtMostMaxRuns` | No more than `agents.dispatch.max_runs` dispatched runs are live (`hold`). | Kept (`cap` and main cfg) |
| `OneLiveRunPerCallerRun` | One caller run id is live in one run only (`hold`, ALREADY_EXISTS). | Kept |
| `AcceptNeedsAdmissionAndShare` | A run is taken only for an admitted caller and a repository shared with run access. | Kept |
| `RevokedRunEnds` | A run whose caller was revoked ends: the heartbeat stops it or it finishes. | Kept (liveness, fair heartbeat) |
| `FetchOnlyShared` | The repository is fetched only while it is shared. Dispatch asks `Shares` once, before the fetch; a reload between the two does not stop it (#390). | Window, `Dispatch.unshare` |
| `NoResultAfterRevoke` | A caller revoked mid-run gets no patch. `Recheck` runs on the heartbeat only, so a patch before the next beat is sent (#391). | Window, `Dispatch.revoke` |
| `PatchOncePerRequest` | A caller run id is answered once. It dedupes only while live; after the release the same id is a new request. By design (RFC 0030). | Window, `Dispatch.rerun` |

What each `DataOut` property means:

| Property | Meaning | Kept or window |
| --- | --- | --- |
| `ConnNeedsAllowed`, `StreamsNeedConn` | A connection exists only for a peer the gater admits, checked across an `enforce` gap; a stream needs its connection. | Kept |
| `AuthOpensForVoter` | An authority stream opens only for a current voter, or one whose removal is awaiting the next lease-loop `cut`. | Kept |
| `RepoOnlyShared` | Repository data is served only while the repository is shared. A rule for the code of RFC 0008 chunk 5; there is no Go to cite yet. | Kept |
| `RevokeEndsConn`, `RemovalEndsAuth` | A revoked peer is disconnected, and a removed voter's stream ends (with `enforce` and `cut` fair). | Kept |
| `NoLogAfterRevoke` | The members log is sent only to a peer the gater admits, checked against a revoke between two `enforce` runs. Each write on the sync stream asks `Policy.Allowed` again. | Kept, `DataOut.revoke`; before the per-write check it was a window |
| `LogOnlyToNamed` | The log goes only to a peer the log names. Checked against a bootstrap node, which admits a pinned peer before the log names it, by design. | Window, `DataOut.unnamed` |
| `NoAuthAfterRemoval` | Authority traffic goes only to a peer that is a voter, checked against a removal between two `cut` runs. Each read and write on the stream asks `voter` again. | Kept, `DataOut.voter`; before the per-use check it was a window |

What each `LogV2` property means:

| Property | Meaning | Kept or window |
| --- | --- | --- |
| `SignedByAdmin`, `OnlyCADelegates`, `GenesisFirst`, `TimeMonotonic` | Each entry in an accepted log was signed by an admin at its index, only the CA delegates, the genesis is first and times do not go back. | Kept |
| `AdminTimelineMatches` | The flip-count `adminAt` agrees with replaying the log. | Kept |
| `ClassifiedByIndex` | An entry offered at a held index that chains on ours is a fork when its signer was an admin there, else a bad entry; one that chains elsewhere is only diverged, and is not judged. | Kept |
| `NewSetClearsRehearsal` | A new guardian set clears the rehearsal. | Kept |
| `ForkAlwaysIncident` | A fork signed by a key that was an admin at that index in our log is reported as a fork, including one signed by a key later demoted. An entry that chains elsewhere is only diverged; the v1 sync walks back to the entry where the branches part (`MembershipLog.forkclass`, and `MembershipLog.nowalk` shows the fork stays quiet without the walk). | Kept, `LogV2.forkclass` |
| `NewSetRecoverable` | No weak set is completed by honest signers: a change installs only a set that passes the rule `RecoveryReady` holds (`k < n`, `2k - n > 1`; 3 of 4 is the smallest). The log still takes any `CheckGuardians` set, so old logs replay alike; the proposer (`identity.SetGuardians`) and the guardian signing (`Quorum.Signable`) refuse a weak set, and a node warns on loading one (#442). The model may start weak. Shown to fail when the signer refusal is dropped. | Kept, `LogV2.recovery` |
| `CompromisedCAReplaced` | The CA can be replaced in the log. Window (#441): the model has no such entry. | Window, `LogV2.carekey` |

What each `Grants` property means (RFC 0047, P8). Each kept one has a cfg that removes its
rule and expects it broken, so dropping the rule from the model, or from the code it cites,
shows:

| Property | Meaning | Kept or window |
| --- | --- | --- |
| `OnlyAuthorsGrant` | Every grant a node holds came from an entry the CA or a delegate signed. Whether the person who asked was an admin is the gateway's check (`GrantRole` is admin only), not the log's. | Kept; `Grants.forged` drops the signer check |
| `NoEscalation` | A call is allowed only for a need the caller earned (a CA-signed grant or join at its own index, not ungranted, the person not revoked), or for an admin. | Kept; `Grants.readwrites` lets read stand in for `tasks.write` |
| `AdminKept` | Some live credential holds admin after any entry (the last-admin rule over sets of grants). | Kept; `Grants.lastadmin` drops the rule |
| `RevokedHoldsNothing` | A revoked credential is allowed nothing, whatever grants are still in the log. | Kept; `Grants.revoked` drops the live check |
| `OldNodeNeverMore` | A node built before `tasks.write` allows at most what a new node allows on the same log: it fails closed. | Kept; `Grants.oldnode` reads any bit as a reader |
| `GrantIsByHash` | An ungrant takes back the grant it names and leaves the others. | Kept; `Grants.byprincipal` ungrants every grant of the principal |
| `ReplayInert` | An entry offered again at another index adds no grant, also after its ungrant. | Kept; `Grants.replay` drops the chain check |
| `JoinBitsRevocable` | A bit an invite gave can be taken back without revoking the person: an ungrant may name the join (RFC 0047, P2; reader 6), and `RevokeRole` takes a person and a grant name and ungrants every source of it. | Kept; `Grants.joinungrant` drops the ungrant of a join |
| `NoEscalation` (expiry) | A grant with a ttl counts only until its end; admin never expires (reader 7). | Kept; `Grants.expiry` ignores the end and expects `NoEscalation` violated |

The model has one node whose view lags the log: nodes do not talk to each other in it and
every property is per node.

Each kept `Dispatch` property was shown to fail when its rule is dropped: no share test at
accept or no admission test breaks `AcceptNeedsAdmissionAndShare` (exit 12), no cap breaks
`AtMostMaxRuns` (exit 12), no dedupe breaks `OneLiveRunPerCallerRun` (exit 12), and a
heartbeat that never stops a run breaks `RevokedRunEnds` (exit 13).

Two more were shown to fail: dropping the `shared` guard from `ServeRepo` in `DataOut` breaks
`RepoOnlyShared` (exit 12), and counting a flip at the entry's own index in `AdminAt` in
`LogV2` (`<=` for `<`) breaks `ClassifiedByIndex` (exit 12).

## What TLC does not tell you

TLC checks every state of the model at the cfg's constants. A pass says no bug exists in
that model at that size; it is not a proof for every size, and it says nothing about code the
spec does not model. The spec abstracts signatures, hashes, time and the network. Keep the
Go tests that run the real code, such as the lease model in `src/p2p/authority`.
