---
kind: rfc
number: 58
title: Roles and permissions, one access check and grants scoped to a task root
status: proposed
date: 2026-12-14
public: true
summary: "One read API, CheckAccess and WhoCan, answers 'may this caller do X on Y' and 'who can do X on Y' by running the same decision Authorize makes on every rpc, in a dry run that journals nothing; the web UI, the CLI, MCP and the terminal app call it instead of keeping their own copies. Roles are named sets of the grant bits that already exist. Step A3 adds a grant scoped to a task root (a root task is a project, so there is no second project type), for task reads and writes, optionally covering the repositories its tasks name; it builds on MayWriteTask (PR 1693) and the scopedForTask rule of RFC 0047. Step A1 adds groups on the departments of RFC 0047, one model. Existing grants keep their meaning and no behaviour changes unless an admin writes a new grant. Six small steps; nothing is built by this document."
---

# Roles and permissions, one access check and grants scoped to a task root

PRD 0017. Extends RFC 0047 (grants, and its departments section G1 to G10), RFC 0014 (the membership log) and RFC 0056 (step 14, "rights by person", is taken over
by step A3 here). Builds on PR 1693 (`identity.MayWriteTask`, open on 2026-12-14). ADR 0079 stands
(history is private to its owner; nothing here grants it). A root task is a project (`proto/ahto/task/v1/task.proto:5`). Status: proposed; nothing is built.

**In plain words.** Today a person can write tasks everywhere on a gateway, or only in the
repositories a pattern names, or not at all. A team lead cannot say "this agent may change the
tasks of the Payments project and nothing else". And no screen can answer "why was I refused" or
"who may change this" without copying the rules. This RFC adds one question API, lets a grant name a
project (a root task), and lets a group hold grants, all on the pieces that exist.

## Decided in the design (engineering, not owner calls)

- **Where a root scope lives in the log.** The existing grant entry's `glob` field carries
  `task:<root id>` (a repository key always contains a slash, a root id never does), and the first such
  entry writes `KindMinReader` as groups do (RFC 0047 G9). An old reader matches nothing for it, which is
  less access, never more. A new entry kind would cost a spec change and a second table for no gain.
- **Group admin** stays out, as RFC 0047 Q2 already decided (admin only in v1). Not asked again.

## Open questions for the owner

1. May a root-scoped holder create a new project (a root)? Recommendation: no. `AddTask` without a
   parent and `MoveTask` to the top need a network-wide `tasks.write`, so a root grant cannot mint scope
   for itself.
2. Does a task-root grant also cover repositories? Recommendation: only when the grant says `repos`
   (`task:<root>+repos`), only for `read` and `source.write`, on the repositories the root's tasks name
   at call time. Default off, and step 6 only.
3. Per-root reads with the first release of A3, or writes first? Recommendation: writes in step 3,
   reads in step 4, because reads touch every list, export and watch call (section 3).
4. Custom roles (a named set an admin defines) or only the built-in names? Recommendation: built-in names
   now (section 2); custom roles as step 6 only if a real need shows up.
5. May `CheckAccess` answer about another person, and `WhoCan`? Recommendation: admin only for both. A
   root's owner seeing who can reach their project waits for group admin.

## 1. What exists, and what is reused

Read on origin/main at `1e8674e6`, 2026-12-14.

| Need | Exists | Where |
| --- | --- | --- |
| The decision, per rpc | `Service.authorize(c, rpc, req, journal)`; with `journal` false it notes and refuses nothing | `src/identity/authorize.go:59` |
| What an rpc needs | the `(ahto.options.v1.needs)` option, read by `protocol.NeedFor`; table in `docs/grants.md` | RFC 0047 P3 |
| Roles as bits | `p2p.RoleSet`; `Grants{Roles, Scoped []Scope{Glob, Roles}}` per credential | `src/p2p/snapshot.go:56` |
| Scoped tasks.write | `scopedForTask` resolves the repository of every task a write touches and requires a glob match for all | `authorize.go:209` |
| A task's repository | `Service.TaskRepo`, `Service.Resolve` | `src/identity/service.go:86-90` |
| Expiry | `rolesAt`, judged per grant at call time | RFC 0047 P2 |
| A task write check for another service | `identity.MayWriteTask` | PR 1693, open |
| Departments | `KindGroup`, `KindGroupMember`, group grants, union, no deny, limits | RFC 0047 G1 to G10, proposed; no code on main (`KindGroup` is absent from `src/p2p/logv2.go`) |
| A root task is a project | `parent_id` empty, `AddTask` "without parent_id it is a new project" | `proto/ahto/task/v1/task.proto:5,51` |
| Held roles of a caller | `heldBy` (network-wide plus every scoped role), used by `Hide`, `Holds`, `Grants` | `authorize.go:312`; `Grants` repeats its loop at `:350` |
| Task ops are signed | the op log, RFC 0056 section 2 | `proto/ahto/task/v1/task.proto:393-415` |

