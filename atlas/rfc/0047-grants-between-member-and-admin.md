---
kind: rfc
number: 47
title: "Grants between member and admin, so an agent can write tasks without owning the network"
status: draft
date: 2026-12-07
public: false
summary: "With sign-in on, a person is admin or member and nothing in between, so an agent that must move a task gets either no write or the whole network. This RFC names five grants (read, tasks.write, source.write, runs.dispatch, network.admin) as bits of the role set the membership log already stores per grant, so no new entry kind and no log format change is needed and old logs verify. Every rpc declares the grant it needs in a new proto option beside ahto.base.v1.tool; authorize.go reads that option instead of its name lists, a test fails for an rpc without one, and GetInfo and the MCP tool list say what the caller may call. ahto setup --agent-role takes presets (member stays the default, plus tasks, source, runs, owner) or a list of grants, and a refusal says what was missing and what the caller holds. A new TLA+ spec models grants, since none of the existing ones does. Eight questions stay open for the owner. Docs only; no code, no proto change and no spec change in this PR."
---

# Grants between member and admin, so an agent can write tasks without owning the network

Tracking issue: #1156. Builds on RFC 0014 (identity and the membership log v2) and ADR 0062
(agents sign in through `ahto mcp-headers` and `ahto mcp-proxy`). Docs only until reviewed.

## Asked (issue #1156, 2026-12-07)

With sign-in on, a person holds `ROLE_ADMIN` or `ROLE_MEMBER`. `ahto setup --agent-role member`
gives an agent a credential that reads and cannot write. `--agent-role owner` signs in with the
node key, which can also invite, admit and revoke people, rotate guardians and rekey the CA.
A coding agent that must move a task (`TaskService/SetState`) therefore has two choices: no
write, or the whole network. The wanted behaviour, from the issue:

1. grants by capability: read, write tasks, write source state, dispatch runs, administer the
   network; a credential holds a set, recorded in the membership log like roles are today;
2. every rpc declares what it needs in the proto, so `authorize.go` reads it instead of name
   lists, a new rpc cannot ship without one, and `GetInfo` and the MCP tool list say what the
   caller may call;
3. `ahto setup --agent-role` takes the new grants, default stays read only, and the
   `mcp-headers` and `mcp-proxy` credentials follow it;
4. least privilege is the documented path;
5. existing `ROLE_ADMIN` and `ROLE_MEMBER` entries keep their meaning, an old log verifies, and
   the TLA+ spec changes in the same PR as the code;
6. a refusal names the missing grant and the call log records the grant used.

## What exists (read on origin/main at a6674843, 2026-12-07)

Each claim of the issue was checked against the code. Paths are relative to the repository root.

