---
kind: study
number: 114
title: An admitted phone is not dialed by the member dial loop
status: done
date: 2026-12-16
public: true
summary: "After the first phone was admitted (2026-12-13), the gateway tried to dial it on every retry and logged that the member was not reached. A phone is behind mobile data or Wi-Fi NAT, announces no dialable address and always dials out. The membership log keeps no device kind, so AdmitMember now gives an admit that answers a pending phone join request the existing client role, and dialMembers skips a live client member and says so once at debug level."
---

## What was asked

Issue #1620: skip the outbound dial and its log line for a phone member, log the skip once at debug level, and test that a phone is not dialed while a desktop with no announced address still logs "member not reached".

## What was found (2026-12-16, origin/main)

- The dial loop is `Node.dialMembers` (`src/p2p/dht.go`), run by `goDialMembers` after Start, on each log change and on each expire tick. It dials every live member it is not connected to. A failed try waits `memberRetryMin` (30 s), doubling to `memberRetryMax` (10 min), so a phone costs a dial and a log line every 10 minutes at best. The first failure logs at info ("p2p: member not reached ... set announce on it"), later ones at debug.
- The log has no device kind. `Entry` and `Member` (`src/p2p/members.go`) hold name, roles and expiry. The kind (`DeviceKinds`, `src/p2p/pairing.go`) lives only on the pending `JoinRequest` and is dropped when `AdmitMember` deletes the request.
- The log already has the role `client` ("dials out only", `src/p2p/members.go`), used by `allowReserve` (`src/p2p/relay.go`). The comment on `memberRetryMin` already names the client member as the case a server would retry for nothing. No code skipped such a member.
- A phone admitted from its join request got the default role `member`, so nothing marked it.

## What was decided and built

- `AdmitMember` (`src/p2p/service.go`): when the pending request it finds has device kind phone, the request goes to the Admit hook with `client` added to its roles (`member` too when none were named). One existing role, no new field and no format change of the signed log.
- `dialMembers`: a live member with the client role is left out of the candidates, with one debug line the first time ("p2p: member not dialed: a client member dials out"); the node keeps a small set of those it logged (`Node.skipped`, owned by the dial loop like `tried`).
- Tests: `TestDialSkipsClientMember` (a phone is not dialed and logged once at debug; a desktop member is dialed twice and logs "member not reached", the first at info), `TestWithClientRole`, `TestAdmitMemberGivesAPhoneTheClientRole`.

## What stays unproven

- A phone admitted before this change keeps the role `member` and is still dialed; re-admitting it (an admit entry with the client role) fixes that. No migration was written.
- A tablet, laptop or server joined through the same flow gets no client role; only phones do, as the issue asks.
- Not run against a real phone or a gateway; the proof is the targeted tests.
