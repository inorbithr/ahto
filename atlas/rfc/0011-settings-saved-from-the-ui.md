---
kind: rfc
number: 11
title: Settings saved from the UI
status: accepted
date: 2026-11-26
public: false
summary: "The gateway lists every setting with its value, default and source (GET /v1/settings) and saves changes to one saved settings file (POST /v1/settings); log level and format apply at once, the rest after a restart, and a public gateway refuses every save."
---

## Asked

Owner, 2026-11-25: load the settings on the settings page (`#/settings?pane=gateway`)
from the running gateway, and make a change "actually stick and be saved". Saves are off
in demo mode and on everywhere else. Also: the settings page is badly sorted and grouped,
and its help text is too long. "Used by", "As the running gateway reports it" and
"Change it" should be a small note that is closed by default.

## Found (code read 2026-11-26)

- The settings page (`ui/app/src/views/settings.tsx`) is a table built into the UI. Its rows are fixed. Only a few
  are live, and only through `GET /v1/base/info`: `public`, `allow_remote`, TLS and the
  surfaces (comment at line 8, help text at lines 584 to 591). Nothing is saved: each row
  says which config key or `AHTO_*` variable to change by hand.
- Settings load from these layers, a later one wins: the defaults of the environment, the
  `--config`/`AHTO_CONFIG` files, `AHTO_*` variables, then flags (`cli/cli.go`, README
  "Configuration"). Nothing kept which layer set a key.
- An `AHTO_*` variable sets a scalar only: a list cannot be given that way (`src/config`).
- The gateway has no sign-in. `public: true` is the mode for a gateway that other people
  reach, such as the demo server (README "Configuration").
- `logger.Setup` replaces the global logger. That makes `log.level` and `log.format`
  safe to change while the gateway runs. Every other key is read once at start: listeners,
  the lake, adapters and peers.

## Decided

1. **One saved settings file, as one more config layer.** It is read after the config
   files and before the `AHTO_*` variables and the flags. `AHTO_SETTINGS_FILE` names it.
   Otherwise it is `$XDG_CONFIG_HOME/ahto/settings.yaml`, then
   `~/.config/ahto/settings.yaml`. A save writes only this file, never the config files,
   so a hand-written config is never rewritten. A key set by a variable or a flag would
   override the saved value, so it is locked and the row says which variable or flag sets it.
2. **A new service, `ahto.settings.v1.SettingsService`**, on the gateway like the other
   services. So it is gRPC, Connect, REST (`GET` and `POST /v1/settings`) and two MCP
   tools (`settings_list_settings`, `settings_update_settings`).
   - **ListSettings** answers every key with:
     - the value in effect, and the value the files give now;
     - the default;
     - the source: default, file, saved, environment or flag;
     - its variable;
     - whether a change applies live or after a restart;
     - whether it is editable, and why not.
   - **UpdateSettings** works in this order:
     1. Checks all values together by loading them as the program would. One bad value
        saves nothing.
     2. Writes the file in one step with mode 0600. Taking the last key out removes the file.
     3. Applies the live keys.
3. **Live keys:** `log.level` and `log.format`. Every other key is saved and marked
   pending, and the list says `restart_needed`. Restarting from the UI was not built.
4. **Locked, with a reason:**
   - `env`.
   - `public`: saving it from the page would lock the page.
   - `protocol.allow_remote`: there is no sign-in, so opening the gateway to the network
     needs a hand edit.
   - Keys a variable or a flag sets.
   - Secrets: keys ending in password, secret, token, dsn or ssh_command. These are shown
     only as `sha256:` plus 12 hex characters.
   - Maps (adapters, locations): these are shown as "{N entries}" and edited in the config
     file.
5. **Public mode is read only.** UpdateSettings answers FailedPrecondition, the list says
   `writable: false` with the reason, and file paths are left out of every answer. The demo
   server runs public, so saves are off there. That is the "disable saves in demo mode" asked for.

## Alternatives considered

