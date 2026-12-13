---
kind: study
number: 97
title: A refused device-key sign-in named no reason, and which reasons are safe to name
status: built
date: 2026-12-12
public: true
summary: "VerifySignIn gave one message for an unknown key and every bad signature; each refusal now carries an ErrorInfo reason except that an unknown credential and a wrong signature share one, so no caller can ask whether a key is enrolled; TestSignInRefusalReasons proves each."
---

# What was asked

Issue #1606: a client cannot tell the person what to fix when a sign-in is refused (PRD 0013,
RFC 0047).

# What was found (origin/main, 2026-12-12)

- `src/identity/service.go` `verify` answered an unknown or revoked credential and every signature
  failure (double hash, DER, wrong text, audience, origin) with one `Unauthenticated` message and
  no ErrorInfo. The challenge checks in `challenged` and `spend` had messages only.
- `protocol.ReasonStatus` and `protocol.Reason` (`src/protocol/reason.go`) already carry a reason
  with an unchanged message; `src/agent` and `src/source` use them.
- A separate reason for "key not enrolled" would answer "is this key in the network?" for any key
  to a caller holding a valid challenge.

# What was decided

Reasons for the faults in the caller's own request: `bad_credential_id`, `bad_nonce`,
`challenge_mismatch`, `challenge_expired`, `challenge_used`, `bad_signature_encoding`. One shared
`credential_or_signature` for unknown, revoked and wrong signature. The encoding check uses the
signature length alone (`p2p.KnownSigLen`), before any lookup, so it says nothing about
enrollment. Table and reasoning in RFC 0047, section 2026-12-12 (issue #1606).

# What was built

`src/identity/service.go`, `src/p2p/logv2.go` (`KnownSigLen`), `TestSignInRefusalReasons`.

# Not proven

Nothing was run against a live gateway or the terminal app. The wrong-text cases cannot be told
apart by design. The timing difference between an unknown key (no verify) and a wrong signature
(a verify) already existed and is not changed here.
