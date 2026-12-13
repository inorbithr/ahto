---
kind: study
number: 89
title: A device key can be added by approval on the gateway's own page
status: proposed
date: 2026-12-12
public: true
summary: "AddCredential needs a nonce made with the page's own origin, so a native app cannot add its own device key; the design lets the app create a pending request with a possession proof, and the signed-in owner approves it on the gateway's own page with a single-use token, with no terminal step."
---

# What was asked

A terminal app signs in as the owner's person with a device key. Its key has to be added once,
and the owner should do it by approving on the gateway's own page, not in a terminal (PRD 0013,
RFC 0047, ADR 0008).

# What was found (origin/main 94b7a215, 2026-12-12; code read, nothing run live)

- `AddCredential` needs a session of the person, a sign-in or reauth within 5 minutes
  (`src/identity/invites.go:234`, `src/identity/store.go:34`) and a nonce from a challenge made
  with the same Origin as the call (`invites.go:241`, `service.go:363-373`). A native app sends no
  Origin, so its nonce does not match the page's.
- The possession proof is `SHA-256("ahto-poc" + fingerprint + nonce + type + key)`
  (`invites.go:26,55-59`); the new key signs it, so it is not the sign-in text.
- There is no device-key panel in the web page (`ui/app/src/identity.ts` knows passkeys) and no
  add-key CLI on main; no pull request for one was open.
- Cookie-only writes already need the gateway's own origin (#1588, `sessionWriteRefused`,
  `src/protocol/http.go:148`; WebSocket upgrades in #1590); a session header and a write token
  pass that rule.
- Roles are on the person, so a new device key of the owner holds the owner's roles
  (`src/p2p/snapshot.go:229-234`).

# What was decided (proposed)

Pending request created by the app (possession proof over a nonce it made with no Origin),
approved on the page with the exact own-origin check and a single-use server token naming the
stored request; the gateway adds the credential to the approver's person. Short code and
fingerprint are derived by both sides, so the owner compares them. Rate and count limits, 5
minute life, journal of ids and fingerprints. The text is in RFC 0047, section "2026-12-12: a
device key is added by approval".

# What was built

Nothing: docs only.

# What stays unproven

Whether the short code is compared in practice; the limits' numbers; behaviour behind a proxy.