- **Rewrite the config file that set the key.** This would lose its comments and layout,
  and it could be a shared `base.yaml`. Rejected.
- **Keep settings in the lake (DuckDB).** The settings are needed before the lake opens,
  and the lake is per location. Rejected.
- **Watch the files and reload everything live.** Listeners, the lake and adapters would
  each need their own reload path. Deferred.

## Built

- `proto/ahto/settings/v1/settings.proto`, generated into `src/pb/ahto/settings/v1`.
- `src/config/trace.go`:
  - `Trace[T]`: the load plus, for each key, its value, default and the layer that set it.
  - `Fields`.
  - `Text`: a value on one line of YAML.
  - `TextSource` and `Optional`: layers.
  - `Edit`: set or unset dotted keys in a YAML document.
- `src/config/source.go`: `load` returns its layers.
- `src/settings`: the service.
- `cli/cli.go`:
  - `layers()` is the one place the sources are built. The program's load and the tracer
    both use it, so the list always matches what the program read.
  - `SavedFile`.
  - `Tracer` in the context.
- `cli/settings.go`: the service on the gateway, its Apply (the logger) and the locked keys.

## Proof

- `src/settings/settings_test.go`:
  - a list with sources and locks;
  - a secret shown as a fingerprint;
  - one bad value saves nothing;
  - refusals: a key set by a variable, a secret, an unknown key, `env`, an empty request;
  - a live save against a restart save;
  - file mode 0600;
  - unset removes the file;
  - public mode refuses saves and hides paths.
- `cli/settings_test.go`, through the gateway's REST router as `ahto serve` builds it:
  - `--listen` and `--lake` show as flag;
  - `public`, `env` and `protocol.allow_remote` are locked;
  - a POST applies `log.level` to the running logger and marks
    `protocol.streams.max_items` for a restart;
  - a bad level answers 400;
  - the next start reads the saved file, with source saved and nothing pending;
  - with `AHTO_PUBLIC=true` the list is not writable and no file is written.
- `mise run ci` passes.

## Not built yet

- More live keys, for example sync schedules and MCP tool titles.
- Restarting the gateway from the UI: the call is built (2026-12-09 note below); the button is the UI session's.
- Watching the files for changes.
- Setting a list through a variable.
- Editing maps from the UI, other than the two below.
- The UI side: the ahto-ui session does it. It fetches `GET /v1/settings`, joins rows by
  key, regroups and shortens the panes, puts "Used by / Source / Change it" in a closed
  note, and adds edit and save controls that are turned off with `read_only_reason`, plus
  a restart badge.

## Note: map entries and write-only secrets (2026-12-01)

RFC 0016's connections amendment needs two maps and their secrets saved from the UI.

- `Options.Entries` names maps edited one entry at a time: `agents.custom` and
  `agents.mcp.servers`. Each field of an entry is a row (`agents.custom.kimi.model`), and a
  header or variable is a row of its own (`agents.mcp.servers.gh.headers.Authorization`).
  The map's own row stays locked ("change one entry at a time"). Unsetting an entry's key
  removes the entry. A saved entry applies after a restart.
- `Options.WriteSecrets` lets a secret be saved. It is never shown: the value is
  `sha256:` and 12 hex characters, and an unset secret is `""`. The agents turn it on only
  while `protocol.allow_remote` is off, because remote callers have no sign-in to check.
- Nothing else changed: one bad value still saves nothing, and a public gateway refuses
  every save. ADR 0022 records why headers are secrets.

## Note: restarting the gateway from the UI (2026-12-09, issue #1318)

