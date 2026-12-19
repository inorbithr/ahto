---
kind: prd
number: 15
title: Tasks and subagents, shared between nodes and seen from every app
status: proposed
date: 2026-12-14
public: false
summary: "Tasks become useful on the phone, in the terminal app and in the web UI, and a task tree that a person marks as shared moves between the nodes of a network with nothing a peer can tamper with. An agent run belongs to a task, a subagent is an ordinary run on its parent's task under hard caps the gateway counts, and the task shows every run as one tree. Built on the existing task op log and the membership log; no second store and no second project type. Owner-approved 2026-12-13; the design is RFC 0056. Docs only."
---

# Tasks and subagents, shared between nodes and seen from every app

Implemented by RFC 0056. Amends PRD 0004 (see "What this amends"). Decision record: ADR 0014
stands, with one added line (below).

## Asked

2026-12-13: the owner approved a proposal to make ahto's tasks distributed and to make agent
subagents visible and controllable, and chose the option that also starts showing subagents in the
terminal app's Inspector now. The owner accepts this document before any code of the new steps.

## Problem

Read from origin/main on 2026-12-14:

- The task tree is one store per node. Every task change is already a signed, hashed, ordered op
  (`proto/ahto/task/v1/task.proto:393`, `src/task/store.go:236`), but the log does not travel: PRD
  0004 chunk 4 and RFC 0049 phase 2 are written, not built.
- Import checks an op's hash and shape but not its signature (`src/task/export.go:109`; the
  `TODO(chunk 4)` at `src/task/store.go:299`), so today one node could write as another.
- A run has a `task_id` field that nothing fills (`proto/ahto/agent/v1/agent.proto:551`). The phone
  reaches no task. The terminal app makes no task call and has no run record to write.
- A subagent lives inside one vendor's harness: it cannot be seen as a unit, capped, routed or
  handed to another model, and a child can hold looser rules than its parent.
- Nothing limits how many runs one task starts, how deep they nest, or what they cost together.

## Users

- A person with a phone, a Mac and a terminal app, who wants Mine, Next and a task's runs on each.
- A team on one network that shares some task trees and keeps others private.
- An agent, on any harness and any model, that reads its task, reports its run, and asks a person.
- The terminal app (Term) and the phone app, each building its own screens on one contract.

## Decided by the owner (2026-12-13)

These are recorded as decided; RFC 0056 says how.

1. **Only trees marked as shared sync.** A task tree marked as shared with a network syncs with that
   network. Private trees stay on the node and no peer, phone or teammate receives them.
2. **Nobody can tamper.** A node trusts only entries it verified itself. The task tables are a view
   rebuilt from the log, and a difference between the view and the log is reported. Each entry links
   to the hash of its author's previous entry. Signatures and the signer's right at that time are
   checked before an entry is applied, import included. Clocks are bounded. Two entries with one
   number from one author are kept as proof of a fork.
3. **Six subagent rules.**
   1. No runaway spend: hard caps per task on depth, runs at once, total runs and cost, counted by
      the gateway. At a cap the start is refused and nothing retries by itself.
   2. A subagent never holds more rights than its parent, and a denial follows the task.
   3. A result returns as data from a named run, size limited.
   4. A subagent runs on the person's own machines or in a sandbox; another member's machine only
      with that person's signed approval each time.
   5. The task shows every run as one tree.
   6. Rate limits are configurable per person, per task and per network, with low defaults.

Approved as recommended with the proposal:

4. Keep last writer wins per field; no visible conflict state.
5. The phone may start runs in a sandbox with a fresh signed approval and a cost limit, never a run
   in a terminal tab on a Mac, and it can always stop a run.
6. One namespaced field per app on a task; apps read each other's, write only their own.
7. Order: the local steps first (runs tied to tasks; snapshot plus deltas with filters and a resume
   cursor; tasks over the phone link), then sync, then a session for harnesses, then rights by
   person.
8. Authority checkpoints of the task log, co-signed k of n as RFC 0050 does (not the distributed key
   generation), once sync exists.
9. A run's content (prompts, answers, terminal output) is readable only by the person who ran it
   unless they share it; the task shows state and cost to everyone who may see the task.

## Rules that hold for everything built here

- **Harness-neutral.** A task, a run and an app never branch on a model or harness name. They carry
  them as opaque text.
- **One log, one store.** Everything rides on the existing task op log (and the membership log for
  who may write). No parallel store, no second project type: a project is still a root task.
- **Honest limits** are stated in the product text, not hidden (RFC 0056, "Honest limits").

## Goals

1. A run is tied to its task, and a host such as the terminal app can create and update the run
   record it hosts.
2. One snapshot-then-deltas contract with filters (mine, next, subtree, by run), a resume cursor and
   a cheap "changed since", the same on gRPC, REST, MCP, the CLI and the phone link.
3. Tasks on the phone over the existing phone link, as that person.
4. A shared tree syncs between the nodes of one network, and a node that refuses a bad entry says why.
5. Subagents as runs: caps, rate limits, a rights floor, results as data, one tree on the task.
6. Any harness can sign in to its task and ask a person, through one call.

## Out of scope

- Importing tasks from another tool (PRD 0004 stands).
- A central hosted tree; a visible conflict state; a model-specific run shape.
- A board on the phone; a run that types into a Mac's terminal started from the phone.
- Lake files between peers (RFC 0049 phase 3) and a group key (the distributed key generation).
- Changing the terminal app's code from this repository: its steps are listed in RFC 0056 and land
  in its own repository.

## What this amends

- **PRD 0004**: its chunk 4 ("Merging between peers") is now defined by RFC 0056 and limited to
  trees marked as shared; its "Out of scope: a hosted tree" stands. One status-log line is added.
- **RFC 0020** ("Merging between peers", and "Continued in RFC 0049"): the merge rule is unchanged;
  what is signed gains a network, a tree and the author's previous hash, and a run summary op kind
  is added. A pointer is added.
- **ADR 0014**: decision 2 stands (last writer wins per field by (hlc, peer_id); a cycle-making move
  is skipped). Decision 3 (one store per node) stands. The status log records that only shared trees
  travel. No new ADR is needed because no decision is reversed.
- **RFC 0049, phase 2**: B1's op hash v2 is replaced by the one in RFC 0056 (adds tree and the
  previous hash); its order of receipt gains the check "right at the op's time"; "Tasks first" is
  narrowed to shared trees; phase 2 is cut into the steps of RFC 0056.

## Success

- A person marks a tree as shared; a second node on the network shows it within one sync round and
  never receives an unmarked tree (a test lists everything that crosses and finds nothing private).
- Every attempt in RFC 0056's tamper table is refused by a test, and the reason is a plain name.
- A task with a subagent at depth 2 is refused when depth 1 is the cap; a fifth run at once is
  refused when four is the cap; the refusal reaches the person once and nothing retries.
- The same 10,110-op import that takes about 130 ms today (ADR 0014) takes under 450 ms with
  signature checks.
- The phone shows a task's runs and their cost and never a prompt or an answer of someone else's run.
- A search of the task, run and sync code finds no comparison against a model or harness name.

## Status log

- 2026-12-14: opened from the owner-approved proposal of 2026-12-13; RFC 0056 written. No code.
