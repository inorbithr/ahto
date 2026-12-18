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
- **Group admin** stays out, as RFC 0047 Q2 already decided (admin only in v1). Not asked again. (2026-12-17: for roles only, a group manager flag is added in the update below; member writes stay admin.)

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
   now (section 2); custom roles as step 6 only if a real need shows up. **Decided 2026-12-17 (owner asked): custom roles, see the update of that date.**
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
| 6 | **Custom roles** (designed in "Update 2026-12-17: step 6, custom roles"; the `repos` flag stays optional) | none until a role is written | as 3, plus the escalation tests of that update |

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

## Update 2026-12-17: step 6, custom roles under the caller's own ceiling

Asked by the owner on 2026-12-17: add a role and change existing roles, bounded by one's own
permissions and group. This turns open question 4 ("custom roles or only built-in names") into a
decision and designs step 6. Docs and a proto draft only; nothing here is built. Read on origin/main
at `448eee0b`, 2026-12-17.

### What exists, and two corrections to the ask

| Need | Exists | Where |
| --- | --- | --- |
| The bits | six grant bits and `network.admin`: `read`, `tasks.write`, `source.write`, `runs.dispatch`, `network.read`, `phone.link`; bits 7 to 15 kept for ahto, 16 to 31 for a network's own table | `src/internal/grants/grants.go:14` |
| A grant in the log | `KindGrant` (5): `F0` principal, `F1` glob, `arg` role bits, optional expiry from reader 7; the bits are copied into the entry | `src/p2p/snapshot.go:846` |
| A role as a name | none in the log. `member`, `task editor` and the rest are CLI presets that write bits | RFC 0047 P6, this RFC section 2 |
| The access check | `authorize`; `heldBy` is the union of network-wide and scoped bits of a caller | `src/identity/authorize.go:67,718` |
| Who signs an entry | the CA or a key it delegated; the entry may carry the asking person's credential key as its actor | `src/p2p/snapshot.go:721`, `src/p2p/logv2.go:242` |
| A group | designed in RFC 0047 G, **not built** (no `KindGroup` in `src/p2p/logv2.go`) | |
| Reader versions | `ssoReader` 10 is the newest; `maxReader` is still 7, so a service raises it when it writes the first newer fence | `src/p2p/logv2.go:117`, `src/p2p/sso.go:33` |

Corrections to the ask, so nobody builds on a wrong premise:

1. **Group managers do not exist.** PR 1598 designed departments and left group admin out on purpose
   (RFC 0047 G3 and Q2, "admin only in v1"); this RFC's own "decided" list (line 29) repeats it. The owner's
   request reopens that question for roles, so this update decides it (below) and makes the manager
   part of step 5, not an assumption.
2. **A bit is a named grant, not a (kind, action) pair.** The matrix a client draws is grant names by
   scope (the whole network, a repository glob, a task root, a group). A finer pair would be a new grant
   bit (the reserved range), never a role.
3. RFC 0047 G2 numbers its kinds 27 and 28 and the fence 9; those are taken now (`KindHolders` 27 to
   `KindLift` 33, readers 9 and 10). Numbers below are the next free on 2026-12-17 and are assigned at
   build from whatever is free then.

### Decided (engineering, from the owner's five requirements)

**D1. Where roles live: two new critical kinds, no change to the bits of existing kinds.**

| Kind | Fields | Meaning |
| --- | --- | --- |
| `KindRole` (34, new) | `F0` role id (16 random bytes, hex), `F1` name, `F2` scope (`""` organisation, `group:<id>`); `arg` low 32 bits the grant bits, bits 32 to 35 the op (1 create, 2 replace, 3 delete) | Defines, replaces or ends a role. A replace carries the whole new state, so the log's last entry for an id is the role; `F2` of a replace or delete must equal the create's (a scope never moves). |
| `KindRoleGrant` (35, new) | `F0` principal (person, workload or group), `F1` glob, `F2` role id, `F3` the writer's credential key, empty only for an assignment the CA wrote without an actor (an admin act); expiry as a grant; `arg` 0 | Gives a role by reference, bound to its writer (D3, clip). `KindUngrant` takes it back by hash, unchanged. |

