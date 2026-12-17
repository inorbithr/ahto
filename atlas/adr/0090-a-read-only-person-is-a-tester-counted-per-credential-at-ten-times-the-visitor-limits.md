---
kind: adr
number: 90
title: A read-only person is a tester, counted per credential at ten times the visitor limits
status: accepted
date: 2026-12-17
public: true
summary: "protocol.limits.tester (default ten times requests and calls) applies to a signed-in person whose network-wide roles are read and at most network.read, chosen by Options.Tester and counted by credential; a read-only invite lives 30 days by default; query time and query places are not raised."
---

## Context

An outside tester needs a personal credential for the public demo with higher limits than a visitor, which
an admin can revoke (PRD 0017). Limits were per address (RFC 0032), so a tester behind a shared address
shared a visitor's budget. A role for it already exists: `member` is the grant `read`.

## Decision

1. No new role and no new token. A tester is a signed-in person whose live credential holds `read`, at most
   `network.read`, network-wide (`identity.readOnly`). Admin, any write grant and a scoped grant are not.
2. `protocol.Options.Tester(caller)` names that person, `""` for anyone else. The guard asks it once per HTTP
   request, only for a limited client that sent a session, and keeps the answer in the visit, so the request
   limit, the call limit and a WebSocket's calls use it. A visitor with no session pays one nil check.
3. `protocol.limits.tester.requests` and `.calls` default to ten times the client's (200 per second, burst
   2,000), are counted per credential and never per address, and are off when the client's are off.
   `protocol.limits.global` still caps all calls together.
4. An invite whose roles are read-only lives 30 days when no `ttl` is named (every other invite: 7 days;
   the cap is 30). `AddCredential`, which any session may call for itself, is refused to a read-only person, so keys cannot
   be added to multiply the bucket. Revoking the credential or person ends the session, so the next request is limited as a
   visitor and every session call is refused.
5. `lake.limits.query_time` and `query_running` are not raised: they are one shared bound on the host's
   memory, not a per-person rate.

## Alternatives

- A new `tester` grant bit: needs a proto need value, a reader fence and a table row for no new right.
- Counting by address with a higher rate: a tester behind a shared address still shares it, and a visitor
  behind the tester's address would get the higher rate.
- Raising the query places per person: the places are one channel for the host; a per-person share is a
  design of its own (follow-up).

## Consequences

Every read-only member, invited or not, is counted per credential at the tester rate. An invite for the role
`member` now lives 30 days by default, not 7. MQTT calls keep the client rate. A tester's access has no end
date of its own after joining; the admin revokes it.
