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
- A call within 5 s of the start gets RESOURCE_EXHAUSTED. Repeated calls restart once.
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
