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

# Independent security read (2026-12-12) and how each note was answered

A reader who had not seen the change read `ahto identity add-key` (head 1773a181) and passed it with
notes.

| Note | Answer | Test |
|---|---|---|
| MUST: `--finish` printed the computed code, and the mismatch said "the code is not <computed>". A user whose pasted key was swapped would read the swapped key's code and type it. | The code is never printed, on mismatch or success. A mismatch prints the key fingerprint and "code does not match". | `TestIdentityAddKey` (wrong code: neither error nor output holds the code; success output holds no code) |
| Revoke the owner session the command opened. | `endSession` (GetSession for the id, then RevokeSession) runs on every exit after the sign-in. | `TestIdentityAddKey` (after a good add and after a refused duplicate the owner has one session, the test's own), `TestIdentityAddKeyP256FromStdinAndFile` |
| Key, signature, nonce and code from stdin or a file, not only flags (arguments show in `ps`; a member who sees them within five minutes could bind the app's key to themselves first: a denial, not an escalation). | `--from <file>` or `--from -`, `name: value` lines; a flag overrides. Explained in `docs/identity.md`. | `TestIdentityAddKeyP256FromStdinAndFile` (stdin and file) |
| `--begin` does the loopback check `--finish` does. | One check for both, before any call. | `TestIdentityAddKey` (`--begin` at 203.0.113.9) |
| Detect "bound already" by status, not substring. | `identity.StatusError` now carries the problem `Code`; the command tests for `failed_precondition`. | `TestIdentityAddKey` (a key that is a credential) |
| Tests: replayed nonce, expired nonce, P-256, session revoked. | Added. The expired nonce is tested at the service, where the clock can move; the CLI cannot wait five minutes. | `TestIdentityAddKey` (replay: "used already"; forged nonce), `TestAddDeviceKeyNonce` (expired, then fresh, then replay), `TestIdentityAddKeyP256FromStdinAndFile` (P-256 r\|\|s), sessions as above |
| Docs say it plainly. | `docs/identity.md`: the app's key is a permanent admin credential of the owner's person until revoked, and `POST /v1/identity/revoke` with the credential id revokes it. | docs only |

Not proven: the gateway's refusal has no `ErrorInfo` reason today, so the problem code is the signal
(`failed_precondition` is the only one `AddCredential` gives for a bound key once signed in).
