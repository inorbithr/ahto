---
kind: rfc
number: 61
title: A never-share list keeps private repositories off every way out
status: proposed
date: 2026-12-16
public: true
summary: "A node-local never_share setting names repository globs that nothing may let out of this node: no share glob however wide, no bundle publish, no scoped grant or remote admin read, no dispatch list and, when it is built, no peer fetch. It is not a fourth gate. It folds into the one exposure rule RFC 0056 step 10 asks for: Shares.Allows and Shares.Barred are the single place every data-out path asks. A config that names a barred repository outright in a share or in agents.dispatch.repos refuses to start; a wildcard is fine and is filtered when it is asked. The owner on this machine reads everything as before."
---

# A never-share list keeps private repositories off every way out

PRD 0017. Amends RFC 0034 (what a node shares) and RFC 0056 (step 10, the one share rule). Builds on
RFC 0047 (grants), RFC 0030 (dispatch). ADR 0082 records the placement. Status: proposed; the
check, the startup refusal and the bundle refusal are built in the same PR, peer fetch is not.

**In plain words.** Some repositories on a node are the owner's own closed code. The owner wants
them searchable on their own devices and on no one else's. Today nothing marks a repository
private: a single wide `share` glob, a bundle publish or a broad grant could let one out. This adds
one list the owner writes once, and every way out asks it first.

## Asked

2026-12-16, the owner: private repositories (closed-source apps) may be indexed by ahto, kept
private to the owner's own devices, with a never-share list that exists before anything is indexed.

## What was found (read on origin/main at e5c28c14, 2026-12-16)

| Claim | Evidence | Result |
|---|---|---|
| No per-repository private flag | `atlas/rfc/0034`, "Repositories carry no owner, visibility or network" | confirmed |
| Sharing is `p2p.networks[].share` globs, empty by default | `src/p2p/shares.go` (`Shares.Allows`) | confirmed |
| Checked for a peer's dispatched run | `src/agent/dispatch.go`, `shareErr` | confirmed |
| Checked for a member's remote read | `src/identity/authorize.go`, `sharedRead` and `shared` | confirmed |
| Admin, loopback, scoped grant and local agents skip the share check | `authorize.go`, the `RoleAdmin` case and the `scopedMember` test | confirmed; a scoped grant and an admin were a way out |
| Repository data does not replicate yet | the P2P streams carry membership, authority, leases, co-sign, join and phone only; peer fetch is RFC 0008 chunk 5, RFC 0013, RFC 0049, unbuilt | confirmed |
| A bundle publishes a whole lake | `cli/bundle.go` `bundlePublish`, `bundle.Build` reads the lake manifest | confirmed; it asked no list |
| Peer dispatch list | `agents.dispatch.repos`, `repoglob.Any` in `Dispatch` | confirmed; the share check follows it |
| Node-local agent list (#1720) | `identity.LocalAgents`, skipped like loopback | the owner's own credentials; kept exempt |

Ways out, then: (1) a share glob that matches; (2) a bundle publish; (3) a scoped grant whose glob
matches; (4) a remote admin; (5) `agents.dispatch.repos`; (6) the node-local agent list; (7) a
public gateway's anonymous reads; (8) peer fetch, once built (RFC 0013, RFC 0049, RFC 0056
`shared_with`).

## Decision

1. **A node-local setting, `never_share`.** A list of repository identity-key globs (`host/path`,
   the same globs as `share` and `agents.dispatch.repos`, `repoglob`). Empty by default. It lives
   in the node's settings, not in the membership log (ADR 0082): it describes this node's own data,
   and a log entry would be seen and could be changed by someone else's admin. A change needs a
   restart, and the p2p reload (SIGHUP) swaps it with the share list.
2. **One rule, not a fourth gate.** `p2p.Shares` already is the one object the share check, the
   dispatch check, the member read check and the future peer fetch ask. It gains the list:
   `Barred(repo)` and `Barring()`, and `Allows` returns false for a barred repository before it
   reads any share rule. So a share glob, however wide, shares nothing barred, and every path that
   already asks `Allows` is covered without a change. The paths that do not ask a share ask
   `Barred` (below). RFC 0056 step 10 ("the share list of RFC 0049 and `shared_with` are one rule")
   builds on this function; it does not add another.
3. **Every way out calls it.**

| Way out | Where | What it does with a barred repository |
|---|---|---|
| A peer's dispatched run | `agent.Server.shareErr` (also the fetch) | refuses, naming `never_share`; no row, no sandbox |
| A member's read | `identity.Service.shared` through `Allows` | refuses |
| A scoped grant, a remote admin, a member | `identity.Service.barredCall`, before roles are read | refuses a call that names it or spans repositories |
| A public gateway's anonymous read | `barredCall` on the visitor path | refuses the same calls |
| Bundle publish | `cli.refuseBarred`, before the manifest is built, dry run included | refuses; nothing leaves; removed repositories count (rows stay until a gc) |
| `agents.dispatch.repos` | `Shares.Allows` through `shareErr`, plus the startup check | cannot name it; a wildcard is filtered |
| Peer fetch (RFC 0013, RFC 0049) | must call `Shares.Allows` | not built; the rule is stated here so it cannot be forgotten |
| `shared_with` of a task tree (RFC 0056) | its own repository check must call `Shares.Barred` | not built |

