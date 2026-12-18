---
kind: study
number: 91
title: Departments as groups of people with grants, the design and what the log already has
status: proposed
date: 2026-12-12
public: true
summary: "The terminal app asks for departments; the membership log has no group, but its grant entries, scoped globs, expiry, reader versions and the grant spec carry most of the design, so RFC 0047 gains a proposed section: two new entry kinds, union with no deny, fixed limits, admin-only writes with step-up where power rises, and a Grants.tla extension."
---

# What was asked

A client of the gateway (the terminal app) asked how people could be managed as groups
(Engineering, Finance, a Guest set) instead of one grant per person. PRD 0013, RFC 0047,
ADR 0008.

# What was found

Read on origin/main b19b6b04, 2026-12-12; nothing was run.

- No group, department or team exists in the log: entry kinds 1 to 26 (`src/p2p/logv2.go:41-66`).
- A person's reach is its own grants only: `KindGrant` with bits, an optional glob and an
  optional expiry; the snapshot holds a union of network-wide bits and a scoped list per
  principal (`src/p2p/snapshot.go:46-57`, `:419-429`).
- `Authorize` reads those from the snapshot with no lock and no allocation on an allowed call
  (`src/identity/authorize.go:41-47`, `:134-158`). That fixes the design: any union of person
  and group grants has to be computed when an entry applies, not at call time.
- Nothing subtracts. `Grants.tla` is built on grants adding bits and an ungrant taking one back.
- A reader version fences old nodes: the first grant with an expiry writes minimum reader 7;
  `timeReader` is 8 (`logv2.go:138`, `:154`). A first group entry can use 9 the same way.
- `Person`, `Grant`, `ListPersons` and `GetPerson` exist (`identity.proto`, `src/identity/persons.go`).
- The terminal app's own proposal (a group kind, a member kind, group grants reusing the grant
  entry, a group admin grant) fits; it did not know the grant spec or the limits.

# What was decided

Proposed, not yet accepted: RFC 0047, "departments, groups of people that hold grants".
Reuse the grant kinds for group grants; add `KindGroup` and `KindGroupMember`; union and no
deny; admin-only writes in v1; step-up under RFC 0050 C2 only for writes that raise power;
limits fixed at apply; `Grants.tla` extended in the build PR. Open questions Q1 to Q7 are
listed there for the owner.

# What was built

Documents only: the RFC section and this study. No code, proto or spec was changed.

# What stays unproven

Commit-to-refusal latency of a group removal is not measured. Whether a client needs a
nested group is not known. The size limits are a recommendation from the shape of the data,
not from a measured network.
