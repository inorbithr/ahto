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
- Restarting the gateway from the UI.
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
- 2026-12-09: custom agent and MCP flow proven end to end (note above, #1311).
- 2026-12-09: Test on the MCP server card (#1329): `AgentService.TestMCPServer`, an admin call
  next to the settings calls (RFC 0016), tests a server as saved, before a restart. It takes the
  name only, never an address, and answers no header value. No change to `SettingsService`.
- 2026-12-09: the MCP Test and the agent run answer at the context bound; the SDK's 5 s cancel wait runs detached (note above, #1363).
- 2026-12-09: `mcpCall` answers at its bound too; `openTools` and `mcpCall` share `safego.Bounded` (#1376).
