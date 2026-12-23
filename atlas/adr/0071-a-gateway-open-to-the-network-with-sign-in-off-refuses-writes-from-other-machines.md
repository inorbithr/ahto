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
- The web app a gateway with `allow_remote` serves is no longer handed the token. (This first
  step minted no token for such a gateway and had the demo role deny 27 write rpcs; the second
  update below replaced both: the CLI mints the token, and the role keeps its seven names.)

Built: src/protocol/invoke.go (`allowWrite`, `errRemoteWrite`, `remoteBind` removed),
src/protocol/http.go (guard, `forwarded`), src/protocol/principal.go (`Caller.Trusted` removed),
src/protocol/registry.go (`openWrites`, `openWritesError`), src/protocol/ui.go (no token with
`allow_remote`), src/protocol/config.go (field docs; `WideTrustedProxies` removed),
docs/gateway.md, docs/security.md.

Tests (Mac, 2026-12-11): src/protocol/remotewrite_test.go (truth table with the pinned case
flipped: a loopback bind refuses a write without the token, from a loopback caller too, and
passes with it; a write rpc that loads after the start is refused; a forwarded write through the
router is refused with `remote_write` and passes with the token; the guard's locality cases,
among them a `Host` rewritten to localhost from another machine and a listed proxy peer; the
start refusal and the four configurations that start), src/protocol/ui_test.go (no token in the
page with `allow_remote`), cli/remote_write_test.go (every write rpc and every audit class over
REST, gRPC and MCP without the token; with the token; a caller on this machine, a loopback bind,
a forwarded request and a trusted proxy without the token refused),
cli/serve_restart_caller_test.go and cli/settings_test.go (run with a token).

Consequences:

- The container image sets `AHTO_PROTOCOL_ALLOW_REMOTE=true` with no token, and the Helm chart
  uses the image's setting. With this first step alone both would have refused to start; the
  second update below mints the token so they start. Before, their writes from a published port
  were refused already (the peer is the bridge address) and a caller inside the container could
  write without a token.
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
demo role defaults (applied through the steps of templates/ahto.yaml.j2 since the third update),
the Dockerfile ENV and the chart's `values.config`, builds each gateway as
`ahto serve` does, and checks a token is minted and kept, a remote write without it is refused
with `remote_write`, one with it passes the gate, and a read passes.
src/protocol/remotewrite_test.go `TestGuardLoopback` (locality needs the token) and
`TestLoopbackDecisionsNeedTheToken` (what identity's Authorize sees and the `ahto-loopback`
metadata). cli/serve_restart_caller_test.go (`writeCaller` with `allow_remote`),
cli/writetoken_test.go and cli/mcpheaders_test.go (the token for `allow_remote`).
The upgrade note is in docs/releases/README.md.

## Update 2026-12-11 (third): socket locality for identity, proxies without allow_remote

Asked: after the second update a browser on this machine sends no write token, so with
`allow_remote` and sign-in on it lost the lease bypass of identity (src/identity/authorize.go,
the lease check) and the redeeming of the `ahto ui` one-time code. A token that cannot be kept
was logged as "kept at". A same-host proxy in front of a gateway without `allow_remote` still
made its callers local and got the page with the write token.

Decided and built:

- `Caller.SocketLocal` (src/protocol/principal.go): the socket, `Host` and `Origin` are this
  machine and no proxy marked the request (no forwarding header; with `allow_remote` not a peer
  in `trusted_proxies`). It is `Loopback` without the token. Only identity reads it, through
  `Caller.LocalSocket`, for the lease check and the one-time code. This is safe for both. The
  one-time code is itself a short-lived, single-use secret that only the node's own key can
  mint, from the CLI on this machine; a wrong guess spends every live code. So the socket
  check is a second gate on a secret the caller must already hold. (The CLI turns codes off
  when `allow_remote` is on, `Owner` unset, so in a CLI-built gateway this path stays closed
  anyway.) The lease keeps a caller's view of the group current; skipping it for this machine's
  socket changes no right: the session is still checked. Writes and the `ahto-loopback`
  metadata keep the token rule.
- `persistedWriteToken` (cli/settings.go) says why a token was not kept (no data dir, or the
  file could not be written). The start log then says "not kept" and why, at warning level, and
  `ahto write-token` fails with that reason instead of printing a token that would not match.
