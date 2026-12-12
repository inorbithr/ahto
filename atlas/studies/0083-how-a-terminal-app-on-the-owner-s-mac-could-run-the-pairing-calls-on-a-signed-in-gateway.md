---
kind: study
number: 83
title: How a terminal app on the owner's Mac could run the pairing calls on a signed-in gateway
status: proposed
date: 2026-12-12
public: true
summary: "With sign-in on, the pairing rpcs need network.admin and an agent credential cannot hold it; no file, token or loopback socket the same OS user can read proves the owner, so the design lets the app ask on the local socket and the owner approve in a signed-in session, with a short lease that never admits and a separate confirm per admit (RFC 0052)."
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