| Claim in the issue | Found | Where |
|---|---|---|
| A person is admin or member and nothing else (enum `Role`) | Confirmed at the API: `Role` has admin and member only. Corrected below: the log itself already stores a set of role bits per grant, so the limit is in the API and in `authorize.go`, not in the log. | `proto/ahto/identity/v1/identity.proto:322-329`, `src/identity/roles.go:19-27`, `src/p2p/snapshot.go:30-36` |
| `authorize.go` decides with `adminOnly`, `adminRead`, `open`, `local`, `yours` | Confirmed, and it also decides with `protocol.ChangesNothing` (read versus write) and with four method names written inline in `Authorize` (`RekeyCA`, `GetSession`, `SignOut`, `SignQuorumRequest`, `RevokeSession`, `AddCredential`). | `src/identity/authorize.go:70-155` (flow), `:199` (`adminRead`), `:218` (`adminOnly`), `:231` (`open`), `:238` (`local`), `:252` (`yours`) |
| A member reads and cannot write | Confirmed. A member passes when `ChangesNothing` holds, or for two own-session calls; anything else is `errDenied`. `RoleMember` is bit 1, `RoleAdmin` is bit 0. | `src/identity/authorize.go:20-23`, `:141-151` |
| `--agent-role member` is the default; `owner` signs in with the node key | Confirmed. Any other value is an error. With identity off the flag is ignored (not in the issue). | `cli/setup.go:88`, `:131-137`, `:141-143` |
| `mcp-headers` and `mcp-proxy` credentials follow `--agent-role` | Confirmed, but the switch is a bool: `--member` picks one fixed credential (`agent-key`, admitted by an invite for `ROLE_MEMBER`). There is no place for a second role. | `cli/mcpheaders.go:58-59`, `:149-221` (invite at `:203-205`), `cli/setup.go:453`, `:508` |
| docs/mcp.md "When the gateway has sign-in on" recommends `owner` | Corrected: it does not recommend it. It describes `member` as the default and warns about `owner` (user-scope entry, every project). The practice of running a supervisor as owner comes from member being unable to write tasks. | `docs/mcp.md:311-333`, `:354-355`, `docs/identity.md:110-111`, `:123` |
| An option beside the existing annotations | Partly. One exists: `(ahto.base.v1.tool)` (`ToolHints`, extension 51000) with `read_only`, `destructive`, `idempotent`, `secret`. It describes the MCP tool and decides `ReadOnly`; it says nothing about who may call. 151 rpcs, each with `google.api.http` and 50 with `idempotency_level`. | `proto/ahto/base/v1/options.proto:14-35`, `src/protocol/mcp.go:325-333`, `:416-431` |
| `GetInfo` can say which tools the caller may call | Not today. `GetInfoResponse.denied_rpcs` is the operator's deny list (`protocol.rpcs`), the same for every caller. | `proto/ahto/base/v1/base.proto:112-122`, `src/base/base.go:110` |
| The call log records the grant used | Not today. The MCP call log keeps tool, time, duration, error, arguments and result, with no person and no grant. The identity journal notes only refused calls (`call.denied`), with person, credential and rpc. Allowed calls are not journaled. | `src/protocol/calllog.go:57-66`, `src/identity/authorize.go:289-292`, `src/identity/journal.go:323-327` |
| The TLA+ spec in `atlas/specs` changes in the same PR (AGENTS.md rule) | The rule is confirmed. But no spec models roles or grants. `LogV2.tla` leaves out "admissions, revokes and the last-admin rule"; `MembershipLog.tla` models the v1 admit and revoke only. So this is a new model, not an edit. | `AGENTS.md:28-29`, `atlas/specs/LogV2.tla:35-45`, `atlas/specs/MembershipLog.tla:40-46` |
| RFC 0014 and ADR 0062 hold the identity decisions | Confirmed. RFC 0014 "Authorization" says admin may call every method and member may call read methods (`NO_SIDE_EFFECTS`) and manage its own sessions and credentials. ADR 0062 says the agent gets the owner's rights, then adds the member credential. | `atlas/rfc/0014-enterprise-identity-and-membership-log-v2.md:232-244`, `atlas/adr/0062-ahto-setup-gives-agents-a-signed-in-mcp-connection-when-identity-is-on.md` |

### Corrections to the issue

1. The log needs no new entry kind and no format change. `KindGrant` already carries "role bits
   to add" in a 64-bit `arg` (apply refuses bits past 32) and an optional resource glob, and the
   state keeps the union per principal plus a scoped list per glob
   (`src/p2p/logv2.go:45`, `src/p2p/snapshot.go:784-795`, `src/p2p/snapshot.go:46-57`).
   `KindUngrant` takes back one grant by its hash. `KindInvite` carries role bits too. The
   limit is `roleBits` (`src/identity/roles.go:19`), which accepts admin and member only, and
   the two checks that read exactly two bits (`authorize.go:142-144`, `:180-185`).
2. Scoped grants already exist: a grant may name a repository glob, and `Authorize` matches it
   against the request's `repo` field (`authorize.go:117-139`). `TaskService` has no `repo`
   field, so a per-repository task grant is not possible without a proto change (see D3 of the open decisions).
3. The docs describe `owner`, they do not recommend it (see the table).
4. `GetInfo` and the call log do not have the data the issue assumes; both need a field.
5. No TLA+ spec models roles; a new spec is needed.
   The issue names an `AdmitMember` rpc; there is none. The admit calls are `AdmitWorkload`
   and `CreateInvite` with `AcceptInvite` (`identity.proto:150-170`).
6. `rolePB` shows every non-admin as `ROLE_MEMBER` (`src/identity/roles.go:30-35`), so a person
   who holds only `tasks.write` would show as a member. It must change with the API.

### Pieces to reuse, and duplicates found

Reuse:

- the role bit set in the log (`p2p.RoleSet`, `KindGrant`, `KindUngrant`, `KindInvite`) and its
  scoped grants, unchanged;
- `GrantRole`, `RevokeRole`, `CreateInvite`, `ListPersons` (`identity.proto:141-195`), extended
  with a list of grants;
- `ahto.base.v1.tool` (`options.proto`): the new option goes in the same file, as a second
  extension, read the same way (`hints`, `src/protocol/mcp.go:416`);
- `protocol.ChangesNothing` and `ReadOnly` for the one request-dependent case (a built-in
  function call);
- `Service.note` and `refused` (`authorize.go:289`) for the journal;
- `agentSetup.roleName`, `memberSession` and `admitAgentKey` in `cli`, generalised from one
  role to a set.

Duplicates found (to fold, not extend):