- The guard (src/protocol/http.go) treats a request with `Forwarded`, any `X-Forwarded-*`,
  `X-Real-IP` or `CF-Connecting-IP` as not local whether or not `allow_remote` is on. Without
  `allow_remote` such a request is refused with a message that names it, so it never gets the
  page with the token. A gateway behind any proxy sets `allow_remote`. The dev server's proxy
  (ui/app/vite.config.ts) adds no forwarding header, so `mise run dev:all` is unchanged.
- Docs: listing `127.0.0.1` in `trusted_proxies` takes locality from every program on this
  machine, the `ahto` command included (docs/gateway.md, the field comment).

Tests (Mac, 2026-12-11): src/identity/code_test.go
`TestOneTimeCodeAndLeaseThroughHandlerWithAllowRemote` (through the handler: the code redeems
from this machine's socket without the token and is refused when forwarded; the non-voter lease
check lets the socket through and holds the forwarded call), src/identity/authorize_test.go (a
`SocketLocal` caller on a non-voter), src/protocol/remotewrite_test.go `TestGuardLoopback`
(`SocketLocal` per case) and `TestForwardedWithoutAllowRemote`, cli/writetoken_test.go
`TestWriteTokenNotKept`. Tests that send a forwarding header to a gateway now run it with
`allow_remote` (src/protocol/limit_test.go `serveBehindProxy`, discovery_test.go, ui_test.go).

## Update 2026-12-11 (fourth): read-only rpcs that run caller code, and the peer paths

Asked: the final review of the third update found that `FunctionService.Test` is marked
read-only (it keeps nothing) but compiles and runs the wasm module the caller sends, or one it
downloads from a URL the caller names (`TestRequest.fetch`). On a gateway with `allow_remote`
on, sign-in off and not public, an anonymous remote caller could run code through it without
the write token. Also asked: say how peer runs and the direct p2p channels relate to this rule,
and check every other read-only rpc for the same class.

Decided and built:

- `protocol.RunsCallerCode` (src/protocol/mcpbuiltin.go) names the read-only rpcs that run code
  the caller sends; today only `FunctionService.Test`. `Invoke` (src/protocol/invoke.go) sends
  such a call through `allowWrite` when `allow_remote` is on, so with sign-in off it needs the
  write token like a write and is refused with `remote_write` without it. A loopback gateway
  without `allow_remote` is unchanged. A public gateway still refuses it (the function service's
  public refusal, with the token too).
- Chosen over dropping the read-only mark of `Test`: that mark is read by the MCP tool hints
  (`readOnlyHint`), the keyed-write store (src/protocol/limit.go), the grants document, the
  identity journal (src/identity/authorize.go) and the public-mode check of a visitor; changing
  it would change all of those for one gate. `Test` is not in `openWrites`, so a gateway
  without a token still starts and refuses it per call.
- The sweep of every other read-only rpc (a GET route, `NO_SIDE_EFFECTS`, or a `read_only`
  tool hint) for the same class: runs caller-supplied code, fetches a caller-chosen URL, or
  spends budget or CPU on caller input beyond a read.
  - `RunQuery` and `StreamQuery` (client SQL): not the same class. The engine is locked down
    (src/query/browse.go `LockDown`: no files outside the lake, no network, configuration
    locked), the statement is one non-recursive `SELECT` or `WITH`, at most 60 s, under the
    query memory cap. It reads only what the other reads expose; it is the read surface the
    rule keeps open, and public mode serves it too.
  - `ExportAuditEvents` (and `ListAuditEvents`): not open. The identity service answers it to a
    signed-in admin only (src/identity/audit.go, `signedIn`); with sign-in off nobody can call it.
  - `CheckUpdate`: asks GitHub at a fixed address at most once an hour; the caller picks
    nothing. Public mode refuses it.
  - The rest (the source, security, deps, task, debug, p2p, agent and settings reads, `Watch`,
    `GetSyntax`, `PlanTasks`, `Search`) read the lake or this node's own state with the
    caller's arguments as filters; none runs caller code or fetches a caller URL.
- Peer paths: a peer run goes over the other peer's normal gRPC gateway (`dialPeer`,
  src/agent/dispatch.go), so it meets that gateway's guard, write gate and authorization;
  `Dispatch` itself needs a signed-in admin of the network (the same file, the `MDPerson`
  check). The direct p2p channels carry no gateway calls: the membership sync admits a peer by
  the member policy, asked again on every read and write (src/p2p/node.go, `handleSync`), and
  the authority channel serves voters only (src/p2p/authority/transport.go).

