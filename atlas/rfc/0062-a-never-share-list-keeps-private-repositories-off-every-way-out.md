---
kind: rfc
number: 62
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
   and a log entry would be seen and could be changed by someone else's admin. A change is taken
   on a reload (SIGHUP, or a call that saves a network), which runs `Settings.Validate` first; a
   list with a bad entry is refused whole and the list in force stays, so a bad edit never drops a
   bar (`Shares.SetNever` returns the error instead of dropping the entry).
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
| A scoped grant, a remote admin, a member | `identity.Service.barredCall`, before roles are read | refuses a call that names it; filters it out of every answer (`Redact`); refuses free SQL and an unfilterable empty-repository read while the lake holds a barred repository |
| A public gateway's anonymous read | `barredCall` on the visitor path, and `Redact` | the same |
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
6. **Filter, refuse only where filtering is impossible** (review of #1732, 2026-12-16). While the
   list is set, a caller off this machine who is not on the agent list:
   - is refused, `PERMISSION_DENIED` "private to this node", a call that names something of a barred
     repository anywhere in its request, whatever the role: the repository, a task, an artifact or a
     blob. Since 2026-12-22 the gate and the filter read the same field list (last section);
   - is served the calls that answer across repositories, with the barred ones taken out of the
     answer by `identity.Service.Redact` (`protocol.Options.Redact`, applied in `Stream.Recv`, so
     every surface, unary and stream, gets it): the elements of any list whose rows carry an
     `identity_key`, `repo`, `repository` or `repository_id` that resolves to a barred repository,
     or whose `task_id` is a task of one, judged on the element or on a message it holds at any
     depth (the task of a tree node or of a late task). An answer that is one such record is
     judged the same way since 2026-12-22 ("The filter covers single records").
     That covers `ListRepositories`, `WatchSnapshots`, `Search` (a read with an empty `repo` means
     every repository, and was the leak of the first draft) and the lists of tasks and activity.
     `ListFolders` lists folders of the file system, not repositories, and is served as before;
   - is refused, only while the lake holds a barred repository (`source.Server.AnyRepoKey`, removed
     rows included), the two things that cannot be narrowed: free SQL (`RunQuery`, `StreamQuery`)
     and a read that leaves its repository empty and whose answer has no list of repository rows
     (`filterable`), such as `ListAuthors` without `repo`, or that picks one repository by a commit
     (`picksOne`). A list that bars nothing in the lake
     costs a caller nothing, so one entry cannot break a public site.
   With no list the cost is one atomic load.

## Limits, said plainly

- A function call whose input names repositories is not caught by `barredCall`; only a
  share-gated member is. Closing it needs a function's input resolved on the way in. Filed as a
  follow-up and a red-team re-test. Task reads are covered (round 2 of the review of #1732): a task
  named in a request is resolved to its repository, lists are filtered by the task a row holds or
  names, and a watch of every task (`WatchTasks` with no `task_id`), which has no list to filter,
  is refused while the lake holds a barred repository.
- Totals a backend summed over every repository (`total_size`, `ok_count` of `ListRepositories`, a
  `total` of a search group) are not recomputed after rows are dropped, so a count can include a
  barred repository.
- The `/raw/v1/` blob route and the `/arrow/v1/` routes of the source service were outside
  `Authorize` when this was written. Since 2026-12-16 (#1737) they go through the same
  authorization as the rpcs, so `never_share` reaches them too.
- With identity off (no `p2p` authority member) the gateway has no way to tell its caller from
  the owner, so `never_share` would bar nothing on reads. `Settings.Validate` therefore refuses
  `never_share` on a gateway others reach (`public` or `protocol.allow_remote`) with sign-in off; a
  loopback-only gateway is the owner's and is fine.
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
- Two copies of the "repo names in a request" walk: `sharedRead` and `barredCall` both read the
  fields `repo`, `repository`, `repository_id` and `repositories`. Folded (2026-12-16): the field
  list is `repoFields`, used by `sharedRead` (which resolves and pins), `barredCall` (which only
  tests) and `Redact` (which reads the same names on answer rows). Likewise the owner test
  (`ownerCall`: loopback or the agent list) and the glob check (`badNeverGlobs`, used by
  `SetNever` and `CheckNeverShare`) each exist once.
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
owner on loopback still reads it. For the review of #1732: `TestNeverShareFiltersAnswers` (list,
snapshots and search answers drop the barred repository for a remote admin and a public visitor, not
for the owner), `TestNeverShareEmptyRepoReads` (a search or an empty-repository read, free SQL, and
the same calls served when the lake holds nothing barred), `TestSharesNeverBarsWideGlob` (a bad glob
refuses the list and keeps the one in force), `TestRedactEditsAnswers` (the gateway applies the
edit on every answer). For single records: `TestNeverShareFiltersOneRun`,
`TestNeverShareFiltersOneCrash`, `TestNeverShareReadsEveryFrameOfACrash`,
`TestNeverShareEmptiesTheAnswerOfAWrite`, `TestNeverShareFiltersEveryAnswer` (every method of every
service), `TestNoAnswerNamesARepositoryInAMap`, `TestRedactLeavesARefusedMessageOutOfAStream`.
Bench: `BenchmarkSharesAllows`, `BenchmarkAuthorize`,
`BenchmarkAuthorizeAdmin` against main, `BenchmarkSharesAllowsNever` with a list set, and `BenchmarkRedact`.

## Not decided here

Indexing the private repositories on the owner's machine, the phone's read grant and the
red-team re-test of every data-out path are the next steps, in that order, each after this merges.

## Bench, empty list against main (2026-12-16, same machine, 3 runs each)

`BenchmarkAuthorize` 336 to 359 ns/op on main, 343 to 351 ns/op here; `BenchmarkAuthorizeAdmin`
334 to 339 ns/op on main, 344 to 345 here; both 4 B/op and 1 allocs/op on both. With no list the
new code adds one atomic load in `barredCall` and one in `Redact`, and no allocation.

## The filter covers single records (2026-12-22)

Asked: the filter should treat an answer that is one record as it treats a row of a list.

Decided and built: `Redact` judges the answer itself and every message below it, and drops barred
rows from the lists it holds. `barredCall` still refuses a call that names a barred repository or
task before it runs; this is about answers to calls that did not name one.

| Answer | What the caller gets when it is about a barred repository |
|---|---|
| a row of a list, at any depth | the row is left out |
| one record, on a read | not found, as for a record that does not exist |
| one record, on a write | an empty message: the write has happened and must not read as failed |
| one message of a stream | that message is left out and the stream goes on |
| a crash with a frame in one | not found, whichever goroutine or depth: its panic and raw text say what the frame says |

- A method is a read when `protocol.ReadOnly` says so, the rule the key scopes and MCP use too.
- A task is judged by its repository and by its issue link, a record of a task by that task.
- The names are read by a plan made once per message type (`scrubPlan`), so fields that can not
  name a repository are never visited, and each name in an answer is resolved once.
- No answer names a repository in a map field. The filter does not look into maps, and a test
  fails if a new message does.
- A list of plain names (`repositories`, `partial_repos`, `task_ids`) loses its barred names and
  keeps the order of the others.
- A sync job says which repository it is about by its key (`SyncJob.identity_key`), so it is judged
  after the repository was removed too. A late or planned task carries its repository.
- Several repositories can show the same name. A name that finds one live repository is judged by
  that one. Any other name is judged by every repository that carries it, removed ones included,
  and is barred when one of them is on the list. The cost of failing closed: a record of an
  unlisted repository is withheld when it shares its display name with a listed one.
- A search names a repository in `partial_repos` by its display name only when that name finds
  exactly that repository, else by its id.
- Counts that a backend summed over every repository are still not recomputed.

`protocol.Options.Redact` now answers an error next to the edit, and `Stream.Recv` is the one place
that applies it, for unary and stream calls on every surface.

Diagram: art-0900d4a90c5d72a18966 (artifacts/diagrams/never-share-single-records.json)

Bench against main (Apple M4 Pro, 8 runs each, 6 for streams and `Invoke`, alternated, a list of one barred repository):

| Benchmark | main | here | B/op | allocs/op |
|---|---|---|---|---|
| `Authorize` | 362.1 ns | 366.6 ns | 4 and 4 | 1 and 1 |
| `Redact`, no list set | 14.5 ns | 14.7 ns | 0 and 0 | 0 and 0 |
| `Redact`, 100 repositories | 43.7 µs | 11.3 µs | 9139 to 74 | 407 to 2 |
| `Redact`, 100 repositories, 10 dropped | 44.1 µs | 15.3 µs | 12.9 to 4.9 KiB | 460 to 95 |
| `Redact`, 100 tasks | 62.7 µs | 6.1 µs | 11255 to 73 | 608 to 2 |
| `Redact`, one task | 413 ns | 496 ns | 176 to 24 | 6 to 1 |
| open a stream | 44.5 µs | 45.0 µs (p = 0.82) | same | same |
| `Invoke`, a limited key | 3.21 µs | 3.29 µs | same | same |

One task takes 83 ns more because it is now judged. The other `Invoke` benchmarks show no
significant change.

## One field list for requests and answers (2026-12-22)

Asked: a request and an answer should be judged by the same names, and a record that is about
several repositories by all of them.

Found: `barredCall` had its own short list of request fields and `Redact` another for answers. A
task was judged by one repository, though its record can name two: its own and the one of its
linked issue.

Decided and built: one plan per message type (`scrubPlan`) says which fields name what. `Redact`
reads it for answers, `barredCall` for requests (`asksBarred`), at every depth of the message.

| Name | Fields | Judged by |
|---|---|---|
| a repository | `identity_key`, `repo`, `repository`, `repository_id`, and the lists `repositories`, `repos`, `partial_repos` | the repository |
| a task, project or role | `task_id`; in the task and artifact packages also a link's `from_id` and `to_id`, `project`, `parent`, `parent_id`; in task requests also `id`, `root_id`, `before_id`, `after_id` | its own repository, its issue's, and those of every task above it (`task.Server.RepositoriesOf`), removed tasks included |
| an artifact | `artifact_id`; in artifact requests also `id`, `artifact` | its project's repositories (`ArtifactRepositoriesOf`) |
| a blob | `sha256` in artifact requests | the projects that hold it (`task.Server.BlobBarred`, the section below) |
| a repository a version sync left out | `SyncVersionsResponse.skipped`, "name: reason" | the name before the colon |

- A record is barred when any repository it names is. An unknown id bars nothing.
- A read that leaves the repository empty and picks one by a commit is refused while the lake holds
  a barred repository, because the answer, or its error, is about that one repository. `HEAD` and a
  call that names its repository are served as before.
- `TestEveryNamingFieldIsJudged` walks every request and answer of every service. A new field that
  can name a repository, a task or an artifact fails it until it is judged or excused with a reason.
- The owner's own calls on this machine and those of the agent list are not judged, as before.

Not chosen: a second list of request fields kept next to the first, because the two had already
drifted apart.

Diagram: art-777aaa4dae151eb7b3a1 (artifacts/diagrams/never-share-one-field-list.json)

Bench against main at bf22edb8 (Apple M4 Pro, 5 runs each, median; a list of one barred repository):

| Benchmark | main | here | B/op | allocs/op |
|---|---|---|---|---|
| `Authorize` | 363.9 ns | 368.7 ns | 4 and 4 | 1 and 1 |
| `Authorize`, admin | 363.4 ns | 363.9 ns | 4 and 4 | 1 and 1 |
| `Redact`, no list set | 14.7 ns | 14.6 ns | 0 and 0 | 0 and 0 |
| `Redact`, 100 repositories | 11.1 µs | 11.3 µs | 72 and 72 | 2 and 2 |
| `Redact`, 100 repositories, 10 dropped | 15.3 µs | 15.5 µs | 4992 and 4992 | 95 and 95 |
| `Redact`, 100 tasks | 6.17 µs | 6.27 µs | 72 and 72 | 2 and 2 |
| `Redact`, one task | 494.6 ns | 508.8 ns | 24 and 24 | 1 and 1 |

## A blob two projects hold (2026-12-22)

Asked: the store keeps one file per hash, so two projects can hold the same picture. Say which of
them decides whether a caller may have it.

Decided and built:

- `GetBlob` serves a blob when the projects with no repository on the list are enough by themselves:
  one of them was sent the bytes, and one of them, the same or another, shows the blob to the
  caller. A project on the list answers neither check. When no project on the list holds the blob,
  the list has no say.
- A caller with an unscoped `tasks.write` or `admin` grant sees any blob that was uploaded to such a project. Any
  other caller sees it when a network-chain version of a non-private artifact in such a project names
  it, the rule of RFC 0066. A version alone, with no upload in any of them, does not open it.
- The picture an MCP `GetArtifact` answer carries goes by the same rule (`MayReadBlob`).
- `PutBlob` is judged by the project it names. Its answer depends on that project alone, and an
  upload is complete only after its bytes were received and hashed.
- A request is judged by the names in its nested messages and lists as well.
- When the store cannot say whose a name is, the call is refused.
- A miss of `PlanTasks` names its task's issue, so it is judged by both repositories of the task.

Not chosen: one file per project and hash. It would store the same bytes many times and change the
files on disk, and the rule needs only the rows the store already has.

Diagram: art-d57fbd8700683870c62c (artifacts/diagrams/never-share-a-blob-is-judged-by-the-projects-that-hold-it.json)

Bench against main at 24e6b466 (Apple M4 Pro, 5 runs each, median; a list of one barred repository
unless the row says otherwise):

| Benchmark | main | here | B/op | allocs/op |
|---|---|---|---|---|
| `Authorize` | 410.8 ns | 362.1 ns | 4 and 4 | 1 and 1 |
| `Authorize`, a blob read | 1.21 ms | 1.68 ms | 12447 and 13099 | 265 and 277 |
| `Authorize`, a blob read, no list set | not measured | 362.8 ns | 4 | 1 |
| `Redact`, no list set | 16.7 ns | 14.6 ns | 0 and 0 | 0 and 0 |
| `Redact`, 100 repositories | 13.0 µs | 11.1 µs | 73 and 73 | 2 and 2 |
| `Redact`, 100 repositories, 10 dropped | 17.3 µs | 15.2 µs | 4992 and 4992 | 95 and 95 |
| `Redact`, 100 tasks | 6.64 µs | 6.17 µs | 73 and 73 | 2 and 2 |
| `Redact`, one task | 534.0 ns | 511.5 ns | 24 and 24 | 1 and 1 |
| `PutBlob`, 1 MiB | 6.24 ms | 4.77 ms | 42461 and 42312 | 186 and 186 |

A blob read asks the store one query about the holders; with 200,000 more ops in the lake it takes
the same time (`BenchmarkBlobBarred`, 1.7 ms in both). The rows that look faster were not made
faster: the machine was busier while main ran.

## A task is judged by the tasks above it (2026-12-22)

Asked: a project's tasks are a tree, and most of them name no repository of their own. Say how a
task without one is judged.

Decided and built:

- A task belongs to its own repository, to its issue's, and to those of every task above it up to
  the root. One of them on the list is enough. `task.Server.RepositoriesOf` answers this with one
  recursive query. A removed task still counts, and a loop in the parents ends the walk.
- In an answer, `parent_id` is a name to judge like `repository_id`, so a list drops a task under a
  project on the list and keeps its neighbours.
- Each task is judged once per answer. Its children reuse the verdict.
- A miss of `PlanTasks` and `ListLate` carries its task's `parent_id` for the same reason.
- `repository_id` and an issue's `repo` in the task package are judged by the listed name as well as
  by the repositories in this lake (`barredRepo`), the same for a request, an answer and
  `RepositoriesOf`. A task can name a repository this node never had. Other packages keep their rule.
- `TestNeverShareTaskTrees` builds random trees and compares every read that serves tasks with the
  rule worked out by hand.
- An ancestor the store does not know has no say. It cannot occur in a normal answer: task rows are
  marked as removed and never deleted one by one.

Not chosen: copying the repository into every child when it is written. A project that gets its
repository later, or a task that moves, would leave old copies behind.

Diagram: art-977ba7cae4ddba4f8a32 (artifacts/diagrams/never-share-a-task-is-judged-by-the-tasks-above-it.json)

Bench (Apple M4 Pro, a list of one barred repository):

| Benchmark | before | here | B/op | allocs/op |
|---|---|---|---|---|
| `RepositoriesOf`, a root task | 651.9 µs | 587.2 µs | 11424 and 1875 | 223 and 51 |
| `RepositoriesOf`, 4 tasks above | not judged | 745.6 µs | 1937 | 54 |
| `RepositoriesOf`, 8 tasks above | not judged | 804.7 µs | 1937 | 54 |
| `Redact`, one task | 0.50 µs | 0.52 µs | 24 (here) | 1 (here) |
| `Redact`, 100 tasks | 6.9 µs | 12.1 µs | 72 and 9104 | 2 and 11 |

With a real store behind it, filtering a `ListTasks` answer takes 0.63 ms for 100 tasks under 11
parents and 0.67 ms for 200 tasks under 51; the list itself takes 3.3 ms and 3.9 ms. Judging each
row anew, without the reuse, took 7.72 ms and 15.36 ms (`BenchmarkRedactTaskList`).

## What gc takes out keeps its name (2026-12-22)

Diagram: art-c5a6d229eba6d39c6a37 (artifacts/diagrams/storage-gc-keeps-the-names-of-what-it-removed.json)

A task, an artifact and a picture name their repository by its id, and the never_share list names it
by its identity key. The `repositories` table ties the two together. `ahto repo rm` keeps the row,
marked removed. `ahto storage gc` deletes it, and from then on nothing could say which repository an
id had meant.

**Decided.** gc remembers what it takes out. Before it deletes anything it writes the id, the
identity key and the display name of each repository to `forgotten.json` in the lake's folder.
`Catalog.AnyKey` reads that list next to the live rows when it is asked about a name:

| The repository | Its tasks, artifacts and pictures |
| --- | --- |
| on the list, collected | refused to a remote caller, as before the gc |
| not on the list, collected | served, as before the gc |
| put on or taken off the list after the gc | judged by the list as it is now |
| never in this lake | served; nothing says what the id means |

Free SQL and the reads that cannot be filtered ask another question: whether a repository the lake
holds now is on the list. A collected one has no row in `repositories`, so remembered names do not
count there.

**Why a file of its own.** The manifest refuses fields it does not know, so an older ahto could not
open the lake any more. A kept row would show in `ahto repo list --all`, in SQL and in bundles. The
file holds names of private repositories, so it stays on the machine: a bundle ships only the files
the manifest names. A missing file means nothing was collected; one that does not parse is an error,
because reading it as empty would open what it keeps closed. It is written before the rows go, so a gc
that stops halfway leaves a name too many and never one too few.

**Limits.** Repositories collected before this version are not in the file, and their names cannot be
recovered. Crawling a collected repository again makes a new row with a new id; the old id keeps its
entry in the file, so what was written under it is still judged by the same identity key.

Hot path: `Catalog.AnyKey`, which every judged name goes through. `BenchmarkAnyKey` with 100
repositories, two rounds of three runs by turns on a busy laptop: 5.1 to 6.2 µs a call, against 5.3 to
7.4 µs before, and no allocations in either. The runs spread more than the two versions differ, so
this shows no cost, not a gain. A collected repository adds one more comparison to a call that names
one.

## What gc takes out, continued (2026-12-23)

Diagram: art-2172cfb9fd24d8c6c3df (artifacts/diagrams/ahto-storage-gc-bundle-install-and-reload-signal.json)

**Asked.** gc also drops the `deps_shadow` rows of the repositories it removes and the
function-table rows of the files it drops, a bundle install keeps the node's own list of removed
names, and a repository id given as free text is compared without `.git`.

**Built.**

- `query.GC` drops `deps_shadow` rows by the display name of each removed repository (a name a
  kept repository also has stays). It drops `fn_*` rows of dropped blobs and commits, and their
  seen index, so a later crawl of the same repository fills them again.
- A bundle install carries the node's `forgotten.json` into the installed lake
  (`lake.CarryForgotten`). Nothing from the bundle's folder is merged into it.
- `Shares.Barred` and `CheckNeverShare` compare an id both as written and with `.git` trimmed
  (`repoglob.TrimGit`).

**Every table with rows of a removed repository.**

| Table | gc drops its rows |
| --- | --- |
| `repositories`, `remotes`, `crawl_runs`, `ref_updates`, `repo_commits`, `author_logins` | yes, by repository id |
| `snapshots`, `refs`, `commits`, `commit_parents`, `changes`, `tags`, `trees`, `tree_entries`, `tree_files`, `path_changes`, `blobs`, `blob_contents`, `submodules`, `file_versions` | yes, when no kept repository reaches them |
| `parse_status`, `symbols`, `imports`, `symbol_refs`, `calls`, `comments`, `syntax_nodes` | yes, with their blob |
| `deps_shadow` | yes, by display name (added here) |
| `fn_*` function tables and their seen index | yes, with their blob or commit (added here) |
| `languages`, `package_versions`, `advisories`, `advisory_events`, `advisory_versions`, `advisory_refs`, `advisory_sources`, `kev`, `epss` | no: they hold no rows of a repository (language data, registry versions, public feeds) |

**Rows of names and blobs the lake no longer lists.** A gc that takes a repository out also drops
`deps_shadow` rows whose name is no longer a repository's, and `fn_*` rows, with their seen index,
whose blob is no longer in `blobs`. A gc with no repository to take out looks for such rows too, since
an older ahto may have left them: it reads `deps_shadow` and the `fn_*` tables, and publishes nothing
when there are none (`leftovers`, src/query/storage.go; `TestGCDropsRowsAnEarlierGCLeft`,
`TestGCDropsShadowRows`).

**Installing a bundle.** A bundle replaces the whole lake, but tasks and artifacts that name one of its
repositories stay. The new lake therefore gets the names the old one had forgotten and those of the
repositories it held and the new one does not (`lake.CarryForgotten`, `TestCarryForgotten`). An old lake
that cannot be read stops the install and says to move the folder aside.

**A folder added as `/x/.GIT`.** On a disk that ignores case it is the folder `/x`, and the entry
`file:/x` matches it (`repoglob.TrimGit`).

**Limits.** A `deps_shadow` row names its repository by display name only, so rows stay when a kept
repository has the same name. Rows of a blob that a kept repository also holds stay, including a
column such a row took from a path.

**Speed.** gc is not a hot path. On a scratch lake of 3 repositories with 20 commits each, removing
one, `query.GC` took a median of 172 ms before and 174 ms after (5 runs each, one Mac).

## Local folders on the list (2026-12-23)

Diagram: art-2172cfb9fd24d8c6c3df (artifacts/diagrams/ahto-storage-gc-bundle-install-and-reload-signal.json)

**Asked.** An entry for a local folder matches however its git directory is written, the folder is
shown by its own name, a misspelled entry is noticed, and the docs say how to write one.

**Built.**

- The one comparison (`neverShared`) takes the entry and the key as written, and both without a
  trailing `/`, `/.git` or `.git` (`repoglob.TrimGit`). A `.git` after a wildcard is part of the
  pattern and stays. `Shares.Barred`, `CheckNeverShare` and the start check use it.
- `lake.DisplayName` of a key that ends in `/.git` is the folder's name.
- With a network, the gateway logs one warning at start for each entry that matches no repository in
  its lake (`Shares.Unmatched`). It names the entry only, stays in the node's log and refuses nothing.
- `file:/dir` given as a repository address reads as an ssh address, so it is now an error that says
  to give the path. A `lake.locations` entry written that way is an error too.

**Limits.** The warning compares identity keys, is written once at start and not on a reload, and a
node with P2P off writes none (nothing leaves it).

**Speed.** `Barred` is on the read path. Two entries, one of them ending in `.git`, a key no entry
bars, Apple Silicon Mac, 3 runs each against main: a remote key 133-135 ns/op before and 213-240
after, a local key 132-136 before and 269-282 after; 0 B/op and 0 allocs/op before and after. The
added time is the second comparison.

## Debug records and open streams (2026-12-23)

Diagram: art-5b729962f39736adc1c6 (artifacts/diagrams/never-share-two-nodes.json)

**Asked.** An acceptance test with two real gateways on loopback, one of them with a list, shows that
a listed repository reaches the other by no way out while an open one does, and what it finds is fixed.

**The test.** `TWO_NODE_NEVER_SHARE=1 go test -tags=duckdb_arrow ./cli -run TestNeverShareTwoNodes`
starts both gateways, asks every way out for a listed and an open repository before and after a restart,
after a reload that adds the list entry, and after the repository is removed, then searches the other
node's folder. `TWO_NODE_BREAK=1` runs it with no list, and it fails.

**What is judged.** A trace, a span, a log record, a crash, a probe, a probe site list and a build carry
text a running service sent. Each names the repositories it can be from (`built_from`); a trace summary
also those of the build its error message came from (`error_built_from`), which can differ from the root's.

**How a record is tied to a repository.** By the commit its sender named: `vcs.revision`, or with none sent
the commit in `service.version` (at least 12 hex digits). Every repository of the lake that holds the commit
counts. A tag or a branch does not count, as any repository can have one of that name, and neither does a
commit the lake does not have. This is apart from the mapping that opens a frame in the code (`repository`
of a `Build` and a `CodeRef`), which may try a tag. Two builds can send the same service and version, so the
store keeps every commit it got for them (`debug_build_commits`), and a record is judged by all of them; one
sender that named no commit makes the answer empty. What was stored before this table existed is from an
unknown build until the retention drops it.

**What is withheld, and why.** While the list has an entry, a caller it applies to is not given such a
record when `built_from` is empty, names a repository the lake no longer holds, or names a listed one. The
list is a list of repositories, so text whose repository cannot be told cannot be shown to be open. One
withheld span or log withholds the whole trace, as one frame does a crash.

**Lists, pages and queries.** The gateway marks a call it filters (`ahto-filtered`), and the debug service
then leaves the withheld builds out in the query of `FindTraces`, `ListLogs`, `ListCrashes`, `ListProbes` and
`ListTargets`. Rows, totals, page tokens and what `query` matches are over the records the caller gets. It
asks the same judgement as `Redact` (`OpenRepository`), which stays as the second layer. The commits are read
before the records and again after them, and the call starts over when a build sent its first record in
between. The lake is asked for all commits in one query (15 ms for 200, and for one, over the commits of the Go
repository), once for each change of the lake. A call that is not filtered runs the query it always did and
gets no `built_from`.

**Probes.** A filtered call that names a build whose records the caller may not read, or a probe on one, is
answered as one that names none that exists, before anything else is looked up. A site table is not a record
of its build, so each file of it is judged by the commit its sender named (`revision` of `POST /v1/sites`, which
`probebuild publish` fills in from git), and one that names none is as if it had not been sent.

A crash and a trace asked for by id are judged in the same place, so a withheld one has the answer of one
that is not there: a crash's id is a hash of the build and the text, which a caller can guess. That a
withheld span failed is not told either, also when it gave no message: the trace is left out of the list.

**Open streams.** A stream asks for the list on each message, so a list set or changed while the stream
is open holds for what it sends next. A unary answer with no list is not touched.

**Limits.** A trace whose root and error may be read is listed with its whole count of spans and its
whole duration, also when spans of a withheld build are in it; those spans are not answered.
A service that sends only a tag is not shown to a caller the list applies to; sending
`vcs.revision` (the OpenTelemetry resource attribute, or what `go build` stamps) is the way out. So is a
build of a commit that is not crawled yet. A crash reported by hand with a tag makes the whole build one of
unknown commit. A service is left out when no build of it is left to show, and its counts are of the builds
that are. Agent
traffic records carry no commit and no file contents and are not changed here.

**Speed.** Redaction is on the answer path of every remote call. See the table below (Apple Silicon Mac,
3 runs each, against the branch point).

| `Redact` case (median of 3) | before ns/op | after ns/op | B/op | allocs/op |
|---|---|---|---|---|
| nothing listed | 14.8 | 15.5 | 0 | 0 |
| one unary answer | 607 | 616 | 24 | 1 |
| one stream message | 209 | 222 | 48 | 1 |
| 100 repositories | 12539 | 12423 | 72 | 2 |
| 100 repositories, 10 dropped | 16283 | 16642 | 4992 | 95 |
| 100 tasks | 12592 | 13003 | 9104 | 11 |

B/op and allocs/op are the same before and after.

`BenchmarkList`: a page of 100 of 1,000 records of 20 builds, medians of 5 rounds in turn against main, on a busy Linux server.

| case | main ms/op | here ms/op | main allocs | here allocs |
|---|---|---|---|---|
| `ListLogs`, not filtered | 5.58 | 5.42 | 2,012 | 2,013 |
| `ListLogs`, filtered | | 8.39 | | 3,160 |
| `FindTraces`, not filtered | 5.68 | 5.83 | 1,555 | 1,568 |
| `FindTraces`, filtered | | 10.1 | | 2,941 |

## An error follows the rules of an answer (2026-12-23)

An error's details pass through the same function as an answer, and an error that loses something has a
fixed message.

Diagram: art-ba08f776d125c99a6e52 (artifacts/diagrams/an-error-passes-the-same-filter-as-an-answer.json)