Asked (#1318, after #1308): an admin-only call that restarts the gateway, so the restart
banner can offer a button. It must work under the supervisors the gateway runs with, or say
it cannot, and it is refused on a public gateway.

Found (code and deploy files read 2026-12-09):

- Supervisors that exist in the repository: systemd (`deploy/ansible/roles/ahto/templates/ahto.service.j2`,
  `Restart=always`, `RestartSec=2`), Docker (`deploy/docker/compose.yaml`, `restart:
  unless-stopped`), Kubernetes (the Helm deployment), `ahto serve --background`
  (`cli/serve_background.go`, a pid file naming the child) and a plain foreground process.
  No launchd plist is shipped; a user may write one with `KeepAlive`.
- Only `Restart=always` and `unless-stopped` restart after a clean exit 0. `Restart=on-failure`,
  launchd `KeepAlive` with `SuccessfulExit=false`, a background child and a foreground process
  would stay down. So "exit and let the supervisor restart it" works under some units and
  fails under others, and a restart that depends on the unit file cannot be promised.
- `ahto serve` already stops cleanly on SIGTERM or SIGINT: `protocol.ServeListener` drains
  the calls in flight (`Server.Shutdown`, then `Close` after `shutdownTimeout`), the deferred
  closes shut the lake, the stores and the peer node, and the restart record is stopped clean
  (`cli/settings.go`, `src/protocol/server.go`).
- Every end of `ahto serve` logs its cause (signal, exit code, panic with stack; ADR 0068, study 0102),
  so a restart that a supervisor performs after an unexplained exit is distinguishable from the
  re-exec this RFC adds, which logs `restart asked for` first.
- `UpdateSettings` writes the saved file atomically before it answers, so a restart after
  a save loses nothing.

Decided:

1. **One mechanism for every supervisor: stop cleanly, then start the same program again in
   the same process (`exec`).** The process id does not change, so systemd (Type=simple),
   Docker (the program may be PID 1), Kubernetes, launchd and the pid file of `serve
   --background` all keep tracking one live process and need no policy of their own. The
   restart starts the program file at its path, so an upgraded binary is picked up. The
   alternative, exit and rely on the supervisor, is rejected for the reason above.
2. **The supervisor is detected, and only named.** From facts the process has: `INVOCATION_ID`
   (systemd), `KUBERNETES_SERVICE_HOST`, `/.dockerenv` or `container` (Docker, Podman),
   `XPC_SERVICE_NAME` other than `0` on macOS (launchd), a pid file of `serve --background`
   naming this process, else foreground. It is in the answer and the log; it does not change
   what happens.

   Over MCP, an admin connection on a default or `tools=all` view can call
   `settings_restart_gateway`. It is not in the core tool set and is refused on a pinned
   (`?pin=1`) view, so a sandboxed run cannot call it. The restart re-execs the binary at the
   same path, so an upgraded binary is picked up; it is not a sandbox.
3. **When it cannot restart, it says so.** Refused with FAILED_PRECONDITION and a reason:
   Windows (no `exec`; restart the service by hand), the program file is gone, a server that
   is not `ahto serve` (bench, `--stdio`), and a public gateway. `ListSettings` carries
   `can_restart` and `restart_blocked_reason` (a non-admin gets "only an admin restarts the
   gateway"), so the button is shown only when it would work.
4. **A new rpc, `SettingsService.RestartGateway`** (`POST /v1/settings/restart`, MCP tool
   `settings_restart_gateway`), `NEED_ADMIN` as `UpdateSettings` (RFC 0047, which decided
   settings stay admin). No change to `authorize.go`: the rpc declares its need in the proto
   and the grants table (`docs/grants.md`) was regenerated.
5. **The answer goes first.** The call replies `{restarting, supervisor}`, and 200 ms later
   asks serve to stop; the HTTP server's graceful shutdown then waits for the reply and every
   other call in flight. The exec happens after serve returned, so after the lake and stores
   closed. If the exec fails the process exits with the error and the supervisor, if any,
   takes over.
6. **Repeated clicks do not loop.** The first call arms the restart; calls while it restarts
   answer the same and restart once. A gateway within 5 seconds of its start answers
   RESOURCE_EXHAUSTED, so a script cannot make a restart loop (each exec resets the clock).
7. **Network restart is in scope.** The issue asks for it by name and an admin can already
   change every setting, so no owner decision was needed. With sign-in off, the gateway
   serves loopback callers only and the call needs the write token like any write.

Built: `proto/ahto/settings/v1/settings.proto` (rpc, `can_restart`, `restart_blocked_reason`),
`src/settings` (`RestartGateway`, `Options.Restart`, `Options.RestartBlocked`), `cli/serve_restart.go`
with unix and windows `execSelf`, the `restartable` wrapper of `ahto serve`, and the
regenerated `sdk/go`, `docs/grants.md` and `ui/app/src/api-catalog.json` (154 methods; the count in
`ui/app/test/seo.test.ts` follows).

Proof: `cli/serve_restart_test.go` (supervisor detection; blocked reasons; through the router:
not run by serve, blocked platform, public gateway and a gateway that just started are
refused, an allowed call answers before serve is asked to stop and a second call restarts
once); `src/identity/restart_test.go` (member and tasks writer 403, no session 401, admin
allowed); `TestEveryRpcAuthorize` and the grants doc test cover the new rpc. A real scratch
gateway on loopback answered a restart with 200, kept its PID, logged one listening line
again and answered `/healthz`.

Not proven live: systemd, Docker, launchd and Windows. The UI button is the UI session's.

## Note: custom agent and MCP flow proven end to end (2026-12-09, issue #1311, server half)

Asked: prove add, remove, restart, secrets and Test of a custom agent and an MCP server
through the API the Settings page uses, not only the pieces.

Found: `cli/settings_test.go` covered one save and one restart of an entry. Nothing
removed an entry, asked a saved agent, or checked logs and errors for secrets.
`RestartGateway` (#1319) was not on main, so each restart is a new gateway on the same
saved file, as the existing serve tests do. A new entry's rows are not listed until the
restart (pending entry), so the fingerprint is read after it.

Decided: one test, `TestSettingsCustomAgentAndMCPEndToEnd` in
`cli/settings_agents_e2e_test.go`, about 1 s, in the normal suite. A fake OpenAI-style
chat endpoint stands in for a provider. Test on the page is `POST /v1/agents/<name>/ask`.

Proved:

- A custom agent saved as `agents.custom.acme.*` is listed `custom`, enabled and ready
  after the restart, and not before it was added.
- An ask reaches the endpoint with the saved key and returns its answer.
- An MCP server with `headers.Authorization` shows only `sha256:` in ListSettings, in
  the save answer, in the ask error and in the logs; the saved file keeps the value (0600).
- Unsetting both entries removes them (and the secrets) from the saved file; after a
  restart the agent and every row of both entries are gone.

Finding for later: a provider that echoes the key in its own error body is relayed in an
ask error; ahto does not redact provider text.

## Note: the MCP Test answers at its bound, not 5 s later (2026-12-09, issue #1363)

Asked: `TestTestMCPServerTimesOut` failed under `-race` at 5.3 s (run 48277568685), and the
Settings Test button promises an answer within `mcpTestTimeout` (10 s).

Found, proven by a timed run against a server that never answers (bound 300 ms, MCP Go SDK
v1.9.0): `openTools` returned after 5.30 s under `-race` (5 of 5 runs; a goroutine dump at
2 s sat in `mcp/transport.go:335-338`, the `notifications/cancelled` send bounded by
`notifyCancellationTimeout`, 5 s). Without `-race` it often returned at 0.30 s, so the hold
depends on timing. `closeDeleteTimeout` (the DELETE on close, 5 s) is the same kind of wait
and is bounded the same way. The chat run path (`chatAgent.loop`) calls the same `openTools`,
so a cancelled run could be held 5 s too.

Decided: bound it once, in `openTools` (src/agent/mcp.go): the connect runs on a goroutine
(`safego.Go`) and `openTools` answers on `ctx.Done()`; the goroutine closes the toolbox when
the SDK lets it go, so it ends at the SDK's own 5 s bound and nothing leaks. Built: that, and
the test now asserts 2 s (passes `-race -count=20`). Other MCP connects (src/bench/history
`serveTools`, `claudecode.go`) are bench code against ahto's own gateway and are left alone.

### Follow-up: the same bound for the bench's `mcpCall` (2026-12-09, issue #1376)

Asked: `TestProbeTimesOut` (src/bench/history/probe_test.go) took about 5.2 s on the Mac.
Found: `mcpCall` (src/bench/history/claudecode.go) had the same cause as #1363: its 200 ms
context ended, but the SDK's 5 s cancel and close waits held the return. The earlier note left
bench code alone; the test shows it is not free to.
Decided: one helper, `safego.Bounded` (src/safego), runs a call on a goroutine and answers at
`ctx.Done()`, handing a late success to a release func. `openTools` and `mcpCall` both use it
(src/safego is a leaf package, so the bench may import it; src/agent keeps no private copy).
Built: that, a unit test for it, and the probe test now asserts 2 s. `-race -count=20` on
`TestProbe` runs in 6.5 s in total on the Mac.

## Status log

- 2026-11-26: opened, decided and built (backend); UI handed to ahto-ui.
- 2026-12-01: map entries and write-only secrets for the agents (note above, RFC 0016).
- 2026-12-09: RestartGateway built (note above, issue #1318).
- 2026-12-09: custom agent and MCP flow proven end to end (note above, #1311).
- 2026-12-09: Test on the MCP server card (#1329): `AgentService.TestMCPServer`, an admin call
  next to the settings calls (RFC 0016), tests a server as saved, before a restart. It takes the
  name only, never an address, and answers no header value. No change to `SettingsService`.
- 2026-12-09: the MCP Test and the agent run answer at the context bound; the SDK's 5 s cancel wait runs detached (note above, #1363).
- 2026-12-09: `mcpCall` answers at its bound too; `openTools` and `mcpCall` share `safego.Bounded` (#1376).
- 2026-12-12: `.env.example` rewritten and tested (docs/env-example).

## Update 2026-12-09: UpdateSettings needs a known caller (#1372)

With sign-in off, `protocol.allow_remote` on and no write token, the write gate is off, so UpdateSettings let an anonymous remote caller save settings. It now calls the same caller check as RestartGateway (`writeCaller`, `Options.Caller`): an admin with sign-in on; with sign-in off the gateway's loopback metadata or the write token. Forged `ahto-loopback`, `ahto-person` and `ahto-surface` from a remote caller do not pass. Details and proof: ADR 0069.

## Update 2026-12-12: .env.example is every variable ahto reads, and a test keeps it so

Asked: the root `.env.example` named only the compose passwords and ports (last touched 2026-11-23),
while ahto reads far more.

Found (read from `cli/envexample_test.go`'s scan and `config.Fields[Settings]`, 2026-12-12):
every setting of `Settings` is also a variable (`src/config/source.go` `Env`: `AHTO_` plus the
key, "." and "-" as "_"), which is 237 names in the gateway, lake, p2p, agent, decide, task, debug,
run and self-review sections; Go code reads 20 more through literals and `EnvPrefix + "NAME"`
(`cli/bundle.go`, `cli/queryservice.go`, `cli/cas.go`, `cli/cli.go`, `src/light/cli.go`); scripts,
compose, the Helm chart, workflows, mise and `ui/app/vite.config.ts` read about 50 more.
One thing has two names: the write token is `protocol.write_token` (`AHTO_PROTOCOL_WRITE_TOKEN`) and
`AHTO_WRITE_TOKEN` (`cli/settings.go` `resolveWriteTokenKept`, `src/bench/history/run.go`, the dev
scripts and vite). Other pairs that name one thing twice are listed in the pull request.

Decided: one file, grouped, every variable commented out with its default except the five compose
lines (`scripts/compose-env.sh` copies the file and fills the `*_PASSWORD=` lines); a credential
has an empty value and sits in one group. The five other built-in agents list no lines of their own:
they have the same keys as the Claude block. No code was renamed.

Built: `.env.example`, and `TestEnvExampleMatchesCode` in `cli/envexample_test.go`: a name Go code
holds (a setting, a literal, or a prefix plus a literal) that the file lacks fails, and so does a
name in the file that no Go code, script, chart, workflow, mise task or the UI build reads. Names ahto sets
itself are listed with the reason in `envExampleInternal`.

## Update 2026-12-22: lists from variables, and a settings folder that gives nothing

Diagram: art-4dd3a00a2337a17db01c (artifacts/diagrams/settings-from-variables.json)

Asked: `AHTO_NEVER_SHARE` must work, and an `AHTO_CONFIG` that names a folder without settings or
a missing file must stop the start and name the path.

Found (read in `src/config/source.go` and tried, 2026-12-22):

- `Env` handed every variable over as one plain YAML scalar. A setting that is a list or a map
  then never decoded: any value of `AHTO_NEVER_SHARE`, `AHTO_LAKE_LOCATIONS` and most other list
  settings stopped the settings from loading, also in the form `.env.example` documents (`[a, b]`).
  `protocol.trusted_proxies` and `protocol.sign_in_peers` did work: their type (`AddressList`) reads
  a text with commas or spaces itself.
- `Dir` skipped each file that is absent. A folder with none of them gave no settings and no error,
  so the program started with the defaults. A container runtime makes such an empty folder when the
  file to mount is missing. A path that does not exist was refused already.

Decided:

- `Env` reads the variable by the setting's type. A list or a map is YAML text, as documented. A
  list of plain values is also read with commas (`a, b`). There a quote or an empty entry is refused
  with the variable's name, because a pattern that keeps a quote matches nothing without a word.
- A list type that decodes itself keeps getting the text as it is, so every form of the two address
  settings that worked still works. New for them: `[a, b]` in a variable is read as a list.
- A list from a variable replaces the list from the files, as every later layer does.
- `Dir` refuses a folder in which it read no file, and names the folder and the files it looked
  for. **This changes one case**: a folder that is empty, or that only has another environment's
  file, started with the defaults before and now stops the start.

Rejected: a warning in the log for the empty folder (the gateway would still run without the
settings the operator wrote), and splitting on commas inside each setting's own code.

Built: `Request.Fields`, `rawValue` and the check in `Dir` (`src/config/source.go`); tests
`TestDirWithoutSettings`, `TestEnvList`, `TestEnvOwnDecoder`, `TestEnvMap`
(`src/config/config_test.go`), `TestAddressListFromVariable` (`cli/neversignin_test.go`) and
`TestNeverShareFromVariable` (`cli/neversignin_test.go`). Settings load once at start and on a
reload, so no request path changes.

## Update 2026-12-28: the list of networks waits for a restart only when it does

Diagram: art-fa2e799ab3ed3c87b566 (artifacts/diagrams/settings-networks-wait-for-no-restart.json)

Found on a throwaway gateway (main 133ecf99): after the first network was founded, `ListSettings` said `restart_needed` with
`p2p.networks` pending, although the network ran. The same after leaving one and after the switch. Networks go on and off
without a restart since 0.2.14 (RFC 0051), but the settings still compared the saved list with the one of the start.

Decided: `p2p.networks` is compared with what the P2P service runs. A node keeps what it was made with, and only its peer list
and shares change at a reload, so another listen address, a key file or a network that carries the gateway's sign-in still
waits, and is said. An empty list and one that is not written are the same, and so are a peer without the word `enabled` and an
enabled one. With networking off no network runs; the switch
says so, and the list does not wait.

Built: `networksInEffect` in `cli/settings.go`, the network's settings in `runningNode` (`cli/p2p.go`), and
`Options.InEffect` in `src/settings`, which now gets the saved value. Test: `TestNetworksWaitForNoRestart`. Settings are
listed when a person opens them, so no request path changes.
