---
kind: rfc
number: 35
title: A write token gates loopback writes when identity is off
status: draft
date: 2026-12-01
public: false
summary: "Every write RPC on a loopback gateway with identity off now requires a per-gateway write token in the Ahto-Write header, checked once at the Invoke chokepoint, so a cross-site page or a DNS-rebinding attacker that can reach the port cannot forge a write."
---

## Problem

A loopback ahto gateway runs with identity off by default (the dev and single-user case).
With identity off `Options.Authorize` is nil, so the gateway authenticates nothing: every
write RPC on every network surface (`/rpc`, `/openapi.json`, `/ws`, `/graphql`, `/mqtt`,
`/agent`, the REST root) runs for whoever reaches the port.

The MCP read-only default (commit bfcc5e3) only hides write tools from the `/mcp` tool list;
it is not a runtime gate, and the other surfaces never consulted it. The Origin check
(commit 1c4ccc5) stops a browser on another origin, but a non-browser client sends no Origin,
and a page cannot be trusted to send a truthful one. The red-team in study 0036 confirmed the
gap: an unauthenticated local caller could `POST /rpc` to index an arbitrary filesystem path
and read its bytes back. This is the study's one critical finding.

The threat we must stop on a loopback gateway: a malicious web page the user opens, or a
DNS-rebinding attacker, reaches `127.0.0.1:8080` from the user's browser and issues writes.
Such an attacker can make cross-origin requests but cannot set a custom request header, nor
read a cross-origin response, under the browser's own rules.

## Proposal

Add one write gate at `Gateway.Invoke` (src/protocol/invoke.go), the single chokepoint every
network surface funnels through. A write is any rpc for which `ReadOnly(rpc)` is false.

- The gateway holds a `writeToken` (from `Settings.WriteToken`). When identity is on
  (`Options.Authorize != nil`) or the gateway is remote-capable, the token is empty and the
  gate is off — identity already decides every call.
- With identity off, a loopback gateway carries a write token. Every write must present it in
  the `Ahto-Write` request header. `callerOf` reads the header into `Caller.WriteToken`;
  `allowWrite` compares it to the gateway's with `crypto/subtle.ConstantTimeCompare`.
- A call with no `Caller` (the program's own in-process call, MQTT) passes: it never crossed
  the network.
- The gateway never forwards the header to a backend.

The CLI mints the token for a loopback gateway without identity: config `write_token`, else
`$AHTO_WRITE_TOKEN`, else a token minted once and kept at `0600` under the data dir
(`<data>/write-token`). It logs the token once so the operator can export it. Clients send it:
`.mcp.json` sets the `Ahto-Write` header from `$AHTO_WRITE_TOKEN`, `scripts/dev-all.sh` pins
and exports one for the dev session, and the UI dev server inherits it (the UI's own
`api.ts` wiring is handed to the UI session).

The app the gateway serves itself (`src/webui`, embedded) is same-origin and goes through no
proxy, so it cannot inherit the token from the environment. When the gate is live, the gateway
injects the token into its own `index.html` as a small inline script that adds the `Ahto-Write`
header to the page's own same-origin `/api` requests (`src/protocol/ui.go`,
`injectWriteToken`). This is safe against the same browser threat: the same-origin policy keeps
a cross-site page from reading this page's HTML, so the attacker never sees the token. The token
is injected only into `index.html`, only when identity is off and a token is set, and is
HTML-escaped (JSON-encoded) so it cannot break out of the script. Static assets never carry it.

This is the Jupyter notebook-server token model: a secret in a custom header that a
cross-origin attacker can neither set nor read.

## Alternatives considered

- **Origin allow-list only (already shipped).** Necessary but not sufficient: it binds only
  browsers with a truthful Origin. A non-browser client has none. Kept as defense in depth.
- **Require identity everywhere.** Too heavy for the single-user and dev case ahto is built
  for; it would push every local user through sign-in. The token gives the same protection
  against the web-page threat with no account.
- **Per-surface gates.** The bug was exactly that the guard lived on one surface. One gate at
  the shared `Invoke` chokepoint cannot be bypassed by reaching another surface.
- **CSRF double-submit cookie.** Protects browsers only, and ahto's loopback clients are
  mostly not browsers.
- **Turn off AllowLocalFolders by default.** The critical PoC abused local-folder
  indexing (a write: `source_add_repository`/`function_add`). Disabling it on loopback
  would break the core single-user and dev workflow of adding a local repo. The write gate
  protects that same write behind the token while keeping it usable, so it is kept on.

## Trade-offs

- Buys: closes the critical write gap on every loopback surface with one check; constant-time
  comparison; no account needed; in-process calls unaffected.
- Costs: local write clients must now carry a header. Dev ergonomics change — `dev:all` and
  `.mcp.json` carry the token, and the token is logged and persisted for the operator. A
  client that writes without the token gets a clear `PermissionDenied` naming the header.

## Open questions

- Whether to rotate the persisted token on a schedule. For now it is stable per data dir.
- Whether non-loopback-but-identity-off deployments should exist at all (today the gate is
  off when remote is allowed; remote without identity remains out of scope and discouraged).

## Decision

Adopted. See ADR 0027. Built in this PR: the gate at `Invoke`, `WriteHeader`/`Caller.WriteToken`,
`Settings.WriteToken`, the CLI mint, the client wiring, the embedded-UI token injection in
`ui.go` (`injectWriteToken`), and the tests `writegate_test.go` and `TestWebAppWriteToken`
(fail-before / pass-after).

## Status log

- 2026-12-01: opened with `iohr atlas new`.
- 2026-12-01: written up from study 0036's critical finding; gate built and tested.
- 2026-12-09: ADR 0071 extends this RFC to the open question above. With protocol.allow_remote on, a bind that is not loopback and sign-in off, a write from another machine is refused unless the write token is sent, the caller is on this machine, or its socket peer is in protocol.trusted_proxies.
- 2026-12-11: ADR 0071 update. With protocol.allow_remote and sign-in off every write needs the write token, whatever the listen address; the CLI mints and keeps it as for a loopback gateway, and `ahto write-token` prints it. The served page is not given the token with allow_remote, and the web app has no field to enter one (checked 2026-12-11: the app reads only `window.ahtoWriteToken`, ui/app/src/api.ts), so a browser on such a gateway reads only unless sign-in is on. A way to enter the token in the app is open work for the UI.
