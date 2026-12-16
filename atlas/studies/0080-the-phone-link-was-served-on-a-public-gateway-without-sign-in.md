---
kind: study
number: 80
title: The phone link was served on a public or remote-open gateway without sign-in, though the docs say it is left out
status: built
date: 2026-12-12
public: true
summary: "With no sign-in and public or protocol.allow_remote set, cli/settings.go denied only p2p.*, so PhoneLinkService stayed served on the main port against docs/p2p.md; phonelink.* is now denied on the same condition, and TestPhoneLinkAccessWithoutSignIn fails before for the public and remote cases and passes after."
---

# What was asked

Issue #1574 (PRD 0013, RFC 0052, ADR 0008): a gateway without sign-in that is public or open to
remote callers must not serve the phone link, as `docs/p2p.md` says (setting `phone.enabled`).

# What was found

- On main, `cli/settings.go:230` appended only `p2p.Name+".*"` to `protocol.rpcs.deny` when there
  is no member sign-in and `cfg.Public || cfg.Protocol.AllowRemote`. The phone link service is
  registered separately (`WithPhone`), so `PhoneLinkService` stayed in the served list.
- `docs/p2p.md:386` says a public or remote-open gateway without sign-in "leaves it out". The code
  did not.
- Effect: reads (`ListPhones` and the like) answered any caller the gateway let in; writes still
  needed the write token, so no write got through without it. The gap was exposure, not a bypass
  of the write rule.
- The MCP tools follow the same policy: every rpc has one catalog entry, and a surface lists it
  only if `g.settings.Rpcs.Allows(...)` (`src/protocol/registry.go:456`; `Policy.Allows` at
  `src/protocol/config.go:129`). `protocol.mcp.allow` and `deny` only narrow that list further
  (`src/protocol/config.go:112-113`, validated at `:349`), so a deny on `protocol.rpcs` removes
  the `phonelink_*` tools too.
- Reproduced 2026-12-12 with the new test on main: the public and remote cases fail.

# Decision

Deny `phonelink.*` in the same append as `p2p.*`, on the same condition. One rule, one place; no
second rule for MCP, because it reads the same `protocol.rpcs` policy. Rejected: a separate
check inside the phone service (a second copy of the condition that could drift again).

# What was built

- `cli/settings.go:230`: `p2p.PhoneLinkName+".*"` is appended with `p2p.Name+".*"`.
- `cli/settings_test.go`: `serveSettingsWith` (passes a p2p server to `gateway`) and
  `TestPhoneLinkAccessWithoutSignIn`. Three gateways (loopback-only, public, remote-open), no
  sign-in, phone enabled. It asserts `denied_rpcs` in `/v1/base/info` names
  `PhoneLinkService.ListPhones` only for public and remote-open, and that a loopback call to
  `/v1/phone/networks/acme/phones` reaches the service only on the loopback-only gateway.
- RFC 0052 has a short note.

# Proof

Test run 2026-12-12: public and remote cases fail on main (ListPhones not denied, reachable);
all three pass with the fix. `mise run lint`, `go test ./cli -run TestEnvExampleMatchesCode`
and the targeted `-race` run pass. No hot path is touched: the deny list is built once at start.

# Not proven

Run in-process against the gateway router, not on a running container image with `allow_remote`
set, and not through a real MCP client.
