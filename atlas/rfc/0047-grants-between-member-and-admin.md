---
kind: rfc
number: 47
title: "Grants between member and admin, so an agent can write tasks without owning the network"
status: accepted
date: 2026-12-07
public: false
summary: "With sign-in on, a person is admin or member and nothing in between, so an agent that must move a task gets either no write or the whole network. This RFC names five grants (read, tasks.write, source.write, runs.dispatch, network.admin) as bits of the role set the membership log already stores per grant, so no new entry kind and no log format change is needed and old logs verify. Every rpc declares the grant it needs in a new proto option beside ahto.base.v1.tool; authorize.go reads that option instead of its name lists, a test fails for an rpc without one, and GetInfo and the MCP tool list say what the caller may call. ahto setup --agent-role takes presets (member stays the default, plus tasks, source, runs, owner) or a list of grants, and a refusal says what was missing and what the caller holds. A new TLA+ spec models grants, since none of the existing ones does. The owner decided all eleven open questions (D1 to D11) on 2026-12-08, each as recommended. Docs only; no code, no proto change and no spec change in this PR."
---

# Grants between member and admin, so an agent can write tasks without owning the network

Tracking issue: #1156. Builds on RFC 0014 (identity and the membership log v2) and ADR 0062
(agents sign in through `ahto mcp-headers` and `ahto mcp-proxy`). Accepted 2026-12-08: the owner
decided D1 to D11, each as recommended (see "Decisions"). Built in chunks, one PR each.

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
   field, so a per-repository task grant is not possible without a proto change (see decision D3).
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
A write grant does not imply `read` in the log (decided, D1); the setup presets add both.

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

#### Revoking what an invite or a join gave

`RevokeRole` finds only `KindGrant` entries (`src/identity/roles.go:127`), but the bits a person
gets from a `KindInvite` and its `KindJoin` (`snapshot.go:907`) are a grant too, and agent presets
use invites. So:

- `KindUngrant` may name the hash of a join entry as well as a grant entry; apply removes that
  join's bits from the principal, as it does a grant's;
- `RevokeRole` takes either a grant id or a pair (principal, grant name): "revoke bit X" writes
  one ungrant for every grant and join of that principal that holds X, so a bit cannot survive
  in a source the caller did not know about;
- `ListPersons` shows each bit with the entry it came from.

This needs one new rule in `apply` (an ungrant of a join), so it is the one change that is gated:
the entry is written only once the log's minimum reader is the new version (decided, D2,
which changes: see there). Old nodes refuse an ungrant of a join as a bad entry, so a log never
forks on it.

`AddCredential` lets a person add a sibling credential; a revoke of one credential leaves the
others live, and each carries the person's grants. A revoke of the person, not of one credential,
is the way to remove an agent's rights. The docs say so, and `ListPersons` shows every credential.

#### Versioning and migration