Both need reader 11 (`roleReader`, the next free), written by the service in the first role call and
never `FlagNonCritical`, as RFC 0047 G2 does for groups: a node that does not know them is fenced and
authorizes nothing, never more. `maxReader` is raised to 11 in the same change. Apply refuses: a name
that is not `Text` (64 bytes) or repeats in its scope case-folded; a bit outside the table's grant bits;
**the `network.admin` bit in any role** (admin stays one built-in, so the one guard of the log,
`ErrLastAdmin`, keeps counting one bit); a group scope whose group is not live; an assignment of a role
that is not live or whose scope is a group other than the principal group; a delete while an assignment **in force** is
left (an expired one, judged at the entry's log time, does not block it). Also refused: **a role id or group id
ever used before**, deleted ones included (ids are never reused, so a stale reference cannot revive); **a group
as a member of a group** (no nesting, as RFC 0047 G1); a name equal to a built-in name in any scope; and an
**entry with no actor**, unless the CA itself signed it (only that counts as an admin act). Names are
compared after NFKC, case folding and a confusable skeleton, so "Admin", "Аdmin" and "admin " collide; the
scope is always shown beside the name (`ListRoles`, the step-up prompt).
Limits, as G5: 256 organisation roles, 64 per group, 1,024 role grants of which at most 64 for any one group,
and **60 role writes per actor** an hour of log time (the `rateState` of the removals, keyed by the actor and
not by the signing key, so one delegated key cannot spend everyone's budget); admins have a separate budget of
the same size.

A different design was weighed and refused: copying the role's bits into a plain `KindGrant` at assign
time. It needs no new grant kind, but an edit then reaches nobody, which breaks requirement 1 ("holders
get the new bits at once") and leaves a name that no longer says what its holders can do.

**D2. Built-in roles stay fixed and are not in the log.** Ids `builtin:admin`, `builtin:member`,
`builtin:task-editor`, `builtin:repository-editor`, `builtin:agent-runner`, from `ListRoles`
(section 2). Update and delete are refused; "duplicate" is `CreateRole` with `copy_of`, an ordinary custom
role that must pass the same ceiling. A copy of `builtin:admin` is **refused** (FAILED_PRECONDITION, "the admin
role cannot be copied; pick the grants"), not stripped: a silent strip would give a role named like admin that is
not admin. `copy_of` of a role the caller cannot see answers NOT_FOUND with the one text; a copy into a group
scope passes the define ceiling of that scope.

**D3. The ceiling, one function in the one access check.** `ceiling(caller, scope)` sits beside `heldBy`
in `src/identity/authorize.go` and is called by `authorize` and `CheckAccess`; no handler keeps its own
copy.

- To **define or replace with added bits**: every bit of the new set is in `heldBy(caller)` (network-wide plus
  scoped, as the existing union). A role is a template; the bits give nothing until assigned.
- To **assign** at glob `X`: every bit of the role is held by the caller at `X`, meaning network-wide, or a
  scope with the identical glob string (no glob-containment reasoning: when unsure, refuse; a manager holding
  `repo/*` therefore cannot assign at `repo/sub`, as intended). The bits the caller holds **only through the
  target principal itself** (their own group's grants, or the personal grant of the target) do not count: assigning
  to your own group is self-assignment, and counting its bits would let a revoked personal grant live on in the
  group, or a copy of a role outlive the original. The expiry of the assignment is at most the earliest end among the
  caller's grants it relied on (`CheckAccess.until`), so a manager on a day's grant cannot hand out for ever.
- **An assignment is bound to its writer and clipped, not cascaded.** `KindRoleGrant` stores the writer's
  credential. For a non-admin writer, apply resolves the assignment's bits as `role bits & writer's ceiling at that
  glob, less what the writer holds through the target`, and the same index rebuild as D10 re-clips it whenever the
  writer's grants, suspension, revocation or manager flag change. So when an assigner is suspended, revoked or
  demoted, their assignments lose what they no longer hold, at once, and regain it on a lift (the entry stays, the
  resolved bits move). This is a clip of assignments; role definitions are never cascaded (D7). `Grant.assigned_by`
  and `RoleInfo.assignments` show the writer.
- **Resolve as the least fixed point.** The resolved bits of all assignments are the least fixed point of the clip:
  start from the **grounded** bits, which are the plain grants and the assignments the CA wrote with no actor,
  and nothing else; add a non-admin assignment's bits only when its writer's ceiling, computed from already
  grounded bits and excluding those held through the target, covers them; repeat until nothing changes. A
  cycle (M1 manages G1 and is in G2, M2 manages G2 and is in G1, each assigning B to the other's group) is then
  never grounded, so once its source is revoked every member of it loses B. An incremental re-clip from the current
  resolved bits would find the greatest fixed point and keep the cycle, so a rebuild restarts from the grounded set
  over **all** assignments on every role, on every assignment, grant or membership change. A component
  "connected by writer and target" would miss the cycle: M1 to G1 and M2 to G2 are linked only by membership (M1 is in
  G2, M2 in G1). It is bounded by the 1,024 assignments, runs at apply only and is the hardest to get wrong. A
  derivation rank per assignment is an allowed optimisation only if the rank is recomputed from the grounded set,
  never inherited from the previous resolve.
- **What "admin-written" means.** Only a CA-written entry with no actor is grounded on its own. An assignment written
  by a person who was an admin at the time is grounded only while that person is an admin: the writer's standing is
  judged at resolve time, so a demoted admin's roles are clipped like anyone's and do not outlive the demotion
  (an admin's ceiling is every bit but `network.admin`, so an admin-written assignment is covered while they remain
  one). This fits the log-time determinism below because resolve reads the standing as of the current log head,
  never the node clock: the same head gives the same resolved bits on every node, while whether an entry was
  *accepted* is judged once, at its own log time.
- **A widening passes the assign rule for every live assignment.** A replace by a non-admin that adds bits must,
  for each live assignment of that role, find the added bits held by the editor at that assignment's glob
  (network-wide or the identical glob), checked in the service and again at apply; otherwise it is refused and the
  refusal names the globs. One rule for organisation and group roles. Chosen over "a non-admin widens only a role
  with no holders" because that rule makes a shared role uneditable the moment it is used, which is the common
  case, while this one keeps editing and costs one pass over at most 1,024 assignments (64 for a group) at the
  write. Admins are exempt: their widening is the explicit act of D6.
- **Admin** holds every bit, so its ceiling is everything but `network.admin`, which no role holds.
- **Reductions** need only authority over the scope, not the ceiling: a rename, a replace whose bits are a
  subset of the old ones, an unassign and a delete. They only take access away.
- The check runs twice: in the service before the entry is written (so a refusal is a clean
  PERMISSION_DENIED naming the missing grants, as the refusal text does today), and in **apply**, with the
  entry's actor, against the state just before the entry. A race, or an editor whose rights shrank
  between the two, fails closed on every node alike. **The apply check is deterministic:** expiry is judged at
  the entry's log time, never the node's clock; the actor's standing includes `KindSuspend` and `KindLift`
  and the credential's revocation at that point of the log; a refused entry stays in the chain with no effect, and
  every node reaches the same verdict. Apply trusts the actor only because the entry is
  signed by the CA or a delegated key, the same trust `KindGrant` has; it does not defend against a CA that lies about an actor, and nothing in the log does.

**D4. Scope and who may write.**

| Scope | May define, replace, delete | May assign |
| --- | --- | --- |
| Organisation | `network.admin` holders | admins to anyone; a group manager to **their own group only**, an organisation role within their ceiling |
| `group:<id>` | that group's managers, and admins | admins to anyone; the group's managers to **that group only** (the group principal, never a person), so a person leaving the group keeps nothing |

A manager **unassigns only assignments to their own group**; any other id answers NOT_FOUND with the same text as an
unknown id. A group role cannot be assigned to another group or to a person: that bounds a manager to their group and
removes the case where a leaver keeps a role. A scope never moves: org to group or the reverse is create
and delete, each checked on its own, so a group manager cannot promote a role to organisation level (the
write is refused: a manager has no authority over the organisation scope).

**D5. A group manager is a flag on membership, built with step 5.** `KindGroupMember` (RFC 0047 G2) gets
`arg` 2 for "member and manager" beside 1 add and 0 remove. A manager is a member, never more than the
admin who set the flag; only an admin sets or clears it, so managers cannot mint managers. This answers
RFC 0047 Q2 for roles only: a manager adds no one to the group in this step (member writes stay admin,
G3); the manager's whole power is the group's roles and their assignment to the group. Until step 5
exists, only the organisation scope works, and a group-scoped call answers FAILED_PRECONDITION "groups
are not enabled" with the reason in the text.

**D6. An edit of a role that is held.** Every holder gets the new bits at once: apply rewrites the
resolved bits of each assignment of that id and rebuilds the union of each holder (index: role id to
holders, cost at apply, as RFC 0047 G4). The ceiling is checked at edit time against the editor, not
against the holders. A widening of a shared organisation role by an admin raises every group that holds
it, by the admin's explicit act; `RoleInfo.holders` and `ListRoles` show the reach before the call so a
client can warn.

**D7. The editor's access shrinks later.** Roles stay; no cascade (the roles were within the ceiling when
written, and a cascade would turn a demotion into a surprise outage). From then on the editor cannot add
bits above the new ceiling, but may narrow, rename, unassign and delete. The next admin can still replace
the role.

**D8. Delete while assigned: refuse.** FAILED_PRECONDITION with the count of assignments; the client offers
"unassign and delete" as one `RevokeRole` per assignment followed by `DeleteRole`, each its own journaled
entry. Reasons: a cascade would revoke an unbounded number of grants in one click by a person who may not
see all of them (a group manager and an organisation role); it needs a receipt design (a multi-entry
batch) that no kind has; and the refusal costs one extra step. Setting the role to no bits is the
instant way to take effect while still keeping the name. Assignments that have expired (judged at log time) do not block a delete.

**D9. Escalation edge cases, each a test that fails closed.**

| Case | Rule |
| --- | --- |
| Granting a role to yourself | Allowed only when every bit is in your own ceiling at that resource, so it adds nothing; a manager assigns to the group, never a person, so there is no self-targeted path; any bit above the ceiling is refused |
| Widening a role you hold | New bits must be in the ceiling computed from state **before** the edit, so the role's own bits cannot lift the ceiling that checks them |
| Two editors raising each other | Each edit is checked against the log state just before it; neither can use what the other's pending entry would give |
| A manager moves a role to organisation scope | No such call: scope is immutable; create at org scope is refused for a non-admin |
| A manager assigns an organisation role to another group | Refused: a manager assigns to their own group only |
| A role with `network.admin` | Refused at the service and at apply |
| A delegated key or old node | An old reader is fenced by reader 11 and authorizes nothing; a log that carries a role entry before the fence is refused at apply |
| A group manager reads another group's roles | `ListRoles` hides them; a write against a hidden or unknown role id answers NOT_FOUND with one text (the rule of section 6) |
| Expiry longer than the caller's own grant | Capped to the earliest end the caller relies on |
| Widening a role assigned at a glob where the editor holds the new bit only elsewhere (H1) | Refused at the service and at apply, naming the globs |
| Two managers in each other's groups sustain a bit after the admin revokes its source (H2 residual) | M1 manages G1 and is in G2, M2 manages G2 and is in G1; M1 assigns B to G1 from a personal grant, M2 assigns B to G2; the admin revokes M1's grant, a change that touches only one of the two writers: after it, M1, M2, G1 and G2 all lack B at the glob (least fixed point); a three-group cycle likewise, and the same when the trigger is a membership change instead of a revoke |
| A demoted admin's assignments (grounding) | Clipped like anyone's at the next resolve; only CA entries with no actor stay grounded |
| A personal grant is revoked while the group assignment the person wrote keeps the bit (H2a) | The assignment is clipped by what the writer holds through the target, so the bit goes with the personal grant |
| A copy of a role keeps the bits after the original is unassigned (H2b) | The copy's assignment to your own group counts nothing the group already gives you, and is clipped when your own grants change |
| A role id or group id used again after a delete (M5) | Refused at apply |
| An entry with no actor, or an actor suspended, lifted or revoked at that log point (M4) | Refused at apply with the same verdict on every node; only the CA without an actor is an admin act |
| An assignment or ceiling that depends on the node clock (M4) | Expiry is judged at the entry's log time; a replay on a node with a different clock gives the same snapshot |
| `UpdateRole` with grants unset (M6) | A rename: classified a reduction; the classifier reads final against logged bits |
| One delegated key or one admin spends the rate budget of everyone (M7) | The budget is per actor; admins have their own; a group holds at most 64 assignments |
| A manager unassigns an assignment of another group (M8) | NOT_FOUND, byte-equal to an unknown id |
| A role named like a built-in or a look-alike in any scope (L9) | Refused after NFKC, case folding and a confusable skeleton |
| A group inside a group (L10) | Refused at apply |
| `copy_of` of a role the caller cannot see, or of `builtin:admin` (L11, a) | NOT_FOUND with the one text, and FAILED_PRECONDITION; a copy into a group passes the define ceiling |
| `ListRoles` with no session on a public gateway (H3) | UNAUTHENTICATED (the rpc declares `session`); ceilings, holders and assignments go to admins and the scope's manager only |
| An expired assignment and a delete (d) | Does not block the delete |
| Replace after the group is deleted | Refused at apply; a deleted group's roles end with the group (RFC 0047 Q3) and their assignments stop with it |

**D10. Hot path.** Roles are expanded **once, at apply**: each assignment stores its resolved bits, and the
snapshot union per principal is rebuilt on a role replace or a membership change. `authorize`, `rolesAt`
and `heldBy` read the same fields as now: no new lock, clock read, allocation or round trip per call. Cost
sits at apply: a replace rewrites the holders of one role (bounded by the 1,024 role grants limit) and `ListRoles` reads the
snapshot off the hot path. The least-fixed-point resolve of D3 runs at apply only, over all assignments on every change,
bounded by the 1,024 assignments (64 per group); the per-call check reads the stored resolved bits and is unchanged. Target: `BenchmarkAuthorize` (`src/identity/authorize_test.go`) within 2% of
main in ns/op, no more B/op or allocs/op, with one added row for a caller holding a custom role; an apply benchmark for a replace of a role held by 1,000
assignments in the p2p package's existing apply benchmark file.

**D11. Step-up.** Under RFC 0050 C2 a create or replace that adds bits, and an assignment, need a fresh
proof of possession; a narrowing, an unassign and a delete do not (the table of RFC 0047 G3, one rule). The
service classifies a replace from the final bits against the logged bits, not from a flag. C2 is only proposed
and has no code (2026-12-17), so until it is built the fallback of RFC 0047 G3 applies: a write that adds bits is
admin-only on the cached session, and the manager chunk (3) is blocked on C2. A CLI-only admin has a path once C2
exists: the CLI signs in with an owner key file (ADR 0087) and answers the challenge with that key; the wrong denial
is a CLI session that holds only a token, and its refusal text names `ahto identity` sign-in with the key as the fix.
The prompt shows scope and name together.

### The API (drafted in this PR, not served)

`proto/ahto/identity/v1/identity.proto` gains six messages around five rpcs; their handlers are not
written and the embedded `UnimplementedIdentityServiceServer` answers UNIMPLEMENTED, so a client can
generate against them now.

```proto
rpc ListRoles(ListRolesRequest) returns (ListRolesResponse);      // need session, answers what the caller may see; GET /v1/identity/roles
rpc CreateRole(CreateRoleRequest) returns (CreateRoleResponse);   // need session; the ceiling decides
rpc UpdateRole(UpdateRoleRequest) returns (UpdateRoleResponse);   // PATCH /v1/identity/roles/{role_id}
rpc DeleteRole(DeleteRoleRequest) returns (DeleteRoleResponse);
rpc AssignRole(AssignRoleRequest) returns (AssignRoleResponse);   // by reference; RevokeRole takes it back
message RoleScope { string group_id = 1; }                        // empty: the organisation
message RoleInfo { string id = 1; string name = 2; bool builtin = 3; RoleScope scope = 4;
  repeated string grants = 5; uint32 holders = 6; bool may_update = 7, may_delete = 8, may_assign = 9;
  google.protobuf.Timestamp updated_at = 10; repeated Grant assignments = 11; }  // holders, assignments: admins and the scope's manager
message GrantSet { repeated string grants = 1; }                  // UpdateRoleRequest.grants: unset keeps, set (even empty) replaces
message RoleCeiling { RoleScope scope = 1; repeated string grants = 2; bool may_define = 3; }
message ListRolesResponse { repeated RoleInfo roles = 1; repeated RoleCeiling ceilings = 2; uint32 min_reader = 3; }
// Grant gains `string role_id = 7` and `string assigned_by = 8`.
```

Choices: `ListRoles` is the step 2 rpc of section 2 extended, not a second list (it returns the
built-in table too); the ceiling and the per-role `may_*` flags are in the one answer, so a client draws the matrix
and greys out from one call, and ahto enforces in the write. `RevokeRole` stays the one take-back; at
build its need moves from admin to the same decision (an admin, or the manager of the group an
assignment belongs to), which is a behaviour change named in step 6's PR, not here. The role writes
declare `NEED_SESSION` because the rpc decides by the ceiling, so `TestEveryRpcDeclaresANeed` lists them.
`ListRoles` declares `NEED_SESSION` too, not `NEED_READ`: `read` is open to a public visitor on a public
gateway (`src/identity/authorize.go:121`), and the answer is filtered to what the caller may see, as `ListPersons`
is; ceilings, holder counts and assignments go to admins and the scope's manager only. `UpdateRole.grants` is a
`GrantSet`: unset keeps the grants (a rename), set replaces them in full, so no `replace_grants` flag exists.
`docs/grants.md` is generated and shows these rpcs; the build PR adds a sentence there that the CLI presets
(`--agent-role`, `member`, `tasks`) write plain bits and are not roles, while a custom role is a named,
shared definition that follows its edits.

```mermaid
sequenceDiagram
  participant C as Client (role editor)
  participant G as Gateway (identity)
  participant L as Membership log
  participant S as Snapshot
  C->>G: ListRoles
  G->>S: roles, caller's ceilings
  G-->>C: roles with grants and scope, ceilings, may_update per role
  C->>G: UpdateRole(role, grants)
  G->>S: ceiling(caller, scope): new bits within held bits?
  alt a bit above the ceiling, or no authority over the scope
    G-->>C: PERMISSION_DENIED naming the missing grants; nothing written
  else within the ceiling
    G->>L: KindRole replace (actor = caller), reader 11 first if the first role
    L->>L: apply: ceiling again against the state before the entry
    alt the caller's rights changed since the check
      L-->>G: refused, same on every node
      G-->>C: PERMISSION_DENIED
    else accepted
      L->>S: rebuild the union of every holder of this role
      G-->>C: RoleInfo with holders; every holder has the new bits at once
    end
  end
```

### Test plan

Grouped, small, on the build PRs (chunks below). Every row of the D9 table is a test that must fail
closed. Cases marked **closed** must fail closed: refusal, no entry
in the log, an unchanged snapshot, and the same refusal when the entry is replayed on a second node.

1. Log and snapshot (p2p): create, replace, delete round trip; a replace rewrites every holder's union; a delete
   while assigned **closed**; a role with `network.admin` **closed**; a bit outside the table **closed**; a duplicate name
   in a scope **closed**; a scope change on a replace **closed**; an old reader refuses the new kinds
   until `KindMinReader` 11; replay of a saved log reaches the same snapshot; a fuzz on `arg` ops.
2. Ceiling (identity), table test over admin, group manager, scoped person, member, no session: define with a bit above own
   **closed**; widen a role you hold **closed**; assign to yourself above the ceiling **closed**; a manager
   assigns to another group **closed**; a manager creates at organisation scope **closed**; an assignment
   outliving the caller's own grant **closed** (capped); narrowing after a demotion allowed, widening after a demotion **closed**;
   a stale editor racing a demotion **closed** at apply on both nodes; an unknown and a hidden role id answer
   byte-equal NOT_FOUND.
3. One check: `CheckAccess` and the write agree for every case above; `ListRoles` `may_*` equal what the write
   does (a test calls both).
4. Hot path: `BenchmarkAuthorize` before and after with `benchstat`, plus the held-custom-role row; an apply
   benchmark for a replace of a role with 1,000 holders; a soak under `-race` that creates and replaces roles for a minute, goroutines back to
   baseline and a flat heap after GC.
5. Spec: one invariant in the TLA+ of RFC 0047 G8: no role entry applies unless its actor's ceiling at that
   point contains its bits, and no role holds the admin bit.
6. Client: `ListRoles` against a gateway with roles, drawn as a matrix; every grey-out matches a refusal.

### Chunks (build issues, in order)

1. p2p kinds, apply, snapshot expansion, reader 11, limits, spec invariant (tests 1, 5).
2. Identity: `ceiling`, `ListRoles`, `CreateRole`, `UpdateRole`, `DeleteRole`, `AssignRole`, `RevokeRole`'s manager path, step-up, `docs/grants.md` (tests 2, 3, 4).
3. Group manager flag and group scope, with step 5 groups (the group rows of tests 2 and 3).
4. CLI `ahto access role ...` and MCP tools, one place, from the generated rpcs.

The terminal app's role editor builds against the proto draft now and shows every refusal as ahto sends it.

## Threat added by step 6

A delegated key can write any role entry as any actor, exactly as it can write a `KindGrant` today
(RFC 0047 D5); the log does not defend against a CA or a delegated key that lies about an actor. Mitigation:
the RFC 0050 co-sign for role entries that add bits (create, widening replace, assignment), so a leaked
delegated key cannot mint a role alone once co-sign is on. Until then the exposure equals today's. The other
threats of this step are the D9 table.

## Status log

- 2026-12-14: written after the design review (a project is a root task, groups are RFC 0047
  departments), the terminal app's roles PRD and a read of `src/identity/authorize.go`, RFC 0047, RFC 0056
  and PR 1693. Docs only. Review notes applied the same day: preset and deny cites, `heldBy` reuse,
  per-function oracles, the not-found rule limited to root-scoped callers, `Export` and `PlanTasks`,
  the root map cost and main's benchmark baseline.
- 2026-12-17: step 6 designed (custom roles under the caller's own ceiling), see "Update 2026-12-17: step 6, custom roles"; open question 4 is decided: custom roles, scoped to the organisation or a group. Docs and a proto draft only.
