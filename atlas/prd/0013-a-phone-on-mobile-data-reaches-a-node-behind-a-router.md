---
kind: prd
number: 13
title: A phone on mobile data reaches a node behind a router
status: draft
date: 2026-12-12
public: false
summary: "A member's phone on mobile data, away from every network the member's nodes sit on, reaches a node that is behind a home or office router, through the members network's own relay, with no port opened on the router and nobody outside the network able to use the relay."
---

# PRD 0013: A phone on mobile data reaches a node behind a router

No existing PRD covers this (searched `atlas/prd` for relay, NAT, mobile and phone on
2026-12-12; PRD 0001 says what ahto is for, PRD 0012 is about retried writes). Design: RFC 0051.
The network itself is RFC 0008.

## Asked (owner, 2026-12-12)

"RFC now; build after the owner approves it": a phone on mobile data must reach a node behind a
router. The design is in RFC 0051; nothing is built until the owner approves it.

## Who and what for

- A member with a node at home or at the office and a phone in a pocket: opens the phone, sees
  the node's answers, on mobile data, with no router setting changed.
- The operator of a members network: names which nodes relay, and knows that only members can
  use them and how much one member session may cost.

## How we tell it is solved

1. A phone that is a member, on mobile data, reaches a member node behind a router that opens
   no port, and the node's reachability shows `private` with a relay address.
2. A peer that is not a member cannot reserve a slot on a relay and cannot open a circuit
   through it.
3. A relay with the limits of RFC 0051 refuses the 129th reservation and cuts a circuit that
   passes its byte or time budget; both are visible in its log.
4. With the new settings off (the default), a node behaves exactly as before.
5. The iOS background and reconnect behaviour is measured with the test plan in RFC 0051, and
   the numbers are written into the docs before any promise is made about them.

## Not in this PRD

The phone app itself, push notifications, and cross-organization links (RFC 0008, later).

## Status log

- 2026-12-12: draft, with RFC 0051. No code.
- 2026-12-12: RFC 0051 section 7 designs pairing a phone (join requests, no restart, a six digit
  compare code); the phone becomes a member through the same `AdmitMember`, never without an admin.
- 2026-12-12: RFC 0051 now states the v1 phone flow (admission out of band, before the phone
  dials; no pairing across a relay) and reorders its steps so step 1 is the first same-relay
  run: phone on mobile data, a Mac behind a router, switching networks, suspend and resume.
