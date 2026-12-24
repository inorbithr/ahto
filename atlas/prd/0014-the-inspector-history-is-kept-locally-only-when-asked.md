---
kind: prd
number: 14
title: The Inspector history is kept locally, private to its owner, only when asked
status: draft
date: 2026-12-12
public: false
summary: "Private to the member who wrote it. A person who runs a desktop agent Inspector can ask a local ahto to keep its rows and masked bodies, so the past of a conversation survives a restart. Off by default, loopback only, 30 days or 2 GB, forgotten on request, never in ahto's logs."
---

# PRD 0014: The Inspector history is kept locally, private to its owner, only when asked

No existing PRD covers this (searched `atlas/prd` for history, session, agent tap, inspector on
2026-12-12; PRD 0005 is the debugger, PRD 0012 is retried writes). Design: RFC 0053, decision
records ADR 0078 and ADR 0079. Extends RFC 0045 (the agent tap).

## Asked (owner, 2026-12-12)

Keep the Inspector's history in ahto: off by default; rows and masked bodies; 30 days or 2 GB,
whichever first, the oldest conversation dropped first; local only; an ingest API and a read
API; forget one and forget all; never in ahto's own logs.

Added the same day: the history is private to the member who wrote it; each session has an
owner (from the sign-in) and a visibility (private by default); only the owner reads a private
session; sharing is the owner's per-session choice and can be undone; forget is the owner's; no
admin override in version 1.

## Who and what for

- A person with a desktop agent Inspector who wants the past of a conversation back after a
  restart, and one place that knows what every agent session did (handoff, evals, search).
- Anyone who does not turn it on: ahto behaves exactly as before and writes nothing.

## How we tell it is solved

1. With `inspect.enabled` off (the default) no file is created and every inspect call answers
   that history is off.
2. A batch sent twice, in any split, leaves the same store; a part sent in ten sessions is
   stored once.
3. The store never passes 2 GB of live bytes or keeps a conversation older than 30 days.
4. Forget one removes the conversation and the parts only it used; forget all removes the file.
5. A planted canary in a line, a title or a part never appears in ahto's log output.
6. A non-loopback gateway never opens the store.
7. A private session is served only to its owner on every path (rpc, REST, MCP, search,
   exports, backups); another member, an admin and an MCP tool get "not found". A shared
   session is served to the people the owner named until unshared. The capability answer says
   `private_visibility: true` only when this holds.
8. Cost: the numbers in RFC 0053 are met by the benches, with heap profiles and a flat soak.

## Not in this PRD

No admin access to private content (a break-glass path is a later, legally reviewed document),
encryption at rest, a remote ahto (a second document with its own consent text), screen content, encryption at rest.

## Asked again (owner, 2026-12-23)

Keep the history in Parquet, compressed well, for a settable time, on this machine. First slice
(RFC 0053, "Amendment 2026-12-23 (second)"): the store and its service under the name `history`,
`keep_days` and `max_bytes` with the oldest going first and counted. Sealing into Parquet,
search and sharing come later, so points 7 and 8 above are not fully met by this slice.
Diagram: art-251c8fb90e5ced10204f
