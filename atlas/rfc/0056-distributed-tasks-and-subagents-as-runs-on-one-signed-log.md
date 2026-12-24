---
kind: rfc
number: 56
title: Distributed tasks, and subagents as runs on one signed log
status: proposed
date: 2026-12-14
public: false
summary: "A shared task tree syncs between the nodes of a network over the existing task op log, with each entry signed, chained to its author's previous entry, bound to one network and tree, and checked before apply (signature, the signer's right at that time, a bounded clock); tables are a view rebuilt from the log with a reported difference; two entries with one number from one author are kept as proof of a fork. Only trees marked as shared travel. An agent run is tied to its task, a subagent is an ordinary run on its parent's task under caps (depth, running at once, total, cost) and rate limits counted by the gateway, never holds more rights than its parent, returns its result as data from a named run, and runs on the person's own machines or a sandbox (another member's machine only with that person's signed approval). Fifteen numbered steps, one PR each, smallest first; step 1 on 2026-12-15. Implements PRD 0015. Amends PRD 0004, RFC 0020, ADR 0014 (status line) and RFC 0049 phase 2. Owner decisions 2026-12-13. Docs only; no code in this PR."
---

# Distributed tasks, and subagents as runs on one signed log

PRD 0015. ADR 0014 stands. Amends RFC 0020, RFC 0049 phase 2 and PRD 0004 (see "What this amends,
exactly"). Builds on RFC 0014 (membership log, and its 2026-12-14 section on lying writers with
Study 0107), RFC 0030 (dispatch to a peer sandbox), RFC 0047 (grants), RFC 0050 (co-signing) and
RFC 0052 (the phone link). Design only: no code until the owner accepts this document.

## Asked

2026-12-13: the owner approved making ahto's tasks distributed and making subagents visible and
controllable, including starting to show subagents in the terminal app's Inspector now. The owner's
decisions are recorded under "Decided", before any design.

## What exists (read on origin/main at aea73b5e, 2026-12-14)

| Piece | Where | State |
|---|---|---|
| A task is a node; a root task is a project | `proto/ahto/task/v1/task.proto`, RFC 0020 "What a task is" | built |
| Every write is a signed op: `op_id`, `peer_id`, `seq`, `hlc`, `task_id`, `kind`, `body`, `sig` | `proto/ahto/task/v1/task.proto:393-415` | built |
| Op id is sha256 of `peer, seq, hlc, task, kind, body`; it names no network and no previous op | `src/task/store.go:236` | built |
| The node signs the op id when it has a p2p key | `src/task/store.go:290-302` | built |
| Import checks hash and shape only; nothing verifies `sig` | `src/task/export.go:109`, `src/task/store.go:299` (`TODO(chunk 4)`) | gap |
| Import moves the local clock to any well-formed reading | `src/task/export.go:88`, `src/task/ids.go:43` | gap |
| Tables are the ops applied in (hlc, peer_id, seq) order; import is a full apply, about 130 ms for 10,110 ops | ADR 0014, consequences | built |
| One live stream of raw ops with one filter | `src/task/query.go:518`, `src/task/service.go:196` | built, no snapshot, no cursor |
| A run has `task_id` (always empty) | `proto/ahto/agent/v1/agent.proto:551`, `src/agent/runs.go:693` | field only |
| Runs on a peer's sandbox, a per-peer count of runs at once | RFC 0030, `src/agent/dispatch.go:586-601` | built |
| Grants: `tasks.write`, `runs.dispatch` | RFC 0047 P1 | built |
| Co-signing by k of n holders' own signatures on the membership log | RFC 0050, `src/p2p/authority/cosign.go` | step 2 in review |
| The phone link: items to the paired phone, signed answers back, agents table | RFC 0052 | in progress |
| Peers exchanging ops | RFC 0049 phase 2 | written, not built |
| The membership log is checked by every node; a lying writer is a design gap with five fixes | RFC 0014 section of 2026-12-14, Study 0107 | proposed |

Nothing in the task package verifies a signature, orders by author, or moves data between nodes.

## Decided (owner, 2026-12-13)

D1. **Only trees marked as shared sync, with a network.** Private trees stay on the node.

D2. **Nobody can tamper.** A node trusts only entries it verified. The tables are a view rebuilt
from the log and a difference is reported. Each entry links to the hash of the author's previous
entry. Signatures and the signer's right at that time are checked before apply, import included.
Clocks are bounded. Two entries with one number from one author are kept as proof of a fork.

D3. **The six subagent rules** (PRD 0015 lists them; section 4 gives each its
mechanism).

D4. **Recommended answers the owner approved:** last writer wins per field; the phone may start
sandboxed runs with a fresh signed approval and a cost limit, never a terminal-tab run, and can
always stop a run; one namespaced field per app on a task; local steps first, then sync, then a
session for harnesses, then rights by person; authority checkpoints of the task log co-signed k of
n as RFC 0050 does, once sync exists; a run's content readable only by its owner unless shared.

**The rule for everything here (harness-neutral).** A task, a run and an app never branch on a
model or harness name. They carry them as opaque text. Only the harness adapters at the edge
(`src/agent/claude.go`, `src/agent/codex.go`) know a name. A test (step 1) fails the build if the
task, run-record, caps, sync or phone-link code compares a string against a known harness or model
name.

## What this amends, exactly

| Document | What stays | What changes |
|---|---|---|
| PRD 0004 | Goals, "out of scope: a hosted tree" | Chunk 4 ("Merging between peers") is defined by this RFC and applies only to trees marked as shared. One status-log line points here. |
| RFC 0020 | The model, ops, the merge rule, guards | "Merging between peers" and "Continued in RFC 0049" gain a pointer here. The op gains `prev_hash`, `network` and `tree` in what is signed (v2), and a `run` op kind. |
| ADR 0014 | Decisions 1 to 4 unchanged; no decision is reversed | One status-log line: only trees marked as shared travel between peers; what is signed gains network, tree and the author's previous hash. |
| RFC 0049 phase 2 (B1 and "The clock bound") | Lane 1 as signed ops, symmetric cursor sync, idempotent receipt, limits table, the clock bound, B2 warning | (a) The op hash v2 is replaced by the one below (adds tree and previous hash). (b) The order of receipt gains "the signer's right at the op's time" and the fork check. (c) "Tasks first" is narrowed to trees marked as shared. (d) Phase 2 is cut into steps 9 to 12 below. (e) The op's `sig` is checked on import and sync, not only on sync. |

The edits in this PR to those four documents are pointer lines only; the text above lives here.

## Design

### 1. What syncs: a tree marked as shared

A project (root task) carries one field, `shared_with`, empty by default. It holds one network id
when a person with `tasks.write` and the admin grant of that network marks the tree. It is
changed by an ordinary signed op, so the marking is itself in the log, attributed and ordered.

- A node sends a peer only ops whose tree is marked as shared with the network of that peer link
  (RFC 0049's "share list", fixed here to this one rule). A receiver refuses an op for a tree it
  does not know is shared with this network, with the reason `not_shared`.
- **Starting to share.** Existing ops of a tree are v1 ops, which never travel (RFC 0049 B1). At
  the marking, the node writes a baseline: one v2 `create` or `set` op per live task of the tree
  and one per link, with the current values, authored by that node at the marking time. The tree's
  older v1 history stays on the node and is labelled "before sharing". The shared history begins at
  the baseline. No v1 op is rewritten or deleted.
- **Stopping.** Clearing the field stops sending. A peer keeps what it holds: the log is append-only
  and other work was built on it (RFC 0049 "A revoked member"). The docs say so at the toggle.
- **A task cannot move between a shared and a private tree** (or between trees shared with two
  networks): the move is refused with `tree_mismatch`. The person copies instead. This keeps "a
  private tree never reaches a peer" checkable by one test, and keeps `tree` a fixed part of every
  op.
- A node in two networks holds a tree shared with one network at a time (v1).
- Phones receive only what their node's person may see (step 6; rights by person is step 14).

### 2. No tampering

#### 2.1 What an entry is, and what it covers

An entry is today's op plus three signed fields. The new hash, **op hash v3** (RFC 0049 B1 proposed
v2; this replaces that proposal, nothing of v2 shipped):

