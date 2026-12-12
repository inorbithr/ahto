---
kind: study
number: 93
title: Encrypting kept history so admins and the host cannot read it
status: proposed
date: 2026-12-12
public: true
summary: "The terminal app asked for kept history to be encrypted on the client so that neither an admin nor the gateway host can read it. ahto keeps no per-person transcript on main today; the one store that will (RFC 0053) is unbuilt, so RFC 0053 is extended with a per-person history key wrapped to device keys, session keys for sharing, and a stated list of what stays visible and unprotected. The owner check must be built first."
---

# What was asked

A design for encrypting a person's kept history so that admins and whoever runs the gateway
machine cannot read it (the terminal app's change request C9). Docs only.

# What was found (origin/main, 2026-12-12)

- No per-person session or chat transcript is stored by the gateway today. It keeps runs with
  `StartedBy` (`src/runs/store.go:178`), the node's call journal and session records, and
  ahto's own debug and agent-tap views, which have no owner.
- The store that will hold transcripts is RFC 0053 (with ADR 0079, private to the owner). It is
  proposed and not built: no `InspectService` in `proto/` or `src/`. Its question 5 left
  encryption at rest as a later RFC, and it says the host and root can read the file.
- The ownership check the terminal app asked about has nothing to check yet; it belongs in the
  build of RFC 0053, inside the store, because `Authorize` lets `network.admin` call every rpc
  (`src/identity/authorize.go:179`).

# What was decided

Extend RFC 0053 with an amendment (Amendment 2026-12-12 (C9)) instead of a new RFC: one key
per person wrapped to each device, session keys for sharing, recovery by a secret the person
keeps, search on the client. Build the owner check first; encryption does not replace it.

# What stays unproven

Everything: no code or bench. Passkey PRF support, the Secure Enclave wrapping to a second
device, the metadata leak and the cost numbers are listed in the RFC as to be measured.

# Sources

RFC 0053 and ADR 0079 in this repository; the terminal app's RFC 0011 (read only, 2026-12-12).
