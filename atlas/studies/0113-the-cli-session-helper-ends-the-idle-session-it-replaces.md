---
kind: study
number: 113
title: The CLI session helper ends the idle session it replaces
status: done
date: 2026-12-16
public: true
summary: "liveSession in cli/mcpheaders.go signed in again when the kept session idled out and left the old one alive, so sessions piled up per key. It now ends the replaced session (RevokeSession, as the new session of the same key) when it knows its id; a failed end is logged and does not fail the sign-in. Not covered: a missing cache file or a cache for another gateway address, where no id is known, and a client label (issue 1636, item 2)."
---

## What was asked

Issue 1636: with several CLI and MCP helper callers, one key showed dozens of live sessions. `liveSession` kept one session per cache file and signed in again without ending the one it replaced. Wanted: end the replaced session when it is still known, touching only that session; a test that mints, invalidates and mints again; a failed end must not fail the new sign-in. A client label was also asked for.

## What was found

Checked on origin/main 06d29de5 (2026-12-16). `liveSession` (`cli/mcpheaders.go`) reads the cache, calls GetSession, and on an idle answer (OK with `NeedsReauth` or a passed idle expiry) signs in again and overwrites the cache. The idle session stays on the gateway until its life limit. Reused existing code: RevokeSession (`src/identity/sessions.go`, ends a session by id, a member only its own) and the way `endSession` in `cli/identity_addkey.go` uses it. No second revoke path was added.

The old id is only known when GetSession answered OK, so only the idle case is fixable on the client: a missing cache file or a cache for another address leaves nothing to look up. A session that GetSession no longer finds is already gone.

## What was decided

Keep the id from the GetSession answer in the idle branch, and after the new session is kept, call RevokeSession for that id under the new session (the same key, so the same person). An idle session may call only GetSession and SignOut (`idleOK`, `src/identity/authorize.go`), and SignOut would also clear the gateway's secret, so the new session does the ending. The call has a timeout (`revokeTimeout`); any error is logged and the new session is returned. No key, token file or credential is touched.

## What was built

`endReplaced` and a one-line id capture in `liveSession`; test `TestLiveSessionEndsTheSessionItReplaces` (ends the replaced session under the new session, a failed end is no failure, no kept session ends nothing). The test fails on origin/main and passes on the branch.

## Not done

The client label (issue 1636, item 2) and the piles from missing or foreign-address caches stay open.

## 2026-12-16: a later report of "sign in first", and why this change is not the cause

A gateway container updated to a build with this change, and an MCP session then got Unauthenticated "sign in first" on a read. Checked in code and in read-only gateway logs the same day.

- The helper replaces and ends a session only when GetSession answers OK for it and it is idle (`NeedsReauth`, or the idle expiry passed). That happens only under a profile with a session life (enterprise). Under the personal profile an idle session is ended by the store itself (`store.get`, `over`), GetSession then fails with Unauthenticated, and no id is known to end. An idle session of the first kind could already make only GetSession and SignOut (`idleOK`), so ending it changes its error, not whether it works.
- Two helpers on one cache file: a helper that reads the cache after another wrote a new session sees a live session and keeps it; one that read the old id earlier ends only that old id. A fresh sign-in after a gateway restart, or an old cache, fails GetSession, so nothing is ended.
- The gateway logs showed unauthenticated MCP calls with no person and no revoke line (revokes are journaled, not logged), so they neither confirm nor refute the helper. They fit a session the gateway no longer knows.
- The gap found: `mcpProxy.forward` fetched fresh headers only on HTTP 401 or 403. A call refused for an unknown session is a tool result (`isError`, HTTP 200; `protocol.toolError`), so a long-lived proxy kept the dead session id for every later call, after a container swap or a CA rekey, while a fresh `ahto mcp-headers` signed in again.
- Decided: when a forwarded call's answer is an unauthenticated tool result, drop the kept headers, fetch fresh ones by the same path as the 401/403 retry, and repeat the call once, only when the fresh headers differ from the refused ones (the gateway refused the call before it ran, and the same session would be refused again). The refusal is otherwise returned as it came. Tests: `TestMCPProxySignsInAgainOnUnauthenticatedResult`, `TestMCPProxyUnauthenticatedResultRetriesOnce`.
- Not proven live: against a real gateway after a container swap. A batch answer (JSON array) is not inspected.

## 2026-12-16: the proxy as a pane's relay (issue 1726)

Ahto Term will run `ahto mcp-proxy` for each pane. The same gap as above, wider: the proxy
fetched headers again on 401 and 403 and on the 200 unauthenticated result, but not on 404,
had no wait for a gateway that is down (a refused connection was one error reply per call,
and an agent that starts while the gateway is down got no `initialize` answer at all), no
status for a host that wants to show it, and no way to sign in for a gateway whose keys are in
a container. Checked in `cli/mcpproxy.go` at `e5c28c14` (2026-12-16). Decision, build and the
limits are in ADR 0062, section "the proxy keeps a pane connected through a gateway restart".
Evidence: `TestMCPProxyReSignsOncePerTrigger` (each of 401, 403, 404, 200 unauthenticated:
two gateway calls, two sign-ins), `TestMCPProxyWaitsForARestartedGateway`,
`TestMCPProxyRestartMidCall`, `TestMCPProxyCallWaitEndsWithOneError`,
`TestMCPProxyStartsWhileTheGatewayIsDown`, `TestMCPProxyStatusFileLifecycle`,
`TestMCPProxyKeepsHeadersOutOfFilesAndLogs`. Not proven: a real container swap with Ahto
Term; a gateway that keeps MCP sessions (the gateway is stateless today, so the proxy does
not replay `initialize` after a restart).