**Duplicates found (owner rule: fold them).** Several functions answer "may this caller" for a
different slice, each with its own copy of the role arithmetic: `Hide` and `Holds` (MCP tool lists),
`Grants` (GetInfo), `MayListRepositories` (build record names), `Standing` and `Recheck`
(agent reads), plus `MayWriteTask` in PR 1693. The terminal app keeps two more copies of "is this
person an admin" in its core and a role table in a fixture, and a third reading of the grant words
in its UI. CheckAccess (section 2) becomes the one place; each of these becomes a call to it or
disappears (step 1 below). No second "project" type is added: the task tree is the project tree.
No second group model is added: groups are RFC 0047's departments.

## 2. CheckAccess and WhoCan

One read API in the identity service, generated onto REST, gRPC, MCP and the CLI like every rpc
(`mise run proto`, `proto:sdk`, `ui:proto`; `docs/grants.md` shows its need).

```proto
rpc CheckAccess(CheckAccessRequest) returns (CheckAccessResponse);  // need: session (own person)
rpc WhoCan(WhoCanRequest) returns (WhoCanResponse);                // need: network.admin, paged
message Resource { string kind = 1; string id = 2; }   // "task" (any task id), "repository", "network"
message CheckAccessRequest { string person_id = 1;     // empty: the caller; another person: admin only
  string action = 2;                                   // an rpc name (ahto.task.v1.TaskService.MoveTask) or a role word
  Resource resource = 3; }
message CheckAccessResponse { bool allowed = 1; string via = 2;  // "network.admin", "tasks.write", "tasks.write on task:<root>", "group:<id> ..."
  string needs = 3; }                                  // what a refusal says today: "needs X; you hold Y"
```

How it decides: it builds the request message an rpc of that action would take (the id fields set
from `resource`), and calls `authorize(c, rpc, req, journal=false)`. That is the whole point: the
answer and the call can never differ, because they are one function. A pure read: no journal line, no
session touch, no mutation of the caller's request (the pinning of `repo` and `repository_id` happens
on the copy). `WhoCan` runs the same decision against each live person's and group's grants
(`Snapshot()` iteration, off the hot path, paged, at most 200 an answer) and returns who and `via`.
Answers that depend on time (a `ttl` end) carry `until`, the nearest end among the grants relied on.

Roles are named sets of grant bits, shown by name and never stored as a new thing: `admin` is
`network.admin`; `member` is `read`; `task editor` is `read` plus `tasks.write`; `repository editor`
adds `source.write`; `agent runner` adds `runs.dispatch`; the agent presets of RFC 0047 (the `--agent-role` list near its line 356) are the
same names. `ListRoles` returns the table and each name's bits and the rpcs it opens (from the needs
option), so a UI draws "what a role can do" from ahto, not from a copy. A scoped role is that name plus
a scope (a glob today, a task root in step A3, both in a group). Custom roles are step 6, if wanted.

One answer, three callers: the web UI's person page and the terminal app read `effective_grants`
(RFC 0047 G7) and call `CheckAccess` for "why"; the CLI has `ahto access check` and `ahto access who`;
MCP gets the two tools. The MCP `Hide` and `Holds` lists, `GetInfo.grants` and the three `May*` helpers
are re-expressed over `heldBy`, which step 1 extends (it already serves `Hide`, `Holds` and `Grants`; the copy of its loop inside `Grants` at `authorize.go:350` is folded into it), and over one `decide` function that `authorize` also uses.

## 3. A3: a grant scoped to a task root

A scope today is a repository glob. A scope can now also name a root task: the grant `tasks.write` on
`task:<root id>` means "write the tasks in that root's tree". A root task is a project (`proto/ahto/task/v1/task.proto:5`), so
this is "a grant per project" with no new type.

