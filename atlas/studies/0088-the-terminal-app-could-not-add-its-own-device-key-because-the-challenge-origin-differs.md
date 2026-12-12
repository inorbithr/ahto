---
kind: study
number: 88
title: The terminal app could not add its own device key because the challenge origin differs
status: built
date: 2026-12-12
public: true
summary: "AddCredential needs a nonce made from the same Origin as the call, so a web page and a native app could not share one; ahto identity add-key makes both calls itself with the node's own local trust, and TestIdentityAddKey proves the add, the sign-in and the refusals."
---

# What was asked

The terminal app is to sign in as the node owner with a device key of its own (PRD 0013, RFC 0047).
The smallest first step: one command that adds the app's key once.

# What was found (origin/main 94b7a215, 2026-12-12)

- `AddCredential` needs a session of the person, a sign-in in the last five minutes, and a nonce from a
  challenge made with the same Origin (`src/identity/invites.go`). The web page made the nonce; the
  app has no such origin.
- Key sign-in and `AddCredential` have no loopback gate; only the one-time code does
  (`src/identity/authorize.go`). `ahto ui` and `ownerSession` already sign in as the owner with the
  node key over loopback (`cli/ui.go`, `cli/agent.go`).
- The cached session of `ahto mcp-headers` is usually older than five minutes; `ownerSession` signs
  in fresh.
- Through a published Docker port the caller may be the bridge address and counts as remote (needs the
  lease); with host networking it is loopback.

# What was decided

`ahto identity add-key --begin` / `--finish`: the CLI makes the challenge and the call with no Origin,
signs in with the node key as `ahto ui` does, and adds the key only when a code both screens show
matches. No new trust and no new route. Details in RFC 0047, section 2026-12-12.

# What was built

`cli/identity_addkey.go`, `identity.KeyFingerprint` and `identity.AddKeyCode`, docs, the corrected
`VerifySignIn` comment. `TestIdentityAddKey` runs the command against a real gateway handler.

# Not proven

A published Docker port and a real terminal app signing (only an Ed25519 test key was used; P-256 is
the same path through `p2p.VerifyKey`).
