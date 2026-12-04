---
kind: adr
number: 27
title: Loopback writes require the Ahto-Write token when identity is off
status: accepted
date: 2026-12-01
public: false
summary: "On a loopback gateway with identity off, every write RPC must carry a per-gateway secret in the Ahto-Write header, checked once at the Invoke chokepoint, so a cross-site page or DNS-rebinding attacker cannot forge a write."
---

## Context

A loopback ahto gateway runs with identity off by default. With identity off
`Options.Authorize` is nil and the gateway authenticates nothing, so every write RPC on every
network surface ran for whoever could reach the port. The MCP read-only default guards only
the `/mcp` tool list, not the runtime; the Origin check binds only honest browsers. Study 0036
proved the gap with a working PoC: an unauthenticated local caller indexed an arbitrary path
and read its bytes. The threat to stop is a malicious web page or a DNS-rebinding attacker
reaching `127.0.0.1` from the user's browser — able to make cross-origin requests but unable
to set a custom header or read a cross-origin response. See RFC 0035.

## Decision

A loopback gateway with identity off carries a write token. Every write (an rpc where
`ReadOnly` is false) must present it in the `Ahto-Write` header; `Gateway.allowWrite` checks
it with a constant-time compare at `Gateway.Invoke`, the one chokepoint every surface funnels
through. In-process calls (nil `Caller`) pass. The gate is off when identity is on or the
gateway is remote-capable. The CLI mints the token (config, else `$AHTO_WRITE_TOKEN`, else one
persisted `0600` under the data dir) and clients send it via the `Ahto-Write` header.

## Consequences

- Easier: the critical write gap closes on every loopback surface with one check; no account
  is required for a single-user or dev gateway; the in-process and MQTT paths are unaffected.
- Harder: local write clients must carry a header; dev ergonomics change (`dev:all` and
  `.mcp.json` carry and log the token). A write without the token fails with a clear
  `PermissionDenied` naming the header. The app the gateway serves itself gets the token from
  the gateway, which injects it into its own `index.html` when the gate is live (`ui.go`); the
  UI dev server's proxy and `api.ts` wiring are owned by the UI session.

## Status log

- 2026-12-01: opened with `iohr atlas new`.
- 2026-12-01: accepted; gate built and tested in the same PR (writegate_test.go).
- 2026-12-04: the token file is read or minted by `lakedir.ReadOrMintToken`, which stores it
  through `atomicfile.SecretText` (the text variant of `atomicfile.Secret`): same path, text
  and newline, mode 0600 in a 0700 folder, and two racing first starts end up with one token.
  Readers that only read (`lakedir.ReadToken`, the bench) are unchanged.
- 2026-12-04: a monitor proves the gate on the built binary (#669): `TestWriteGateProbe`
  (`mise run write-gate:probe`) starts it as a throwaway loopback gateway and sends a write
  with no token over REST, /ws and /mqtt, which must all answer permission_denied, with a read
  on each that must succeed. It runs on main and after each release (`release.yml`, job
  `write-gate`). Checked 2026-12-04 against a binary whose allowWrite returns nil: all three
  surfaces accepted the write and the probe failed; with the gate as it is, it passes.
