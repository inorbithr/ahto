---
kind: adr
number: 14
title: Tasks are native, one store per node, merged per field
status: accepted
date: 2026-11-29
public: false
summary: "ahto's task tree is its own Go model and store, with nothing imported from another tool; each node keeps one store with an optional repository link per task; peers will merge per field by last-writer-wins on (hlc, peer_id), skipping a tree move that would make a cycle; the service ships on the gateway's existing REST, gRPC and MCP surfaces now and on Connect later."
---

## Context

- ahto needs a task tree (projects, epics, tasks) that agents and people both work from, next
  to the lake and its repositories. The design and chunk 1 are in RFC 0020.
- ahto already has a gateway that puts any local gRPC service on REST, gRPC and MCP, a DuckDB
  adapter with goose migrations, and a p2p node with an ed25519 key per node (RFC 0008).
- A task tree is written from several places at once: a person in the UI, agents through MCP,
  and later other peers of the same network. Writes must not be lost and the tree must stay a
  tree.
- Tasks are often about one repository, but a project spans several, and some are about none.

## Decision

1. **Tasks are native, in Go.** The model, the proto (`ahto.task.v1`), the store and the rules
   are ahto's own. Nothing is imported from another tool, and `Import` reads only the format
   `Export` writes (`ahto.task.v1`). A converter from elsewhere, if ever wanted, is a separate
   program that writes that format.
2. **P2P merges per field, last writer wins by (hlc, peer_id), and a tree move that would make a
   cycle is skipped.** Every write is an op with a hybrid logical clock; the tables are the ops
   applied in (hlc, peer_id, seq) order, so a later op on a field wins and two nodes with the
   same ops have the same tree. A move that would put a task under its own subtree on the node
   applying it is skipped there and stays in the log, so the tree stays a tree on every node
   without a coordinator.
3. **One store per node, with an optional repository link.** Each node keeps one DuckDB file
   (`tasks/tasks.duckdb` in ahto's data folder), opened read-write by `ahto serve` only. A task
   may name a repository (`repository_id`); a project may hold tasks of many repositories, or
   none.
4. **Existing surfaces now, Connect later.** The TaskService is a local backend of the gateway,
   so it is on REST, gRPC and MCP from the start, with MCP hints from the proto option
   `(ahto.base.v1.tool)`. Connect comes when the gateway gets it, for every service at once.

## Consequences

- One write is one op, hashed and, with p2p on, signed; the history of every task is complete
  and can be exported, imported and later exchanged between peers.
- Rebuilding the tables from the log is the merge, so import costs a full apply (about 130 ms
  for 10,110 ops). That is fine at the sizes a node holds; a node with far more ops needs an
  incremental apply.
- Last writer wins per field loses the older of two concurrent edits to the same field. The
  history keeps both, so nothing is gone, but the tree shows one.
- Only `ahto serve` writes the file; other commands and a second serve answer UNAVAILABLE.
- A task that names a repository the lake does not have is still a task; the link is
  informational.

## Status log

- 2026-11-29: accepted. Chunk 1 built the store, the service and the guards on one node
  (RFC 0020); the merge rule of decision 2 is applied by the ordered log already and becomes
  peer merging in chunk 4.