- **Old logs verify unchanged.** Apply already accepts any bit pattern under 32 bits, so every
  entry of every existing log applies as before. The new bits appear only in entries written
  after the change. No rule of `apply` changes, so `VerifyVersion` (`logv2.go`, "bump it
  whenever either changes") is not bumped and no node re-verifies.
- **Existing entries keep their meaning.** A `ROLE_ADMIN` entry is bit 0, a `ROLE_MEMBER`
  entry is bit 1. A person who holds only those is checked exactly as today.
- **Reader version.** The newest is 5 (`admitReader`, `logv2.go:110-113`; `KindMinReader`
  fences older nodes). The new bits alone need no new reader version, because a node that does not know a bit fails
  closed, as the next section shows. The ungrant of a join (above) is a new apply rule: it needs
  reader 6 and a `VerifyVersion` bump (decided, D2).
- **The checkpoint** stores roles as a varint of the set (`src/p2p/checkpoint.go:348-362`), so a
  new bit needs no checkpoint change.
- **Reader 6 for the ungrant of a join only.** Entries before it replay as they did.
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

and on each rpc, for example `option (ahto.options.v1.needs) = NEED_TASKS_WRITE;`. The extension
number follows `tool = 51000`. One value per rpc (decided, D8): an rpc that would need two
grants needs `network.admin`.

How the 151 rpcs map (the table is generated into `docs/grants.md`, see "Docs"):

| Need | Rpcs |
|---|---|
| `NEED_PUBLIC` | `CreateSignInChallenge`, `VerifySignIn`, `CreateOneTimeCode`, `AcceptInvite`, as today (`open`) |
| `NEED_SESSION` | exactly: `GetSession`, `SignOut`, `SignQuorumRequest`, `RevokeSession`, `AddCredential`, and the identity reads a member makes of itself (`GetPerson` and `ListCredentials` of its own person, `ListSessions`; the build lists them by name in the table). `ListInvites`, `ListWorkloads`, `ListGuardians`, `ListAuditEvents` and `ExportAuditEvents` are pinned to `NEED_ADMIN`, not here. |
| `NEED_READ` | every `ReadOnly` rpc outside the admin set: tasks (`PlanTasks` is a GET with `NO_SIDE_EFFECTS`, so it is a read), source (`ListFolders` reads the server's file system and is declared a read, as today), function reads, security, deps reads, `ListSettings`, `GetInfo` |
| `NEED_TASKS_WRITE` | `AddTask`, `UpdateTask`, `MoveTask`, `SetState`, `AddLink`, `RemoveLink`, `AddComment` |
| `NEED_SOURCE_WRITE` | `AddRepository`, `SyncRepository`, `SetSyncSchedule`, function `Add`, security and deps sync |
| `NEED_RUNS_DISPATCH` | the `AgentService` rpcs (7), and `FunctionService.Call` (see below). Reads of runs are limited to the caller's own runs (see "Runs"). |
| `NEED_ADMIN` | the rest of identity (including `ListInvites`, `ListWorkloads`, `ListGuardians`, the audit reads), `UpdateSettings`, `p2p`, `decide`, the debug service (today 7 of its 20 rpcs are admin only: the rest are reads and stay `NEED_READ`; the table pins each), `RemoveRepository`, function `Remove`, `RemoveTask` (removes a subtree) and `Import` (merges foreign operations and can forge actor names) |

Today `UpdateSettings`, the removals and the function and security writes are denied to a
member only because they are not read-only. The option makes each of them a stated choice. The
choices that were not obvious were decided in D4.

A request-dependent case stays in code and is named in the rpc's comment, not hidden in a list:

- `FunctionService.Call` declares `NEED_RUNS_DISPATCH`, the stronger need, and the code lowers
  it to `read` for a function the `Builtin` hook names (today: `ChangesNothing` with that hook,
  `mcpbuiltin.go:214`). The failure direction is closed: a code path that forgets to lower it
  leaves the stronger need. A test requires that a read-only credential is refused on a wasm
  function call and passes on a built-in.
- `VerifySignIn` with a one-time code and `CreateOneTimeCode` stay loopback only (`local`,
  `authorize.go:238`); the option says `NEED_PUBLIC`, the loopback rule stays in code because
  it reads the request's oneof.
- `RekeyCA` by a guardian's own key proves the step without a session (`rekeyByKey`,
  `authorize.go:90`); the option says `NEED_ADMIN`, the guardian path stays.
- `yours` (a member's identity calls name only that member) stays, for `NEED_SESSION` rpcs.

#### What `source.write` reaches

It is broader than it looks, and the grant says so in `docs/grants.md`. `AddRepository` takes any
git URL, an scp-like ssh address, or a folder on the server; `function_add` takes a fetch URL and
a `replace` flag. A holder can therefore make the node fetch from an address it chooses (egress,
and server-side request forgery against its own network), index files on the server, and replace
a function other callers run. The guards that exist stay in force under the grant and have a
test each: a local folder is `PermissionDenied` while the gateway accepts remote clients
(`protocol.allow_remote`), and the fetch follows no redirect to another host. A grant `source.write`
is for an agent whose owner accepts that reach; `member` stays the default.

#### Runs

`runs.dispatch` lets a holder start a run. It does not let it read every run: the run table keeps
prompts, tool calls and answers. Reads of runs are limited to the caller's own (the person the
run was started by), as `Standing` and `SetRuns` (`cli/settings.go:406`) treat only an admin as
seeing all. `GetRun`, `ListRuns` and `WatchRuns` filter by the run's starter for a non-admin; the
build adds the starter filter where it does not exist.

#### The test that fails when an rpc has none

`TestEveryRpcDeclaresANeed` in `src/protocol` (the registry of services is already built there)
walks every service the gateway serves, by `transcode.Rpcs`, and fails with the rpc's full name
when its option is missing or `NEED_UNSPECIFIED`. It runs in `mise run test`, so a new rpc
cannot merge without one. Three more checks in the same file:

1. `NEED_READ` implies `ReadOnly(rpc)`, and a `ReadOnly` rpc declares `NEED_READ`,
   `NEED_SESSION`, `NEED_PUBLIC` or `NEED_ADMIN` (a read that is admin only). A write that says
   `NEED_READ` is the escalation this RFC exists to prevent. A write grant on a `ReadOnly` rpc
   is refused by the same test, which is why `PlanTasks` (a GET, `NO_SIDE_EFFECTS`) is a read.
   `FunctionService.Call` is the one named exception, listed in the test.
2. Every `Need` value has a row in the grants table.
3. The generated `docs/grants.md` is current (the same pattern as the api catalog count).
4. The public-visitor list and the `NEED_SESSION` list are enumerated in the test, so adding
   one is a visible change.

The differential test of chunk 1 is deleted with the lists in chunk 2. After that the only
guard against a wrong need is review, so the generated table (`docs/grants.md`) is part of the
security review of every change that touches an rpc's option.

A backend served by reflection carries the option as unknown bytes until it is parsed. The
reader re-parses it the way `hints` does (`mcp.go:416`), and an rpc whose option cannot be read
is treated as `NEED_ADMIN`, never as open.

`buf lint` cannot require an option, which is why this is a Go test.

### P4. How `authorize.go` reads it

`Authorize` keeps its shape: identity off passes, lease check, own sessions, stale session,
scoped roles. The last `switch` (`authorize.go:141-151`) becomes one rule:

```text
need   = option of the rpc (Need)
held   = bits of the credential: network-wide union, plus scoped grants whose glob matches
         the resolved repository
no session:
  allow  = need == PUBLIC, or the public-visitor rule: the gateway is public, the rpc is not
           identity, its need is READ, and it changes nothing (today `authorize.go:98`:
           `s.Public && !own && !adminOnly(m) && ChangesNothing`), nothing else
a live session:
  allow  = held has network.admin
        or need == SESSION and yours(...)
        or need maps to a bit and held has it
        or the request-dependent rule above
```

The four name lists and the inline names disappear. `Standing` and `Recheck`
(`authorize.go:159-190`) ask the same table: `Recheck` now asks "may this caller still use
`runs.dispatch`", where today it asks for admin on the agent service. Scoped grants work for any
write grant on an rpc that has a `repo` field; the pinned repository id logic is unchanged.

Streams: `Authorize` runs once, when a call or stream opens (`src/protocol/invoke.go:100`).
`Recheck` exists only for agent dispatch (`src/agent/dispatch.go:480`), so today a revoked
member's open `WatchTasks` keeps running. The design adds a gateway-level recheck for every
streaming rpc: the stream holds its `need` and its credential, and the gateway asks the current
snapshot again on each message sent and at least once every 30 seconds when idle (the same
bound as a revoke's reach). It ends with `UNAUTHENTICATED` when the credential is no longer
live, and with `PERMISSION_DENIED: needs ...` when the grant is gone. The agent-only `Recheck`
folds into it. Test plan item 4 covers it.

On a remote node the snapshot is only as fresh as the node's last sync, and a node whose lease
lapsed answers `Unavailable` for remote calls (`errLease`). The bound for a revoke or an ungrant
to take effect is therefore: the entry's sync to the node, plus the stream recheck interval.
The RFC states that bound in `docs/identity.md` and does not promise less.

`Authorize` returns the person today. It returns the person and the grant it relied on
(`protocol.Options.Authorize` gains a second result), so the stream can log it (see P7).

### P5. `GetInfo` and the MCP tool list

- `GetInfoResponse` gains `repeated string grants`: the grants the caller holds, empty for no
  session, and `network.admin` expands to all five. It is per caller; `denied_rpcs` stays the
  operator's list.
- Each MCP tool carries its need in `_meta` (`"ahto/needs": "tasks.write"`) and, with identity
  on, `tools/list` for a session returns only the tools that session may call (decided,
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
| `runs` (not shipped until asked, D4) | `read`, `runs.dispatch` | `agent-key-runs` |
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
  Journaling them was decided in D7. Call arguments stay out of the journal, as do secrets: it holds person, credential, rpc, grant
  and outcome only.

### P8. The TLA+ changes

None of the three existing specs models grants, so this is a new module,
`atlas/specs/Grants.tla`, with its cfgs, run by `mise run spec:check Grants` (decided, D11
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

Actions: `Grant`, `Ungrant`, `UngrantJoin`, `RevokeCredential`, `Invite`, `Join`, `Sync` (append a prefix of
another node's log), `Call`.

Invariants (each has a cfg that breaks it when the rule is removed, as the other specs do):

1. `OnlyAuthorsGrant`: every grant and ungrant entry is signed by the CA or a key it delegated
   (`snapshot.go:670`). Whether the person who asked is a `network.admin` is checked at the
   gateway, not by the log; the spec models both and states the gap.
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
| **An agent raises its own rights.** | Granting is `network.admin` only (`GrantRole`, `CreateInvite`: `NEED_ADMIN`). No grant lets its holder grant. There is no delegation (decided, D5). The helper never raises: it uses the key and preset it was set up with. |
| **A write rpc declared as a read.** | The test in P3: `NEED_READ` implies `ReadOnly`. A wrongly declared option is caught when the rpc is added, in review of one generated table. |
| **A new rpc ships with no option.** | `TestEveryRpcDeclaresANeed` fails. `NEED_UNSPECIFIED` is never allowed, and `Authorize` treats a missing or unspecified option as `network.admin` at run time (default deny), so a build that skipped the test is still closed. |
| **Task writes steer other agents.** | The reason for this RFC. `tasks.write` can change what other agents read as instructions (#1139, task comments over p2p). Task writes are journaled (P7) and every task history entry names the actor (RFC 0046, D8). The grant is `tasks.write`, never implied by `read`, never given by default. |
| **`runs.dispatch` spends keys and keeps prompts.** | Same rpcs that are admin only today; D4 moves `AgentService` to `runs.dispatch`, but no preset gives it until a `runs` preset is asked for, so in practice it stays with admins. |
| **A grant held by a revoked member.** | Authorize reads the credential from the current snapshot on each call (`Credential`, live only). A revoked person or credential is not live, so its grants authorize nothing, and its sessions and streams end on every node the revoke reaches. The grant entries stay in the log; they do not revive it. A re-admission is a new admission hash and a new principal value (`gen`, `snapshot.go:435`), so an old grant does not return; the build proves it (test plan 4). Invariant 4. |
| **A replayed log entry.** | An entry signs its index, time, `prev` hash and network (`logv2.go:24-29`); a copy at another position fails the chain check and is `ErrBadEntry`, `ErrFork` or `ErrDiverged`. A replayed grant adds nothing; a replayed ungrant of a grant already gone is refused (`the principal holds no grant by that hash`). Invariant 7. |
| **A node on an old version.** | Fails closed (see P2): it ignores the bits it does not know, so it allows at most what the grant gives. It still honours `KindMinReader` if an admin fences. Invariant 5. The risk is availability, not escalation: a tasks-only credential is denied on that node. |
| **A node on a new version, a peer on an old one, mixed network.** | The peer decides by its own code. Nothing in the entry's meaning changes for it. |
| **Two admins race: revoke and grant.** | Entries are totally ordered by the log. A grant signed against a state where the principal was revoked applies to no live principal. The last-admin rule is checked at apply, now over the union of sets (`ErrLastAdmin`). |
| **Scope bypass by a repo name.** | Unchanged: the glob matches the repository's resolved identity key, and the request's field is pinned to its id (`authorize.go:117-139`). |
| **A refusal leaks.** | It names the caller's own grants and the one needed, nothing about others. |
| **Sign-in session outlives a demotion.** | Authorize reads the snapshot on every call, so an ungrant is effective on the next call on that node, and on others after the entry syncs. Long streams: `Recheck` (P4). |
| **The node key as owner stays powerful.** | `--agent-role owner` is unchanged and still means the whole network. The docs say it is for administering the network and nothing else. |

## Security review (2026-12-07)

A review of this RFC found the points below. Each is answered in the text.

| Finding | Answer |
|---|---|
| High: authorization runs once per stream, so a revoked member's open `WatchTasks` keeps running | A gateway-level recheck on every stream, with a stated bound (P4); test plan item 4 |
| Medium: bits from an invite or join cannot be revoked | The ungrant takes a join, and "revoke bit X" removes every source of X (P2) |
| Medium: `source.write` reaches egress, server files and function replacement | Documented; the folder and redirect guards stay under the grant with tests (P3) |
| Medium: `FunctionService.Call` declared as a read | Declared `runs.dispatch`, lowered by the built-in hook; a test for a wasm call (P3) |
| Medium: `RemoveTask` and `Import` under `tasks.write` | Kept `network.admin` (D4) |
| Medium: `runs.dispatch` reads every run | Reads limited to the caller's own runs (P3, "Runs") |
| Medium: the new rule drops the public-visitor branch | Restated in P4 |
| Medium: the public and session lists are implicit | Enumerated; identity list and audit reads pinned to admin; the generated table stays under review after the differential test goes (P3) |
| Low: spec invariant 1 | Restated: the log checks the CA or a delegate, the gateway checks admin (P8) |
| Low: `PlanTasks` is a read | Moved to `NEED_READ` (P3) |
| Low: debug service and `ListFolders` | Pinned in the table (P3) |
| Low: a sibling credential outlives a credential revoke | Documented; revoke the person (P2) |
| Low: stale grants on a remote node during a lease outage | The bound is stated (P4) |
| Low: reflection-served options are unknown bytes | Re-parsed like `hints`, and a failure is `NEED_ADMIN` (P3) |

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
   `WatchTasks` stream end within the recheck bound (P4); a re-admitted person holds no grant; a
   grant that came from an invite is revoked by "revoke bit X"; a sibling credential is shown.
   A read-only credential is refused on a wasm function call; a `runs.dispatch` holder sees only
   its own runs.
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
2. `Authorize` reads the option; the lists go; refusal text; the grant in the result; the
   stream recheck (P4).
3. API and log: grant names on `GrantRole`, `CreateInvite`, `Grant`; `rolePB`; log tests.
4. Setup, `mcp-headers`, `mcp-proxy`, docs, skill.
5. `GetInfo.grants`, tool list, call log and journal.
6. `Grants.tla`, its cfgs, and the live proof.

Each chunk ends with grouped targeted tests; the spec lands in chunk 6 at the latest, and
before any chunk that changes the log's meaning merges (chunk 3).

## Built

### Chunk 1: `tasks.write` end to end (2026-12-08)

Asked: build the grants in chunks, one PR each, the first being `tasks.write` end to end (the
log, the check, the tool list, the journal, tests, and the spec). So the build goes grant by
grant, not layer by layer as "Chunks" above lists; each later chunk adds one grant through
the same pieces.

What was built:

- `proto/ahto/base/v1/options.proto`: `enum Need` with the eight values of P3 and the
  extension `needs = 51001`. Every `TaskService` rpc declares one: the reads (with
  `PlanTasks` and `Export`) `NEED_READ`, the seven writes `NEED_TASKS_WRITE`, `RemoveTask` and
  `Import` `NEED_ADMIN` (D4). `SyncIssues` (RFC 0046, added to main while this chunk was
  built) is `NEED_ADMIN` too: it writes to the forge with the node's credentials, and only an
  admin could call it before. So is `CreateTaskIssue` (RFC 0046, same reason), and an
  `AddTask` that sets `issue_create` asks `Authorize` for admin as well: filing a forge issue
  is not part of `tasks.write` until that is decided (#1203). Other services declare nothing
  yet and keep the older rules.
- `proto/ahto/identity/v1/identity.proto`: `repeated string grants` on `GrantRoleRequest`,
  `CreateInviteRequest`, `Grant` and `Invite`. `role` keeps its meaning; both together give
  their union.
- `src/identity/grants.go`: the one table of grants (name, bit, need). `RoleMember` moved
  here from `authorize.go`, beside `RoleAdmin` and the new `RoleTasksWrite` (bit 2), so no
  other file spells a bit. `grantSet` turns a request's role and names into bits and refuses
  an unknown name with the list of names. `source.write` and `runs.dispatch` are not in the
  table yet: a request that names them is refused, and an rpc that declares one needs
  `network.admin` until it is served (closed, never open).
- `protocol.Needs(rpc)` reads the option the way `hints` reads `tool` (reflection-served
  backends included). `Authorize` asks it after the scoped roles: a `tasks.write` need is met
  by its bit or admin; an admin need by admin; a read need refuses a credential with no
  `read` with the new text. The refusal is `needs tasks.write; you hold read` (P7) for an rpc
  that declares its need; the others keep "no grant of yours allows this call".
- D7: an allowed call of a `tasks.write` rpc writes `call.write` to the node's journal with the
  person, the credential and the rpc, for every caller, admins included. `call.denied` carries
  the new text as its reason, which names what was needed and what was held.
- D6: `protocol.Options.Hide`, a middleware on `tools/list`, leaves out the tools
  `identity.Service.Hide` says a signed-in caller may not call (a write grant or admin need it
  does not hold, network-wide or on any glob). Without a session nothing is hidden. Each tool
  whose rpc declares a need has `_meta` `"ahto/needs"`. Hiding is not the check: a call by
  name still reaches `Authorize`.
- D3: `GrantRole` refuses `tasks.write` with a resource glob, since no task request names a
  repository and a scoped task grant would allow nothing.
- `atlas/specs/Grants.tla` (D11) with one kept cfg (8 invariants) and eight windows: seven
  remove one rule each and expect its invariant broken (`readwrites`, `revoked`, `oldnode`,
  `byprincipal`, `replay`, `forged`, `lastadmin`), and `joinungrant` records the open window
  of P2 (a bit from an invite is not revocable by `RevokeRole`). The model uses one node whose
  view lags the log: nodes do not talk in it and every property is per node, and two nodes
  took 73 seconds against the workflow's 120 second limit, one takes 12.

Tests: `TestTasksWriteGrant` (the rule table for read, read plus `tasks.write`, `tasks.write`
alone, admin, no session and public mode; the journal; `Hide`), `TestGrantByName` (the log
entry's bits, the API's names, revoke, invite, refusals),
`TestTaskRpcsDeclareANeed` (every task rpc declares a need, read needs are `ReadOnly`, write
grants are not, the `_meta`) and `TestMCPHideTools` (the middleware on both views and a call
by name). They do not compile on main (the names and fields are new), and on main a
credential with bit 2 is a member at most, so the task-write rows fail there.

Not in chunk 1, as planned: `GetInfo.grants`, `Person` and `Grant` in the MCP call log,
`--agent-role tasks` and `--grants`, the stream recheck (P4), the ungrant of a join (P2, D2),
`rolePB` (a person with `tasks.write` alone still shows `ROLE_MEMBER` in `role`; `grants`
shows the truth), and `TestEveryRpcDeclaresANeed` over every service. Each is a follow-up
issue.

Duplicates found while building: the role bits were declared in two packages
(`identity.RoleMember`, `p2p.RoleAdmin`); they now sit in one table, `RoleAdmin` still an alias
of the `p2p` constant the log's last-admin rule needs. The four name lists of `authorize.go`
and `LogV2.methods` remain, as listed under "Pieces to reuse".

### Chunk 2: the `tasks` preset and `--grants` (2026-12-08, issue #1184)

Asked: `ahto setup` gives an agent `read` plus `tasks.write` without `owner` (P6, D10).

Built, stacked on chunk 1 (#1192), reusing its grants table:

- `src/identity/grants.go`: `ParseAgentGrants` reads a preset (`member`, `tasks`; `read` is an
  alias of `member`) or a comma list of grant names through the same `grantBits`, so a bad name
  lists the grants. A list equal to a preset is that preset; `network.admin` in a list is
  refused (that is `owner`). `AgentGrants.Key` names the credential: `member`, the preset, or
  a short hash of the sorted list. `AgentPresets` is the one list of preset names the help
  text and the error read. `source` and `runs` join with their grants (D4).
- `src/lake/lakedir`: `AgentKey(key)` and `AgentSession(key)`; `member` keeps `agent-key` and
  `mcp-session-member`, so nobody migrates.
- `cli`: `--grants` on `mcp-headers` and `mcp-proxy` (`--member` is `--grants member`, and
  naming both with different rights is an error); `admitAgentKey` invites with the
  credential's role and grant names; `ahto setup --agent-role` takes a preset, a list or
  `owner` and writes `--member` or `--grants X` into the helper and the proxy; `checkHelper`
  reads both shapes and still never changes a stored role.

Tests: `TestMCPHeadersTasksCredential` (a gateway with identity on: the tasks credential's
tool list has the task writes a member's lacks, the two sessions differ, and the tasks
credential cannot invite), `TestAgentGrantsFlags`, the setup tables for `--grants tasks`, a
list, and role changes. The spec is unchanged: the log and the checks did not change.


### Chunk 3: every rpc declares its need; the name lists go (2026-12-08, issue #1187)

Asked: put `(ahto.options.v1.needs)` on every rpc, add `TestEveryRpcDeclaresANeed` with its
companion checks, generate `docs/grants.md`, and make `Authorize` read the option instead
of `adminOnly`, `adminRead`, `open` and the inline names (P3, P4, chunks 1 and 2).

Found: `needs` shared `options.proto` (package `ahto.base.v1`) with `tool`. `base.proto`
imports `identity.proto` (the authority status in `GetInfo`), and identity rpcs declare the
option, so buf lint failed on the package cycle `ahto.base.v1 -> ahto.identity.v1 ->
ahto.base.v1` and on two `go_package` values in one proto package (2026-12-08, PR #1197
check-full). Checked first: no shared options or annotations package existed besides this
file. Decided: `tool` and `ToolHints` stay in `ahto.base.v1` (`basev1`, unchanged); `Need`
and `needs` (still extension 51001) move to their own package `ahto.options.v1`, in
`proto/ahto/options/v1/options.proto`, with one Go package `sdk/go/ahto/options/v1`
(`optionsv1`). The option is new and unreleased, so its wire name changed to
`(ahto.options.v1.needs)` at no cost.

Built, stacked on chunk 2 (#1196):

- The option on all 151 rpcs, by the table of P3. Each choice is in `docs/grants.md`,
  generated by `mise run proto` (`protocol.GrantsDoc`, `TestGrantsDoc`), one row per rpc.
- `protocol.CatalogRpcs` (was `catalogRpcs`) is the one list of every rpc; the new tests, the
  api catalog and the docs read it. `protocol.NeedFor` lowers `FunctionService.Call`
  (`runs.dispatch`) to `read` for a built-in; `LowersToRead` names that rpc, so `Hide` does
  not hide `function_call`. A request that is not clearly a built-in keeps the stronger need.
- `TestEveryRpcDeclaresANeed`: no rpc without a need; `NEED_READ` implies `ReadOnly`; a read-only
  rpc never needs `tasks.write` or `source.write` (the run reads may need `runs.dispatch`);
  `public` is exactly the four sign-in rpcs and `session` exactly the eight listed identity
  rpcs; `function call` is `runs.dispatch`. The differential test of the lists
  (`TestOptionMatchesLegacyLists`, in the first commit of the PR) showed the option decided
  every rpc as the lists did, for a member, an admin and a public visitor, then went with them.
- `Authorize` is one rule: public rpcs (the one-time code stays loopback only), a guardian's
  own `RekeyCA`, then admin, a write grant by its bit (journaled, admins included), `read`
  and `session` needs for the caller's own person (`yours`), and everything else, including an
  rpc that declares no need or whose option cannot be read, admin only. `TestEveryRpcAuthorize`
  runs it over every rpc for a reader, a writer without read, both and an admin, and for a
  public visitor. `session` needs any grant, not `read`, so a write-only credential can
  list its own sessions.
- The refusal now covers every rpc: `needs <grant>; you hold <grants>`, and a call that names
  another person says so (`errYours`) instead of the old "no grant of yours allows this call".
  `runs.dispatch` and `source.write` rpcs say `network.admin` until their grants are served.

Behaviour changes worth review: an rpc of a backend served by reflection whose option cannot
be read is admin only now (the RFC's rule), where a read-only one was open to a member.
`Recheck` and `Standing` keep their admin check for the agent dispatcher until `runs.dispatch`
(#1189).

### Chunk 4: `GetInfo.grants`, who and which grant in the call log (2026-12-08, issue #1186)

Asked: `GetInfoResponse.grants` (what the caller holds; `network.admin` lists all), `Person` and
`Grant` on the MCP call log for allowed and refused calls, and `rolePB` and the `Role` enum
comments stop showing a write-only person as a plain member (P5, P7).

Built, stacked on chunk 3 (#1197):

- `GetInfoResponse.grants` (field 19), filled by `identity.Service.Grants` through
  `protocol.Options.Grants` into `base.Service.Grants`, the way `Authority` is. It reads the
  caller's credential network-wide and on any glob; empty with no session, a stale session or
  identity off. It is information, not a check.
- Found: P4 planned a second result of `Options.Authorize`; 73 call sites use the old shape,
  and a refused call returns no person. Built instead: `protocol.CallNote` (person, grant),
  which the call log asks for in the call's context and `Invoke` hands to `Authorize` on a copy of
  the `Caller` (`WithNote`; a MQTT `Caller` is a whole connection's, so the note is per call).
  `authorize` calls `c.Note` for every decision: the grant relied on for an allowed call
  (`network.admin` for an admin, else the need's grant, `read`, `session` or `public`), the person
  and no grant for a refusal. `LoggedCall` gains `Person` and `Grant`.
- `rolePB`: write grants alone are `ROLE_UNSPECIFIED`; the `Role` comments say so and name
  `grants` as the truth.

Tests: `TestGrantsOfCallerAndCallNote` (each preset's list, the admin's expansion, no session,
the note of a read, a refusal and an admin write), `TestCallLogNotesPersonAndGrant` (the plumbing
over MCP), `TestGrantByName` (a write-only grant shows no role).

## Not built

- Time-limited grants (an expiry on a grant). The log has no expiry per grant; see D9.
- Delegated granting (a grant that lets its holder grant). See D5.
- Per-repository task grants: needs a resource on `TaskService` requests (D3: a follow-up).
- Removing the unused `LogV2.methods` table; a follow-up.
- Removing `ReadOnly`'s guess once every rpc declares its need.
- A UI for grants.
- Changing what `public` mode shows.
- Any code, proto or spec change: this PR is the RFC.

## Decisions

Each had options and a recommendation. On 2026-12-08 the owner decided all eleven, each as
recommended. The options stay below for the record.

### D1. Does a write grant imply `read`?

Decided 2026-12-08: A. A write grant does not imply `read`; the log stores exactly what was granted and the presets add `read`.

- A. No. The log stores exactly what was granted; presets add `read`. One rule, simple spec.
- B. Yes. `tasks.write` always includes `read`.
- Recommendation: A. It keeps the log literal and lets a write-only credential exist (an
  agent that only reports). The presets cover the usual case.

### D2. Fence old nodes with a new reader version, and gate the ungrant of a join?

Decided 2026-12-08: A for the new bits: no fence, old nodes fail closed. The ungrant of a join is a new `apply` rule and writes `KindMinReader 6` when it is first used.

- A. No fence. Old nodes fail closed (less access, never more).
- B. Write `KindMinReader 6` when the first new grant is made, so an old node authorizes nothing
  until upgraded.
- Recommendation: A for the new bits. The ungrant of a join is a new `apply` rule and needs reader 6 in any case (see "Revoking what an invite or a join gave"); that is a fence for old nodes on that one entry, written only when it is first used. B turns an upgrade lag into an outage for every member on the old node,
  and the fail-closed result already holds. Revisit if a later grant could widen on an old node.

### D3. Do write grants honour a repository scope?

Decided 2026-12-08: A now: `tasks.write` is network-wide; `source.write` scopes by glob where the request has `repo`. B (a repository scope on task requests) is a follow-up issue. Superseded the same day by issue #1191 (see the last section): B is built, without new request fields.

- A. Network-wide only for `tasks.write`; `source.write` already scopes by glob where the
  request has `repo`.
- B. Add a resource to task requests (the task's `repository_id`) and scope `tasks.write` too.
- Recommendation: A now, B as a follow-up issue. Either way the journal keeps call arguments out. B changes the task requests in `task.proto`, and the
  forge sync (RFC 0046) reads the same field.

### D4. Which grant do the doubtful rpcs need?

Decided 2026-12-08: A for the table: settings, `decide`, p2p, debug, removals of repositories and functions, `RemoveTask` and `Import` stay `network.admin`; `AgentService` is `runs.dispatch`, shipped as defined and unused by any preset until a `runs` preset is asked for. `UpdateSettings` stays admin.

`runs.dispatch` rpcs (admin today), `decide`, `UpdateSettings`, the removals
(`RemoveRepository`, function `Remove`, `RemoveTask`), `ListFolders`.

- A. As the table above: settings, `decide`, p2p, debug, removals of repositories and
  functions, `RemoveTask` (it removes a subtree) and `Import` (it merges foreign operations and
  can forge actor names) stay `network.admin`; `AgentService` is `runs.dispatch`.
- B. Everything not named by the issue stays `network.admin`, and `runs.dispatch` is added only
  when asked.
- Recommendation: A for the table, but ship `runs.dispatch` as defined and unused by any preset
  until the owner asks for a `runs` preset. `UpdateSettings` stays admin in every option.

### D5. May a holder of a grant pass it on?

Decided 2026-12-08: A. Only `network.admin` grants; no delegation.

- A. No. Only `network.admin` grants.
- B. A grant option (`tasks.write+`) lets its holder grant `tasks.write`.
- Recommendation: A. B is delegation, which adds a path for an agent to widen the set of agents
  that can steer other agents.

### D6. Tool list: hide what the caller may not call, or show everything?

Decided 2026-12-08: A. With identity on, hide the tools the caller may not call and mark each tool's need in `_meta`; the call check stays.

- A. Hide (with identity on), and mark each tool's need in `_meta`.
- B. Show all, mark the need, refuse at call.
- Recommendation: A. An agent that never sees `source_add_repository` does not try it and does
  not argue with the refusal. The call check is the same in both.

### D7. Journal allowed writes?

Decided 2026-12-08: A. Journal allowed writes of non-admin grants (`call.write`), not reads.

- A. Journal allowed writes of non-admin grants (`call.write`), not reads.
- B. Journal denials only, as today.
- C. Journal every call.
- Recommendation: A. Low volume (writes only) and it answers who moved the task. C costs an
  entry per read.

### D8. One need per rpc, or a list?

Decided 2026-12-08: A. One need per rpc; an rpc that would need two grants is `network.admin`.

- A. One. An rpc that needs two grants is `network.admin`.
- B. `repeated`, all required.
- Recommendation: A. No rpc found needs two; B invites combinations the spec must cover.

### D9. Grants with an expiry?

Decided 2026-12-08: A. No expiry now; revoke with `RevokeRole` or `Revoke`. Expiry is a follow-up issue. Superseded the same day by issue #1191: B is built as reader 7 (see the last section).

- A. Not now. Revoke by `RevokeRole` or `Revoke`.
- B. An `expires` on `KindGrant` (the field exists in every entry), enforced in `Snapshot`.
- Recommendation: A. B is a good fit for short-lived agent credentials but needs a rule in
  `apply`, so a reader version and a `VerifyVersion` bump. File it as a follow-up.

### D10. One credential per preset, or raise the existing one?

Decided 2026-12-08: A. One key per preset (`agent-key`, `agent-key-tasks`, ...).

- A. One key per preset (`agent-key`, `agent-key-tasks`, ...). Different agents never share a
  session or a set of rights.
- B. One `agent-key`; setup asks an admin to grant more to it.
- Recommendation: A. B means a `member` agent on the same machine silently gains write when
  another agent's setup runs.

### D11. A new spec module or an extension of `LogV2.tla`?

Decided 2026-12-08: A. A new `Grants.tla` spec module.

- A. New `Grants.tla` (above).
- B. Add grant actions to `LogV2.tla`.
- Recommendation: A. `LogV2` models admin timelines and rekeys on a deliberately tiny state
  space; sets of grants multiply it.

## Sources

Read on 2026-12-07, origin/main at a6674843, the files and lines in the tables above;
issue #1156; RFC 0014; RFC 0046 (task history names the actor; task sync, the second path to task writes); ADR 0062; `docs/mcp.md`, `docs/identity.md`, `docs/specs.md`;
`AGENTS.md`. Open pull requests checked for a clashing RFC or ADR number: none uses 0047.

## 2026-12-08: the list shows the writes a caller holds (issue 1219)

Asked: a gate found that a credential with `tasks.write` did not see `task_add_task` in
`tools/list`, although D6 says the list is what the session may call. Found (main `5e2112e5`):
D6's `Options.Hide` only removes. The default list is the core list, which has no task tool,
so removal left nothing to show; the docs described a hide-only rule as if it were a
show-what-you-may-call rule. Decided: add `Options.Holds` beside `Hide`: a signed-in caller
that holds the write grant an rpc declares (`tasks.write` today) sees that tool listed on
every view, once, in the view's form; a reader, an anonymous caller and an admin-only tool
get nothing added; the call is still decided by Authorize. Built: `identity.Service.Holds`
(sharing `heldBy` with `Hide`), `protocol.shapeList`; the list syntax that reaches a whole
group is in ADR 0059 (2026-12-08).

## 2026-12-08: the ungrant of a join, reader 6 (issue #1190)

Asked: let `KindUngrant` name a join so the roles an invite gave can be revoked; `RevokeRole`
takes a person and a grant name and writes one ungrant per source of the bit; gate it with
`KindMinReader 6` and a `VerifyVersion` bump; turn the `Grants.joinungrant` window into a kept
property.

Found (main `496fa8cb`, 2026-12-08):

- `apply` of `KindUngrant` already took a join's hash. A join stores its invite's roles as a
  `roleGrant` under the admission's hash (`snapshot.go`, `KindJoin`), and the ungrant looks the
  hash up in the principal's grants, so the entry was valid; nothing wrote one, because
  `RevokeRole` searched `KindGrant` entries only. The "new rule in apply" of P2 is therefore the
  gate, not the acceptance. The index behind `ListPersons` (`netIndex.track`) already lists the
  join as a grant with the join's hash, so the id to revoke is already shown.
- A join and its person share one hash (`principal.adm`), so the join's grant is told from a
  plain grant by `g.h == p.adm`, with no new field and no checkpoint change (the checkpoint
  stores each grant's hash, glob and roles).

Decided: `apply` refuses an ungrant whose grant is the person's join until the log's
`KindMinReader` is 6 (`p2p.UngrantJoinReader`); `ReaderVersion` is 6 and `VerifyVersion` is 4. A
node that reads 5 is fenced by the `KindMinReader 6` entry and authorizes nothing, never more
(D2: written only when the first ungrant of a join is made, not before). `RevokeRole` takes
either `grant_id` (a grant or a join) or `principal_id` with grant names, never both or
neither. By name it ungrants every entry of the person that gives one of the grants, scoped
ones too, and first grants again, on the same glob, what else the entry gave (so revoking
`tasks.write` from an invite that gave `read` and `tasks.write` leaves `read`); if the ungrant is
then refused (the last admin) nothing was lost. The response lists the ids taken back. A
workload is not a person in the index, so it is not revoked by name (NotFound).

Built: `p2p.UngrantJoinReader`, the gate in `apply`; `RevokeRole` and `netIndex.sources`;
proto `RevokeRoleRequest.principal_id` and `grants`, `RevokeRoleResponse.grant_ids`;
`TestUngrantOfAJoin` (before and after the fence, an old node fenced, a plain ungrant needs no
reader) and `TestRevokeRoleOfAJoin` (by name, two sources of one bit, by the join's id, the last
admin, the refusals); `Grants.cfg` now has `UngrantJoin = TRUE` and checks `JoinBitsRevocable`,
and `Grants.joinungrant` drops the ungrant of a join and expects it broken, so the window is a
kept property.

## 2026-12-08: `source.write` served (issue #1188), and the follow-ups of the #1197 and #1199 gate

Asked: serve `source.write` (bit 3) for `AddRepository`, `SyncRepository`, `SetSyncSchedule`,
function `Add`, and the security and dependency syncs, keep the local-folder and redirect
guards under it with a test each, and add a `source` preset. From the gate of #1197 and #1199:
(a) a test that an rpc with no `needs` option is refused for everyone but admin; (b) show the
call log's `Person` and `Grant` in the API; (c) make `NeedName`, `needBit` and `adminNeed` read
one table.

Found (main `496fa8cb`, 2026-12-08):

- The five rpcs already declared `NEED_SOURCE_WRITE` (chunk 3) and were decided as admin only
  because `needBit` knew `tasks.write` alone. Serving the grant is the table row plus the bit.
- `NeedName` (`src/protocol/mcp.go`) and `needBit` and `adminNeed` (`src/identity/grants.go`)
  each re-spelled the same grants, beside the `grants` slice: three places for one fact. The
  table cannot live in `identity` (it imports `protocol`) nor in `p2p` (it depends on
  `protocol`), so it is a leaf, `src/internal/grants`: name, bit, need, write or not.
- The local-folder guard exists and is tested at both entries (`syncer` for `AddRepository`,
  `function` for `Add` and `Test`: a folder is `PermissionDenied` without
  `protocol.allow_remote` being off). The redirect guard the RFC listed under "What
  source.write reaches" did not exist for a function's fetch: the default client followed a
  redirect to any host. A git URL given to `AddRepository` also follows git's own first
  redirect (`NoRedirects` is set only for fetches made for another peer); that is a follow-up.
- `AgentCall` in `debug.proto` did not carry `Person` and `Grant`, which `LoggedCall` has
  held since #1199.

Decided: the table has a row for every need; a row with no bit (`runs.dispatch` until #1189)
is declared and not served, so an rpc that declares it is `network.admin` only, as before. A
scoped `source.write` grant holds only for a call whose request has a `repo` field
(`SyncRepository`, `SetSyncSchedule`); `AddRepository`, the function add and the syncs name no
repository, so a scoped holder is refused there (closed, as for `tasks.write` in D3). A
function's fetch refuses a redirect to another host or scheme: a change for admins too, and
for a CDN that redirects release assets, whose final address the caller then gives. The
person and the grant of a call are shown to whoever may read the agent session log, which is
`network.admin` (`ListAgentSessions`, `GetAgentSession`).

Built: `src/internal/grants`; `RoleSourceWrite`; the `source` preset (`--agent-role source`,
`--grants source`, key `agent-key-source`); the redirect guard in `function.download`;
`AgentCall.person` and `AgentCall.grant`; `TestSourceWriteGrant` (rows per credential and rpc,
the scoped grant, the journal, `Hide` and `Holds`), `TestSourceWriteByName`,
`TestRpcWithoutANeedIsAdminOnly` (no option, `NEED_UNSPECIFIED` and an unknown value, in public
mode too), the redirect rows in `TestFetch`, `TestEveryRpcAuthorize` over a source writer. The
before and after of `Authorize` over every rpc is in the pull request.

## 2026-12-08: `runs.dispatch` and the caller's own runs (issue #1189)

Asked: serve `runs.dispatch` (bit 4) on `AgentService` and on `FunctionService.Call` (read for a
built-in), with `GetRun`, `ListRuns` and `WatchRuns` limited to the caller's own runs for a
non-admin. No preset gives it (D4).

Found (stacked on #1188, main `496fa8cb`, 2026-12-08):

- Every `AgentService` rpc declared `NEED_RUNS_DISPATCH` since chunk 3 and was admin only because
  the bit had no row. The run row already keeps who started it (`runs.started_by`, filled from the
  gateway's person in `agent.begin`); nothing read it back for `ListRuns`, `GetRun` or
  `ListRunEvents`, which returned every run to whoever could call them.
- There is no `AgentService.WatchRuns`. `FunctionService.WatchRuns` streams the runs of one
  wasm function, with a `read` need, and the function run table keeps no starter; it is not the
  agent run table and is left as it is. The own-runs rule covers the three agent reads.
- `Standing` (the answer the run built-ins use) refused a credential with no `read`, and
  `Recheck` is the long-call check for `AgentService.Dispatch` only.
- `Authorize` journaled `call.write` for any call whose need is a write grant, which would
  have made `ListRuns` (a read that declares `runs.dispatch`) a write in the journal.

Decided: `Dispatch`, the call a peer's gateway makes with the node's key, moves from
`NEED_RUNS_DISPATCH` to `NEED_ADMIN`: it is admin only today and its own comment says so, and
a holder of the grant starts a run through `Run` or `Ask`, which reach a peer with the node's key
when `on` is set. So no rpc widens beyond what the owner listed for a holder, and `Recheck`
stays admin only. A non-admin reads the runs whose `started_by` is its own person; another
person's run and a run that records no starter are `NOT_FOUND` to it (no tell that the run
exists), and an admin reads all. A caller whose standing cannot be read gets that error, never
every run. The grant is network-wide: `GrantRole` refuses a glob with it, as with `tasks.write`.
`Standing` also lets a `runs.dispatch` holder through. `call.write` is noted only for a call
that is not read-only.

Built: the row's bit; `runs.Filter.StartedBy`; `agent.Server.SetStanding` (wired in `cli` to
`identity.Service.Standing`), `ownerOnly` and `readable` in `src/agent/runs.go`;
`TestRunsDispatchGrant` (every agent rpc per credential, function call per credential and
function, the journal, `Hide` and `Holds`, `Standing`, `Recheck`), `TestRunsReadOnlyOwn`,
`TestEveryRpcAuthorize` over a runs holder. The before and after table is in the pull request.

## 2026-12-08: a crawl follows no redirect to another host (issue 1239)

Asked: `AddRepository` takes any git URL, and git's default (`http.followRedirects=initial`)
follows a redirect on the first request, so a holder of `source.write` could aim a crawl at a
host it did not name. Wanted: no redirect to another host for `AddRepository` and
`SyncRepository`, a same-host redirect (http to https on one forge) kept working, and a
decision on admins.

Found (main `496fa8cb`): `git.Settings.NoRedirects` existed and was set only for the fetch made
for another peer (`src/agent/sandboxed.go`). `function.download` (issue 1188) refuses a redirect
to another host or scheme with a `CheckRedirect` rule. git cannot tell the two cases apart:
`http.followRedirects` is `true`, `initial` or `false`, so `false` would also break
http to https on the same host. Both server paths (Add, and Sync through `Again`) end in
`crawl.Discover` with the lake's settings.

Decided: the server's syncer always sets `Git.NoRedirects`, and `Discover` then asks first with
one request for the refs advertisement (`git.SameHostURL`), following redirects on the same
host only and never from https to http. It fetches from the address that answers; a redirect
to another host stops the job with "give the final address". Admins are covered too: the
syncer does not see who asked, a scheduled sync has no caller at all, and an admin who
meets the refusal only needs the final address. The local `ahto crawl` command does not go
through the syncer and keeps git's default. The probe sends no login and sits before the
git call, so a redirect cannot carry a token anywhere.

Built: `src/git/redirect.go`, a line in `Discover` (`src/crawl/plan.go`) and in `syncer.New`;
tests `TestSameHostURL` and `TestAddRedirects` (Add and Sync, with a real `git http-backend`).

### One redirect policy for every server fetch (issue 1258, 2026-12-08)

Asked: the redirect rule was written four times (`src/git/redirect.go`, `pinned` in
`src/forge/forge.go`, the scheme check in `src/bundle/fetch.go`, `noRedirect` in
`src/decide/wire.go`), and the dependency watcher's `git ls-remote` (`src/depwatch/tools.go`,
`src/depwatch/apply.go`) followed any redirect. The package and registry URLs it reads are
not chosen by the caller of AddRepository, but the server fetches them, so the same rule holds.

Found (main `2cbfdcae`): the git rule was the strictest that still allows a same-host move
(same host, http to https, 10 hops). forge checked host only and allowed https to http; bundle
checked the scheme only and any host; decide followed none. A same-host https to http downgrade
was reported as "redirects to another host".

Decided: one `src/internal/redirect` package (no dependencies, so any package may import it)
with a `Policy`. The zero value is the git rule. Options keep each caller's own need:
`None` (decide: the key stays where it was sent), `AnyHost` plus a `Scheme` hook (bundle: a
bucket may sit behind a CDN, https or this machine only). forge and `git.SameHostURL` use the
zero value; the downgrade is now its own error and wording. depwatch asks `git.SameHostURL`
first and runs `git -c http.followRedirects=false ls-remote`, the way the crawl does.
forge now also refuses https to http on the same host (it carries a token).

Not done: the probe still uses Go's default transport, not git's CA, proxy or TLS settings
(item 4 of the issue). A same-host redirect on a forge with an internal CA stops working
because git then refuses the redirect; nothing is bypassed. Left as a follow-up issue.

Built: `src/internal/redirect` (`TestPolicy`, `TestClientStopsAtAnotherHost`), callers in
git, forge, bundle, decide, depwatch; tests `TestActionsRefuseAnotherHost`,
`TestApplyActionsRefuseAnotherHost` (fail before: git ran and followed the move),
`TestProvidersFollowNoRedirect`; `TestTools` no longer reaches github.com.

### The probe reaches the forge like git does, and the fifth check folds in (issue 1283, 2026-12-08)

Asked: `git.SameHostURL` probed with Go's default transport, so a forge that git reaches
through a CA or a proxy could fail the probe and lose the same-host redirect. Also fold in the
fifth redirect check, `function.download` (its own `CheckRedirect` and `errRedirectedAway`).

Found (main `f060997e`): the git child runs with `GIT_CONFIG_GLOBAL=/dev/null` and
`GIT_CONFIG_SYSTEM=/dev/null` and an environment cut to `childenv.Base`: the proxy variables
(a proxy with a login dropped), `SSL_CERT_FILE` and `SSL_CERT_DIR`. So `http.sslCAInfo`,
`http.proxy` and `http.sslVerify` are not read by the fetch at all. Go's default transport
differed from the child in two ways: it kept a proxy with a login, and it ignored `ALL_PROXY`,
which curl reads.

Decided: the narrower option. The probe uses what the child uses, no more: `probeClient`
builds its transport from `childenv.Build(env, childenv.Base)`: proxy from `HTTPS_PROXY`,
`HTTP_PROXY`, `ALL_PROXY` and `NO_PROXY` (x/net `httpproxy`, now a direct module), and the
system roots plus the PEM files of `SSL_CERT_FILE` and `SSL_CERT_DIR`. Reading git config
would let the probe trust or reach more than the fetch, which would then fail on the address
the probe chose, and `http.sslVerify=false` would switch off a check; TLS verification stays
on. The fifth check now uses `redirect.Policy`: the zero rule (same host, 10 hops) and a
`Scheme` hook that requires the scheme to equal the address given, as before; a client's own
`CheckRedirect` still runs after it. `errRedirectedAway` is `redirect.ErrCrossHost`.

Built: `src/git/redirect.go` (`probeClient`, `extraRoots`), `src/function/service.go`; tests
`TestProbeClientFollowsTheChildEnvironment` (CA by `SSL_CERT_FILE`, git-only TLS variables
ignored, proxy rows), and a redirect-loop row in `TestFetch` (10 hops kept). Packages
changed: src/git, src/function (source fetch code), go.mod (x/net direct).

## 2026-12-08: Phone sign-in through an invite-link QR (issue #1265)

Asked: a person signs in on a phone by scanning a QR of an invite link, then registers a
passkey on an https origin. The loopback-only rule for one-time codes does not change (a
plain-http LAN would expose the code and the session, and a remote client could burn a live
code). This section holds the plan, then what was built.

### Plan: what exists, what is missing

Found (main `2cbfdcae`, 2026-12-08):

- Exists, server: `CreateInvite` (admin) and `AcceptInvite` (no session) in
  `src/identity/invites.go`; `AcceptInvite` takes a passkey registration over a challenge and
  signs the new person in; `relyingParty` (`src/identity/webauthn.go`) takes the caller's
  origin as the relying party only if it is loopback or in `protocol.origins`. The guard
  (`authorize.go`) already opens `CreateSignInChallenge`, `AcceptInvite` and `VerifySignIn` to
  remote callers and refuses `CreateOneTimeCode` and a one-time-code `VerifySignIn` to them
  (`authorize_test.go`, rows "remote code mint" and "remote code redeem"). So the server side
  needs no change, and `authorize.go` is untouched.
- Exists, CLI: `gatewayBase`, `ownerSession` and `callProto` (`cli/ui.go`) make the owner's
  session over loopback; `cli/mcpheaders.go` `admitAgentKey` already makes an invite through
  `CreateInvite` the same way (the one use of it in the CLI; no duplicate to fold).
- Missing: no QR printer anywhere in the repo (grep `qr`: none), no command that prints an
  invite link, and the page that reads the link (UI).

Smallest change: `ahto ui --phone` in `cli/ui_phone.go`. One QR printer (`printQR`), on
`rsc.io/qr` v0.2.0 (latest on the proxy; a 2018 tag, 600 lines, no dependencies; the other
choices, `skip2/go-qrcode` unmaintained since 2020 and `qrterminal` pulling terminal
packages, were not taken).

### Decided

- Opt in with `--phone`, not on every `ahto ui`: each invite is a membership log entry, and
  most runs of `ahto ui` are for the local browser.
- The origin is `--url` or the first https origin of `protocol.origins`; `--url` must be
  listed there, since the gateway refuses a passkey from any other origin. No https origin
  listed: refuse with the fix.
- Terminal only, as the issue says: the link holds a bearer token, so it is not written to a
  pipe or a log; the command refuses before it makes an invite.
- The invite is a member's, valid ten minutes. An admin phone is not offered here: use
  `ahto ui` on the machine, then add the phone's passkey from the signed-in page.
- The token sits in the URL fragment (`<origin>/#invite=<token>`), as the one-time code does
  (`/#<code>`), so no proxy or access log sees it.

### Built

- `cli/ui_phone.go`: `phoneOrigin`, `phoneLink`, `printQR` (half blocks, quiet zone of 4),
  `uiPhone`; the flag in `cli/ui.go`. Tests: `TestPhoneOrigin`, `TestPrintQR`,
  `TestUIPhoneNeedsTerminalAndOrigin` (`cli/ui_phone_test.go`).
- `src/identity/phone_test.go` `TestPhoneJoinsRemotely`: a non-loopback caller is refused the
  one-time code (mint and redeem), may start a challenge and accept an invite, joins with a
  passkey at the https origin as a member and signs in with it; an unlisted origin gets no
  passkey sign-in.
- `docs/identity.md` (Sign in), RFC 0014 (phone line moved from planned to built).

### Not built

- The page that reads `#invite=<token>`, accepts the invite with a passkey and shows the
  signed-in page: UI, follow-up issue. It calls `POST /v1/identity/signin/challenge`, then
  `POST /v1/identity/invites/accept` with `{token, nonce, display_name, credential}`.
- The proof on a scratch gateway behind an https origin with a phone-width screenshot: it
  needs that page.

## 2026-12-08: repository-scoped task grants, grant expiry, no method table (issue #1191)

Asked: let `tasks.write` be given on a repository; let a grant end by itself; drop
`LogV2.methods`, the second method table the grants made redundant.

Found (stacked on #1190, main `496fa8cb`):

- `GrantRole` refused `resource` with `tasks.write`, on the premise that a task request names no
  repository. Tasks do carry a `repository_id`, and `task.Service` can answer which repository a
  task belongs to, so no request field has to change.
- `KindGrant` entries already carry an `expires` field that `apply` ignored.
- `LogV2.methods` (a method-name to roles table) was kept only by `NewLogV2`/`LoadLogV2` and the
  test-only authority paths; `identity.Authorize` reads the one table in `src/internal/grants`
  and the protos. A second table is a place for the two to disagree.

Decided:

- D3 is B, by lookup: for a scoped `tasks.write` grant, `Authorize` reads the repositories of
  the tasks the request names (`id`, `task_id`, `from_id`, `to_id`, `parent_id`) through the
  `Service.TaskRepo` hook, plus the `repository_id` the write sets, resolves each to its identity
  key and asks that every one match a scoped grant's glob. A task with no repository, an unknown
  task, an unresolved repository or a write that names none gets nothing from a scoped grant, so
  scope only ever narrows: a network-wide grant behaves as before and an rpc's need did not change.
  The repository is read from the task, never from what the caller says.
- D9 is B, as reader 7: `expiryReader`, `VerifyVersion` 5, checkpoint format 3 (each grant row
  stores its end). Before reader 7 `apply` ignores the field as it always did, so old logs replay
  alike. `GrantRole` takes `ttl` (up to 365 days, never with `network.admin`: the last-admin rule
  must not depend on a clock) and writes `KindMinReader 7` once before the first expiring grant,
  which fences an older node (it authorizes nothing, never more). The end is checked where the
  grants are read, with the service's `clock`, so a call after the end is refused without a new
  log entry; `ListPersons` and `GrantRole` show `expires_at`.
- `LogV2.methods` is removed. `NewLogV2` and `LoadLogV2` lose the argument; tests that exercised
  the authority path use a test-only table in `authorize_test.go`.

Built: the above plus `TestGrantExpiry` (before and after the end, a pre-reader-7 log, a
checkpoint round trip), `TestGrantWithATtl`, `TestTasksWriteScopedToARepository` (in scope, out of
scope, a move across repositories, a task with no repository, a network-wide grant). The spec
`Grants.tla` gains a clock, an `exp` on entries and `ExpiryCheck`; `Grants.expiry` ignores the
end and expects `NoEscalation` violated, while `Grants.cfg` keeps all nine invariants.

### Review holds on the scoped task grant and the expiry (issue #1191, 2026-12-09)

Asked: fix the security review holds on the PR for #1191.

Found (read from the code at head 494278d6):

- A scoped `tasks.write` checked the task repositories and `repository_id` but not the `issue` link
  (`AddTaskRequest.issue`, UpdateTask's mask `issue`). The issue sync comments on and closes a linked
  issue with the node's credentials, so a grant on repository A could get an issue of repository B
  commented on and closed.
- `RevokeRole`'s keep re-grant wrote a grant with no `Expires`, and `ungrantBits` ignored a grant's end:
  a partial revoke made a timed grant permanent, and brought an ended one back.
- `AddTask`'s `repository_id` was stored as the caller wrote it, so an alias that later pointed
  elsewhere could move the task's scope.

Decided: close both sides of the link. The authorization requires the issue's repository (resolved,
fail closed) to match the grant like the task's repository does; the sync independently refuses to act
on an issue whose repository differs from the task's, so a task made before the scope check or by a
network-wide writer cannot be used to reach another repository either. A task with no repository is
left to network-wide writers, as before. The re-grant carries the entry's own end; an ended grant is
not a source of a revoke at all. A scoped `AddTask` is served with `repository_id` pinned to the
resolved id, as `repo` is.

Built: `scopedForTask` (issue repo), `IssueSync.crossRepo` (skip with a logged reason, counted as
skipped, no request), `revokeStep.exp` and the ended-grant skip in `ungrantBits`, the pin. Tests:
`TestTasksWriteScopedToARepository` (issue rows), `TestScopedAddTaskPinsRepositoryID`,
`TestRevokeRoleKeepsTheExpiry`, `TestAuthorizeRefusedAfterGrantExpires`,
`TestSyncNeverTouchesAnIssueOfAnotherRepository`.

### UpdateTask cannot clear or move a scoped task's repository (issue #1326, 2026-12-09)

Found in the confirm review of #1249: a scoped `tasks.write` caller could clear a task's repository
(UpdateTask, mask `repository_id`, empty value), and UpdateTask's `task.repository_id` was checked but
not pinned to the resolved id as AddTask's is. Decided: for a scoped caller `scopedForTask` gives
nothing (PermissionDenied) when the mask names `repository_id` with an empty one, so only a
network-wide writer may clear; a non-empty one is pinned to the resolved id by the same helper as
AddTask's (`pinRepository`). Tests: `TestScopedUpdateTaskRepositoryID`.

## 2026-12-12: `phone.link` for the PhoneLinkService calls (issue #1580)

Asked: let the terminal app on the owner's machine carry the phone link under sign-in without
being the owner (owner decision on #1580, 2026-12-12: a narrow grant and a preset; pairing
through a local-owner helper is a separate part).

Decided: a grant `phone.link` (bit `1<<6`, `NEED_PHONE_LINK = 9`), a write grant row: met by its
bit or `network.admin`, an allowed state change journaled, rechecked on a long-lived `WatchLink`
stream like the other write grants, hidden from `tools/list` for a caller without it. It is
network-wide, as `network.read` is (no per-network scope: the grant bits are per person, not per
network). Preset `phone` = `read` + `phone.link`. `ParseAgentGrants` refuses only
`network.admin`, so an agent credential may hold it. Nothing in `P2PService` declares it.

| Grant | Meets |
| --- | --- |
| `phone.link` | `PublishItems`, `WatchLink`, `PublishDetail`, `ResolveAnswer`, `ListPhones` (RFC 0052) |

Since 2026-12-24 it also meets `PictureService.Make` and `Check` (RFC 0060, status log).

Built: `src/internal/grants` row and bit, `src/identity` (`RolePhoneLink`, preset), the options
and phonelink protos with regenerated SDKs, `docs/identity.md`, `docs/mcp.md`, `docs/grants.md`,
the `--grants` help. Tests: `TestPhoneLinkGrant`, `TestEveryRpcAuthorize`, `TestParseAgentGrants`.

## 2026-12-12: `network.read` for the four P2P listing calls

Asked: let a credential list a node's networks, self, peers and members without
`network.admin`, with every call that changes anything staying admin only (owner decision,
recorded on the approvals service).

Found: `ListNetworks`, `GetSelf`, `ListPeers` and `ListMembers` declared `NEED_ADMIN`, and
`read` could not be widened to them because `GetSelf` and `ListPeers` show peer and listen
addresses (location data). `needBit` handled only write rows, so a read row with its own bit
had no way to be met.

Decided: a grant `network.read` (bit `1<<5`, `NEED_NETWORK_READ = 8`, not a write grant, not
journaled), met by its bit or by `network.admin`; `read` does not carry it. The four calls
declare it. `WatchPeers` stays `NEED_ADMIN`: its frames carry the same peer list as
`ListPeers`, but a stream outlives a grant and `Reauthorize` would have to recheck it on
revoke, so it is left for a later change. `GetMemberAt` and every write stay admin only.
`ParseAgentGrants` still refuses `network.admin`; a preset `network` is `read` plus
`network.read`. A node without the bit reads it as no grant and not admin (the log keeps role
sets unmasked and `grantNames` skips unknown bits), so an older node gives that credential
`read` only. An unknown or unserved need stays admin only (`adminNeed`).

Built: `src/internal/grants`, `src/identity` (`readBit`, the `Authorize` case, `Hide`), the
options and p2p protos with the regenerated SDKs, `docs/identity.md`, `docs/mcp.md`,
`docs/grants.md`, the `--grants` help. Tests: `TestNetworkReadGrant`, `TestEveryRpcAuthorize`,
`TestParseAgentGrants`.

## 2026-12-12: `ahto identity add-key`, a device key added to the owner once

Asked: the terminal app should sign in as the owner with a device key of its own (owner decision
2026-12-12: "signs in as you with its own device key now; scan pairing follows later"). Adding the
key needs `AddCredential`, whose challenge nonce is bound to the request's `Origin`
(`src/identity/invites.go` `AddCredential`, `service.go` challenge). A web page and a native app
have different origins, so neither could make the nonce for the other.

Decided: one CLI command, `ahto identity add-key`, which makes the challenge and submits
`AddCredential` itself, both with no `Origin` header (bound to the empty origin, as every client
that is not a browser). Two steps, because the app holds the key: `--begin` prints the network
fingerprint and the nonce (stateless, five minutes, single use); the app signs
`SHA-256("ahto-poc" || fingerprint bytes || nonce || key id)` (`PossessionText`; Ed25519 signs the
digest, P-256 signs the text and sends `r || s`); `--finish --key --signature --nonce --code` adds
it. Both screens show the key fingerprint and a code, 10 hex characters of
`SHA-256("ahto/add-key/v1\ncode\n" || hex(nonce) || "\n" || key id)` (`identity.AddKeyCode`); `--finish`
adds the key only when the typed code equals the one it computes. The credential belongs to the
owner's person, so it holds the person's roles (roles live on the person,
`p2p/snapshot.go` Credential), including `network.admin`.

Trust, exactly what `ahto ui` uses (`cli/ui.go` `mintCode`, `cli/agent.go` `ownerSignIn`): the node
key file, read by the OS user that runs the command; a gateway address that is a loopback address
(`protocol.LoopbackAddr`; else "not on this machine" and nothing is sent); a fresh key sign-in with
no `Origin` (not a cached session, because `AddCredential` wants a sign-in from the last five
minutes, `invites.go`). No new trust mechanism and no new gateway route or gate: key sign-in and
`AddCredential` have no loopback gate of their own (only the one-time code has, `authorize.go`
`local`); the gateway's checks (session, freshness, proof of possession, the log refusing a bound
key with "bound already") apply as for any caller.

Docker: with host networking a call from the Mac arrives from loopback and is local; through a
published port the caller may be the bridge address, which is not a loopback socket
(`Caller.LocalSocket`), so it needs the authority lease and `allow_remote` (`authorize.go` lease
check, `protocol/http.go`). `docker exec <container> ahto identity add-key ...` runs inside the
container and reaches its gateway on loopback, with the key file in the container, so it avoids the
question. Not run live on a published port.

Never: it adds no credential without the app's possession proof and the owner's typed code; it
refuses a key already bound to anyone; it prints no secret (the node key, the session, the
signature are never printed; the fingerprint, code and nonce are not secrets); it does not ask the
gateway for a one-time code and mints no session for the app. A label is checked and not kept. Scan
pairing (the app shows a code and the owner approves it on the page) follows later.

Also: the stale comment on `VerifySignIn` (one-time code "refused whenever allow_remote is true")
now says the code redeems from this machine's own socket with or without `allow_remote` (ADR 0071;
`code_test.go` `TestOneTimeCodeAndLeaseThroughHandlerWithAllowRemote`).

Built: `cli/identity_addkey.go`, `src/identity/addkey.go`, `docs/identity.md`. Tests:
`TestIdentityAddKey` (add, sign-in with the new key and its grants, journal, a bound key refused, a
wrong proof refused, a wrong code refused, a gateway elsewhere refused), `TestAddKeyCode`.

## 2026-12-12: a refused device-key sign-in says which check refused it (issue #1606)

Asked: `VerifySignIn` answered an unknown key, a revoked key, a wrong text layout, a wrong
audience or origin, a DER signature and a bad signature with one message and no ErrorInfo
reason, so a client could not tell the person what to fix.

Decided: each refusal gets an ErrorInfo reason through `protocol.ReasonStatus` (domain `ahto`,
read from `details[0].reason`, never from the message). The messages stay as they were. Which
distinctions are safe is judged by one test: does the reason depend on anything the caller does
not already hold? A fault of the caller's own request (its challenge, its encoding) reveals
nothing; a fact about the membership log would.

| Reason | Code | Case | Exposed |
| --- | --- | --- | --- |
| `bad_credential_id` | invalid_argument | the credential id is not hex | yes: the caller's own text |
| `bad_nonce` | invalid_argument | the nonce is not 32 bytes | yes |
| `challenge_mismatch` | unauthenticated | the challenge is not for this network and origin | yes: the caller holds the challenge and its origin |
| `challenge_expired` | unauthenticated | older than five minutes | yes |
| `challenge_used` | unauthenticated | spent already | yes |
| `bad_signature_encoding` | unauthenticated | length of no supported key type (a DER signature, an empty one) | yes, judged before the credential lookup, from the signature alone |
| `credential_or_signature` | unauthenticated | the credential is not live, or the signature does not sign this challenge | one reason for both |

Merged on purpose: an unknown or revoked credential and a wrong signature. Two reasons would let
anyone holding a valid challenge ask "is this key enrolled?" for any key, an oracle on who is in
the network. The wrong text layout, audience, origin and hash also land in
`credential_or_signature`: telling them apart needs the credential's key, and it is the
signature check itself. The client's own log of the exact text it signed is the remedy for those.

`bad_signature_encoding` is not split by key type: the length is checked against the lengths of
every supported type (`p2p.KnownSigLen`), so it holds for an enrolled and an unknown key alike. A
64-byte signature for an ML-DSA key, or the reverse, is `credential_or_signature`.

The passkey path shares the challenge reasons. Not changed: the one-time code, session and grant
refusals, and the journal note (it keeps the code and message as before).

Built: `src/identity/service.go` (the reasons), `p2p.KnownSigLen`. Tests: `TestSignInRefusalReasons`
(every reason, an unknown key and a wrong signature alike, an unknown key with a DER-sized signature
alike to an enrolled one).

### Review fixes (2026-12-13): refusals are byte-equal, a refusal spends nothing, one timing gap remains

- An unknown key, a revoked key and a wrong signature are refused with the same gRPC code, message
  and details, byte for byte: `TestSignInRefusalIsIdentical` compares the marshalled status of all
  three (the revoked key is a real `KindRevokeCredential` entry).
- A refusal does not spend the challenge. The signature check runs before `spend`, so only a
  verified sign-in records the nonce. This is deliberate: a holder of the challenge can retry after
  a typo, and an attacker who sends a wrong signature cannot burn a challenge that belongs to
  someone else's open sign-in (the nonce travels to the browser, so it is not secret from every
  caller). `TestSignInRefusalLeavesChallengeUnspent` refuses four ways and then signs in once with
  the right signature, and a second use answers `challenge_used`.
- Remaining gap: an unknown key returns at the lookup miss, a wrong signature for an enrolled key
  returns after the signature verify. The answers are equal but the time is not, by about one
  verify (30 microseconds order, `BenchmarkVerifyKey`). A caller with a valid challenge could
  measure it over many tries to ask whether a key is enrolled. It existed before this change and is
  not closed here; tracked in issue #1624.
- Cost of the change on the success path: two integer compares (`p2p.KnownSigLen`), 0 added
  allocations; `BenchmarkVerifyKey` is 19 allocs/op and 1216 B/op on main and on the branch.

### Timing gap closed (2026-12-16, issue #1624)

Decided: close it. When the credential lookup misses (unknown or revoked key), `verify` runs the
same signature check against a dummy public key of the claimed type (ed25519, P-256 or ML-DSA-65,
chosen from the credential id's type tag and the signature length), made once on first use
(`src/identity/dummykey.go`). Both failure paths now cost one `p2p.VerifyDomain`. The answer is
unchanged; the dummy never signs anything and is never enrolled. The signature check that runs for
a miss cannot succeed, and `!ok` is still part of the refusal condition.

Success path: the dummy is touched only on a miss. `BenchmarkVerifyKey` on main and on the change:
about 28 microseconds, 1216 B/op, 19 allocs/op, both (5 runs each, one machine).
`TestSignInUnknownKeyStillVerifies` counts verify calls (one for an unknown key against a key that
is not the caller's, one for a wrong signature against the enrolled key) instead of timing them.
Not measured: the residual timing difference of the hash and key parse between key types, and the
lookup itself (a map read). Neither depends on a signature.

## 2026-12-12: a device key is added by approval on the gateway's own page (C6, Proposed)

Status: Proposed, 2026-12-12. Design only: no code, no proto change, no log change. Backend in
ahto. The approve panel is a UI-lane task (a list of pending requests on the signed-in page).
Study 0089 holds the evidence.

### Asked

A terminal app on the owner's machine signs in as the owner's person with a device key (Ed25519
or P-256). Adding that key today needs the owner's signed-in web page, because the nonce of
`AddCredential` must come from a challenge made with the same Origin as the call
(`src/identity/invites.go`, `challenged`). A native app sends no Origin, so the page has to
carry nonce and fingerprint back and forth. There is no panel for it (the page knows only
passkeys). Wanted: no terminal step; the owner approves on the gateway's own page.

### Proposal

The app creates a pending request that proves it holds the key, and shows a short code and the
key's fingerprint. The owner, signed in on the gateway's own page, sees the same two values and
approves. The gateway then adds the credential to the approver's person. The app never needs a
nonce made with the page's origin, because the gateway adds the key itself after the check.

Two calls in `IdentityService`, plus a list and a status read.

| Call | Needs | Request | Answer |
|---|---|---|---|
| `CreateDeviceKeyRequest` | nothing, like `CreateSignInChallenge` (public) | `nonce` (from `CreateSignInChallenge` made with no Origin, spent here), `key_type`, `public_key`, `signature` (the key signs the possession text `ahto-poc` over fingerprint, nonce, type and key, the text `AddCredential` already checks), `label` (at most 64 bytes, shown as "named by the app, not checked") | `request_id` (128 random bits chosen by the gateway), `short_code`, `fingerprint`, `expires_at` |
| `GetDeviceKeyRequest` | nothing (the id is unguessable; the answer is the state only) | `request_id` | `state`: pending, approved, denied or expired |
| `ListDeviceKeyRequests` | `NEED_SESSION`, own origin | none | the pending requests with `short_code`, `fingerprint`, `key_type`, `label`, `created_at`, and for each one an `approve_token` issued to this call |
| `DecideDeviceKeyRequest` | `NEED_SESSION`, own origin, a sign-in or reauth within 5 minutes | `request_id`, `approve_token`, `approve` (true or false) | the state |

After an approval the app signs in with the new key (the existing sign-in); it has no secret to
poll with and needs none.

### Rules

- **Own origin, exactly.** `DecideDeviceKeyRequest` and `ListDeviceKeyRequests` are refused
  unless `Origin` is present and equals the request's `Host` (or `X-Forwarded-Host`) and the
  session came in by the cookie. This is stricter than `sessionWriteRefused` (#1588, #1590):
  no `Sec-Fetch-Site: none` fallback, no cookie-jar program with no headers, and no session
  header, because the approval must come from the page and never from a program. The refusal
  reuses the reason `foreign_origin`.
- **Single-use server token naming the stored request.** `approve_token` is 128 random bits held
  with the request, bound to the request id, the approver's person and session, valid 2 minutes,
  replaced by the next list call, and spent by the first decide that reaches it, approve or deny.
  A decide for another request id, another session, or a used token is `permission_denied`
  with reason `approve_token_invalid`. A page that did not list the request cannot approve it.
- **Fresh owner sign-in.** The same check as `AddCredential` (`freshProof`, 5 minutes, one
  shared helper): otherwise 401 "reauthenticate first". A session loaded from disk after a
  restart is not fresh, so the owner signs in again.
- **Never another person.** The credential is added to the person of the approving session and
  to no other; the request names no person. **Never a role change:** no grant is written, the
  key holds what the person's roles are, as every credential does; `transport_role` is not in
  the request (a device key with one stays refused). **Never without the approver's own
  decision:** an approver cannot approve through a token issued to another session.
- **An already bound key** is refused as in `AddCredential` (412 "bound already"), at create and
  again at approve. Identity off: the calls are not served.
- **Short code.** Eight decimal digits shown as `1234 5678`: the first 32 bits of
  `SHA-256("ahto/devicekey/v1\n" + network fingerprint + "\n" + key id + "\n" + request_id)`
  read as an integer, modulo 10^8. The gateway chooses `request_id` after it has the key, so an
  app cannot grind a key to a chosen code. **Fingerprint:** the first 10 bytes of the SHA-256
  of the key id (type byte and raw key), 20 hex characters in groups of four. Both are computed
  by the gateway and by the app from the same inputs; the owner compares both. A different
  pending request shows a different pair, so a second request cannot pass as the first.
- **Limits.** At most 5 pending requests per network and 2 per source address; at most 10
  creates per hour per source address and 60 per hour per network; each over the limit is
  `resource_exhausted`. A request lives 5 minutes (the nonce life); an approved or denied one
  stays 10 minutes so the app can read it, then goes. Requests are held in memory and bounded,
  like sessions; a restart drops them and the app creates a new one. The source address is used
  for the limit only and is not stored in the journal.
- **Journal.** `device_key.request` (target: request id and fingerprint; no actor), `device_key.approve`
  and `device_key.deny` (actor person and credential, target the same request id and
  fingerprint), `device_key.expire` (node scope). The `credential.add` entry that follows an
  approval is the existing one. Ids and fingerprints only: no label, no public key, no address,
  no token. A refusal is the existing `call.denied` with its reason.

### What the owner sees

A pending request on the page reads "Terminal app wants to sign in as you: code 1234 5678, key
ab12 cd34 ef56 7890 1234", with Approve and Deny. The terminal app prints the same code and
fingerprint and waits. If they differ, the owner denies.

### How it relates to the add-key CLI

C1 (`ahto identity add-key`, which signs in with the node key and calls `AddCredential` itself)
is not on main and no pull request for it was open on 2026-12-12. C6 replaces the app's use of
it. C1 stays as the fallback for a machine with no browser, and it should print the same code
and fingerprint. Both paths end in one helper extracted from `AddCredential` (the proof check,
the bound check, the log write), so there is one place that adds a device key. C1 remains an
additional path by which a same-user process can add a key to the owner (the node key is
readable by that user); C6 does not widen that and does not close it.

### Not in this change

No log entry kind, so no TLA+ change. No UI source here. No change to `AddCredential`'s own
contract. Passkey step-up for dangerous writes is a separate change (RFC 0050, 2026-12-12).

### Open questions

1. May `CreateDeviceKeyRequest` be called from a non-loopback socket when `allow_remote` is on? Recommended: yes, with the limits above, as `CreateSignInChallenge` already is.
2. Should the owner be able to approve from a phone session (a passkey session)? Recommended: yes, the rule is the same.

## 2026-12-12: departments, groups of people that hold grants (proposed)

Status of this section: proposed, 2026-12-12. The rest of the RFC stays accepted. Design only:
no code, no spec text yet. Asked by the terminal app (its change request C5, "departments"),
which wants Engineering, Finance or a Guest group to be a set of people with a set of grants,
so the owner stops granting person by person. Study 0091 holds the reading behind it.

### Reading (origin/main b19b6b04, 2026-12-12)

- No group exists. The entry kinds run 1 to 26 (`src/p2p/logv2.go:41-66`); none names a group.
- A grant is `KindGrant`: `F0` principal, `F1` resource glob, `arg` role bits, `expires`
  optional. The snapshot keeps, per principal, the union of its network-wide bits (`roles`) and a
  scoped list by glob (`src/p2p/snapshot.go:419-429`, `:46-57`). `Authorize` reads
  `g.Roles` and `g.Scoped` from that snapshot and takes no lock and allocates nothing on an
  allowed call (`src/identity/authorize.go:41-47`, `:134-158`).
- There is no deny anywhere: a grant adds bits, `KindUngrant` takes one grant back by hash,
  and `Grants.tla` is built on that monotone rule.
- `Person` carries `grants` and `state`; `ListPersons` and `GetPerson` read an index kept
  beside the log (`src/identity/persons.go`; `identity.proto` `Person`, `Grant`).
- A grant with an expiry already writes `KindMinReader` 7; reader 8 is `timeReader`
  (`logv2.go:138`, `:154`). A node below the log's minimum reader authorizes nothing.

### G1. What a department is

A group is a named set of people. It holds grants exactly as a person does (the same role
bits, globs and expiry from P1 and P2 above); a person in the group holds them as well as
their own. A group is not a principal that signs in, has no credential, and cannot be admitted
as a node. Groups are flat: a group holds people, never another group (no cycles, no depth to
bound). A person may be in several groups. A group name is company data, not personal data
(a department, not a human), so it may sit in the log; see the names RFC for why people's
names may not.

### G2. Log entries

Two new kinds, and two existing ones reused.

| Entry | Fields | Meaning |
|---|---|---|
| `KindGroup` (27, new) | `F0` group id (16 random bytes, hex), `F1` name; `arg` 1 create, 2 rename, 3 delete | Create, rename or end a group. `F1` is checked by the one text check (`Text`, 64 bytes, no control characters); names are unique, compared case-folded. A deleted id is never reused. |
| `KindGroupMember` (28, new) | `F0` group id, `F1` person id; `arg` 1 add, 0 remove | Add or remove one person. Adding an existing member, or a person that is not live, is refused by apply. |
| `KindGrant` (5, reused) | `F0` a group id instead of a person or workload id | A grant to a group: bits, glob and expiry as today. Apply refuses `network.admin` for a group, and refuses a group that is not live. |
| `KindUngrant` (6, reused) | `F0` group id, `F1` grant hash | Takes the group's grant back, as today. |

Why reuse the grant kinds: the grant list, the glob matching, the expiry and the journal
already exist and are specified; a group grant is the same entry with another kind of
principal, so apply tells them apart by looking `F0` up in the group table. A person id and a
group id live in different spaces (16 random bytes against a key hash), and apply refuses an
entry whose `F0` is neither.

Reader version: the first `KindGroup` needs `KindMinReader` 9 (the next free number after
`timeReader` 8), written by the gateway in the same call, as the first expiring grant does for 7.
Both new kinds are critical: never `FlagNonCritical`, because a node that skips them would
authorize without a group's grants (more access is not the risk; less is, and fail closed is the
rule: it would still authorize nothing once fenced by the minimum reader).

### G3. Who may write

Every group write is an admin write: the call needs `network.admin` and the entry is signed by
the CA or a delegated admin key, as `GrantRole` is today. No group admin in v1 (open question
Q2): the terminal app proposed `group.admin`, a grant whose resource is a group id, so a
department lead adds people. It is a second delegation path beside the CA's, with its own
escalation checks, so it waits for its own decision.

Step-up under RFC 0050 C2 (a fresh proof of possession from the caller's credential, within
five minutes, where the write raises power): required for a write that gives, and not for one
that takes away.

| Call | Step-up |
|---|---|
| Grant to a group (`GrantRole` naming a group id) | yes |
| Add a member to a group that holds any grant beyond `read` | yes |
| Create, rename a group; add a member to a group that holds only `read` or nothing | no |
| Remove a member, revoke a group grant (`RevokeRole`), delete a group | no (each only reduces access) |

The step-up helper is the one RFC 0050 C2 adds; this RFC adds no second freshness rule. If C2 is
not built when this is, group grants and member adds to a granting group are admin-only with
the cached session, and the table above is a build item behind C2.

### G4. How `Authorize` evaluates person and group grants

Union, no deny, and the reasons:

1. Every rule in force is monotone: a grant adds bits and nothing subtracts. `Grants.tla`'s
   invariants (a credential holds what the log gives it, no more; revoke ends it) rest on that.
   A deny needs an order (deny over allow, most specific first) and then a new invariant and
   explanations for "why was this refused" across two principal kinds.
2. Revoking a person already stops everything, and removing someone from a group stops what
   the group gave. A person who must lose one thing is removed from the group that gives it.
3. The hot path stays one read of precomputed bits. With deny, a call would need the group
   table at call time or a second pass.

The effective roles of a person are the union of: their own network-wide roles; the
network-wide roles of every live group they are a live member of; and, for the scoped list,
every scope of those groups merged by glob. Expiry is judged per grant at call time, as now
(`rolesAt`); a group's expiring grant sets `timed` on every member's principal.

Cost sits at apply, not at call: the snapshot is built once per entry, copy on write. A
member add or remove rebuilds that one person's union; a group grant or ungrant rebuilds the
union of every member (at most the member limit, G5). `Authorize` still reads `g.Roles` and
`g.Scoped` and takes no lock and no allocation on an allowed call. The refusal text names the
missing grant, and the call log records the grant relied on; for a grant that came from a
group it records `group:<id>` after the grant name so an admin can see why a call passed. A
group member's refusal does not leak the group list.

### G5. Limits

Fixed at apply, so every node refuses the same entry (a limit read from settings would make
nodes disagree).

| Limit | Value | Why |
|---|---|---|
| groups per network | 256 live | a department list, not a directory; keeps the snapshot copy small |
| members per group | 1,024 | bounds the rebuild of one group grant |
| groups per person | 32 | bounds a person's union |
| grants per group | 32 | as the grants per person today |
| name | 64 bytes of valid UTF-8, no control characters | the existing display-name check |

A bigger company needs a new RFC (nested groups or an external directory), not a bigger number.

### G6. Revoke latency

A removal is a log entry: it commits through the authority group (Raft), replicates to every
node, and a node applies it before its next call reads the snapshot. So the latency of
"removed from a group" is that of "revoke a person" today: the commit plus replication to the
node that serves the call, and no session cache sits in between (a session does not hold roles;
`authorize` reads the snapshot on each call, and `Reauthorize` re-reads it for a stream that is
open). A node cut off from the authority keeps the old union until it hears the entry, and
follows the network's outage policy (`fail_closed`, the default, stops serving remote calls
once the lease is gone). The build PR measures commit to first refusal on a three-node network
and reports it; this RFC states no number because none was measured.

### G7. What `ListPersons` and `GetPerson` return

- `Person.grants` stays the person's own grants, unchanged, so no client breaks.
- New `Person.group_ids` (repeated string): the live groups the person is in.
- New `Person.effective_grants` (repeated `Grant`): the own and the group grants that apply
  now, each with a new `Grant.via_group_id` (empty for the person's own). The terminal app
  shows "Reads everything (from Engineering)" from it, so it never merges grants itself.
- New `ListPersonsRequest.group_id`: only the people in that group (admin).
- Groups: `CreateGroup`, `ListGroups`, `GetGroup`, `RenameGroup`, `DeleteGroup`,
  `AddGroupMember`, `RemoveGroupMember`, each a rpc with its `need` option (RFC 0047 P3) and a
  generated MCP tool and route. Writes need `network.admin`. `ListGroups` and `GetGroup`: an
  admin sees all; a member sees only the groups they are in (the session need and the own-person
  check). Group grants are read with `GetGroup`; they are written with `GrantRole` and
  `RevokeRole` (same call, a group id in `principal_id`), so the grant list stays one table.
- Audit lines: `group.create`, `group.rename`, `group.delete`, `group.member.add`,
  `group.member.remove`, and `role.grant` or `role.revoke` with the group id as target; ids
  only. A person's name is never in them (see the names RFC).

### G8. TLA+ impact

A protocol change changes its spec in the same PR (AGENTS.md, RFC 0036). Which spec: `Grants.tla`,
the one that models `KindGrant`, `KindUngrant`, `KindJoin`, `KindRevokePerson`, the last-admin
rule and `Authorize` (`atlas/specs/Grants.tla`, nine configs). Not written now. What changes:

- state: `groups` (id to live), `member` (group to set of persons), `ggrants` (group grants as
  the person's grants are modelled: id, bits, glob, expiry);
- actions: `CreateGroup`, `DeleteGroup`, `AddMember`, `RemoveMember`, `GrantToGroup`,
  `UngrantFromGroup`; `RevokePerson` also drops the person from every group;
- `Authorize` reads the union of person and group bits, with expiry;
- invariants: `NoGroupAdmin` (a group never holds the admin bit); `Effective = own union
  live groups' grants` (nothing else adds bits); `RemovalEnds` (after `RemoveMember`, `DeleteGroup`
  or `UngrantFromGroup` commits, the bits that came only through it are gone on every node that
  applied it); `LastAdminUnchanged` (a group never counts toward the last-admin rule); an old
  reader below the minimum authorizes nothing (as `Grants.oldnode.cfg`);
- configs: `Grants.groups.cfg` (the run that must pass), `Grants.groupremove.cfg`,
  `Grants.groupadmin.cfg` (a forged group admin grant, which must fail the check, like
  `Grants.forged.cfg`).

`LogV2.tla` is checked at build: if it lists the entry kinds, it gets the two new ones; if it
says "admissions, revokes and the last-admin rule are left out", it needs nothing. The CI
step is `mise run spec:check` (opt-in, needs Java; `docs/specs.md`).

### G9. Migration for existing networks

Nothing changes for a network that creates no group: its log is unchanged, old nodes keep
authorizing, and no entry is rewritten. Person grants are not converted to groups; an admin
does that by creating a group, adding the people, granting, and ungranting the person
grants. The first `CreateGroup` writes `KindMinReader` 9; every node older than that then
authorizes nothing (fail closed) until upgraded, exactly as with grant expiry at 7. The
gateway refuses the write, with the node names, when it knows a node still reports a lower
reader version, and the admin may force it. A log read by an old tool still verifies: the new
kinds follow the shared layout, so a reader steps over what it cannot read, and the minimum
reader fences authorization.

### G10. Open owner questions

Each is recommended; none is decided.

- Q1. Union with no deny (recommended), or deny wins?
- Q2. A group admin (a lead who adds people to their own department) in v1, or admin only
  (recommended)?
- Q3. Delete a group that still has members: allowed, grants stop at once (recommended; it
  only reduces access), or refused until empty, as the terminal app proposed?
- Q4. The limits in G5 (256, 1,024, 32, 32).
- Q5. May a group give `network.read`? Recommended yes (it is a read grant); `network.admin`
  never.
- Q6. An invite that puts the accepter in a group (`CreateInviteRequest.group_id`) with this
  RFC, or as a follow-up (recommended: follow-up; the invite entry carries role bits only).
- Q7. Is a "Guest" a group with a scoped read grant? Recommended yes; no separate role.

## 2026-12-17: `ahto identity status`, which key each sign-in path uses and whether it works

Asked (issue 1784, first half): one answer, for a person, a script or an agent, to "who does
this machine sign in as, and does it work". The second half, a `purpose` on a credential, needs a
log-entry field (reader version, reader fence, spec check, RFC 0014) and its own design; it is not
decided here.

Found (2026-12-17): `ahto doctor` already builds the report, one line per sign-in path
(`signinDoctor` in `cli/signinpaths.go`: `keyReport`, `localKeyReport`, `keyOf`, `logRevoke` in
`cli/ownerkey.go`), and a container answers it through the hidden `doctor --key-of`. The key lookup
exists in `cli/doctor.go`, `cli/signinpaths.go` and `cli/ownerkey.go` (`explainRefusal` shares
`logRevoke`); `cli/mcpheaders.go` only reads the refusal and holds no lookup of its own.

Decided: one record per path, `pathStatus`, built once by `signinDoctor.statuses()`. `doctor`
prints its `check` part (unchanged, byte for byte) and `ahto identity status` prints the same
lines, or the whole record with `-o json`. It reads this machine's keys and log only: no gateway
call, no request-time path. It exits non-zero when a path is refused. The hidden `doctor --key-of`
stays, so a newer doctor can still ask an older container; `keyReport` gained `revoked_time`.

JSON fields, one object per path (documented in `docs/identity.md#is-my-sign-in-working`):
`name`, `level`, `message` (as `doctor`); `key` with `fingerprint`, `source`, `node_key`, `state`
(`live`, `revoked`, `unknown`, `none`), `revoked_at`, `revoked_time`, `file`; `works` (`true`,
`false`, `null` when it is not known from here); `reason` (`revoked`, `unverified`, `no_key`,
`not_made`, `node_key`, `helper_refused`, `helper_failed`, `unreadable`, `fixed_header`); `fix`.
Fields are only added. Never a key or a token.

Not built yet: the gateway-side reasons (expired, suspended, person removed, identity off,
gateway unreachable) need a call to the gateway as the owner and are a follow-up; the `purpose`
field; folding `--key-of` into `identity status` once no older container is in use.