Decision, per touched task `t` of a request (the same list `scopedForTask` already collects: `id`,
`task_id`, `from_id`, `to_id`, `parent_id`, and the `task` of an update):

- `t` is covered by a root scope when `root(t)` equals the scope's root id. `root(t)` is read from the
  task store, never from a field the caller wrote, exactly as `TaskRepo` is today.
- `t` is covered by a glob scope when its repository's key matches, as today.
- A write is allowed when every touched task is covered by some scope the caller holds (a root scope or
  a glob scope), for a role that has the needed bit, or by a network-wide grant. A task with no root
  (unknown), or a task the store cannot resolve, gives nothing: only network-wide grants cover it
  (fails closed).
- With the `repos` flag (open question 3), a root scope also covers the repositories its tasks name,
  for `read` and `source.write` only. This is the only place the two scopes meet, and it only adds
  coverage that the root's own tasks already name; it never widens a glob.

**What changes for a call.** `NeedFor` stays. `authorize` gets one more branch beside the `scopedForTask`
one: when `g.Scoped` holds a root scope and the need is `tasks.write`, the roles of the matching root
scopes are added for every touched task. `scopedForTask` returns the intersection over touched tasks;
that stays, with each task's coverage now "glob match or root match". `MayWriteTask` (PR 1693) calls the
same function, so this RFC extends it by one case and adds no second check. A reader needs no new field:
`g.Scoped` is the list the snapshot already holds; the entry parser reads the `task:` prefix.

**Reads (A3.2).** Task reads (`GetTask`, `ListTasks`, `GetTree`, `GetChain`, `WatchTasks`, `ListNext`,
`ListLate`, `ListHistory`, and `Export` and `PlanTasks`, both `read` in `docs/grants.md`) need `read` for the whole gateway today. A root-scoped `read` lets a caller
see only the trees of its roots. The list calls filter in the query (a root id set added to the
tree-order scan), so counts and pages never include what the caller cannot see; a watch filters before
it sends. A caller holding whole-gateway `read` is untouched.

**Moves between roots.** `MoveTask` changes a task's root. A scoped caller may move a task only when it
is covered in the source root and covered, with the write bit, in the destination root, and a move to the
top (a new root) needs a network-wide `tasks.write` (question 2). Both ends are read from the store before
the move and checked in the same call; the check runs again inside the op's apply on the node that
applies it, so a move that raced with another move cannot land a task in a root the caller does not
hold (section 6).

## 4. A1: groups on the departments of RFC 0047

RFC 0047 section G describes departments (`KindGroup`, `KindGroupMember`, grants to a group, union with no
deny, limits 256, 1,024, 32 and 32, `Person.effective_grants`, `Grant.via_group_id`). That is the group
model; this RFC adds none. It states what A1 needs on top, nothing more:

- A group grant may carry a root scope (`task:<root>`) or a glob, as a person's can. The union of
  scopes merges by scope string. Cost stays at apply (G4): `Authorize` reads the person's precomputed
  union.
- `CheckAccess` and `WhoCan` name `via: group:<id>` for a grant that came from a group, and `WhoCan` by
  group answers "everyone in Engineering holds this".
- A department is the default home of a project: `ahto access grant --group Engineering --root <id>`
  is the usual command. Nothing models a department as the owner of a root; the grant is the link.
- Guest is a group with a scoped `read` (RFC 0047 Q7), not a role.
- The TLA+ change in G8 gains one invariant: a root scope never exceeds what its grant's bits give.

## 5. Migration, with no behaviour change by default

- Every existing grant entry keeps its meaning. A network that writes no root scope and no group keeps
  an unchanged log, and old nodes keep authorizing (RFC 0047 G9).
- `CheckAccess` is new; no existing call changes its answer, and no existing caller's refusal changes: only a root-scoped caller, which exists only after an admin writes a root scope, gets not found (section 6). The `Hide`, `Holds`, `Grants` and `May*`
  rewrites (step 1) are checked by a table test that runs both the old and the new function over every
  rpc for admin, member, scoped, network-wide and no-session callers and requires equal answers before the
  old code is deleted. The oracle differs per function, because they differ today: `Hide`, `Holds` and
  `Grants` are checked against the old `heldBy` (network-wide roles plus every scoped role);
  `MayListRepositories` and `Standing` against the old network-wide-only reading (`g.Roles`, no scoped
  roles); `authorize` against itself, since it uses neither (it adds scoped roles per touched
  repository). The new code keeps each reading as a named mode, so no answer changes.