1. **Four name lists in one file.** `adminOnly` (three services and seven debug rpcs),
   `adminRead` (seven rpcs), `open` (four), `local` (two), plus inline names in `Authorize`.
   All become the option on each rpc. `open` and `local` keep a request-dependent part (see
   "How `authorize.go` reads it").
2. **Two answers to "is this a read".** `ReadOnly` guesses from the HTTP verb,
   `idempotency_level` and `ToolHints.read_only` (`mcp.go:325`); `Authorize` calls it through
   `ChangesNothing`; `allowWrite` (`invoke.go:55`) calls it for the write token. The new option
   becomes the one source; a test requires that an rpc needing only `read` is `ReadOnly`, and
   the reverse, so the guess can later be removed.
3. **A third method table.** `LogV2.methods` (`map[string]RoleSet`, `snapshot.go:1020`, read by
   `allows` at `:323-338`) is a table of the roles each method needs. Every constructor outside
   tests passes `nil` (`cli/identity.go:72`, `:145`, `cli/p2p_members.go:578`), so it needs
   nothing and denies everything. The gateway does not use it. This RFC does not extend it;
   a follow-up removes it or feeds it from the option, so there is one table.
4. **The role words in five places**: `docs/identity.md:110-123`, `docs/mcp.md:327-355`,
   `cli/setup.go:69-88`, `cli/mcpheaders.go:40-59`, and the `Role` enum comments
   (`identity.proto:322-329`). They are rewritten from one generated table (see "Docs").
5. `RoleMember` is declared in `identity` (`authorize.go:22`) and `RoleAdmin` in `p2p`
   (`snapshot.go:36`). The grants table below puts all five bits in one place.

Name lists that stay, because they are not about who may call: `openWorldTools` (`mcp.go:377`)
and the operator's `protocol.rpcs` deny list behind `denied_rpcs`.

## Proposal

### P1. The grant set and its names

| Grant | Bit | What it lets a credential call |
|---|---|---|
| `network.admin` | 0 (`RoleAdmin`, unchanged) | everything. Holding it holds every other grant. Invite, admit, revoke, grant, guardians, rekey, checkpoint, settings, p2p, debug, the audit log, `decide`, and the removals below. |
| `read` | 1 (`RoleMember`, unchanged) | every read rpc, and the holder's own sessions and credentials. |
| `tasks.write` | 2 | every write of `TaskService`: add, update, move, set state, link and unlink, comment, remove, plan, import. |
| `source.write` | 3 | adding and syncing repositories, sync schedules, adding a function (`function_add`), the security and dependency syncs. Not removals. |
| `runs.dispatch` | 4 | start an agent run and read its run table (`AgentService`). |
| reserved | 5 to 15 | ahto's own future grants. |
| network-defined | 16 to 31 | free for a network's method table, as RFC 0014 allows. |

Wire names are the dotted strings above, used in the API, the refusal text, `GetInfo`, the
docs and `--agent-role`. One table in `src/identity` maps name, bit and the option's enum value;
a test checks every enum value has a row. No other file spells a bit.

`ROLE_ADMIN` and `ROLE_MEMBER` keep their meaning exactly: they are `network.admin` and `read`.
A write grant does not imply `read` in the log (open decision D1); the setup presets add both.

### P2. How a grant is recorded in the membership log

A grant is the `KindGrant` entry that exists today: `F0` principal, `F1` resource glob, `arg`
the bits to add. `GrantRole` writes `arg` as the union of the bits named. `RevokeRole` writes
`KindUngrant` for one grant hash. `CreateInvite` writes the bits into `KindInvite.arg`, so a
person can join already holding `read` and `tasks.write`. Nothing else in the log changes: no
entry kind, no field, no signature rule, no `FlagNonCritical` use.

API (a proto change, in the build PR, not here): the existing `role` field stays and means what
it does; a new `repeated string grants` field joins `GrantRoleRequest`, `CreateInviteRequest`
and `Grant`, holding the dotted names. When both are set the request means their union.
`Role` stays as it is; its comments are updated.

#### Versioning and migration