```
op_id = sha256( "ahto-op-v3" \n network \n tree \n peer \n seq \n prev_hash \n hlc \n task \n kind \n body )
```

- `network`: the id of the network whose log the op belongs to (RFC 0014). An op valid in network A
  fails the hash recomputation in network B.
- `tree`: the id of the root task of the tree at write time. An op is valid in one tree only.
- `prev_hash`: the `op_id` of the same author's previous op in this network and tree set. The
  author is the origin node (`peer_id`); the first op of an author has `prev_hash` empty and
  `seq` 1. The chain is per author across all that author's shared trees, so a dropped or
  reordered entry anywhere breaks the next one.
- The origin node signs `op_id` with its ed25519 key (as `sig` does today). When a signed-in person
  made the change, the person's signature (RFC 0049 "Person signature") covers the same op id.
- v1 ops keep their hash and stay local.

#### 2.2 The checks, in order, before any state change

Extends RFC 0049's order of receipt (steps 1 to 12 there stay; the new ones are marked). Every step
runs for sync, for `Import`, and for rebuilding the view from a file. All happen before
`clock.observe`.

1. Size caps (RFC 0049 limits table).
2. Hash equals id, shape (`checkOp`). A known id is skipped.
3. Network and tree: equal to this network, and the tree is shared with it (`wrong_network`,
   `not_shared`).
4. **Chain (new).** For an author we hold: `seq` is the next number and `prev_hash` is the hash of
   our last op from that author; or the op is a number we already hold with the same hash (skipped);
   or a number we hold with a different hash, which is a **fork** (2.4). A gap (`seq` ahead) is not
   applied; the receiver asks for the missing range (cursor sync) and holds nothing in the
   meantime beyond the size caps.
5. Live admission of the origin and the sending peer (RFC 0049 steps 4 and 5).
6. Origin signature, strict verification (RFC 0049).
7. Person credential live, person signature, strict verification (RFC 0049 steps 7 and 9).
8. **The signer's right at that time (new, in place of "the grant permits" of RFC 0049 step 8).**
   The grant must have been held by the signer (a `tasks.write` for any op other than `comment`,
   which needs `read`; marking a tree as shared needs the admin grant) at the op's clock time, read
   from the membership log at that time, and the credential must be live now (step 5 and 7 stay
   live checks). Both: a later revoke does not void an old op (ops already held stay), and a revoked
   member cannot deliver an op they had not yet delivered (RFC 0049 "A revoked member").
9. The clock bound (2.3).
10. Only then: store, observe, apply.

Checks 4 to 9 are cheap compared with the signature work (see "Hot paths and cost targets"); the
membership log is read once per batch into an immutable snapshot, not per op.

#### 2.3 Clocks are bounded

`p2p.sync.max_clock_skew` (RFC 0049, default 10 minutes) applies to sync and to `Import`: an op
whose hlc is further ahead of the receiver's wall clock than the bound is not stored, not observed
and not applied, and the sender is told `clock_too_far_ahead`. An op may never be older than the
previous op in its author's chain (`clock_before_previous`). Backdating is bounded by the previous
entry's clock and by the live admission check. The local clock reading is taken once per batch.

#### 2.4 A fork is kept as proof

Two entries with the same author and the same `seq` but different `op_id` are a fork. The receiver:

1. keeps both, in a separate `task_forks` table (author, seq, both entries, both signatures, first
   seen, from which peer), without applying the second;
2. stops accepting anything further from that author for that tree and reports the fork, naming the
   author, as an audit event and in the Notifications of the people who can see the tree;
3. does not delete or hide the author's earlier entries (append-only).

Peers compare, on each sync, the last `(seq, hash)` per author (the cursor message of RFC 0049 B1,
extended by one 32-byte hash per entry) so a node shown a different history by two peers finds out
when they meet. This reuses the shape of the `heads` stream proposed for the membership log in the
2026-12-14 section of RFC 0014 (G2), not a second mechanism: one heads message carries both logs'
last hashes. Detection, not prevention: a partition that outlasts a lease finds the fork when it
ends, as that section says.

#### 2.5 The tables are a view, rebuilt and compared

The task tables are not an authority. The node rebuilds the view from the log it verified, on start
and every `tasks.verify_every` (default 1 hour), into scratch tables, compares a per-task row hash
of the scratch result with the live tables, and on a difference reports it (an audit event and a
Notifications item, naming the task ids) and, by default, replaces the live rows with the rebuilt
ones. The rebuild is read-mostly, off the write path, and holds no write lock beyond the final swap.
A hand edit of the database changes one screen on one node, is reported, and is overwritten.

#### 2.6 The tamper table

| Attempt | What stops it | Where | Test (step) |
|---|---|---|---|
| Edit the tables by hand | The view is rebuilt from verified entries; a difference is reported | 2.5 | 3 |
| Change, drop or reorder an old entry in your own log | `prev_hash` chain breaks; peers refuse the branch and report | 2.2 step 4 | 9 |
| Add an entry through the API or an import as someone else | Origin and person signature, and the signer's right at that time, checked on import and sync | 2.2 steps 6 to 8 | 2 |
| Backdate or postdate to win a conflict | Clock bound, not older than the previous entry, live admission | 2.3 | 2 |
| Show two peers two histories | Last `(seq, hash)` per author compared; two hashes for one number are kept as proof | 2.4 | 9 and 10 |
| Replay an entry into another network or tree | `network` and `tree` are inside the signed hash | 2.1 | 9 |
| A revoked member delivers old work | Live admission at receive time | 2.2 step 5 | 10 |

What this cannot do, stated plainly. A member with write rights can always add a new, correctly
signed entry under their own name; that is an edit, attributed to them for good. On your own
machine you can make your own screen show anything. What nobody can do is make another node accept
a change not signed by a member allowed to make it, or remove the record that it happened. The
last gap, a member who holds their own node and key presenting an older state as current to a
newly joining peer, is closed by checkpoints (2.7).

#### 2.7 Authority checkpoints (after sync exists)

