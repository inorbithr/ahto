---
kind: adr
number: 71
title: A gateway open to the network with sign-in off refuses writes from other machines
status: accepted
date: 2026-12-09
public: false
summary: "With protocol.allow_remote on, a listen address that is not loopback, sign-in off and no write token, allowWrite refuses a non-read-only call unless the caller is on this machine. protocol.trusted_proxies (off by default) names socket addresses that count as this machine. Owner decision, approval apr_01M9DRN21Z0NEMJ9BNBGNB1EV4, 2026-12-09, option B."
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

Update 2026-12-11 (issue 1387, found by the UI session in PR 1474): `ListFolders` was refused with no reason, so the page took "no reason" to mean the folder case. Found by grep for the refusal text: two places refused a folder on a remote-accepting gateway without a reason, `ListFolders` (src/source/folders.go) and a function from a folder on the server (`compile`, src/function/service.go). Decided: both build the status with `protocol.ReasonStatus` and `protocol.ReasonFolderOnRemote`; messages unchanged. Other `permission_denied` refusals of the same gateway mode (decisions, agents, debugger) are different causes and keep no reason. The wording of the three is not shared text, so nothing was folded. Tested: src/source/folders_test.go (gRPC and problem JSON), src/function/try_test.go. Docs: docs/gateway.md. Not run live.