- **Old logs verify unchanged.** Apply already accepts any bit pattern under 32 bits, so every
  entry of every existing log applies as before. The new bits appear only in entries written
  after the change. No rule of `apply` changes, so `VerifyVersion` (`logv2.go`, "bump it
  whenever either changes") is not bumped and no node re-verifies.
- **Existing entries keep their meaning.** A `ROLE_ADMIN` entry is bit 0, a `ROLE_MEMBER`
  entry is bit 1. A person who holds only those is checked exactly as today.
- **Reader version.** The newest is 5 (`admitReader`, `logv2.go:110-113`; `KindMinReader`
  fences older nodes). This RFC recommends no new reader version (open decision D2), because a
  node that does not know a bit fails closed, as the next section shows.
- **The checkpoint** stores roles as a varint of the set (`src/p2p/checkpoint.go:348-362`), so a
  new bit needs no checkpoint change.
- **Validation at write, not at apply.** The service refuses a request that names an unknown
  grant or bits in the reserved range 5 to 15. `apply` stays permissive, so a log never fails to
  load because of a grant a newer node wrote.

#### A node on an old version

An old node sees the new bits in the role set and ignores them. Its `Authorize` passes a call
only for bit 0 or bit 1 (`authorize.go:141-151`), so a credential that holds `tasks.write` and
`read` is a read-only member there, and one that holds `tasks.write` alone is denied every
call (`roles&RoleMember == 0`). Both are less than the grant, never more. The only visible
difference is cosmetic: an old node lists the person as `ROLE_MEMBER`.

### P3. The per-rpc proto option

In `proto/ahto/base/v1/options.proto`, beside `tool`:

```proto
// What a caller must hold to call the rpc. Every rpc sets one.
enum Need {
  NEED_UNSPECIFIED = 0;     // not allowed: the test fails
  NEED_PUBLIC = 1;          // no session (sign-in, accept an invite)
  NEED_SESSION = 2;         // any live session; the rpc checks "yours" itself
  NEED_READ = 3;            // read
  NEED_TASKS_WRITE = 4;     // tasks.write
  NEED_SOURCE_WRITE = 5;    // source.write
  NEED_RUNS_DISPATCH = 6;   // runs.dispatch
  NEED_ADMIN = 7;           // network.admin
}

extend google.protobuf.MethodOptions {
  Need needs = 51001;
}
```

and on each rpc, for example `option (ahto.base.v1.needs) = NEED_TASKS_WRITE;`. The extension
number follows `tool = 51000`. One value per rpc (open decision D8): an rpc that would need two
grants needs `network.admin`.

How the 151 rpcs map (the table is generated into `docs/grants.md`, see "Docs"):

| Need | Rpcs |
|---|---|
| `NEED_PUBLIC` | `CreateSignInChallenge`, `VerifySignIn`, `CreateOneTimeCode`, `AcceptInvite`, as today (`open`) |
| `NEED_SESSION` | `GetSession`, `SignOut`, `SignQuorumRequest`, `RevokeSession`, `AddCredential`, and the member's own identity reads |
| `NEED_READ` | every `ReadOnly` rpc outside the admin set: tasks, source, function reads, security, deps reads, `ListSettings` |
| `NEED_TASKS_WRITE` | `AddTask`, `UpdateTask`, `MoveTask`, `SetState`, `AddLink`, `RemoveLink`, `AddComment`, `RemoveTask`, `PlanTasks`, `Import` |
| `NEED_SOURCE_WRITE` | `AddRepository`, `SyncRepository`, `SetSyncSchedule`, function `Add`, security and deps sync |
| `NEED_RUNS_DISPATCH` | the `AgentService` rpcs (7) |
| `NEED_ADMIN` | the rest of identity, `UpdateSettings`, `p2p`, `decide`, the debug service, `RemoveRepository`, function `Remove` |

Today `UpdateSettings`, the removals and the function and security writes are denied to a
member only because they are not read-only. The option makes each of them a stated choice. The
choices that are not obvious are open decisions (open decision D4).

A request-dependent case stays in code and is named in the rpc's comment, not hidden in a list:

- `FunctionService.Call` declares `NEED_READ`; `Authorize` keeps the existing rule that a call
  of anything but a built-in function needs `runs.dispatch` (today: `ChangesNothing` with the
  `Builtin` hook, `mcpbuiltin.go:214`).
- `VerifySignIn` with a one-time code and `CreateOneTimeCode` stay loopback only (`local`,
  `authorize.go:238`); the option says `NEED_PUBLIC`, the loopback rule stays in code because
  it reads the request's oneof.
- `RekeyCA` by a guardian's own key proves the step without a session (`rekeyByKey`,
  `authorize.go:90`); the option says `NEED_ADMIN`, the guardian path stays.
