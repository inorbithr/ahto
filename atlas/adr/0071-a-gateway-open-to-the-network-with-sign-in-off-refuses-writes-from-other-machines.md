---
kind: adr
number: 71
title: A gateway open to the network with sign-in off refuses writes from other machines
status: accepted
date: 2026-12-09
public: false
summary: "With protocol.allow_remote on and sign-in off, every write needs the write token (set, or minted by the CLI under the data dir), whatever the listen address and wherever the caller is; a gateway built without the CLI does not start without a token while it lists a write rpc. With allow_remote a loopback caller counts as local only with the token. protocol.trusted_proxies opens nothing: it marks proxy peers as not local. First decision by the owner, approval apr_01M9DRN21Z0NEMJ9BNBGNB1EV4, 2026-12-09, option B; rule widened 2026-12-11 (see the update)."
---

## Context

Issue #1380 audited every write rpc with sign-in off and `protocol.allow_remote` on (study 0036). `resolveWriteToken` returns no token in that state, so `allowWrite` passed every write from every caller. 22 of 55 non-read-only rpcs had no guard of their own: function Add, Call and Remove, repository add, sync and remove, the sync schedule, task edits, removal and import, deps and advisories sync, and the task issue sync. Per-handler checks would need 22 edits and one more for every future rpc.

## Decision

Option B, decided by the owner (approval apr_01M9DRN21Z0NEMJ9BNBGNB1EV4, 2026-12-09 16:02 UTC).

