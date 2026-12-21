---
kind: study
number: 138
title: A refused network create did not say why
status: built
date: 2026-12-21
public: true
summary: "A network create on a Mac answered invalid_argument with no reason shown: the settings-check failure in editNetworks was uncoded, so the service turned it into a bare INVALID_ARGUMENT; it is now FAILED_PRECONDITION with the reason settings_invalid, and the call log line carries the reason."
---

# What was asked

Diagram: art-ba438fae885e18ea5a53

A network create on a Mac answered invalid_argument with no reason shown. Make a refused CreateNetwork or JoinNetwork say why, and put the status reason in the gateway's call log line (PRD 0001, RFC 0034).

# What was found

- `editNetworks` (`cli/p2p_invite.go`) returned the settings-check failure ("the settings with network X do not hold: ...") as a plain error. `opError` (`src/p2p/service.go`) maps an uncoded error to INVALID_ARGUMENT, so a fault in the saved settings looked like a bad request. Other uncoded errors on the path did the same: "give the network id", `networkByID`, `freeListenFor`, and the invite, half-join and write errors of `joinNetwork` (2026-12-21).
- `codedError` had a `reason` field that `opError` reads, but nothing set it.
- The call log line (`Stream.Close`, `src/protocol/invoke.go`) held the code but not the reason.

# What was decided

- `p2p.CodedReason(code, reason, err)` sets the field; no other helper. Reasons: `settings_invalid`, `network_not_saved`, `network_required`, `network_invalid`, `no_free_listen`, `invite_invalid`, `join_conflict`, `join_write_failed` (documented in `docs/p2p.md`). Messages are unchanged.
- The call log line gets `reason` when the status has one. A reason is a fixed code; the message is never logged, so the secret RPCs (invite, join) stay safe.

# What was built

`src/p2p/service.go`, `cli/p2p_invite.go`, `src/protocol/invoke.go`, tests in `cli/p2p_invite_test.go` and `src/protocol/invoke_test.go`, `docs/p2p.md`.

# What stays unproven

Only the Mac was used; no live gateway was called.