- A root scope is only written by an admin, with `ahto setup --agent-role` or the grant call naming
  `--root`. The first one writes `KindMinReader`; the gateway refuses the write while a node reports a lower
  reader version, as G9 says.
- Per-root reads (A3.2) are off for every caller until a grant names a root with `read`; whole-gateway
  `read` holders see all trees as now.
- Rollback: ungrant the root scopes; nothing else changed. The reader fence stays up.

## 6. Threats

| Threat | Rule |
| --- | --- |
| Privilege escalation by moving a task between roots (a scoped caller drags a foreign task into its root, or its own task out to read or write elsewhere) | A move needs a covered source and a covered destination, both read from the store, never from the request; the apply re-checks the signer's right on both roots at the op's time (RFC 0056 2.2 "the signer's right at that time"). A move to the top needs network-wide `tasks.write`. |
| A task is reparented by `UpdateTask` or `AddTask` `parent_id` | `parent_id` is in the touched list already; the new parent's root must be covered. |
| Escalation through a root scope minting scope (creating a root) | A root scope never creates a root (question 2). |
| Leak through distinct refusal codes (told "exists but not yours" against "no such task") | The rule PR 1693 used for a run's `task_id`: unreachable equals not found (it maps an unknown id and a task the caller may not write to `task_not_found`). For a **root-scoped** caller this RFC applies it to reads, writes and `CheckAccess`: a task outside its roots answers NOT_FOUND with the unknown id's reason, one text, one code. **Glob-scoped** callers keep today's refusal (`needs tasks.write; you hold ...`, `authorize.go:162`), which names the need and not the task; a later step may move them to not found, and this RFC does not change it. A refusal on a task the caller can reach still names the need, as today. |
| A list or count leaking what it hides | Filtering is in the query, so totals, pages and the cursor exclude hidden trees; a watch filters before it sends. |
| `CheckAccess` as an oracle for probing another person's rights | Own person for any session; another person and `WhoCan` need `network.admin`. A caller asking about an unreachable resource gets the not-found answer. |
| Time of check against time of use (a root changes between check and apply) | The check is pinned to the ids it resolved, as `pin(req, "repo", id)` pins today; the apply re-checks (as above); a stream calls `Reauthorize`. |
| A removed group or revoked person keeps access | The snapshot union is rebuilt at apply (RFC 0047 G6); no session holds roles. |
| `source.write` or `runs.dispatch` reaching through `repos` | Only `read` and `source.write`, only on repositories the root's own tasks name, only when the flag is set. |
| An agent holding a root scope outliving its owner's rights | RFC 0056 step 8 (a child's credential is an intersection) stays the rule; this RFC does not widen it. |

## 7. Hot path cost, and the benchmark plan

The check runs on every rpc. Hot paths touched: `Service.authorize` (every call), `scopedForTask`
(task writes by a scoped caller), the task list scan (A3.2), the snapshot rebuild at apply (A1).