- One rule in `allowWrite` (src/protocol/invoke.go): when `allow_remote` is on and the listen address is not loopback, a non-read-only call with no `Authorize` (sign-in off) and no write token is refused unless `Caller.Loopback`. The refusal is `PermissionDenied` and names the fix: sign in, use the write token, or call from this machine.
- Unchanged: a loopback listen address, sign-in on, a caller with the write token, a read, and the self-call with a nil Caller.
- `protocol.trusted_proxies` (env `AHTO_PROTOCOL_TRUSTED_PROXIES`), off by default: socket addresses, IP or CIDR, whose requests count as this machine for this rule only. No header is read (a header is the caller's to set), the Host and Origin checks are not touched, and the list is not passed to backends as loopback.
- `writeCaller` of PR #1381 stays as defence in depth for settings; this rule does not depend on it.

## Alternatives rejected

- A check in each of the 22 handlers: 22 edits and a gap for each new rpc.
- Trusting `X-Forwarded-For` or a similar header: any caller can set it unless the peer is known, which the address list already says.

## Consequences

- A remote browser UI with sign-in off becomes read-only. The UI shows the server's message of a refused write; whether it needs a change is for the UI session.
- A same-host proxy or container port publish must turn sign-in on, set a write token, or be listed in `trusted_proxies`.
- Who is affected: a gateway with `allow_remote` off is not (the owner's Mac gateway); a gateway bound to loopback behind a proxy is not (the demo binds 127.0.0.1 behind Caddy); a Docker published port or a same-host proxy with `allow_remote` on needs `trusted_proxies` (the bridge or proxy address).
- `trusted_proxies` guards: an entry with 0 bits (`0.0.0.0/0`, `::/0`) fails validation, so the gateway does not start and the message says it would turn the rule off (security review, 2026-12-09). Any entry wider than /8 (IPv4) or /32 (IPv6) that is not inside a private or loopback range is logged as a warning at start.
- Tests: cli/remote_write_test.go (TestRemoteWritesEveryRpc walks every non-read-only rpc of the registry over REST, 28 of 93, so a new write rpc is covered with no new row; every audit class over REST, gRPC and MCP, forged headers, the allowed cases, the trust list) and src/protocol/remotewrite_test.go (truth table, address matching).

## Update 2026-12-10: each refusal has its own reason (issue 1387)

Asked: the UI could not tell the folder refusal (`ErrLocalRefused`), this rule's refusal and the write-token refusal apart; all three were a plain `permission_denied` with the same shape, so a refused folder add showed the folder text for a remote-write refusal.

Found: the gateway already sends `google.rpc.ErrorInfo` details (domain `ahto`, `reasonStatus` in src/source/source.go: `path_not_found`, `repository_not_found`, `ambiguous`), and `FromError` (src/protocol/problem.go) already puts every detail in the problem JSON `details`, which the MCP tool error text also carries. No new field was needed. The existing reasons are lower snake case; the three new ones follow the same lower snake case (issue 1387 first named them in upper case).

Decided: reuse that convention. `protocol.ReasonStatus` (src/protocol/reason.go) is now the one builder (`reasonStatus` delegates to it). Reasons: `folder_on_remote` (`StatusOf` of `ErrLocalRefused`), `remote_write` (`errRemoteWrite`), `write_token_required` (`errWriteToken`). Messages are unchanged. Documented in docs/gateway.md.

Built and tested: src/protocol/reason_test.go (each reason on gRPC and in the problem JSON, an unrelated `permission_denied` has none), src/protocol/remotewrite_test.go (reason per refusal in the rule's truth table), src/source/sync_test.go (folder refusal over REST and `StatusOf`). Not run live; the UI half (issue 1387) keys on `details[0].reason`.

## Update 2026-12-11: the rule holds whatever the listen address

Asked: with sign-in off and `protocol.allow_remote` on, the rule above applied only when the
listen address was not loopback. A gateway that listens on loopback behind a proxy on the same
machine (the usual deploy, the demo role among them) is reached by every visitor through that
proxy, so it must follow the same rule. Decide what `protocol.trusted_proxies` may open, keep
`Caller.Loopback` from coming from a header a proxy can set, refuse to start a gateway whose
writes would be open, and say which writes the demo's config takes.

Found (main at 6aa56c9c, 2026-12-11):

- `resolveWriteToken` (cli/settings.go) gives no token with `allow_remote`, and `allowWrite`
  (src/protocol/invoke.go) applied the remote rule only through `remoteBind()`, which is false for
  a loopback listen address. So with a loopback listen address, `allow_remote` and sign-in off,
  the gate passed every write from every caller. src/protocol/remotewrite_test.go pinned it as
  "loopback bind passes".
- `trusted_proxies` (src/protocol/config.go `TrustedProxies`, parsed in `New`, matched by
  `trustedPeer` in invoke.go, set as `Caller.Trusted` in the guard, src/protocol/http.go) was read
  in one place: `allowWrite` let a write through when the socket peer was in the list.
- The guard (http.go) sets `Caller.Loopback` when the socket peer, the `Host` and any `Origin` are
  all loopback. A header alone cannot make a remote socket local. But a proxy on the same machine
  connects from a loopback socket, and a proxy that sets `Host` to the upstream address (a common
  default) and adds no `Origin` makes each of its visitors local. `Caller.Loopback` reaches
  backends as `ahto-loopback` (principal.go `outgoing`), read by the settings service
  (`writeCaller`), the agent service (a run on this machine) and identity (the lease check).
- The web app the gateway serves had the write token injected into `index.html` whenever sign-in
  was off and a token was set (src/protocol/ui.go `withUI`), also with `allow_remote`, so any
  visitor of the page would get it.
- With sign-in off and `public: true`, the gateway adds no write gate of its own; public mode is
  checked per service. The demo role (deploy/ansible/roles/ahto) denied seven write rpcs; the
  other write rpcs it lists (agent, decide, deps sync, settings, task, function Call) are refused
  by their services in public mode (agent and decide `Refuse`, task `store`, deps `SyncVersions`,
  settings `readOnly` and `restartBlocked`, function `Call` runs built-ins only), and debug and
  P2P rpcs are denied by the CLI on a public gateway.

Decided:

- `allowWrite`: with `allow_remote` and sign-in off, a write passes only with the configured write
  token. The listen address, `Caller.Loopback` and the proxy list no longer open a write. The
  refusal is `remote_write` whether or not a token is set; a loopback gateway keeps
  `write_token_required`.
- A trusted proxy alone does not open writes. A proxy that forwards everyone would turn the list
  into the same open gate; a proxy could vouch for a caller only if it authenticated the caller
  itself, and the gateway cannot see that. So a request from a listed proxy counts as a remote
  caller, and its write needs the token or sign-in like any other. `trusted_proxies` now does the
  opposite of what it did: a request whose socket peer is listed is never `Caller.Loopback`.
  Listing the address a same-host proxy connects from (127.0.0.1) keeps its visitors from
  counting as local for the backends that read `ahto-loopback`. The wide-range warning is gone (a
  wide entry now only takes locality away); an entry with 0 bits still fails validation.
- `Caller.Loopback` with `allow_remote`: also false when the request carries a forwarding header
  (`Forwarded`, `X-Forwarded-For`, `X-Forwarded-Host`, `X-Real-IP`, `CF-Connecting-IP`). Headers
  only ever take locality away. A proxy that adds none of them and is not listed still looks
  local; that no longer opens a write, and the operator can list it.
- `New` refuses to start a gateway with `allow_remote`, sign-in off and no write token while it
  lists a write rpc (not read-only; `function.Call` is left out when the built-in hook is set,
  as a built-in call reads and `allowWrite` refuses any other). The message names the open rpcs
  and the fixes: set `protocol.write_token`, turn sign-in on, or deny every write rpc in
  `protocol.rpcs.deny`. `allowWrite` refuses such writes anyway (a remote backend's rpcs can load
  after the start); the start check makes the setting fail early instead of every write.
- Nothing is minted for a remote gateway (unchanged), and the web app it serves is no longer
  handed the token.
- The demo role denies every write rpc it lists (27 names in `ahto_rpcs_deny`), so it starts with
  no token and lists no write tool. A write rpc added to ahto later stops the demo from starting
  until it is denied there, which is the intended direction.

Built: src/protocol/invoke.go (`allowWrite`, `errRemoteWrite`, `remoteBind` removed),
src/protocol/http.go (guard, `forwarded`), src/protocol/principal.go (`Caller.Trusted` removed),
src/protocol/registry.go (`openWrites`, `openWritesError`), src/protocol/ui.go (no token with
`allow_remote`), src/protocol/config.go (field docs; `WideTrustedProxies` removed),
deploy/ansible/roles/ahto/defaults/main.yml (deny list), docs/gateway.md, docs/security.md.

Tests (Mac, 2026-12-11): src/protocol/remotewrite_test.go (truth table with the pinned case
flipped: a loopback bind refuses a write without the token, from a loopback caller too, and
passes with it; a write rpc that loads after the start is refused; a forwarded write through the
router is refused with `remote_write` and passes with the token; the guard's locality cases,
among them a `Host` rewritten to localhost from another machine and a listed proxy peer; the
start refusal and the four configurations that start), src/protocol/ui_test.go (no token in the
page with `allow_remote`), cli/remote_write_test.go (every write rpc and every audit class over
REST, gRPC and MCP without the token; with the token; a caller on this machine, a loopback bind,
a forwarded request and a trusted proxy without the token refused; the demo role's own config
starts, refuses to start without its deny list, and starts with a token instead),
cli/serve_restart_caller_test.go and cli/settings_test.go (run with a token).

Consequences:

- The container image sets `AHTO_PROTOCOL_ALLOW_REMOTE=true` with no token, and the Helm chart
  uses the image's setting. Both now refuse to start until the operator sets
  `AHTO_PROTOCOL_WRITE_TOKEN`, turns sign-in on, or denies every write rpc. Before, their writes
  from a published port were refused already (the peer is the bridge address) and a caller inside
  the container could write without a token.
- An operator who listed a proxy or bridge address in `trusted_proxies` to let it write now sets
  a write token or turns sign-in on.
- A remote browser with sign-in off reads only, as before for remote callers.

## Update 2026-12-11 (second): installs keep starting, locality needs the token

Asked: an upgrade must never leave a running install refusing to start. The container image
(deploy/docker/Dockerfile sets `AHTO_PROTOCOL_ALLOW_REMOTE=true`) and the Helm chart (it runs
that image) set no token, so the start refusal above would stop them. Also close the remaining
case where a same-host proxy that adds no forwarding header and is not in `trusted_proxies`
makes its callers local for the settings service (`writeCaller`), a local agent run
(src/agent/service.go, the `ahto-loopback` check) and identity's lease check
(src/identity/authorize.go).

Decided and built:

- `resolveWriteToken` (cli/settings.go) mints and keeps the token for a gateway with
  `allow_remote` too, sign-in on included: the same 0600 file under the data dir, printed by
  `ahto write-token`. The CLI resolves it before the settings service is built, so that service
  sees the token. Docker and Helm installs start, and take no write without the token. The start
  refusal in `protocol.New` stays for a gateway built without the CLI. The admin listener keeps
  only an explicit `protocol.write_token` (`adminWriteToken`), so a sidecar works as before.
- The guard (src/protocol/http.go): with `allow_remote`, `Caller.Loopback` also needs the write
  token in the request. One rule covers the three sites, because identity reads
  `Caller.Loopback` and the settings and agent services read the `ahto-loopback` metadata
  written from it. The `ahto` command on this machine reads the token from the data dir and sends
  it (`callGateway`, `mcp-headers`), so it is still local. The Origin kept for passkeys still
  follows the socket. `writeCaller` also ignores the loopback metadata with `allow_remote`.
- The demo role's deny list is back to its seven names. With the minted token it starts without
  more, and a visitor's other writes keep the same `403 permission_denied` (now refused first by
  the write gate, reason `remote_write`) where denying them would have made them unknown rpcs and
  changed what the web app offers (it reads `denied_rpcs`).
- The web app has no field to enter a write token (it reads only `window.ahtoWriteToken`), so a
  browser on a gateway with `allow_remote` and sign-in off reads only. A way to enter the token
  in the app is open work for the UI (RFC 0035 status log).

Tests (Mac, 2026-12-11): cli/remote_write_test.go `TestInstallDefaultsStartClosed` reads the
demo role defaults, the Dockerfile ENV and the chart's `values.config`, builds each gateway as
`ahto serve` does, and checks a token is minted and kept, a remote write without it is refused
with `remote_write`, one with it passes the gate, and a read passes.
src/protocol/remotewrite_test.go `TestGuardLoopback` (locality needs the token) and
`TestLoopbackDecisionsNeedTheToken` (what identity's Authorize sees and the `ahto-loopback`
metadata). cli/serve_restart_caller_test.go (`writeCaller` with `allow_remote`),
cli/writetoken_test.go and cli/mcpheaders_test.go (the token for `allow_remote`).
The upgrade note is in docs/releases/README.md.

