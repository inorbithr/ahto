---
kind: adr
number: 69
title: An admin can restart the gateway in place by re-exec
status: accepted
date: 2026-12-09
public: false
summary: "SettingsService.RestartGateway drains the gateway through the graceful shutdown and re-execs the same program with the same argv and env, keeping the PID. It is admin only and refused on a public gateway, on Windows, when the program file is gone and when the server is not ahto serve."
---

## Context

The Settings page lists changes that wait for a restart but cannot restart anything (#1318, follows #1308). The banner needs a button that works under every way the gateway is run: systemd, Docker, Kubernetes, launchd, `serve --background` and a plain foreground process.

## Decision

- `SettingsService.RestartGateway` (`POST /v1/settings/restart`) needs `NEED_ADMIN`. `ListSettings` reports `can_restart` and `restart_blocked_reason` so the banner shows the button only when it works.
- It is refused on a public gateway, on Windows, when the program file was deleted, and when the running server is not `ahto serve`.
- A call within 5 s of the start, or within 60 s of the last restart, gets RESOURCE_EXHAUSTED. Repeated calls restart once.
- The reply is sent before the stop. The gateway then drains through the existing graceful shutdown and re-execs `os.Executable` with the process's own argv and env. The PID stays the same, so systemd, Docker, launchd and `serve --background` keep tracking it.
- The MCP tool `settings_restart_gateway` is not in the core set and is refused on pinned views.

## Alternatives rejected

- Exit and let the supervisor start it again: only `Restart=always` and `unless-stopped` restart after exit 0. A foreground or background process would stay down.
- A separate restart helper process: a second program to ship, supervise and secure, and the PID would change under the supervisor.

## Consequences

- An upgraded binary at the same path is picked up by the restart.
- It is not a sandbox: an admin already can change every setting, and the restart runs the same program file with the same arguments and environment.
- Windows keeps the manual restart.

## Update 2026-12-09: the stop is a clean stop (after #1337)

Merged with main's end handling (finishRun, restartlog, ADR 0068). A restart ends serve by
cancelling the gateway's context with no signal; serve returns no error, so finishRun records
a clean stop (`run.Stop()`) before the program is started again, and the next start reads no
unclean end. `TestFinishRunRestartIsCleanStop` (cli/ended_test.go) pins it.

## Update 2026-12-09: security review fixes (#1319)

A security review held the PR. What was found and what changed:

1. Caller check. The handler checked only a public gateway and a blocked platform. With sign-in off and `protocol.allow_remote` on, `resolveWriteToken` gives no token and `allowWrite` passes every write, so an anonymous remote caller could restart the gateway. `writeCaller` (cli/settings.go, named `restartCaller` before #1372) now refuses unless the caller is an admin (identity's `Standing`, the check `adminOf` already uses) when sign-in is on, or, with sign-in off, comes from this machine (the gateway's `ahto-loopback` metadata, the same one the agent and decide services read) or the gateway holds a write token, which `allowWrite` has then checked on every surface. `TestRestartGatewayCallerCheck` runs that exact setup over REST, gRPC and MCP behind a TLS server with a non-loopback peer and Host: refused with no token; allowed on loopback; with a write token allowed with it and refused without it. With the check removed, the anonymous case restarted over all three. `UpdateSettings` had the same gap (read from the code on 2026-12-09, #1372).
2. Floor. exec starts the new process's clock over, so the 5 s uptime floor never held across restarts. The time of the restart now crosses the exec in `AHTO_RESTARTED_AT` (the environment is the channel the program already passes to the process it becomes) and a restart less than 60 s after it is refused (`TestRestartFloorAcrossExec`). A restart by a supervisor (a new process, not our exec) starts with no such time.
3. Who asked. The log line carries `person` (the caller's id, empty with sign-in off) and `surface` (rest, grpc, mcp), taken from a new `ahto-surface` metadata the gateway sends a backend. No secret is logged.
4. Proof. `TestRestartExecLive` runs the real `restartable`, `Request`, `restartNow` and `execSelf` in a process that holds a file lock (`filelock.Lock`) and has a child process group with a grandchild. Captured on the Mac, 2026-12-09:

```
phase 1: pgid 85971 grandchild 85972 pid 85950, lock held
phase 2: pid 85950 (phase 1 pid 85950), lock taken, old child alive false, old grandchild alive false, old group gone true, restarted at 1796820862
RESULT ok
```

   CI run on Linux in a container (supervisor docker), 2026-12-09 13:12 UTC, failed this test with "old group alive or no restart time" while it passed on the Mac and on a Linux host outside a container. The check used `kill(pid, 0)` once, which also succeeds for a killed process that is a zombie (not yet reaped by its parent) and for a signal not yet delivered; the orphaned grandchild's parent is pid 1, which in a container may not reap. The test now polls up to 5 s and reads `/proc/<pid>/stat` to treat a zombie as gone. The restart code was not changed: the path does not depend on the supervisor, which only names itself in the log and the reply. The container case itself was not reproduced here (no container run was available); the fix is proven on the Mac and on a Linux host with `-race -count=10`.

   The pid stayed, the new process took the lock, and no process of the old group was left. The child was stopped by the serve function the test wrote (it cancels its child's context and waits), as serve closes what it started; the test does not prove that every child process `ahto serve` starts is stopped that way. The refusals over MCP are in `TestRestartGatewayCallerCheck`; a view pinned to a repository refuses `settings_restart_gateway` in `TestScopeRepoPin`; gRPC is in the same test as REST.

### Not proven

- tini as PID 1 in a container.
- systemd, including `Type=notify`.
- launchd.
- Windows (refused by design, never run).
- Drain under load: no test runs calls in flight during the stop.
- The exec target is not verified beyond that the file exists: a file that exists but is not the right program, or cannot run, is not detected before the old process is gone.

## Update 2026-12-09: UpdateSettings uses the same caller check (#1372)

What was asked: the caller check of RestartGateway on UpdateSettings, which checked only `readOnly()`, so with sign-in off, `protocol.allow_remote` on and no write token an anonymous remote caller could save settings (other keys and the `agents.custom` and `agents.mcp.servers` entries; secrets are off under allow_remote).

What was decided: one check, not two. `restartCaller` became `writeCaller` (cli/settings.go) and is passed to the settings service as `Options.Caller`; `UpdateSettings` calls it after the read-only check, and the restart is built on the same function. Sign-in on: an admin by `Standing`. Sign-in off: the `ahto-loopback` gateway metadata or a write token. With sign-in on, saving settings now needs an admin like the restart; before, any caller `Authorize` passed could save.

What was built and proved: `TestRestartGatewayCallerCheck` now runs both RPCs over REST, gRPC and MCP: an anonymous remote caller is refused, a loopback caller is allowed, a remote caller with the write token is allowed and refused without it, and a remote caller sending `ahto-loopback: 1`, `ahto-person` and `ahto-surface` as gRPC metadata or REST and MCP headers is still refused. With `Caller` left unset, the six refusal cases of UpdateSettings (anonymous and forged, three surfaces) saved the file. The other write RPCs were not audited here (follow-up issue).

## Update 2026-12-19: the gateway's caller keys replace any outgoing value (#1884)

`Caller.outgoing` (src/protocol/principal.go) now builds the backend's metadata from a copy of the outgoing metadata already in the context: it sets `ahto-origin`, `ahto-client`, `ahto-person` and `ahto-surface`, sets or removes `ahto-addr`, `ahto-session-id` and `ahto-loopback`, and leaves every other key as it was. Before, it appended, and `FromGateway` reads the first value of a key. No surface copies a caller's metadata into the outgoing context today; this keeps a later one from putting a value ahead of the gateway's. Test `TestOutgoingCallerKeysReplaceAnyValue`; details: Study 0129.

## Update 2026-12-19: the debug service reads the caller with protocol.FromGateway (#1893)

`src/debug/service_probes.go` had its own `incoming` helper, a copy of `protocol.FromGateway`. It is deleted; the debug probes read `ahto-person` and `ahto-origin` through `FromGateway`, so the first-value rule for the gateway's caller keys lives in one place. No other hand-rolled read of a gateway caller key remains in `src` outside tests: `queryservice` reads `authorization` and `gatewaytest` reads `idempotency-key`, neither a gateway caller key.
