---
kind: study
number: 92
title: Names and emails cannot go in the signed log, so they sit beside it
status: proposed
date: 2026-12-12
public: true
summary: "A client asked for people's names and emails; the membership log is signed, replicated and permanent, so personal data there could never be erased; RFC 0014 gains a proposed design for a signed, versioned person directory beside the log that replicates by pull, is erased by a tombstone, and leaves only the opaque person id in the log."
---

# What was asked

A client of the gateway (the terminal app) wants to show people by name and keep an email,
and asked how (its change request C4). PRD 0013, RFC 0047, ADR 0008. The privacy problem comes
first: the log cannot forget.

# What was found

Read on origin/main b19b6b04, 2026-12-12; nothing was run.

- Every log entry is signed and chained to the one before; every node keeps the whole log
  (`src/p2p/logv2.go`). A value written there cannot be removed.
- No human name is in the log today: a join writes none, founding writes the id or the label
  `owner`, `AcceptInvite` checks the display name and drops it (`src/identity/invites.go:183`).
  RFC 0014 decided that names wait for a store that can forget them (names policy, 2026-11-26).
- `Person.display_name` exists and is empty where names are not shared (`identity.proto:612-614`).
- Sessions already live in a per-node file store (`src/identity/store.go`) and persons are
  indexed from the log (`src/identity/persons.go`), so a third store of the same kind is not
  a new kind of thing.
- Audit lines hold person ids only (`identity.proto:1251-1287`).

# What was decided

Proposed, not yet accepted: RFC 0014, "names and emails for people, kept beside the log".
A per-node person directory keyed by the opaque person id, records signed by the person or an
admin and versioned, replicated by pull, read by field rules, erased by a signed tombstone
that keeps no personal field. Rejected: a name or a hash in the log, and crypto-shredding.
Backups: the directory apart from the log, with a retention, and a restore syncs tombstones
before it serves. Open questions Q1 to Q9 are listed there.

# What was built

Documents only: the RFC section and this study. No code, proto or spec was changed.

# What stays unproven

Whether an opaque id with no mapping left is no longer personal data is a legal question and
has not been reviewed. Compaction within a minute and tombstone sync after a long outage are
not measured. No real log was scanned for a stray name; the build does that first.
