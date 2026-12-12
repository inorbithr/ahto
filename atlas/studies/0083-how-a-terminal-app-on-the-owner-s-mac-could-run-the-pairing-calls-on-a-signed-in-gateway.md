---
kind: study
number: 83
title: How a terminal app on the owner's Mac could run the pairing calls on a signed-in gateway
status: proposed
date: 2026-12-12
public: true
summary: "(Revised after a security review, 2026-12-12.) With sign-in on, the pairing rpcs need network.admin and an agent credential cannot hold it; no file, token or loopback socket the same OS user can read proves the owner, so the design lets the app ask on the local socket and the owner approve in a signed-in session, with a short lease that never admits and a separate confirm per admit (RFC 0052)."
---

# What was asked

Issue #1580 (PRD 0013, RFC 0052, ADR 0008): the owner chose a narrow `phone.link` grant plus a
local-owner helper for the pairing calls, and asked for the helper's design first.

# What was found

Read on origin/main at b41f0426, 2026-12-12.

- The five pairing rpcs are `NEED_ADMIN` (`proto/ahto/p2p/v1/p2p.proto:45,77,120,195,205`) and
  `ParseAgentGrants` refuses `network.admin` (`src/identity/grants.go:153-154`).
- The write token is minted only with `allow_remote` when sign-in is on (`cli/settings.go:382`),
  and `Authorize` does not read it; the admin listener exists only with sign-in off
  (`cli/p2p_admin.go:22-30`).
- A local-socket test exists (`Caller.LocalSocket`, `src/protocol/principal.go:72`) and is used for
  the one-time code of `ahto ui` (`src/identity/authorize.go:97-99`).
- `Node.Announce` (`src/p2p/join.go:264`) has no caller outside tests, and `JoinNetworkRequest`
  carries no name or device kind (`p2p.proto:447-457`).

# Decision

Proposed in RFC 0052: ask on the local socket, approve in the owner's signed-in session, a
10 minute lease for four calls, and a per-admit confirm that the gateway acts on. Rejected: the
admin listener, the write token, a node-key CLI approval and socket file modes (each readable or
usable by any process of the same user). Peer credentials stay a later defence in depth.

# What stays unproven

Nothing was built or run. The approval UI does not exist, WebAuthn on a plain localhost origin was
not tried, and the Mac join announce is a separate item.

# The independent security review (2026-12-12, verdict HOLD)

Structure judged sound (the app asks, the owner approves, the gateway acts, a lease cannot
admit). Four must-fix and a list of should-fix items, all answered in RFC 0052, "The local-owner
helper for the pairing calls". Citations re-read on origin/main 3d4a71a6; those that moved were
corrected (`LoopbackOrigin` is `src/protocol/config.go:407`, `OwnOrigin` `:415`, used at
`http.go:86,90`; `journalRate` is `journal.go:28-30`; the "human act" admit is `service.go:217,235`).

| Finding | Answer in the design |
|---|---|
| MUST 1: approval does not show who asks (User-Agent label forgeable; a rogue request filed first takes the approval) | Step 1: device-flow code the app prints in its own window and the approve screen must match; deny cooldown (60 s, doubling to 10 min) |
| MUST 2: forgeable click (SameSite ignores port; `LoopbackOrigin` takes any loopback origin; `OwnOrigin` only on WebSocket) | Step 2: exact own-origin check, single-use 60 s server-side token naming the stored request; the server executes what it stored, never the POST body |
| MUST 3: session plus click is not enough for admit | Step 4: owner types the six digits shown on the phone; digits withheld from the app in `ListJoinRequests`; confirm screen fields listed; bound to peer, invite id, key id and code, re-checked at execute time; refuses with no pending request; through `Server.AdmitMember` |
| MUST 4: journal flood past `journalRate` | Audit: refusals capped per lease; `pair.approve`, `pair.deny`, `pair.admit`, `pair.off` exempt from suppression |
| SHOULD: response filtering on List/WatchJoinRequests (`pin` rewrites requests only) | Step 3: filter at the answer, stream refused if it cannot be filtered |
| SHOULD: pin `bootstrap` empty | Step 3 |
| SHOULD: a signed invite outlives a restart, leases do not | Step 3: gateway revokes the lease's recorded invites on start |
| SHOULD: `RequestAdmit` after lease expiry | Step 3: refused (`lease_expired`) |
| SHOULD: lease check, admit and off under the reload mutex of `RevokeInvite` | Step 3 |
| SHOULD: sign-out ending the lease has no hook | Step 3: one hook in `SignOut`, stated until built |
| SHOULD: bearer is the secret, only its hash stored | Step 1, Audit |
| SHOULD: `grant_key` and `grant_ttl_seconds` | Step 4: pre-shared-key networks refused in the first version |
| SHOULD: setting name says phone, covers Mac joins | Switched off: `p2p.pairing_helper` |
| SHOULD: `Authorize` must not lock or allocate | Step 3: lock-free lease lookup, atomic immutable table |
| SHOULD: other macOS users reach loopback | The threat: lease tied to bearer hash and owner session |

# The CORS check the reviewer did not do (2026-12-12)

Read on origin/main 3d4a71a6, not run live.

- No `Access-Control` header and no `OPTIONS` handling in `src/protocol` (grep); a preflight gets
  404 or 405 with no allow headers (`http.go:255-265`). A page on another origin cannot read an
  answer, and a request needing a preflight (non-simple method, JSON content type, custom header)
  is not sent.
- A simple request needs no preflight: a cross-origin `POST` with `Content-Type: text/plain` is
  sent with cookies. The gateway does not require a JSON content type (REST reads the body at
  `http.go:277` and binds it as JSON, `transcode/bind.go:78-94`; JSON-RPC and MCP accept any valid
  JSON body, `jsonrpc.go:70-80`).
- The session cookie is `SameSite=Strict` (`principal.go:177`) but the port is not part of the
  site, so a page on another localhost port gets it sent. `LoopbackOrigin` accepts that origin
  (`config.go:407`, `http.go:86`), and `OwnOrigin` is enforced for WebSocket only (`http.go:90`).
  No session-authenticated call checks `Origin`.
- Conclusion: a hole in the current code. A page on another localhost port can make a
  state-changing call as a signed-in owner, though it cannot read the answer. Needs a loopback
  gateway with sign-in on, a signed-in browser, a hostile page on a loopback port and the request
  shape. The fix (exact own-origin on session-authenticated writes, required JSON content type)
  is its own change; the helper's step 2 carries the same rule for the pairing calls.
- Unproven: no browser test was run; the reading is of the code only.
