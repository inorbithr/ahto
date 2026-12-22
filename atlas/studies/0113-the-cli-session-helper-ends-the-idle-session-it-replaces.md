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

## 2026-12-17: Claude Code stayed signed out after a key was added (the 401 gap)

Reported 2026-12-17: after a credential was added to the owner's identity (`AddCredential`,
the command line's new-key flow), some Claude Code clients of the gateway got "sign in first".
The gateway logged `code=unauthenticated` with an empty person for `task_list_tasks`,
`WatchTasks` and `WatchStatus`. Checked on origin/main `15dc33af` (2026-12-17).

- Does `AddCredential` end sessions? No. It writes one credential entry and counts the key
  (`src/identity/invites.go`); nothing calls `sessions.end`. A session is ended by `RevokeSession`,
  `SignOut`, its idle or life limit (`store.get`), a CA rekey (`Service.session`), or the removal
  of its credential from the log (`authorize`, `standing`). Revoking a credential ends its sessions
  at their next call, as `TestRevoke` says; that is right and is kept. Test
  `TestSessionSurvivesAddCredential`: the session stays live through an `AddCredential`, and a
  revoked credential's session is refused (negative control). It passes on main as well: the
  guard documents that adding a key never signs another out, so the cause is not here.
- What the client sees. `/mcp` is an invoking surface: the session is checked inside each call
  (`Options.Authorize`, `authorize.go`), and a refused call becomes a tool result with `isError`
  in an HTTP 200 (`protocol.toolError`, `call`). A client that fetches its headers from a command
  (Claude Code's `headersHelper`, `cli/mcpheaders.go`) runs the command again on an HTTP 401, not
  on a 200 tool error, so it keeps sending the dead session id. Our own `ahto mcp-proxy` already
  re-signs in on that 200 (earlier section of this study); a direct client cannot. A fresh
  `ahto mcp-headers` signs in again (it checks the kept session with GetSession), so the problem
  shows only in a client that holds one connection's headers.
- Why those calls. Every call that is not public reads the session on each call
  (`authorize.go`, `errNoSession`); only a rpc declared `NEED_PUBLIC` is answered without one. The
  list and watch calls need a session, so they are refused; calls that need none still work, which
  fits "other calls succeed". The logs do not say which of the causes above ended the session
  (revokes are journaled, not logged), so the reason it ended is not proven; the missing 401 is.
  A long-lived stream does not keep the old session: `Recheck` asks again while it runs.
- Decided and built: `Options.SessionError` (`identity.Service.SessionError`) is asked by the MCP
  transports (`viewHandler`, so `/mcp` and `/sse`) for a request that carries a session, before the
  transport runs. An unknown, ended, idle-out or revoked-credential session is answered HTTP 401
  with the same problem body ("sign in first") and `WWW-Authenticate: Ahto-Session realm="ahto"`.
  A request with no session, and a gateway with sign-in off, are untouched. The challenge scheme
  is not `Bearer`, so a client does not start an OAuth discovery the gateway does not offer.
  `Service.callerSession` is the one session lookup of `authorize` and of this check (it replaces
  an inline copy). Tests: `TestMCPUnknownSessionIs401` (fails on main with 200),
  `TestSessionSurvivesAddCredential`.
- Cost: `BenchmarkSessionError` 96-100 ns/op, 0 B/op, 0 allocs/op, once per MCP HTTP request that
  carries a session. `BenchmarkAuthorize`, `BenchmarkAuthorizeAdmin` and `BenchmarkSessionGet`
  are unchanged against main (357 vs 413-484 ns/op, 4 B/op, 1 alloc; 12.5 vs 11.4 ns/op, 0 allocs;
  the spread is machine noise, the code on that path is the same lookup).
- Not proven live: a real Claude Code client re-running `headersHelper` on this 401 (its
  documented behavior is to re-run the helper on 401; not exercised here). No gateway on the
  owner's machine was touched.

## 2026-12-17: one regenerated key, four sign-in paths, each on another key (owner report)

After the owner's key was regenerated, agent sign-in failed in several places at once. Checked in `cli/` at `15dc33af` (origin/main, 2026-12-17); nothing was run against the owner's gateway.

- The host command line signs in with `identity.owner_key_file` (`ownerKey`, `cli/ownerkey.go`); Regenerate fixed that one.
- A gateway in a container has its own `ahto`. `ahto setup --helper-prefix "docker exec ahto"` writes a `headersHelper` that runs `ahto mcp-headers` there, and with no `--agent-role` that helper (and every entry written before agent credentials) signs in with the node key of that container, the key that had been revoked.
- Every Claude Code entry whose `headersHelper` is `<prefix> ahto mcp-headers` therefore inherited the container's key, and the relay (`ahto mcp-proxy`, with or without `--headers-helper`) calls the same helper. One key, four places, and only the first was visible to the owner.
- Setup could not see it: `refresh` kept an existing helper when it looked like ahto's own shape (`checkHelper`), and it never ran it. With `--helper-prefix` and no `--mcp-url` it also dialled the port of the host's own `protocol.listen`, which says nothing about the gateway the prefix reaches.
- `explainRefusal` already named a revoked key where the log is on the machine (`keyRevoke`, `cli/ownerkey.go`, study 0119); nothing listed the keys of the other paths.

What was decided (PRD 0017, RFC 0014, ADR 0062 and 0087):

- `ahto doctor` gets an identity section (`cli/signinpaths.go`), extending the existing command: one line per path (the host command line, a container's ahto, each Claude Code entry that points at ahto, each `mcp-proxy` relay) with the key's fingerprint (`identity.KeyFingerprint`, never key material) and live or revoked on the log. A path on a container asks that `ahto` (`<prefix> ahto doctor --key-of <role>`, a hidden flag that prints the same report as JSON), so the revoke is read from the log where the key is. Revoked is a failure; an agent path on the gateway's own node key is a warning with the exact `ahto setup` line; the host command line on the node key is not flagged, since it is the default owner key and ADR 0087 makes it unrevocable on a current gateway. Reused: `logRevoke` (the lookup `explainRefusal` used, now shared), `helperFlags` (the flag reading `checkHelper` had, now shared), `proxyParts`, `claudeJSONPath` (the path `keptHelper` computed inline).
- `ahto setup --helper-prefix` without `--mcp-url` reads `protocol.listen` with `<prefix> ahto config` (as the gateway's user) and says what it took; a failed read stops with the way out. A port mapped differently on the host is the caller's to name with `--mcp-url`.
- `refresh` runs a kept helper once (`handshakeHelper`: the helper as `mcp-proxy --headers-helper` runs it, then one `tools/list`). A helper that fails, a 401 or 403, or an unauthenticated tool result is a refusal: it is replaced by the helper of this run's agent credential, the same one setup admits for a new entry (`memberSession`, `admitKey`), and only after that new helper passes the same call; otherwise the entry is left as it was, with both reasons said. `--agent-role owner` never replaces a refused helper, because the only key it could write is the node key. A helper that works is kept as before (negative control).
- A failure that is no refusal (container down, gateway unreachable) changes nothing.

Not proven live: against the owner's gateway and container; that a member credential can be admitted inside a container whose own node key is revoked (admission needs an owner sign-in there, so such a container needs a live owner key first, which doctor now says); the relay is read from Claude Code's config only, not from the status files of running proxies, and the other agents' own config files (Codex, Cursor and the rest) are not read.

## 2026-12-17: agent sign-in repair with no command (design, issue 1789)

Asked: when `ahto mcp-headers` is refused because its key was revoked, repair it without the
person running a command, with the owner approving once on a device. Checked on origin/main
`9cf6949c` (2026-12-17); read `cli/mcpheaders.go`, `cli/signinpaths.go`, `cli/ownerkey.go`,
`cli/setup.go` and RFC 0052's items and answers. Nothing was run against a gateway.

- Why the helper cannot repair itself today: `memberSessionOf` finds a key file that is refused
  and stops with "delete that file to admit a new one". With no key file, `admitKey` signs in as
  the owner (`localSession`) to call `CreateInvite`; with the owner key revoked, that call is
  what fails first. The owner key is the one thing the repair must not use, and must not need.
- Three wordings of one remedy, to fold into one function: `signinDoctor.fix`
  (`ahto setup --identity on --agent-role ...`), `agentSetup.refresh` (the helper rewrite and its
  "was refused" text) and `errNoSignIn` with the refusal text of `memberSessionOf`. The rewrite
  code exists once (`refresh`, `handshakeHelper`); the text exists three times.
- Duplicates in the key lookup (issue 1784): `cli/doctor.go` (`--key-of`), `cli/signinpaths.go`
  (`keyReport`, `keyOf`, `localKeyReport`), `cli/ownerkey.go` (`logRevoke`, `keyRevoke`,
  `explainRefusal`) and `cli/mcpheaders.go` (`signInOutcome`, `memberSessionOf`) each ask "is this
  key live or revoked, and why"; `logRevoke` is already the shared lookup and the design uses it
  as the one source for the typed reason.
- The device prompt already exists three times (join requests, RFC 0052 phone items, add-key
  with a compare code). Decided: the phone item carries it, the join request's compare code is
  reused, add-key is not used (it needs a person at the machine that holds the file). The
  phone's answer key is not an owner credential (RFC 0052), so the terminal app, which holds an
  owner credential, signs the admit digest after it verifies the phone's answer.
- Decided and written: RFC 0014 section "2026-12-17: agent sign-in repair approved once on the
  owner's device": one request filed by the helper (its fresh public key, purpose, host label),
  in memory on the gateway, nothing in the log before the owner signs; one signature over
  `ahto-admit-agent-v1`; one pending request per key; 5-minute expiry; deny backs the helper
  off; threats and the cost on the success path (none added) are tabled there; six build steps.
- Not proven: all of it; docs only. The terminal app's side is outside this repository.
- Design requirements added 2026-12-17: filing only on loopback or the local socket; a fresh key each time and a refusal of any revoked fingerprint; a request names the agent credential it replaces and the gateway verifies it on the log; proof of possession; verified and claimed fields kept apart; two options for the phone's signature (RFC 0014 R3), the owner decides.

## 2026-12-22: the log says why a session ended (issue 1774)

Diagram: art-1f3cbbfe7dd66b1b731f

Asked: one info line in the gateway log for each session that ends, with the reason, the
session id and the credential id. The two sections above looked for the cause of a "sign in first"
in the log and found nothing there: a revoke went only to the audit journal, and the other
ends (idle, life, rekey, a removed key) went nowhere.

Found, on origin/main `677afed85` (2026-12-22):

- Every end passes through `sessions.end` or `sessions.endWhere` (`src/identity/store.go`), and
  the two held a copy each of the same removal. A third way out had no function: `openStore`
  dropped sessions over a limit while it loaded the file, and left them in the file.
- The session id is a hash of the secret, so the id in a log line does not let anyone sign in.

Decided and built:

- `end` and `endWhere` take the reason, a closed list of `endReason` values, so a new caller
  cannot leave it out. Both use one `remove`; the copy is gone.
- The line is written after the session file is saved and outside the store's lock. When the save
  fails, the session has not ended and there is no line.
- `openStore` saves the file without the sessions over a limit and logs them, so a session that
  ended while the gateway was down gives one line at the next start, not one at each start. A
  failed save there does not stop the start.
- The line: `identity: session ended`, with `reason`, `session` and `credential` (both in hex).

| Reason | When |
|---|---|
| `signed_out` | the person signed out |
| `revoked` | `RevokeSession` |
| `credential_removed` | the membership log no longer holds the session's key |
| `person_removed` | the person was removed |
| `person_suspended` | the person was suspended |
| `rekey` | the session was opened before the network's CA key was replaced |
| `idle` | the personal profile's idle limit |
| `life` | the enterprise profile's life limit |
| `not_delivered` | the sign-in answer never reached the client |

One case to know when reading the log: after a person is removed or suspended, a call with the old
session can arrive before the cut runs. That call ends the session first and the line says
`credential_removed`. It is true, and the removal or suspension itself is in the membership log.

Evidence: `TestSessionEndIsLogged` (each reason but the limits; the secret is not in the log),
`TestSessionsOverALimitEndAtStart` (idle and life; two starts give one line),
`TestSessionThatDidNotEndIsNotLogged` (an unknown id; a failed write). Hot path: `Authorize` runs on
each call and logs only when it ends a session. Against main on an M4 Pro, six alternated runs:
`Authorize` 378.1 to 377.2 ns/op and `AuthorizeAdmin` 373.8 to 378.9 ns/op (4 B, 1 alloc in both),
`SessionGet` 12.30 to 12.25 ns/op and `SessionError` 103.5 to 104.1 ns/op (0 B, 0 allocs in both);
benchstat finds no significant difference.

Not proven live: a running gateway with real clients.
