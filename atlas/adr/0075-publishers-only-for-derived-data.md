---
kind: adr
number: 75
title: Publishers only for derived data
status: accepted
date: 2026-12-11
public: false
summary: "A gateway accepts derived data (lake files and their manifest) from nodes the network marks as publishers, not from any member. Sampling and re-deriving may be added later. A hash proves a file is the one a manifest names, not that the manifest is true."
---

## Context

- Lake files are derived from git and any gateway can recompute them. Fetching them from a peer
  is an optimisation (RFC 0049, lane 2), never a dependency.
- Files named by SHA-256 under a manifest signed by its producer (RFC 0044) prove integrity: a
  file cannot change without changing its name. They do not prove the manifest is true: a member
  could sign a manifest for data it derived wrongly.
- Signed operations for state people create (lane 1) are different: that state exists nowhere
  else, so any member's signed operation is accepted under the merge rule (ADR 0014).

## Decision

1. A gateway accepts a manifest of derived data only from a node the network marks as a
   publisher. A member that is not a publisher may fetch, not publish.
2. A failed check or a missing publisher is not an error: the gateway crawls from git as it does
   today.
3. Sampling (re-deriving a part and comparing) is a later addition, not part of this decision.
4. This applies to derived data only; it does not change who may send operations on lane 1.

## Alternatives rejected

- Any member may publish: one wrong or hostile member poisons every gateway that fetches.
- Re-derive everything: removes the point of fetching.

## Consequences

- The membership log needs a way to mark a publisher (a role bit or a grant, to be fixed in the
  phase 3 RFC, reading RFC 0047's grants first).
- The phase 3 RFC states how a publisher is marked and revoked; nothing is built for it in
  phases 1 and 2.

## Status log

- 2026-12-11: accepted, with RFC 0049 (decision 11 of its list).