4. **The owner is not held to it.** A caller on this machine (loopback) and a credential on the
   node's own agent list (#1720) read a barred repository as before. They are the owner's own
   devices; the phone reads through the node with a grant scoped to those repositories, which is a
   later step (a grant on the phone's credential is on loopback only through the node, never through
   a share).
5. **Startup refuses what would expose it.** `p2p.CheckNeverShare`, called by `Settings.Validate`
   and so by every reload: a `never_share` entry must be a valid glob; a `share[].repo` or an
   `agents.dispatch.repos` entry with no wildcard that a `never_share` glob matches is refused with
   the field named. A wildcard entry (for example `*/*/*`) is allowed and is filtered when checked,
   so one wide share stays harmless.
6. **What a remote caller loses while the list is set.** A call that spans repositories
   (`ListRepositories`, `RunQuery`, `StreamQuery`, `ListFolders`, `WatchSnapshots`) is refused to a
   remote admin, member or visitor; a call that names a barred repository in `repo`, `repository`,
   `repository_id` or `repositories` is refused whatever the role. The error is
   `PERMISSION_DENIED` "private to this node". With no list the cost is one atomic load.

## Limits, said plainly

- A remote call that reads without naming a repository (for example a task read by task id, or a
  function call with no repositories) is not caught by `barredCall`; only a share-gated member is.
  Closing it needs the repository of a task and of a function's input resolved on the way in. Filed
  as a follow-up and a red-team re-test.
- The list is matched on the repository's identity key. Two clones of one private repository under
  different keys need two entries.
- Data already published, or already fetched by a peer, is not recalled (RFC 0034, "Shared once is
  shared"). The list comes first, before any private repository is indexed.
- Process memory, the lake files and the machine's other users are not in this list's scope.

## One list for a later model-request guard

A client of ahto already keeps its own never-send list and secret detectors that refuse, mask or hold
a model request (a scan budget, "new value" only if the session has not sent it before). That guard is
planned to move into ahto's gateway. So this list is the one store and `Shares.Barred` the one
matcher, and the model-request guard (RFC 0063, the model route, open) becomes one more caller of
`Shares.Barred` for its secret guard: it asks whether content in a request
comes from a barred repository, and keeps its own detectors, budget and refuse, mask or hold verdicts.
Nothing else is added to this list for it now, and the guard is not built here; its entries (values
and repositories) must not grow a second store.

## Duplicates and reuse (owner rule)

Reused: `p2p.Shares` and its swap-on-reload, `repoglob`, `Settings.Validate`, the `crawl` catalog
for the bundle check, `errNotShared`'s place in `authorize`.

Duplicates found, and what was done:

- Three repository-glob gates: `share` (`src/p2p/shares.go`), `agents.dispatch.repos`
  (`src/agent/dispatch.go`, `repoglob.Any`) and the scoped `GrantRole` (`authorize.go`,
  `repoglob.Match` on `Grant.scoped`, and again in `scopedForTask`). The never-share list is
  asked once, in `Shares`, by all of them. The three globs themselves stay: they say who may,
  and the list says what never.
- Two copies of the "repo names in a request" walk: `sharedRead` reads the fields `repo`,
  `repository`, `repository_id` and `repositories`; `barredCall` needed the same walk. Both stay for
  now (one resolves and pins, the other only tests); folding them into one walker is a follow-up
  that touches the pinning rule.
- `scopedForTask` repeats the scoped match for task writes; a task write is not a way out of
  repository data, so it is not routed through `Barred` here.
- Three "share lists" (RFC 0034 `share`, RFC 0049's list, RFC 0056 `shared_with`): this document
  does not merge them; it fixes the one function they all call.

## Proof plan

Tests that fail before and pass after: a wide share still refuses a barred repository
(`TestSharesNeverBarsWideGlob`, `TestNeverShareHoldsForEveryRole`); a bundle publish of a lake
holding one is refused (`TestBundlePublishRefusesNeverShare`); a scoped grant glob and a remote
admin do not expose it; `agents.dispatch.repos` cannot name it and a peer's run is refused
(`TestDispatchRefusesNeverShare`, `TestCheckNeverShare`, `TestConfigRefusesSharedNeverShare`); the
owner on loopback still reads it. Bench: `BenchmarkSharesAllows`, `BenchmarkAuthorize`,
`BenchmarkAuthorizeAdmin` against main, and `BenchmarkSharesAllowsNever` with a list set.

## Not decided here

Indexing the private repositories on the owner's machine, the phone's read grant and the
red-team re-test of every data-out path are the next steps, in that order, each after this merges.
