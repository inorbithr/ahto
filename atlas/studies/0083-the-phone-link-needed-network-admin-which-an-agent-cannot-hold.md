---
kind: study
number: 83
title: The phone link needed network admin, which an agent credential cannot hold
status: built
date: 2026-12-12
public: true
summary: "With sign-in on, all five PhoneLinkService methods declared NEED_ADMIN and ParseAgentGrants refuses network.admin, so the terminal app could not carry the phone link unless it signed in as the owner; a write grant phone.link (bit 1<<6, preset phone = read + phone.link) meets exactly the five methods and nothing in P2PService, and TestPhoneLinkGrant proves it."
---

# What was asked

Issue #1580 (PRD 0013, RFC 0047, RFC 0052, ADR 0008), part A, owner decision 2026-12-12: a narrow
`phone.link` grant and a preset the terminal app asks for at sign-in. Part B (pairing through a
local-owner helper) is a separate design.

# What was found

- `proto/ahto/p2p/v1/phonelink.proto` declared `NEED_ADMIN` on all five methods (read 2026-12-12 on
  origin/main).
- `src/identity/grants.go` `ParseAgentGrants` refuses `network.admin` to an agent credential, so
  only the node's key could call them.
- The pattern for a new grant exists: PR #1561 added `network.read` as a row in
  `src/internal/grants/grants.go`, a need in `options.proto`, a bit and a preset in
  `src/identity/grants.go`. `needBit`, `Authorize`, `Reauthorize`, `Hide` and `Holds` read the table,
  so a write row needs no new rule.

# Decision

A write grant row `phone.link`, not a read row like `network.read`: the calls change what the phone
sees, so an allowed one is journaled (a read-only rpc such as `ListPhones` is not) and the
long-lived `WatchLink` is rechecked on revoke by the existing `Reauthorize`. No code in
`authorize.go` changed. The grant is network-wide, like `network.read`. Rejected: widening `read`
(it would let every credential take the link), and a check inside the phone service (a second copy
of the rule). `CreateInvite`, `AdmitMember` and the rest of `P2PService` stay `network.admin`.

# What was built

The row and bit, `RolePhoneLink`, the preset `phone`, `NEED_PHONE_LINK = 9`, the five `needs`
options, regenerated SDKs, docs and the RFC 0047 and 0052 text. Proof: `TestPhoneLinkGrant` (a member
without it is refused each method; with it each passes; a P2PService call and AddTask are refused;
an agent credential can hold it), `TestEveryRpcAuthorize`, `TestParseAgentGrants`.

# What stays unproven

No running gateway or signed-in terminal app was used; an older node reads the bit as no grant.