Tests (Mac, 2026-12-11): cli/remote_write_test.go `TestRemoteFunctionTestNeedsToken` (through
the HTTP handler: an untokened remote `function.Test` is 403 `remote_write`, with the token it
runs and answers status ok, a public gateway refuses it with and without the token; it fails
without the change). `TestRemoteWritesEveryRpc` now walks the `RunsCallerCode` rpcs too.

Update 2026-12-11 (issue 1488, gateway half): the page cannot know that sign-in off plus `allow_remote` leaves it without the token (`injectWriteToken` is skipped there), so it offered changes that were refused. Decided: `GetInfo.writes_need_token` (proto field 23) is true under the rule above (allow_remote, sign-in off, token set), computed by `Gateway.WritesNeedToken` (src/protocol/invoke.go), which is the condition `allowWrite` enforces; no second copy. A token that was sent and is wrong is now `write_token_invalid` (also under `allow_remote`, where it was `remote_write`); none sent keeps `remote_write` (allow_remote) or `write_token_required`. Found: before this, nothing limited wrong tokens per peer: `admitRequest` and `admitCall` count every request, so a guess cost one request among 200 of burst per client. Built: `Limits.WrongToken` (a `Rate`, default 5 at once then one per 12 s, the existing `limiter`), checked on REST, gRPC, MCP, MQTT (one `allowWrite` path) and the `/ws` auth frame (`checkWriteToken`); the compare runs first, so a correct token always passes and takes nothing; over the budget a wrong token is `resource_exhausted` with the wait. A request from this machine naming no client is not limited, as for the other limits. The compare stays `subtle.ConstantTimeCompare`. What the limit is: it slows the noise and the log lines of wrong tokens; it does not cap guesses, as every request still gets a right or wrong answer. The protection is the token's length (minted: 256 bits) and the per-request limits. A configured token shorter than 32 characters is logged as a warning at start (not refused). Behind a proxy, the proxy must set or overwrite CF-Connecting-IP, X-Real-IP and X-Forwarded-For (see docs/gateway.md); tests assert no token in the log or the refusal. Tests: src/protocol/writetoken_info_test.go. Not run live.

Update 2026-12-11 (issue 1387, found by the UI session in PR 1474): `ListFolders` was refused with no reason, so the page took "no reason" to mean the folder case. Found by grep for the refusal text: two places refused a folder on a remote-accepting gateway without a reason, `ListFolders` (src/source/folders.go) and a function from a folder on the server (`compile`, src/function/service.go). Decided: both build the status with `protocol.ReasonStatus` and `protocol.ReasonFolderOnRemote`; messages unchanged. Other `permission_denied` refusals of the same gateway mode (decisions, agents, debugger) are different causes and keep no reason. The wording of the three is not shared text, so nothing was folded. Tested: src/source/folders_test.go (gRPC and problem JSON), src/function/try_test.go. Docs: docs/gateway.md. Not run live.

## Update 2026-12-21: protocol.sign_in_peers

Diagram: art-3ffc1dfda29d12cbbc4d

`protocol.sign_in_peers` (off by default, needs `allow_remote`) lets a container bridge peer with a loopback Host and no forwarding header reach the sign-in begin and callback routes only (`Caller.SignInLocal`). It is not Loopback or SocketLocal, so no write and no other route opens, and `trusted_proxies` still takes locality from its peers. See RFC 0059, 2026-12-21.

## Update 2026-12-23: a read that asks for what is private

Diagram: art-9902a0a5de8bd2f98fc5 (artifacts/diagrams/lessons-in-the-role-record.json)

A role's lessons are private (RFC 0068), and a read with `include_private` answers them to the admin grant. With sign-in off there
is no grant, so on a gateway with `allow_remote` such a read needs the write token, as `FunctionService.Test` does. `Invoke` and
`AuthorizeHTTP` had the same condition written twice; it is one function now, `Gateway.gate` (src/protocol/invoke.go), and
`protocol.AsksPrivate` is the one test of the field, also for the grant check. Refused with `remote_write`. Test:
src/task/lesson_test.go `TestLessonOnAGatewayOpenToTheNetwork`, for every read that has the field.
