---
kind: study
number: 84
title: Writes with a session cookie need the gateway's own origin
status: built
date: 2026-12-12
public: true
summary: "A state-changing request authenticated by the session cookie now has to name the gateway's own origin, and a passkey ceremony is taken only from it; TestSessionWriteOwnOrigin and TestCallerOrigin fail before and pass after."
---

# What was asked

Harden the HTTP layer (PRD 0013, RFC 0047, ADR 0008): the session cookie is a browser credential, so
a write that carries it should come from the gateway's own page, as a WebSocket upgrade already must.

# What was found

- The cookie is `SameSite=Strict`, but a port is not part of a site, so a page on another local port
  is "same site" to the browser.
- The origin guard accepted any loopback origin for HTTP; the own-origin rule applied to WebSocket
  upgrades only.
- Passkey ceremonies took any loopback origin, as the relying party id has no port.
- Request bodies are read as JSON whatever the content type, so no preflight stands in the way.

# What was decided

- `sessionWriteRefused` (src/protocol/http.go): any method but GET, HEAD and OPTIONS, authenticated by
  the cookie alone, needs `Origin` equal to the request's `Host` (or `X-Forwarded-Host`); with no
  `Origin`, `Sec-Fetch-Site` same-origin or none (or absent: a program with a cookie jar). Otherwise
  403 `permission_denied` with the ErrorInfo reason `foreign_origin`. Header sessions, bearer keys and
  the write token are not attached by a browser and pass.
- `OwnOrigin` compares the host and port only; the WebSocket guard already needs a loopback origin.
- `callerOf` passes on a loopback origin only when it is the gateway's own, so a passkey ceremony is
  taken from it alone.
- No content-type requirement: the own-origin rule covers it and a stricter one risks connect clients.

# What was built

The rule above with `TestSessionWriteOwnOrigin`, `TestSessionWriteForwardedHost` and an extended
`TestCallerOrigin`; docs/gateway.md says the rule.

# What stays unproven

The Vite dev proxy (it already sends the gateway's origin for its own page) and the demo behind Caddy
(Host kept) are read from config, not run.
