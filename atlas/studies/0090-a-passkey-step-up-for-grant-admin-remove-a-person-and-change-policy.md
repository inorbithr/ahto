---
kind: study
number: 90
title: A passkey step-up for granting admin, removing a person and changing policy
status: proposed
date: 2026-12-12
public: true
summary: "Only AddCredential asks for a recent sign-in; granting admin, removing a person and changing policy need admin and nothing more, and the passkey check exists only for sign-in. The design reuses the assertion check with an action challenge bound to the method and the exact arguments, in three calls a terminal app can drive through the gateway's own page."
---

# What was asked

A Touch ID or passkey step-up for dangerous writes: grant admin, remove a person, change policy,
tied to RFC 0050 step 5 (PRD 0013, RFC 0050, ADR 0008).

# What was found (origin/main 94b7a215, 2026-12-12; code read, nothing run live)

- `GrantRole`, `RevokeRole`, `Revoke`, `SetNetworkPolicy` and `CreateInvite` are `NEED_ADMIN` only
  (`proto/ahto/identity/v1/identity.proto:167,198,214,226,244`); freshness is checked only in
  `AddCredential` (`src/identity/invites.go:234`, `store.go:34`).
- `Service.assert` (`src/identity/webauthn.go:267`) verifies a sign-in assertion: the challenge is
  the sign-in nonce itself, so an assertion says nothing about an action. User presence and
  verification are already required (`:185-187`).
- RFC 0050 step 5 plans to factor the pure check so `apply` and `assert` share it; that is not
  built. Its approval challenge is the SHA-256 of a payload, a different purpose.
- A node-key owner session (the `ahto mcp-headers` default) holds admin and has no passkey.
- A native app cannot do WebAuthn for the gateway's relying party id without a web view on that origin.

# What was decided (proposed)

One option on the rpc, a predicate per rpc, and three calls (prepare, confirm on the own origin,
the action with `step_up`). Challenge = hash of purpose, network, method, person, request digest
and a spent-once nonce. Refusal reason `step_up_required`. Journal of hashes only. Text in RFC
0050, section "2026-12-12: a passkey step-up for dangerous writes by one admin".

# What was built

Nothing: docs only.

# What stays unproven

That a browser tap can be relayed to the app without surprising the owner; the default of the
setting; blind signing of the summary (a passkey has no trusted display).
