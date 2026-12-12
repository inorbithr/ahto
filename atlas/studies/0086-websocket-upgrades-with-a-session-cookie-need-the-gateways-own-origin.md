---
kind: study
number: 86
title: WebSocket upgrades with a session cookie need the gateway's own origin
status: built
date: 2026-12-12
public: true
summary: "The origin rule for session-cookie writes (study 84) now also holds for WebSocket upgrades with allow_remote on or off, one predicate serves both, default ports and IPv6 hosts compare as one origin, and a test walks every GET binding to prove it is a read; one declared exception is listed."
---

# What was asked

Follow up study 84 (PRD 0013, RFC 0047, ADR 0008): extend the rule to WebSocket upgrades, test the
other methods, the header-versus-cookie case, the forwarded-host path, IPv6 and default-port hosts,
and confirm that every GET binding is a read.

# What was found

- With `allow_remote` on, a WebSocket upgrade carrying the cookie from another origin was taken: the
  own-origin check of the guard only applies when the gateway is local. The connection it opens makes
  writes, so a GET upgrade needs the rule a POST has. Source: src/protocol/http.go (guard).
- `OwnOrigin` compared `Origin` host and `Host` as strings, so `https://h` against `h:443` and the
  reverse, or a differently cased host name, were refused as foreign.
- The bearer case: the protocol layer has one identity header, `ahto-session`. A session there wins over
  a cookie sent with it (`callerOf`), so the origin rule has nothing to hold; an `Authorization` bearer
  is not read as identity here. Decided: the header wins, the rule applies to the cookie alone.
- The forwarded-host integration case in study 84 got its 403 from the earlier proxy refusal; the allow
  path needs `allow_remote` with a trusted proxy.
- GET bindings: every rpc with a GET route was walked. One declares itself a write:
  `PhoneLinkService.WatchLink` (`read_only: false`, need `network.admin`: it takes the link from the
  running app). A cookie-authenticated GET is exempt from the origin rule, so it is listed in the test
  as a known exception; changing its binding is its own change. Others that need `runs.dispatch` or
  `network.admin` are reads of their own data and carry read hints.

# What was decided

- `cookieOriginRefused` is the one origin predicate; `sessionWriteRefused` is it behind the method
  switch, and the guard calls it for a WebSocket upgrade. Both `/ws` and `/mqtt` pass through the guard.
- `OwnOrigin` treats the scheme's default port as implied and compares host names case-insensitively;
  another port or host stays foreign.
- `TestGetBindingsAreReads` fails for a new GET write and for a listed exception that is fixed.

# What was built

The predicate and the `OwnOrigin` change in src/protocol, and src/protocol/sessionorigin_test.go with
tests for the upgrade, PUT, PATCH and DELETE, header versus cookie, the forwarded-host allow path,
IPv6 and default-port spellings, and the GET walk. docs/gateway.md says the rule.