| Path | Target | Why it holds |
| --- | --- | --- |
| `authorize` for a caller with no scoped grant | no change: ns/op, B/op and allocs/op within 2% of main (about 365 ns/op), no more than main's 4 B/op and 1 allocs/op | the new branch is behind `len(g.Scoped) > 0` as the repository one is; no lock, no clock read added |
| `authorize` for a scoped task write | at most one added `root(t)` lookup per touched task; 0 extra allocations | `root(t)` is an in-memory map of task id to root id kept by the store beside `TaskRepo` (about 48 bytes a task: a 16-byte id key, a shared root id string header and map overhead, so about 5 MB at 100,000 tasks; rebuilt at boot in one pass over the task table, about the cost of the existing task load, and updated by `MoveTask`, `AddTask` and import only); it changes on `MoveTask` and import only; scopes held per credential in the snapshot as a small sorted slice of root ids, compared by string |
| `CheckAccess` | one `authorize` plus building one small request; not on a hot path | the one function |
| `WhoCan` | O(persons and groups) once per call, paged | off the hot path; read-only snapshot, no lock |
| Task list with a root filter | the unfiltered scan unchanged; the filtered one adds an integer set test per row | the root ids are resolved to the store's integer keys once per call |
| Snapshot rebuild at apply | reuse RFC 0047 G4 (one person's union per member change) | cost sits at apply |

Baseline on main (`1e8674e6`, `go test -run x -bench BenchmarkAuthorize -benchmem -count=5 ./src/identity/`, 2026-12-14, Mac): 361.8 to 365.2 ns/op, 4 B/op, 1 allocs/op. The benchmark's own comment says it must not allocate, yet one allocation exists on main today, so the targets read "no more than main", and step 1 may name and remove it. Benchmark plan, against main with the existing benchmark and no parallel harness: `BenchmarkAuthorize` in
`src/identity/authorize_test.go:431` (a member's read) run on main and on the branch with `-count=10`
and `benchstat`; one added row in the same file for a scoped task write (glob scope, root scope, both),
beside `BenchmarkSessionGet`; the task package's own list benchmark for A3.2 if one exists by then
(RFC 0056 step 2 adds the minimum). Each step's `## Proof` carries ns/op, B/op and allocs/op before and
after, pprof heap (inuse and alloc) and CPU top entries, and for A1 a soak under `-race` with goroutines
back to baseline and a flat heap after GC. Copies left: the root and repository ids are compared as the
strings already in hand; no decode and re-encode.

## 8. Steps, each small and shippable

| # | Step | Behaviour change | Proof |
| --- | --- | --- | --- |
| 1 | **One held function.** `held(caller)` and `decide(caller, rpc, req, journal)` factored out of `authorize`; `Hide`, `Holds`, `Grants`, `MayListRepositories`, `Standing` use it; the old-versus-new table test | none | per-function table test (section 5); `BenchmarkAuthorize` unchanged |
| 2 | **CheckAccess, WhoCan, ListRoles** (identity proto, REST, gRPC, MCP, CLI `ahto access`), with `docs/grants.md` generated | new reads only | own-person, admin, not-found parity tests |
| 3 | **A3.1 root scope for task writes.** `task:<root>` in the grant, `root(t)`, the move rules, `MayWriteTask` extended, `KindMinReader` | none until a root scope is written | scoped write, move and escalation tests; benchmark row |
| 4 | **A3.2 root-scoped reads.** Query filter, watch filter, unreachable equals not found | none until a root `read` is written | list count, page and cursor leak tests |
| 5 | **A1 groups** (RFC 0047 G chunks) with root and glob scopes, `via group` in the answers, `Grants.groups.cfg` | none until a group is created | spec check, soak under `-race` |
| 6 | **Optional: `repos` flag and custom roles**, only if the owner asks | none | as 3 |

The terminal app's work (replace its admin copies and its fixture role table with `CheckAccess` and
`ListRoles`) is that app's steps, not PRs here.

## 9. Not in this RFC

Deny rules on grants (they stay monotone, RFC 0047 G4). RFC 0056 step 8 adds a `deny` op, a different thing: a record on a task that an action was refused, which the gateway checks so a refused action is refused again in another run of that task. It narrows what a run may do and adds no grant bit, so it is a limit on a run, not a deny rule on a person's grants; `CheckAccess` reports it as its own `via: deny` line and the union of grants is untouched. A second project type, a new entry kind for scopes, access
requests routed to approvers, model spend limits, and the app-side resources (workflows, tunnels, tools)
that live in the terminal app and are decided there.

## 10. Risks

- `root(t)` must stay right after a move and an import; a stale entry would give or hide access. Step 3
  rebuilds the map from the store at boot and on every move op, and a test moves, imports and compares.
- A grant that names a root that is later deleted or demoted (a root made a child) covers nothing: the
  scope matches by the id's current root, so it fails closed.
- Per-root reads touch many calls; step 4 lists each rpc it covers in its PR and a test fails for a task
  read rpc that neither filters nor declares itself whole-gateway.

## Status log

- 2026-12-14: written from the owner's correction (a project is a root task, groups are RFC 0047
  departments), the terminal app's roles PRD and a read of `src/identity/authorize.go`, RFC 0047, RFC 0056
  and PR 1693. Docs only. Review notes applied the same day: preset and deny cites, `heldBy` reuse,
  per-function oracles, the not-found rule limited to root-scoped callers, `Export` and `PlanTasks`,
  the root map cost and main's benchmark baseline.
