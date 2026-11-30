---
kind: prd
number: 4
title: A task tree in every node
status: accepted
date: 2026-11-29
public: false
summary: "Every ahto node keeps one tree of projects, epics and tasks that people and agents read and write through the gateway's existing surfaces, with rules that refuse a bad write, a version check that refuses a stale one, and a signed op log so peers can merge their trees later."
---

## Asked

2026-11-29: give ahto its own task tree. A project holds epics, epics hold tasks, and tasks nest
to any depth. People and agents must both be able to plan with it, it must be ahto's own Go code
and store, and two nodes must later be able to share one tree without a central server.

## Problem

ahto indexes code, but the work on that code (what to do, in what order, who does it, what proves
it is done) lives somewhere else. An agent working beside ahto has no place to read the plan or to
record what it did, and a plan kept in files breaks in known ways:

- two writers change the same item and one change is lost without a word;
- an item is marked done with no evidence, or done while its children are still open;
- a dependency loop or a move under its own child goes unnoticed;
- the whole plan has to be read to answer one question, such as "what is ready now".

## Users

- People who plan a project in ahto and follow its progress.
- Agents that take the next ready task, record what they did, and attach the evidence.
- Later, peers that run their own node and share a tree.

## Goals

- One tree per node, in a store that only `ahto serve` opens, reachable over REST, gRPC, JSON-RPC
  and MCP through the existing gateway, with no new surface code.
- A write that breaks a state rule (done without evidence, done with open children, doing before
  its dependencies, dropped without a reason) is refused with the rule's name, unless the caller
  gives a `force_reason`, which the op keeps. A dependency loop or a move under its own subtree is
  always refused.
- A write with a stale `expected_version` is refused with the current row, so no change is lost.
- Reads that answer one question in one call: a subtree, the ready tasks, the rollup of a project
  (counts, hours, percent done).
- Every write is an op in an append-only, hashed and signed log, so a later chunk can merge peers.
- Export and import of the tree in ahto's own format.

## Out of scope

- Importing data from any other tool. ahto's import reads only its own export.
- A hosted, central tree. Each node keeps its own.

## Plan

Six chunks, each its own pull request:

1. The store and the `TaskService` on one node.
2. The `ahto task` CLI, export and import, the plan by date and the longest dependency chain.
3. The UI.
4. Merging between peers.
5. Links between tasks and commits.
6. Connect.

The design is RFC 0020 and the decision is ADR 0014.

## Success

- A 10,000-task tree imports, and its whole-tree rollup answers in under 300 ms on a normal build.
- Every state rule has a test that is refused without `force_reason` and passes with it, and the
  two cycle rules have tests that are always refused.
- A stale write answers ABORTED with the current row.
- The task tools appear in the gateway's MCP list with read-only and destructive hints that match
  what they do.

## Status log

- 2026-11-29: opened; chunk 1 built (RFC 0020, "Chunk 1").
- 2026-11-29: chunk 2 built: the plan by date, the longest chain, what is late, and the
  `ahto task` command with export and import (RFC 0020, "Chunk 2").
- 2026-11-30: chunk 3 designed as a board; a hosted prototype shown to the owner, `ui/app` not
  changed yet (RFC 0020, "Chunk 3, first pass").