Reusing the k of n co-signing of RFC 0050 (distinct holders' own signatures, no group key, not the
distributed key generation, which the owner set aside on 2026-12-12 with the measured 2.3 ms per
partial signature against 27.5 microseconds for a plain one): once a shared tree exists, the
holders co-sign, about once per `tasks.checkpoint_every` (default 1 hour, and on request), a
checkpoint: the network, the tree, and a hash over the sorted last `(author, seq, hash)` vector. A
joining or reconnecting node that holds a checkpoint refuses a peer's history that contradicts it.
One small record per interval per shared tree. The record is an entry on the membership log
(RFC 0050 step 2's co-sign entry shape), which adds one entry kind there; RFC 0050's text is not
changed by this PR and its owner reviews the kind when step 15 comes. Compact group signature: not
now.

### 3. Runs belong to tasks

- `Run.task_id` (`agent.proto:551`) is filled at start: `Run`, `Ask`, `Dispatch` and the local run
  take an optional `task_id` (existing field name) and a `parent_run_id`.
- The **run record** is a plain-string row a host can create and update for a run it hosts (the
  terminal app for a tab): `run_id`, `task_id`, `parent_run_id`, `agent` (a name, opaque), `harness`,
  `model`, `host` (a node or tab label, display only), `state` (starting, working, waiting for a
  person, done, failed, stopped, refused), `cost` (integer micro-dollars, set by the gateway or
  by a host that measured it, source named), `tokens`, `since`, `waiting_on` (a notification id). The
  existing Run table is extended, not a second table; the host writes through the same
  service as the gateway's own runs. `assignee` becomes a person id or an agent name, as plain
  text with a kind (`person` or `agent`).
- **The task shows its runs as a tree**, per run `parent_run_id`, by a read that takes a task id.
- **A run summary is an op.** A new op kind `run` upserts the summary fields above for one
  `run_id` (last writer wins per field, as everywhere), written only by the node that hosts the
  run. It carries no prompt, answer or terminal content. On a shared tree the summary syncs; the run
  record's content stays in the hosting node's run table, readable only by its owner unless shared
  (D4). Summary writes are coalesced: one op per run at most every 5 seconds, cost at most every
  10 seconds or on a 5 percent change, so an active run is not a flood.
- **One namespaced field per app on a task**: a task has `ext.<app>` (a bounded JSON object, 4 KiB),
  merged per field like any other. An app writes only its own namespace (checked from the op's
  author credential's app label; an app name is a label, never a branch). Apps read all.

### 4. Subagents as runs

A subagent is an ordinary run with a `parent_run_id` on the parent's task. It can be on any
harness and any model; ahto never treats it differently for its name.

#### 4.1 The six rules, each with its mechanism

| Rule (D3) | Mechanism |
|---|---|
| 1. No runaway spend | One `admit(task, parent, person, host)` function the gateway calls in every starter (local run, dispatch, sandboxed) before a run starts. Caps per task: depth, running at once per parent and per node, total runs, cost. Counted from the run records the gateway holds; counters in memory, rebuilt at boot from the runs table. At a cap the start is refused with the cap's name (`cap_depth`, `cap_running`, `cap_total`, `cap_cost`), one notification is raised for the person (deduplicated per task and cap), and no code path retries by itself (a test asserts no retry). Cost is the sum of `cost` over the task's runs. |
| 2. Rights never exceed the parent; a denial follows the task | A child run's credential is minted with grants that are the intersection of: its role's grants, its owner's current grants (RFC 0047), and the parent run's effective grants. Effective grants are checked per call at the gateway, so a later revoke of the owner cuts the child. A denial is recorded on the task as an op (`deny`: action pattern, by whom, when). `deny` entries of a task and its ancestors are checked at the gateway before any action of any run of that task, whichever tab or harness asks, and are not removable by a run (only by a person with `tasks.write`, recorded). |
| 3. A result returns as data from a named run | The gateway wraps a child's result as `{run_id, task_id, parent_run_id, agent, state, bytes, truncated, text}` with `text` at most 16 KiB, never as a person's message. Anything it asks the parent to do that needs approval goes through Notifications, not through the result. The parent harness receives the wrapped data on the request path (4.3). |
| 4. Own machines or a sandbox; another member's machine only with that person's signed approval each time | `host` is a node of the starting person, or a sandbox (RFC 0030). Another member's node is refused unless an approval item (RFC 0052 item, signed answer) from that member names the task, the parent run, the requester, the host, a cost limit and an expiry, is signed fresh, and is single use. The approval is recorded as a `run` op field (`approved_by`). Never queued offline. |
| 5. The task shows every run as one tree | Section 3. A start that bypasses the run record is a refused start. |
| 6. Configurable rate limits | RFC 0049 A5's one limiter, extended with three scopes: per person, per task, per network. Starts per minute and per hour. Defaults (low, a setting under `agents.limits`, raising one is a recorded setting change): per person 6 a minute and 60 an hour, per task 20 an hour, per network 120 an hour. Sandbox outbound network use has its own limit in RFC 0030's settings. |

Starting defaults for the caps (a proposal for the owner to set; the terminal app's code suggested
the first three): depth 1 (a subagent starts no subagent), 4 running per parent, 8 per node, total 20
per task, prompt 8 KiB, result 16 KiB, 10 minutes per subagent, cost cap per task set by the owner
(see open point 2).

**Distributed counting, said honestly.** A cap is enforced by the node that starts the run, from the
run summaries it holds. Two nodes offline from each other can each start within the cap, so a
task's total and cost can exceed the cap by at most one cap per extra node until they sync. When
they sync, an over-cap is shown on the task and further starts are refused on every node. Depth and
running-at-once per parent are exact, because a parent's children start where the parent runs.

#### 4.2 The three levels, with the terminal app's corrections

| Level | What a person gets | How | Terminal-app size |
|---|---|---|---|
| 1. See | A tree under each tab: every subagent with type, model, tokens, cost, duration, tool calls, state; its tool calls pass the parent's rules and the row says so | Cost comes from the terminal app's model gateway, which sees every request of the tab, subagents included, with model and usage (no agent id, so attribution is by time window). Starts and stops are paired by `agent_id`, not first-in first-out as today. The run record of section 3 is written by the host. | about 250 lines; the cost rows first |
| 2. Tune | Rules on a subagent start: set or cap the model per agent type, swap the type, trim the prompt, hold it, refuse over a cap; the row shows from and to | The deny and rewrite the host already applies to tool calls, plus one new rule field that reads the subagent call's own input (no such field exists today). Claude only: another harness has no equivalent call | about 400 lines |
| 3. Replace | The harness's own subagents switched off for a tab type; ours start in a real tab or a sandbox, on any harness | Starts inside the terminal app go through its existing request path (a blocking request from the tab, raised in Notifications, approved by the person, size-capped answer). The gateway holds the counts and refuses, and is the only place that can refuse an agent started outside the terminal app. Opening the tab needs one new entry point in that app | not sized |

Corrections from the terminal app's two reads, kept: nothing outside the app can open a tab today,
so "the gateway opens a tab" needs new code either way; its tool server cannot deliver a result
later, so the answer returns on the request path, not as a deferred tool result; cost is better
counted where requests pass than from the harness's own totals; the denial that follows the task
must be kept by the gateway, because that app covers one harness fully, another for refusals only,
and a plain command not at all; the floor is a per-pane overlay built from the parent's rules, with
the parent's deny rules not removable.

The terminal-app steps (T1 to T3 below) are in that app's repository. The owner chose to start
showing subagents in its Inspector now: T1 and T2 run in parallel with ahto steps 1 to 5 and do not
wait for them, because they write the run record only once step 1 exists.

#### 4.3 A start and a result, in order

```mermaid
sequenceDiagram
  participant P as Parent run (any harness)
  participant T as Host (terminal app)
  participant G as Gateway
  participant S as Child run (own tab or sandbox)
  participant N as Notifications
  P->>T: request: start a child (task, prompt up to 8 KiB, type)
  T->>G: admit(task, parent, person, host)
  alt over a cap or a rate limit
    G-->>T: refused: cap_depth / cap_running / cap_total / cap_cost / rate
    G->>N: one notification, no retry
    T-->>P: refused (reason as data)
  else another member's machine
    G->>N: approval item to that member, signed answer, single use
    N-->>G: signed approval
  end
  G->>G: mint child credential, grants = parent's ∩ owner's ∩ role's
  G->>S: start; run record + parent_run_id written
  S->>G: events, cost (counted at the gateway)
  S-->>G: result
  G-->>T: {run_id, task_id, state, text up to 16 KiB} as data
  T-->>P: reply on the request path, marked as data from a named run
```

#### 4.4 Honest limits

- The hard stop on spend exists only where requests pass a model gateway: once a task is over its
  cost cap, further requests are refused, and a reply already streaming finishes. A tab that does not
  route through it is held only by the caps on count and depth. So "runaway spend cannot happen"
  means agent tabs run with that routing on (open point 3).
- Isolation on one Mac is partial. A child gets a clean environment and can get its own working
  copy of the repository; it still shares the user account, the keychain, the SSH agent and local
  services. Real isolation is a sandbox on another machine.
- Rules are per tab type today and not inherited, so a looser child is possible until the floor is
  built as an overlay (T3).
- Not known until measured: whether the harness sends hook events for background subagents, whether
  subagent lines reach the parent's transcript, and whether a separate config folder keeps the
  sign-in. One measurement (open point 1) settles the first two.
- The harness documents no per-subagent dollar budget; a per-run budget flag exists for headless
  runs only. The caps here do not depend on either.

### 5. The phone

- Same contract and same task calls over the existing phone link (RFC 0052), acting as its person;
  the phone never branches on a model or harness name (it receives the run summary as text).
- **Starting a run from the phone**: only a sandboxed run, with a fresh signed approval naming the
  task, the cost limit and the host, never queued offline. Never a run in a terminal tab on a Mac:
  such runs start at the Mac. The phone can always stop a run (a fresh signed stop, no cost gate).
- Offline: new task, comment, field edit and reorder queue and merge later (each is a signed op);
  answering or approving, assigning to an agent, starting or stopping a run, and deleting a task are
  never queued. A delete is a tombstone and online and admin only, as today.
- Never from a phone: terminal input, admit or remove, key changes, secrets, another person's private
  tasks, bulk delete.

### 6. One contract for every app

Snapshot first, then only deltas. Filters are applied at the gateway: mine, next, subtree, by run.
A resume cursor (the node's per-author sequence vector, so a reconnect resumes), and a cheap
"changed since" call (one integer compare against the node's change counter) for hosts on a tight
idle budget (the terminal app: one call a minute). The existing `WatchTasks` (`query.go:518`)
becomes the delta part; the snapshot is a paged `ListTasks` at a counter value. Identical on gRPC,
REST, MCP, the CLI and the phone link (API parity); each app keeps its own views as filters on this
one stream.

### 7. Sessions for other harnesses and the ask call

A session for a harness that takes only a fixed header or an environment value: short-lived (minutes),
bound to one run id and one task id, refreshed by the gateway that starts the run, never a long-lived
key, and no agent creates or stores one. It reuses the agent credential of ADR 0062 (the signed-in MCP
connection for Claude Code) and extends it to a fixed-value form; it is not a new credential type.
One `ask` call: the question becomes a Notifications item naming task and run; the task shows
"waiting for a person" and a pointer to it; whoever answers first settles it; the answer on the
phone is signed. No second answer surface on tasks.

### 8. Rights by person

A phone or a second Mac sees and changes what its person may, from the membership log's grants
(RFC 0047), not per device. This section only states the invariant: effective rights of an agent are
capped by its owner's rights and by its parent run's. The roles document must agree: an agent's
rights are capped by its owner's. Per-tree read and write rights are step 14.

## Hot paths and cost targets

The owner's rule: name the hot paths, benchmark against main with the existing benchmarks, count
allocations, and avoid copies. No benchmark for the task write, apply or import paths exists in
`src/task` today (read 2026-12-14); step 2 adds the minimum, in that package, and each later step
reruns it, so "before" is always main.

| Hot path | Touched by step | Cost target | Zero-copy notes |
|---|---|---|---|
| Local task write (`newOp`, `src/task/store.go:290`) | 9 | at most 5% ns/op over main; 0 extra allocs; no extra query (the previous hash is held in memory per author) | the previous hash is already in hand from the last write; the signed bytes are hashed once |
| Verify and apply a received op, per batch of 500 | 2, 9, 10 | at most 60 microseconds an op all-in; at least 10,000 ops/s sustained on one core; allocations only for the decoded op, none for the checks | verify against the received bytes, no decode-then-re-encode; the membership snapshot is one immutable value per batch, no per-op read; the clock is read once per batch |
| Import of a file (10,110 ops, about 130 ms today) | 2 | under 450 ms with signature checks | one pass; the signature check dominates (a plain verify measured 27.5 microseconds, RFC 0050) |
| Snapshot and delta stream per subscriber | 5 | 0 allocs per op per subscriber beyond the channel send; an op is encoded once and shared by all subscribers; the filter is compiled once per subscription and costs O(1) per op | slice the encoded op, no per-subscriber copy |
| "Changed since" | 5 | one integer compare, no query, no allocation | |
| Run admission `admit` | 7 | under 1 microsecond, 0 allocs; no store read on a start (counters in memory, rebuilt at boot) | counters keyed by interned task id |
| Rate limiter | 7 | RFC 0049 A5's one limiter reused; one token-bucket step per scope, no new lock | |
| Run summary ops | 1 | at most one op per run every 5 s; cost at most every 10 s or 5 percent | coalesced before signing |
| View rebuild and compare | 3 | off the write path; at most one rebuild at a time; under 2 s per 10,000 ops; memory bounded to one row hash per task | streaming apply into scratch tables |
| Fork heads exchange | 9, 10 | 2 frames per peer pair per 5 s, no signature check and no allocation on the match path | one 32-byte hash per author compared in place |
| Phone link task frames | 6 | reuse RFC 0052's frame limits and rates; page of at most 200 tasks | |

Every step's PR carries, in `## Proof`: ns/op, B/op and allocs/op before and after on the benchmark
named for it, throughput where it applies, pprof heap (inuse and alloc) and CPU top entries, goroutine
count and RSS where there are long-lived objects, and for network code a soak under `-race`.

## Steps, one PR each, smallest first

Each step is its own PR, behind a setting that is off by default where it changes behaviour, with
its tests named. **Step 1 lands on 2026-12-15.** The next steps start when their predecessor is
merged and the owner has accepted this document; no other dates are promised.

| # | Step | Hot path | Benchmark | Soak or flood |
|---|---|---|---|---|
| 1 | **Runs tied to tasks.** `task_id` and `parent_run_id` accepted by `Run`, `Ask`, `Dispatch`; the run record fields of section 3 (plain strings, host-writable); `assignee` person or agent; the run summary read; the harness-neutral test | run start; summary coalescing | run start before/after | none (no network) |
| 2 | **Import verifies.** Signature, the signer's right at that time, the clock bound, shape, for `Import` and file rebuild; refuses with plain reasons; the minimum task write, apply and import benchmarks | import, apply | import 10,110 ops: under 450 ms | none |
| 3 | **View check.** Rebuild into scratch, compare row hashes, report the difference, replace on mismatch; `tasks.verify_every` | view rebuild | rebuild per 10,000 ops | goroutines and heap flat across 1,000 rebuilds |
| 4 | **App namespaces.** `ext.<app>` field per task, writer check | task write | write | none |
| 5 | **Snapshot, deltas, filters, resume cursor, "changed since".** | stream, changed-since | per-subscriber allocs; 1,000 subscribers | slow-subscriber and reconnect flood, `-race` |
| 6 | **Tasks over the phone link.** Mine, next, task detail, comments, a task's runs; the offline table of section 5 | frames | 200-task page to 16 phones | slow phone, redial, flood |
| 7 | **Caps and rate limits.** `admit` in every starter, the four caps, three rate scopes, one deduplicated notification, no retry; folds `hold` (`src/agent/dispatch.go:586`) into it | admit | admit | a flood of starts, goroutines back to baseline |
| 8 | **Rights floor and results as data.** Child credential is the intersection; `deny` op and gateway check; result wrapper of 16 KiB | result wrap; deny check | deny lookup | none |
| 9 | **The chain.** Op hash v3 (network, tree, `prev_hash`), the `task_forks` table, the fork rule, forbidden reuse of v1 ids on the wire; TLA+ model extended in `atlas/specs` | newOp; chain check | write before/after | forged, reordered and replayed ops |
| 10 | **Sync, shared trees only** (RFC 0049 phase 2): the `shared_with` marking and baseline, the transport and cursor, all checks of 2.2, the heads exchange | verify and apply | batch of 500 ops | duplicated, reordered and dropped delivery; a forking peer; a flood past the limits; a crash between "applied" and "recorded"; `-race`; goroutines back to baseline, flat heap after GC |
| 11 | **Run summaries on shared trees.** The `run` op kind syncs; the tree of runs across nodes; the distributed-count honesty line in the product text | summary ops | summary flood | as 10 |
| 12 | **Another member's machine, and a phone-started sandbox run.** The signed single-use approval item (RFC 0052) with task, parent, host, cost limit and expiry; the phone start and always-available stop | approval check | none | replayed and expired approvals |
| 13 | **A session for harnesses, and the ask call.** The fixed-value session (extends ADR 0062), the one ask call, the notification pointer | session mint | mint | session refresh flood |
| 14 | **Rights by person.** Per-tree read and write by person; the phone's never-list enforced | authorize | authorize | none |
| 15 | **Authority checkpoints.** k of n co-signed checkpoint per shared tree (RFC 0050's scheme); a joining node refuses a history that contradicts one | checkpoint verify | verify | one holder offline, one wrong |

**Step 1 status (2026-12-14): built in a draft PR, not merged.** Behind `agents.task_runs` (off by
default). Built: `task_id`, `parent_run_id`, `harness` and `host` on `RunRequest` and `AskRequest`
(so `Dispatch`, which carries a `RunRequest`, takes them); the run table (`runs`) gains
`parent_run_id`, `harness`, `host`, `waiting_on` (plain strings, migration 00020), and `Run` reads
them back; an unknown task, an unknown parent run, or a parent on another task is refused with a
plain reason (`task_not_found`, `parent_run_not_found`, `parent_run_other_task`); a child with no
`task_id` takes its parent's; the run summary read is `ListRuns` with `task_id` (the task's runs)
or `parent_run_id` (one run's children), the existing read, not a second one; a task's
`assignee_kind` is read from its assignee text (`agent:` prefix means agent, else person), so no op
or column changes; `TestHarnessNeutral` scans the task and run-table code for a comparison against a
harness or model name. Decided while building: the cost field stays the existing `cost_usd` (a
second micro-dollar field would duplicate it; the unit changes with step 11's op), and a peer that
takes a dispatched run records the caller's labels without checking the caller's task. Left for
later steps: the host-write rpc for the run record (`state`, `waiting_on`, `cost` writes by a
terminal tab) and the `run` op with its 5 s and 10 s coalescing, which need the signed log of steps
9 to 11; `waiting_on` is stored and read but nothing writes it yet.

Terminal-app steps, in that app's repository, not PRs here (sizes are that app's):

| # | Step | Size |
|---|---|---|
| T1 | Read the subagent transcript path and the Agent result's usage; subagent cost from its model gateway's rows; show tokens and cost on each subagent | about 250 lines with T2 |
| T2 | Pair starts and stops by `agent_id`, link to the Agent call; a tree under each tab; the host writes the run record once step 1 exists | |
| T3 | A rule field that reads the subagent call's input (level 2), then the request-path start and the per-pane floor (level 3) | about 400 lines for level 2 |

Order of risk: steps 1 to 4 do not touch the wire; 5 and 6 add read paths; 7 and 8 limit what runs;
9 changes what is signed; 10 is the first step that moves data between nodes and does not land before
2, 3 and 9 are merged.

## Tests promised

- The tamper table's seven rows each with a test that fails without the check and passes with it.
- No private tree: a test lists every op that crosses the link with one shared and two private trees.
- Harness neutrality: a source scan test.
- Caps: refused at depth, running, total and cost, with the named reason; no retry; one notification.
- Rights: a child cannot be granted what its parent lacks; a revoke of the owner cuts the child at
  its next call; a denial recorded in one run refuses the same action in another run of that task.
- Result: 16 KiB cut with `truncated`; a result is never delivered as a person message.
- Network: soak and flood as in step 10; the TLA+ model checks at-most-once apply, convergence of two
  or three peers, and that a fork is never applied.
- The security read of this document and of steps 2, 9, 10, 12 and 13 before they merge.

## Risks and what stays unsolved

- Two people editing one field while apart: the older edit is dropped from the task and kept in
  history. That may surprise people on a shared task (D4 keeps the rule).
- A fork is detected, not prevented (2.4); a member with write rights can add a correctly signed
  entry (2.6).
- Per-task caps are exact only per node until sync (4.1).
- "At that time" needs the membership log to answer "which grants did this credential hold at time
  T". The log is ordered with times on its entries; step 2 begins by checking that the lookup is a
  cheap read and, if not, adds an index built at load, and reports the cost in its Proof.
- A session for harnesses that take only a fixed value is delicate (section 7): short-lived, bound
  to one run, never stored by an agent.
- Cost counts are client-side estimates where a host reports them; the gateway's own count is the
  authority where requests pass it.

## Duplicates and reuse (owner rule)

Reused, not rebuilt: the task op log and `checkOp` (`src/task/export.go:109`), `clock`
(`src/task/ids.go`), `WatchTasks`, the Run table and `Run.task_id`, `AgentService.Dispatch` (RFC 0030),
the agent credential (ADR 0062), the membership log and its grants (RFC 0014, 0047), the one limiter of
RFC 0049 A5, the `heads` stream proposed in RFC 0014's 2026-12-14 section, the co-sign scheme of RFC 0050,
the phone link frames and items (RFC 0052), Notifications.

Duplicates found, to fold in the steps named: the per-peer running count `hold`
(`src/agent/dispatch.go:586-601`) and any other running count of the local and sandboxed starters
become one `admit` (step 7); the op's "network not in the hash" proposal of RFC 0049 B1 (v2) is
replaced, not kept beside v3 (step 9); the share list of RFC 0049 and the `shared_with` field are one
rule (step 10).

Amended 2026-12-16 (RFC 0062): that one rule is `p2p.Shares`, which now also holds the node-local
`never_share` list. `Allows` refuses a listed repository before any share entry, and every path that
lets data out of the node asks it: the member read, the dispatched run, a bundle publish, a scoped
grant and a remote admin (through `Barred`), and step 10's `shared_with` check and the peer fetch
must too. A tree whose repositories include a listed one is not shared, whatever `shared_with`
says.

## Open points for the owner, each with a recommendation

1. **A small measurement of how Claude Code reports background subagents** (one real tab, one prompt
   that starts a subagent, a read of the hook events and files written; spends a few tokens, needs
   a real sign-in under a temporary home). Recommendation: yes, once, before T3 and before the level 2
   design is fixed; it does not block steps 1 to 8.
2. **Starting caps.** Recommendation: depth 1, 4 running per parent, 8 per node, 20 total per task,
   prompt 8 KiB, result 16 KiB, 10 minutes each; for cost, the terminal app's code has no cap today, so
   ask the person at 2 dollars per task and refuse at 5 until the owner sets the number. Rate limits as
   in 4.1.
3. **Do agent tabs route through the terminal app's model gateway by default?** Recommendation: yes,
   because the hard stop on spend exists only there; a tab that opts out shows "count and depth caps
   only" on its row.
4. **A task cannot move between a shared and a private tree** (section 1). Recommendation: keep it
   (refuse, copy instead) for v1.
5. **The checkpoint as a new kind on the membership log** (2.7). Recommendation: yes, as RFC 0050
   already records approvals there; settled in step 15's review with RFC 0050's owner.

## A role with one holder, a lease and a handoff log (2026-12-18, issue #1797)

Asked (owner, 2026-12-18, issue #1797): a long-running agent session that holds a role, such as
the lead of a project, keeps its state in a scratch file that a reboot wipes, and nothing stops
two sessions holding the role at once. ahto holds it instead: a named role per project with at
most one holder, a lease the holder renews, and an append-only log of short state lines that the
next holder reads on start. It is readable and writable through MCP and the CLI, and it travels
with the tasks.

### What was found (read on origin/main at 7fc21d95, 2026-12-18)

- No lease exists in the task or run code. The authority lease in `src/identity` is a voter's
  seat in a network and the `hold` count in `src/agent/dispatch.go` counts runs per peer;
  neither is a holder with an expiry, so none is reused. `src/runs/reconcile.go` "claimed" runs
  are a table read, not a claim.
- Comments are ops that change no row (`apply` returns at `comment`), they export, import and
  sync with every op, and `ListHistory` and `WatchTasks` already read them. A role's events are
  that op, not a new kind: `task_ops.kind` has a CHECK constraint, and DuckDB cannot change it
  without copying the log.
- The `.ahto/tasks/ops.jsonl` copy of issue #1793 is not built yet. It writes the ops "from the
  same place every op is applied", so the role's ops are in it without a line of code here; its
  `tasks.md` view lists task rows only and will not show roles until it is told to.
- Ahto Term built its side on 2026-12-18 (its RFC 0026 S1 to S3, commit a321c14): a journal in
  the artifacts' op shape, a fold, and a lease with holder, epoch, hop and a 120 second expiry.
  Its own record says it is shaped for this section, so the copy between them needs no
  conversion.

### Decided

1. **A role is task-like, not a task.** Its id is `<project>/<name>` in the place of a task id
   (Term's `term/lead` is the same string; neither part may hold a slash, so it never meets a
   task's id). No row of `tasks` stands for it, so no work list, rollup, plan or chain counts a
   role. `project` is the caller's own string, a root task's id or a folder or project name,
   and must be the same each time.
2. **Its events are comment ops** with a `role` object in the body, in the one op log. Nothing
   new is signed, hashed or exported: the op id, the hlc, `peer_id`, `seq` and `sig` are the
   task ops'. `checkOp` checks a role event on import (its event, its session, its note kind).
3. **The lease is one row of `schema_info` per role**, `role:<id>`: holder, epoch, last seen,
   a count of log lines and the hash of the lease token. It is written in the same transaction as the op that changes it, and
   a renewal writes only the row. Renewals are not ops: at one every 30 seconds they would be
   2,880 ops a day for each role, all noise to sync. The row is a cache of the ops where it can
   be (holder, epoch) and the only record where it cannot (the last renewal); with no row, the
   ops give the holder and epoch and the last op's time is the last seen. After an import a row
   stays when its epoch is the fold's or later, with the token hash it holds, and is dropped
   when the imported ops moved the role past it.
4. **A lease token, not a label, makes the holder.** `session` is a label for people. A claim
   (and a takeover) that takes the role mints a random 32-byte token (`crypto/rand`, 64 hex
   characters) and returns it in its own response and nowhere else. The node keeps only its
   SHA-256 in the lease row; the token is in no op (ops export and sync), history, watch, export,
   log line, refusal text or later answer, and the hashes are compared with
   `crypto/subtle.ConstantTimeCompare`. A renewal (a claim by the holder), a note and a release
   need the token and the epoch the claim returned (`role.lease.epoch`): without the token, or with a
   wrong one, they are refused (`role_not_holder`), whatever the session label says; the epoch is
   required, and 0 or a wrong one is refused (`role_stale`). A claim by another session while the lease is live is refused
   (`role_held`). The Go and MCP callers keep the token as a secret. `ahto task role claim` writes
   it, with its epoch, to a file only its owner can read (mode 0600, a file named by a hash under
   the state folder, `role-tokens/`) and prints the path, never the token; renew, note and release read that file or
   take `--token` (the epoch is then `--epoch` or read with `GetRole`). A lost token means waiting for the lease to lapse (120 s) or an owner's
   takeover.

### The record

| Field | Meaning | Term's name |
|---|---|---|
| `role` | `<project>/<name>` | `role.id` |
| `holder` | `session`, `name`, `node`, `pane`, `since` | `holder` |
| `lease.until`, `lease.seen_at` | `seen_at` plus 120 s; the holder's last claim, renewal or note | `lease.until` |
| `lease.epoch` | +1 at every change of holder | `lease.epoch` |
| `hop` | changes of holder after the first, `epoch - 1` | `hop` |
| `live` | the lease has not run out | derived |
| `entries` | the log folded: the latest entry of each kind and key; a `drop` removes a key; `done` closes the `pending` of its key | `entry`, the fold of `state.jsonl` |

An entry has `kind` (objective, decision, done, pending, constraint, note, link, monitor,
worker, drop), `key`, `text`, `why`, `refs` (kind commit, pr, task, ask, artifact, rfc, adr, test
or worktree; at most 8), `state` (ready, doing, blocked, done), `blocked_on` (an approval id, a
task id or a worker session), `task_id`, `by`, `name`, `epoch`, `at` and `op_id`: Term's list.
Term's op kind is the entry kind; here the op kind is fixed (comment), so the entry kind is
`body.role.kind`. Times are timestamps here and seconds in Term's file: that is the one mapping.

### Lease length, renewal and takeover

- **Length.** 120 seconds from the holder's last claim, renewal or note (`RoleLease`).
- **Renewal.** The holder calls `task_claim_role` again with its token (`ahto task role claim`
  reads the token file) at least every 30 seconds (`RoleRenew`); the lease survives three missed beats. A note renews too. A renewal
  answers the holder and the lease only.
- **A second session** is refused while the lease is live: `FAILED_PRECONDITION`, guard
  `role_held`, "held by <name> (session abcd), alive 40s ago".
- **After the lease ran out** a claim takes the role: epoch +1, one `claim` op with `from` (the
  session that lost it) and the reason "lease expired". A holder whose lease ran out and whom
  nobody replaced keeps the role and renews it by its next call.
- **A release** by the holder frees the role at once; the next claim is not a takeover.
- **A forced takeover** is the owner's: `task_take_over_role` needs the admin grant (`NEED_ADMIN`),
  names a reason, and works on a live lease. Its op holds `person` (who made the call at the
  gateway; `local` on this machine with no sign-in), `from`, `by` and the reason. An agent
  credential holds `tasks.write` and cannot do it.
- **Fencing.** A note and a release need the holder's token and the role's epoch (required). Anyone else is refused (`role_not_holder`, `role_stale`) with who holds it, so
  a session that lost the role learns at its next call. The log names the holder as the role has
  it, whatever label the call carried.
- **One authority.** The lease is decided by the node that holds the store the claim reaches.
  Two nodes that claim the same role while apart both succeed; after a sync `GetRole` shows the
  two holders as a conflict (see "Ops that arrive by import or sync") and the first in log order
  holds it. Preventing it needs the authority checkpoint of 2.7 and is not built.

### Ops that arrive by import or sync

The fold applies the rules a live call meets, so an op cannot do by import what a call could not
(`foldRole`): a claim counts only on a free or lapsed lease, with epoch = previous + 1; a takeover
only with epoch = previous + 1; a release and a note only from the holder at its epoch; anything
else is ignored. The time of an op counts no later than now, so a date in the future cannot make
a claim older or stretch a lease. Two different holders at the epoch the role has, from two nodes
that claimed while apart, are a **conflict**: `GetRole` shows it (`conflict`: the epoch and the
sessions, and the summary says CONFLICT) and the first in log order holds the role, not a winner
picked by the clock. Importing keeps this node's lease row, with its token hash, when its epoch
is the fold's or later.

Import refuses the **whole** import when any op, of any kind, is dated more than 5 minutes ahead
of this node's wall clock (not of the log's clock, which an earlier import may already have
moved). The error names the op by its index and id and its date, and nothing is stored, so one
node's ops are never split. The check runs before the node's clock observes the ops, so a
future-dated op cannot carry the node's clock with it. The fold's clamp to now stays as a second
layer. Import is the only entry for ops from another node today; peer sync (steps 9 to 11) must
use the same check. A holder that renews with its token after its lease lapsed, while nobody else
claimed, keeps the role.

### Who may write a role

Claim, note, release and takeover need the `tasks.write` grant for every repository (or admin
for a takeover). A role has no repository, so a caller whose `tasks.write` is scoped to
repositories is refused (`PERMISSION_DENIED`); the server asks the same grant check as the full
view (`MayWriteTask` with no task).

### Who sees a role

A text field (session, name, node, pane, reason, text, why, key, references) holds no control
character, a newline included: a call with one is refused, an imported role event with one is
refused, and the CLI shows a stored one as `?`.

`GetRole` has two views. A caller with `tasks.write` (or admin) sees the role in full. A caller
with only the read grant sees the holder's **name**, the epoch, the lease times, `live` and a
`restricted` mark, and not the session, node, pane, the conflict's sessions or the log entries.
`ListHistory`, `WatchTasks` and `Export` leave role ops out for that caller, because the op body
holds the log and who made a call (`person`); a task id never holds a slash, which is how a role's
op is known. The gateway gives the server the caller's grant from its own context (the same
grant check the task service's writes meet, `MayWriteTask`), never from a request field. With
sign-in off every caller is the owner's own machine and sees everything, as in the rest of the
local API. A scoped `tasks.write` grant gets the restricted view, since a role has no repository.

### What the log may hold

Short lines: at most 400 characters a text or a why, 200 a reference. Every text, why, reference
and holder name goes through `secscan.Redact` before it is written, so a line that holds a
token, a key or a `NAME=secret` pair is stored with `[secret]` in its place and the call says
`masked`. Approval ids, task ids, commits and pull request numbers are not secrets and stay. The
log is for state, not for transcripts: no file contents, no command output, no credentials. The
mask covers what the secret rules recognise; it is not a promise about a value with no name and
no known shape, so an agent is told to write ids and not values.

### Hot paths and cost

The hot path is the holder's heartbeat (a claim by the session that holds the role, every 30
seconds) and its notes. A claim by a session that does not hold it, and a read, run once a
session. Task writes are untouched: `write` gained one boolean test, and the comment `apply` is
unchanged. Measured on an Apple M4 Pro, `go test -bench`, 2,000 iterations, three runs each
(`src/task/role_test.go`; the baseline is `AddComment`, the nearest write that exists without a
role):

| Bench | ns/op | B/op | allocs/op |
|---|---|---|---|
| Nothing (no role call) | 0 | 0 | 0 |
| `RoleRenew` (one transaction, a token hash, no op) | 1.28 to 1.34 ms | 5,950 to 6,010 | 141 |
| `RoleNote` (one op and the row) | 1.68 to 1.76 ms | 9,850 to 9,880 | 214 to 215 |
| `AddCommentBaseline` (one op) | 1.22 to 1.29 ms | 15,210 | 324 |
| `RoleGet100` (fold of 100 lines, the next holder's read) | 0.77 to 0.85 ms | 208,650 | 2,432 |

A renewal is a read and an upsert of one row and a commit: about 1.3 ms each 30 seconds for each
holder, 0.004 percent of a core. The copies left: the fold decodes each body once with
`encoding/json` and reads are not cached; a log of 20,000 lines would read in about 150 ms, extrapolated from the 100-line read and not measured. A
role refuses a 20,001st line (`roleEntriesMax`, rule `role_full`). No claim, takeover or release
resets the count: see "A full role log: a snapshot (proposed)" below.

### Folded

One op log (comments), one shape of op (Term's names), one lease row. `opsOf` now serves both
`Store.ops` and a write's transaction. No second store, table or migration.

### Not built here

- The `tasks.md` view of issue #1793 lists roles (it will, once that copy exists).
- A scoped `tasks.write` grant (a repository glob) is matched on a task's repository; a role has
  none, so only a network-wide grant or admin reaches the role calls in full.
- Peers settling one holder over sync (2.7), and a `ListRoles` call for a client that wants every
  role of a project at once.

## A full role log: a snapshot (proposed)

2026-12-24. Proposed, not built. Built today: only the rule `role_full` for the refusal.
Diagram: art-611d1465a75145eb79f1 (artifacts/diagrams/role-log-full.json)

The problem: a role takes 20,000 lines (`src/task/role.go:52`). The counts only go up, so a full
role is never written again. Wanted: the limit counts lines since the last snapshot, the fold
starts there, the gateway writes the snapshot itself, no line is deleted or rewritten, and keys
`kind-n` go on from the whole count.

### What the code does today

- The fold reads every op of the role in (hlc, peer, seq) order (`role.go:226`, `role.go:243`). A
  release or note counts only from the holder at its epoch, so an op that arrives late with an
  earlier clock can change what counts. Import is the only way ops arrive; peer sync is not built.
- An op is sealed and signed with the node's key (`store.go:318`).
- A released ahto (tag v0.2.12) refuses a `body.role` event it does not know
  (that tag's `role.go:904` to `909`, `export.go:165`), and `Import` then stores nothing of the whole file.
  It accepts and ignores a body field it does not know on a comment.
- A lesson is private by `body.role.kind` (`lesson.go:189`).
- One request is at most 4 MiB (`src/inproc/direct.go:71`, `src/protocol/http.go:34`).

### Recommendation: the snapshot names the lines that have ended

A comment op on the role with `body.role_snapshot` (not `body.role`): a list of pairs, the id of
a note that no longer counts and the id of the line that ended it (superseded, done or dropped),
both of one epoch, so that a missing claim cannot keep one and lose the other.
The fold skips a note listed this way **only when the line that ended it counts in this fold**. A
line that is listed itself counts when its own ending line does. If one ending line does not count, the
fold starts again without any pairs. Every other line is folded as today, so the live entries are what
is left, not a copy.

It is not enough that the ending line is there. Line A, a takeover written on another node, then line B
that replaces A: B is there but does not count, so A is live, and skipping A would lose it.

- **A skipped line keeps its time.** It still moves the role's last sign of life (`Seen`, `NoteAt`) by
  the time of its op, which needs no decoding. Without that the lease would look lapsed earlier, and a
  claim could count that did not before.
- **No words are copied.** Lessons are never listed in a pair: an export without lessons must not show
  how many there were, or their ids. They are always folded.
- **Late and concurrent writes.** A late line is in no list, so it is folded in its place, and what it
  changes is caught by the rule above. Two snapshots add up to the union of their pairs, in any order.
- **Only a node's own snapshots count.** A node knows its own snapshots by its signature. It ignores any
  other and writes its own at the next note that is due. A node with no signing key writes and honours none.
- **The query.** `roleOpsQuery` (`role.go:226`) finds lines by the text `"role":{` and does not find
  `body.role_snapshot`. It must ask for both.
- **Old releases** import it as a plain comment and fold every line: the same entries, slower.
- **Size.** A pair of hex ids is about 135 bytes. At most 10,000 pairs per op (about 1.4 MB);
  more pairs go in a second op, with nothing to assemble.
- **A conflict** (two holders at one epoch) can change which lines count: while the fold reports
  one, it ignores all pairs and folds everything.
- **Who and when.** `NoteRole` writes it, in the same write as the note, once 15,000 lines follow
  the last one; this node signs it like any op. The limit counts lines after the newest snapshot,
  and `role_full` stays as the backstop. Skipped lines still count for keys and totals.
- **Carried** by export, import and a backup (`--include-private`) as any op. The lease row is not
  exported, and the fold rebuilds the counts, as today.

It does not make a log of live lines cheaper: if nothing ends, the list is empty, the limit moves
and each read still grows with the log (about 150 ms at 20,000 lines, extrapolated).

### Alternatives

- Copy the live entries into the snapshot: they may not fit one op, lessons would leak through an
  old node (it sees no `body.role`), and a late line needs a record of what was covered.
- A new `role` event `snapshot`: a v0.2.12 node refuses the whole import.
- Raise or remove the limit: smallest, and reads grow without bound.
- Start a new role: loses the one log a next holder reads.

### Tests the build must pass

- For random logs (drop, done, same key, release, takeover, conflict), the fold with snapshots
  equals the fold without them, in every delivery order and with any one op missing.
- A note from another node with an earlier clock shows after a snapshot.
- A takeover from another node between a line and the line that ended it: the first one is live.
- The lease lapses at the same time with and without the skipped lines.
- A snapshot that this node did not sign is ignored, whichever node it names.
- Two snapshots written apart, imported in both orders, give the same role.
- A caller without the lease token sees no lesson; an export without lessons carries none.
- v0.2.12 imports an export that holds a snapshot and folds the same entries.
- Keys never repeat across a snapshot; 20,001 lines are written with no refusal.
- A benchmark of the read and of `NoteRole` against main (time, bytes, allocations).

### Settled on review (2026-12-24)

1. A node honours only the snapshots it wrote itself, known by its signature.
2. `reconcileRoles` (`role.go:933`) refreshes the row's counts from the fold after an import, never
   downwards, since keys come from them and must not repeat.
3. The export of a full log is larger than one 4 MiB request. It is imported in parts; the limit stays.
4. Live lines get no cap of their own for now. Once snapshots exist, `role_full` advises to end lines
   with done or drop.

`role_full` is `INVALID_ARGUMENT`, where the other role rules are `FAILED_PRECONDITION`. Asked was a code
that no client can take for a bad note. But a client that hands a role over leaves out a line refused as
an invalid argument and goes on, and on any other code it stops and tries again, so the role would never
be released. The rule's name tells the two apart. The code can change once the clients know the rule.

## A role names its parent and lists its child roles (2026-12-19, plan T11)

Asked (owner, 2026-12-19): every agent the terminal app starts, with its workers and subagents,
gets a role record, and the records form one tree, so one read of a role shows what hangs under it
(who holds each child, whether its lease is live, when it last wrote).

Found (origin/main at 4d0af163, 2026-12-19): the role record of 2026-12-18 had no link between roles.
The one parent link in ahto, `runs.parent_run_id` (migration 00020, `src/runs/store.go`), is a
column of the run table checked for existence by its caller only; roles have no table, only ops and
one lease row in `schema_info`.

Decided and built:

- `ClaimRoleRequest.parent` (field 9) is the parent's id, `project/name`. It is stored in the
  claim or takeover op (`body.role.parent`) and in the lease row (`parent`), and folded from the ops
  when the row is absent, so it travels with sync and import like the rest of the log.
- **Re-claim rule: the first parent is kept and never moved.** A claim, takeover or renewal that
  names a different parent than the role has is refused with a clear error; the same parent, or
  none, is accepted. A role with no parent may be given one by a later claim. Moving a role would
  need a log entry and a re-check of every descendant for cycles, and nothing asks for it: a worker
  that must change parents is a new role. This keeps the tree stable under concurrent claims and
  the check for cycles to one walk up at claim time.
- **A parent must exist** (have been claimed once; a released or lapsed parent still exists) **and
  no cycle may form**: the walk up from the parent may not reach the role, and is capped at 64
  levels. Both are `InvalidArgument` with the roles named; nothing is written.
- `Role.parent` (12) is answered for every role. `Role.children` (13) is filled by `GetRole`: per
  child its name, holder name, `live`, lease (epoch, until, seen), `last_note_at` (new in the
  lease row, set when the holder writes a note, not at a renewal) and `depth`. With
  `GetRoleRequest.subtree` (3) it lists every descendant in tree order, siblings by id.
- Children are found by one scan of the lease rows that name a parent (`schema_info`, a few rows),
  never of the op log. A role imported with ops only and no row appears among the children once
  its next claim writes the row.
- A renewal that names a parent on a role that has none sets it, with one `parent` op from the
  holder (the first in log order stays); a different parent than the role has stays refused. A parent
  known only from an imported log (no lease row yet) reads as "does not exist" until it is claimed
  here, as for children.
- A restricted (read-grant) reader gets children with the holder name only, as for the role itself.
- Surfaces: `ahto task role claim|takeover --parent`, `ahto task role show --subtree` (child lines
  under the role), and the MCP/REST tools by the proto.

Duplicate noted, not folded: a role's parent and the run tree's `parent_run_id` are the same idea
(one tree edge) in two stores. They share nothing worth extracting today (the run column is checked by
its caller, the role link is checked in the write), and a role is not a run. If a role is later tied
to its run, the link should be a run id on the role, not a second tree.

Cost: `GetRole` gains one `schema_info` query. Bench `BenchmarkRoleGet100` (0 children) and
`BenchmarkRoleGet100Children20`: see the pull request.

Not built: moving a role to another parent; a `ListRoles` call; names with a slash (Term's
`<project>/<type>/worker/<session>` must be sent as one name without slashes).

## Status log

- 2026-12-14: written from the owner-approved proposal of 2026-12-13 and the terminal app's two read-only
  studies of its code (2026-12-13). Docs only. Pointer lines added to PRD 0004, RFC 0020, ADR 0014
  and RFC 0049.
- 2026-12-18: the role record, its lease and its handoff log (issue #1797): `ClaimRole`,
  `ReleaseRole`, `TakeOverRole`, `NoteRole` and `GetRole`, the `ahto task role` commands and the
  `task_claim_role`, `task_release_role`, `task_take_over_role`, `task_note_role` and
  `task_get_role` MCP tools. See "A role with one holder, a lease and a handoff log".
- 2026-12-19: a role names its parent (`ClaimRole.parent`) and `GetRole` lists its child roles
  (plan T11). See "A role names its parent and lists its child roles".