- `yours` (a member's identity calls name only that member) stays, for `NEED_SESSION` rpcs.

#### The test that fails when an rpc has none

`TestEveryRpcDeclaresANeed` in `src/protocol` (the registry of services is already built there)
walks every service the gateway serves, by `transcode.Rpcs`, and fails with the rpc's full name
when its option is missing or `NEED_UNSPECIFIED`. It runs in `mise run test`, so a new rpc
cannot merge without one. Three more checks in the same file:

1. `NEED_READ` implies `ReadOnly(rpc)`, and a `ReadOnly` rpc declares `NEED_READ`,
   `NEED_SESSION`, `NEED_PUBLIC` or `NEED_ADMIN` (a read that is admin only). A write that says
   `NEED_READ` is the escalation this RFC exists to prevent.
2. Every `Need` value has a row in the grants table.
3. The generated `docs/grants.md` is current (the same pattern as the api catalog count).

`buf lint` cannot require an option, which is why this is a Go test.

### P4. How `authorize.go` reads it

`Authorize` keeps its shape: identity off passes, lease check, own sessions, stale session,
scoped roles. The last `switch` (`authorize.go:141-151`) becomes one rule:

```text
need   = option of the rpc (Need)
held   = bits of the credential: network-wide union, plus scoped grants whose glob matches
         the resolved repository
allow  = need == PUBLIC
      or held has network.admin
      or need == SESSION and yours(...)
      or need maps to a bit and held has it
      or the request-dependent rule above
```

The four name lists and the inline names disappear. `Standing` and `Recheck`
(`authorize.go:159-190`) ask the same table: `Recheck` now asks "may this caller still use
`runs.dispatch`", where today it asks for admin on the agent service. Scoped grants work for any
write grant on an rpc that has a `repo` field; the pinned repository id logic is unchanged.

`Authorize` returns the person today. It returns the person and the grant it relied on
(`protocol.Options.Authorize` gains a second result), so the stream can log it (see P7).

### P5. `GetInfo` and the MCP tool list

- `GetInfoResponse` gains `repeated string grants`: the grants the caller holds, empty for no
  session, and `network.admin` expands to all five. It is per caller; `denied_rpcs` stays the
  operator's list.
- Each MCP tool carries its need in `_meta` (`"ahto/needs": "tasks.write"`) and, with identity
  on, `tools/list` for a session returns only the tools that session may call (open decision
  D6). With identity off nothing changes.
- A direct call of a hidden tool is refused with the text below, so hiding is a convenience,
  never the check.

### P6. `--agent-role` and the credentials

`ahto setup --agent-role` takes one of these presets, or a comma list of grant names:

| Value | Grants | Credential file |
|---|---|---|
| `member` (default, as today; `read` is an alias) | `read` | `agent-key` (unchanged, no migration) |
| `tasks` | `read`, `tasks.write` | `agent-key-tasks` |
| `source` | `read`, `source.write` | `agent-key-source` |
| `runs` | `read`, `runs.dispatch` | `agent-key-runs` |
| `owner` | the node key, `network.admin` | none: the node key |
| a list, such as `read,tasks.write,source.write` | exactly those | `agent-key-` plus a short hash of the sorted list |

The default stays read only. An unknown value is an error that lists the valid ones, as today.
`ahto mcp-headers` and `ahto mcp-proxy` gain `--grants <preset or list>`; `--member` stays as an
alias of `--grants member`. `admitAgentKey` invites with the bits for the preset instead of the
fixed `ROLE_MEMBER`, and the key file name follows the preset, so two agents with different
rights never share a credential or a session file (`mcp-session-<preset>`).

Raising a credential later is a `GrantRole` by an admin on the same person; the helper does
not raise its own rights (see the threat model). With identity off the flag is still ignored
with the message that exists today.

### P7. Refusal text and the call log

A refusal names what was needed and what is held:

```text
PERMISSION_DENIED: needs tasks.write; you hold read
PERMISSION_DENIED: needs network.admin; you hold read, tasks.write
```

It replaces `errDenied`'s "no grant of yours allows this call" for a signed-in caller. It says
nothing about other people's grants and nothing the caller could not learn from `GetInfo`.
A call with no session keeps "sign in first".

The record of use:

- the MCP call log (`LoggedCall`) gains `Person` and `Grant`, set for allowed and refused calls;
- the identity journal's `call.denied` note adds `needed` and `held`;
- a new `call.write` journal note for an allowed call whose need is a write grant other than
  `network.admin` (task writes, source writes, dispatches), with person, credential, rpc and
  grant. Reads are not journaled (volume); admin calls are already entries of the log or audit.
  Whether to journal them is open decision D7. Secrets stay out, as the journal rules say.

### P8. The TLA+ changes

None of the three existing specs models grants, so this is a new module,
`atlas/specs/Grants.tla`, with its cfgs, run by `mise run spec:check Grants` (open decision D11
asks whether to extend `LogV2.tla` instead; the recommendation is the new module, since
`LogV2` is tuned to a small state space around admin timelines and rekeys).

Constants: `Principals`, `Nodes`, `Grants` (the five), `Needs` (the rpc classes: one value per
grant plus `public`, `session`), `MaxLen`.

Variables:

- `log[n]`: the entries of node `n` (grant, ungrant, revoke-person, revoke-credential, invite,
  join, each with its signer);
- `held[n][p]`: the grants `p` holds, derived from `log[n]` (a function of the log, as in
  `principal.union`);
- `live[n][c]`: whether credential `c` is live on `n`;
- `reader[n]`: the version `n` claims, `Old` or `New`, where `Old` ignores the new bits;
- `calls`: the set of `[node, credential, need, allowed]` the model has served, as history.

Actions: `Grant`, `Ungrant`, `RevokeCredential`, `Invite`, `Join`, `Sync` (append a prefix of
another node's log), `Call`.

Invariants (each has a cfg that breaks it when the rule is removed, as the other specs do):

1. `OnlyAdminGrants`: every grant and ungrant entry is signed by an admin at its index.
2. `NoEscalation`: a call is allowed on node `n` only when `held[n][p]` covers its need or
   `network.admin`, so no grant is created by a call.
3. `AdminKept`: some live credential holds `network.admin`, after any entry (the last-admin
   rule, now stated for sets).
4. `RevokedHoldsNothing`: a revoked credential is allowed no call, on any node that has the
   revoke, whatever grants are still in the log.
5. `OldNodeNeverMore`: a node with `reader = Old` allows a subset of what a `New` node with the
   same log allows (fail closed).
6. `GrantIsByHash`: an ungrant removes exactly the grant it names; the others stay.
7. `ReplayInert`: a grant entry offered again at another index or under another head is not
   applied (the chain check), so it adds no grant.
8. `TypeOK`.

The code facts the spec cites are `principal.union` and `set` (`snapshot.go:447-460`), the
`KindGrant` and `KindUngrant` apply (`:784-815`) and `allows` (`:323`).

## Threat model

Assets: the network (membership, CA), the lake and its repositories, the task history, the
model keys behind `runs.dispatch`. Actors: an agent holding a credential, a person with an
invite, a revoked person, a node on an old build, a node that replays a log.

| Path | Control |
|---|---|
| **An agent raises its own rights.** | Granting is `network.admin` only (`GrantRole`, `CreateInvite`: `NEED_ADMIN`). No grant lets its holder grant. There is no delegation (open decision D5). The helper never raises: it uses the key and preset it was set up with. |
| **A write rpc declared as a read.** | The test in P3: `NEED_READ` implies `ReadOnly`. A wrongly declared option is caught when the rpc is added, in review of one generated table. |
| **A new rpc ships with no option.** | `TestEveryRpcDeclaresANeed` fails. `NEED_UNSPECIFIED` is never allowed, and `Authorize` treats a missing or unspecified option as `network.admin` at run time (default deny), so a build that skipped the test is still closed. |
| **Task writes steer other agents.** | The reason for this RFC. `tasks.write` can change what other agents read as instructions (#1139, task comments over p2p). Task writes are journaled (P7) and every task history entry names the actor (RFC 0046, D8). The grant is `tasks.write`, never implied by `read`, never given by default. |
| **`runs.dispatch` spends keys and keeps prompts.** | Same rpcs that are admin only today; moving them to a grant is the owner's choice (open decision D4), not a side effect. Recommendation: keep them admin until asked. |
| **A grant held by a revoked member.** | Authorize reads the credential from the current snapshot on each call (`Credential`, live only). A revoked person or credential is not live, so its grants authorize nothing, and its sessions and streams end on every node the revoke reaches. The grant entries stay in the log; they do not revive it. A re-admission is a new admission hash and a new principal value (`gen`, `snapshot.go:435`), so an old grant does not return; the build proves it (test plan 4). Invariant 4. |
| **A replayed log entry.** | An entry signs its index, time, `prev` hash and network (`logv2.go:24-29`); a copy at another position fails the chain check and is `ErrBadEntry`, `ErrFork` or `ErrDiverged`. A replayed grant adds nothing; a replayed ungrant of a grant already gone is refused (`the principal holds no grant by that hash`). Invariant 7. |
| **A node on an old version.** | Fails closed (see P2): it ignores the bits it does not know, so it allows at most what the grant gives. It still honours `KindMinReader` if an admin fences. Invariant 5. The risk is availability, not escalation: a tasks-only credential is denied on that node. |
| **A node on a new version, a peer on an old one, mixed network.** | The peer decides by its own code. Nothing in the entry's meaning changes for it. |
| **Two admins race: revoke and grant.** | Entries are totally ordered by the log. A grant signed against a state where the principal was revoked applies to no live principal. The last-admin rule is checked at apply, now over the union of sets (`ErrLastAdmin`). |
| **Scope bypass by a repo name.** | Unchanged: the glob matches the repository's resolved identity key, and the request's field is pinned to its id (`authorize.go:117-139`). |
| **A refusal leaks.** | It names the caller's own grants and the one needed, nothing about others. |
| **Sign-in session outlives a demotion.** | Authorize reads the snapshot on every call, so an ungrant is effective on the next call on that node, and on others after the entry syncs. Long streams: `Recheck` (P4). |
| **The node key as owner stays powerful.** | `--agent-role owner` is unchanged and still means the whole network. The docs say it is for administering the network and nothing else. |

## Docs

- `docs/mcp.md` (sign-in section): `tasks` is the path for an agent that moves tasks; `owner`
  is for administering the network only; the table of presets.
- `docs/identity.md`: the grants table; `GrantRole` and invites take grant names.
- `docs/grants.md`: generated from the option, one row per rpc (so the list never goes stale).
- `ahto setup --help`, `ahto mcp-headers --help`: rewritten from the one table.
- ADR 0062 gets a pointer; RFC 0014's "Authorization" gets a pointer to this RFC.
- `skills/ahto-mcp` (embedded in the binary) says what a refusal means and to ask the owner for
  a grant, not for `owner`.

## Test plan

From the issue's Acceptance, plus what this design adds. Heavy runs go to the build host, a
quick targeted run on the author's machine.

1. **A test per grant** (`src/identity`, through the gateway): a credential holding only
   `tasks.write` can call `SetState` and `AddComment`, and is refused (`PERMISSION_DENIED:
   needs ...`) on `AdmitWorkload` (the issue says `AdmitMember`; no such rpc exists), `source_add_repository` and
   `settings_update_settings`. The same table for `source.write` (`AddRepository` passes,
   `SetState` refused), `runs.dispatch`, `read`, and `network.admin` (passes everything).
2. **`TestEveryRpcDeclaresANeed`** and its three companion checks (P3). It must be shown to fail by
   removing one option.
3. **Log tests** (`src/p2p`): a grant with the new bits applies; an ungrant of one of two
   grants keeps the other; a log of old entries replays to the same snapshot; a log that holds
   new bits is read by a node pretending to be reader 5 (`pretend`, `snapshot.go:1177`) with
   fewer rights, never more; a checkpoint round-trips the bits; replayed and re-ordered grant
   entries are refused.
4. **Revocation**: a person with `tasks.write` is revoked, and the next call and an open
   `WatchTasks` stream end; a re-admitted person holds no grant.
5. **GetInfo and tools**: `GetInfo.grants` for each preset; `tools/list` omits what the session
   may not call and a direct call is still refused with the text.
6. **Setup**: `--agent-role tasks` writes the entry with `--grants tasks`, makes
   `agent-key-tasks`, admits it with the bits for `read` and `tasks.write`; default stays
   `member` with the unchanged file; an unknown value lists the valid ones; the two credentials
   do not share a session file.
7. **Refusal and log**: the text for each case; `call.write` and `call.denied` journal entries
   carry person, rpc and grant, and no argument or secret; the call log has `Person` and
   `Grant`.
8. **The spec**: `mise run spec:check Grants`, with a cfg per invariant that fails when its
   rule is removed.
9. **Live proof on a two-node network**: an agent credential with the task grant moves a task
   through the second node and cannot invite; the same credential demoted by an admin is refused
   on the next call; an admin on the first node sees the `call.write` entry. Run on the build
   host with scratch data directories, stopped after.

## Chunks

1. Option and table: `options.proto`, the option on every rpc, `TestEveryRpcDeclaresANeed`,
   the grants table and `docs/grants.md`. No behaviour change: `Authorize` still decides as
   today, and a second test proves the option gives the same answer as the old lists for
   every rpc and role (a differential test, deleted with the lists in chunk 2).
2. `Authorize` reads the option; the lists go; refusal text; the grant in the result.
3. API and log: grant names on `GrantRole`, `CreateInvite`, `Grant`; `rolePB`; log tests.
4. Setup, `mcp-headers`, `mcp-proxy`, docs, skill.
5. `GetInfo.grants`, tool list, call log and journal.
6. `Grants.tla`, its cfgs, and the live proof.

Each chunk ends with grouped targeted tests; the spec lands in chunk 6 at the latest, and
before any chunk that changes the log's meaning merges (chunk 3).

## Not built

- Time-limited grants (an expiry on a grant). The log has no expiry per grant; see D9.
- Delegated granting (a grant that lets its holder grant). See D5.
- Per-repository task grants: needs a resource on `TaskService` requests (open decision D3).
- Removing the unused `LogV2.methods` table; a follow-up.
- Removing `ReadOnly`'s guess once every rpc declares its need.
- A UI for grants.
- Changing what `public` mode shows.
- Any code, proto or spec change: this PR is the RFC.

## Open for the owner

Each has options and a recommendation. None is decided here.

### D1. Does a write grant imply `read`?

- A. No. The log stores exactly what was granted; presets add `read`. One rule, simple spec.
- B. Yes. `tasks.write` always includes `read`.
- Recommendation: A. It keeps the log literal and lets a write-only credential exist (an
  agent that only reports). The presets cover the usual case.

### D2. Fence old nodes with a new reader version?

- A. No fence. Old nodes fail closed (less access, never more).
- B. Write `KindMinReader 6` when the first new grant is made, so an old node authorizes nothing
  until upgraded.
- Recommendation: A. B turns an upgrade lag into an outage for every member on the old node,
  and the fail-closed result already holds. Revisit if a later grant could widen on an old node.

### D3. Do write grants honour a repository scope?

- A. Network-wide only for `tasks.write`; `source.write` already scopes by glob where the
  request has `repo`.
- B. Add a resource to task requests (the task's `repository_id`) and scope `tasks.write` too.
- Recommendation: A now, B as a follow-up issue. B changes the task requests in `task.proto`, and the
  forge sync (RFC 0046) reads the same field.

### D4. Which grant do the doubtful rpcs need?

`runs.dispatch` rpcs (admin today), `decide`, `UpdateSettings`, the removals
(`RemoveRepository`, function `Remove`, `RemoveTask`), `ListFolders`.

- A. As the table above: settings, `decide`, p2p, debug and removals of repositories and
  functions stay `network.admin`; `AgentService` is `runs.dispatch`; `RemoveTask` is
  `tasks.write` (history keeps it).
- B. Everything not named by the issue stays `network.admin`, and `runs.dispatch` is added only
  when asked.
- Recommendation: A for the table, but ship `runs.dispatch` as defined and unused by any preset
  until the owner asks for a `runs` preset. `UpdateSettings` stays admin in every option.

### D5. May a holder of a grant pass it on?

- A. No. Only `network.admin` grants.
- B. A grant option (`tasks.write+`) lets its holder grant `tasks.write`.
- Recommendation: A. B is delegation, which adds a path for an agent to widen the set of agents
  that can steer other agents.

### D6. Tool list: hide what the caller may not call, or show everything?

- A. Hide (with identity on), and mark each tool's need in `_meta`.
- B. Show all, mark the need, refuse at call.
- Recommendation: A. An agent that never sees `source_add_repository` does not try it and does
  not argue with the refusal. The call check is the same in both.

### D7. Journal allowed writes?

- A. Journal allowed writes of non-admin grants (`call.write`), not reads.
- B. Journal denials only, as today.
- C. Journal every call.
- Recommendation: A. Low volume (writes only) and it answers who moved the task. C costs an
  entry per read.

### D8. One need per rpc, or a list?

- A. One. An rpc that needs two grants is `network.admin`.
- B. `repeated`, all required.
- Recommendation: A. No rpc found needs two; B invites combinations the spec must cover.

### D9. Grants with an expiry?

- A. Not now. Revoke by `RevokeRole` or `Revoke`.
- B. An `expires` on `KindGrant` (the field exists in every entry), enforced in `Snapshot`.
- Recommendation: A. B is a good fit for short-lived agent credentials but needs a rule in
  `apply`, so a reader version and a `VerifyVersion` bump. File it as a follow-up.

### D10. One credential per preset, or raise the existing one?

- A. One key per preset (`agent-key`, `agent-key-tasks`, ...). Different agents never share a
  session or a set of rights.
- B. One `agent-key`; setup asks an admin to grant more to it.
- Recommendation: A. B means a `member` agent on the same machine silently gains write when
  another agent's setup runs.

### D11. A new spec module or an extension of `LogV2.tla`?

- A. New `Grants.tla` (above).
- B. Add grant actions to `LogV2.tla`.
- Recommendation: A. `LogV2` models admin timelines and rekeys on a deliberately tiny state
  space; sets of grants multiply it.

## Sources

Read on 2026-12-07, origin/main at a6674843, the files and lines in the tables above;
issue #1156; RFC 0014; RFC 0046 (task history names the actor; task sync, the second path to task writes); ADR 0062; `docs/mcp.md`, `docs/identity.md`, `docs/specs.md`;
`AGENTS.md`. Open pull requests checked for a clashing RFC or ADR number: none uses 0047.
