---
kind: adr
number: 79
title: Inspector history is private to its owner, with no admin override in version 1
status: proposed
date: 2026-12-12
public: false
summary: "Every Inspector session has an owner (the signed-in person, never a client field) and a visibility, private by default. Only the owner reads a private session, on every path. Sharing is per session, by the owner, and undoable. Admins see that history is on, its size, retention and which sessions were shared, never a private session's content. Parts are stored per owner."
---

## Context

A kept history holds prompts, replies and tool output: code, customer data and secrets no
detector knows. On a shared ahto, "admin may call everything" (RFC 0047) would make every
member's history readable by admins, and a content-addressed pool would tell members what
others hold. The owner decided on 2026-12-12 that history is private to the person who wrote it.

## Decision

1. The owner is the person `Authorize` returns (with identity off, the reserved owner kind
   `local`, behind a token checked on every call, reads included; an empty person is refused with
   identity on). A session is created private; the client cannot set owner or visibility.
2. The store enforces it, not the gateway grant: every method of `src/inspect` takes the acting
   person, and the owner check is in the store, so an admin passes the gateway and still gets
   `NOT_FOUND`. Not-found and not-allowed look the same.
3. Sharing is per session, by the owner: everyone on this ahto, or a list of members; read-only
   for them; undone by unshare. No share-all and no sharing by client type.
4. Sessions are keyed `(owner, id)` and parts `(owner, digest)`: no cross-owner dedupe, no id
   collision, no existence leak.
5. No admin override in v1, no break-glass path. An admin reads `GetInspectStatus` (counts,
   bytes, retention, shared-session metadata). A later break-glass path needs notice to the
   person, an audit record and a legal review first.
6. Never offered on MCP, GraphQL or `Call`, by a code rule and not by config, with one exception
   since 2026-12-23: the read-only MCP tool `history_search` (see the amendment below). No owner's
   data is evicted for another's writes.
7. The capability answer says `private_visibility: true` only while the owner check is live.

## Alternatives rejected

- Admin-only reads (the first draft): makes every member's prompts readable by an admin.
- One shared part pool: smaller, but leaks that another member holds the same text.
- Per-owner files: stronger isolation, but one 256 MiB engine per open file; revisit with
  encryption at rest.
- A role that reads all: the override the owner declined.

## Consequences

- No admin can help a member recover or audit a conversation; the member exports their own.
- Dedupe is per person, so the store is somewhat larger than a shared pool.
- Whoever runs the machine can still read the file; "private" is from other members through
  ahto, and the capability text says so.

## Amendment 2026-12-23: one read-only tool on MCP

Diagram: art-d92adccd02a2779757b2 (artifacts/diagrams/agent-history-store-and-search.json)

The owner asked on 2026-12-23 that agents can search the whole history and learn from it. Decision
6 kept every call of this service off MCP, so it gets one exception, and only this one:

- `history_search` reads. Writing, opening settings, sharing and forgetting stay off MCP, and
  GraphQL and `Call` stay closed for all of it.
- It answers with the caller's own history only. Decisions 1, 2 and 5 hold on it: the store checks
  the owner, and an admin gets nothing of anybody else's.
- It needs the right `history.read`, which the owner gives once, and each search is recorded without
  its words.
- The code rule stays a code rule. The tool is added by name, and a test fails when the catalog
  offers anything else of this service.

RFC 0053, "Amendment 2026-12-23", has the design. Nothing of it is built yet.
