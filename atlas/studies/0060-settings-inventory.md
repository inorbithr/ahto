---
kind: study
number: 60
title: Settings inventory
status: built
date: 2026-12-08
public: true
summary: "Settings in the web UI show 54 hand-written rows of which 41 name no real key, while GET /v1/settings lists 205 keys, so about 146 gateway keys have no row; this inventories every row, pane, browser-only preference and gap, lists the wrong and confusing labels, and proposes nine panes in a logical order for approval before any building."
---

Links: Issue 1254 (the request), PRD 0002 (the UI; its Settings sections, chunks 5 and 26), RFC 0011 (settings saved from the UI), RFC 0016 (the agents pane), ADR 0005 (a server is public only as GetInfo.public says), `docs/configuration.md`.

## The question

Issue 1254 says Settings "is not organised well and lacks a great many things". Before anything is built: what does Settings show today, which gateway key does each row map to, what does a public server hide or refuse, what can the CLI set too, and what is duplicated, wrong or confusing? Then, how should it be grouped?

## What we believed

That the Settings page was a thin view over `GET /v1/settings` with a few panes missing. It is not: the page keeps its own hand-written list of rows, and that list is the main problem.

## Method

- Read `ui/app/src/settings-data.ts` (the rows), `views/settings.tsx` (the panes), `views/agents-pane.tsx` and `agents-settings.ts`, `theme.ts`, `devmode.ts` and every `localStorage` key in `ui/app/src` (main, 2026-12-08).
- Loaded the 54 rows with `rowsFor(null)` under node and compared each key with the keys the gateway lists. The gateway's list is `GET /v1/settings` on the public demo (v0.2.1, read only, 205 keys); `ahto config` of a local build prints the same keys (252 lines of YAML).
- Read `proto/ahto/settings/v1/settings.proto`, `src/settings/settings.go` (what is live, locked, secret, withheld) and `cli/settings.go` (which keys apply at once and which are locked). `src/lake/settings.go` is the lake's config struct, not the settings service.
- No gateway was started and no setting was changed. The public demo was only read.

## Result

### The numbers

| What | Count |
|---|---|
| Keys `GET /v1/settings` lists (demo, v0.2.1) | 205 |
| Apply live / after a restart | 34 / 171 (the live ones: `log.level`, `log.format` and 32 `agents.*`) |
| Secrets (shown as a fingerprint) | 10 |
| Editable on a writable (local) gateway | 168 |
| Rows hand-written in `settings-data.ts` (Environment and log 3, Gateway 19, Backends and storage 32) | 54 |
| Of those, rows whose key the gateway lists | 13 |
| Of those, rows whose key does not exist (1 `protocol.tls`, 8 `protocol.surfaces.<name>.enabled`, 1 `protocol.services.<name>.timeout`, 31 `adapters.<kind>.<field>`) | 41 |
| `agents.*` keys the Agents pane edits (of 86) | 46 |
| Gateway keys with no row anywhere (205 - 13 - 46) | about 146 |
| Browser-only preferences kept in `localStorage` | 12 groups, 2 with a control |
| Other items shown: Lake 4, Agents pane (switch, default, per-agent fields, custom APIs, MCP servers), Appearance 2, Developer mode 1, Config file 1, About | see below |

### What writes

Only two things write to the gateway: the Agents pane (`POST /v1/settings`, RFC 0016) and the per-repository sync interval (`SetSyncSchedule`). Every other row is read only and shows the default, with an Info panel that says to edit the YAML or an `AHTO_` variable and restart. `GET /v1/settings` already carries the value in effect, the source (default, file, saved, environment, flag), the variable, `apply` (live or restart), `editable`, `locked_reason`, `pending` and `secret`, so the page throws away what the API says and repeats a weaker copy by hand (`change`, `used_by`, `envVar()`, the "default" tag).

### Panes today (`ALL` in `settings-data.ts`)

| Group | Pane | Holds | Writes |
|---|---|---|---|
| ahto | Lake and repositories | 3 read-only facts, per-repository sync interval | sync interval |
| ahto | Agents and connections | agents, custom APIs, MCP servers | yes |
| ahto | Appearance | Theme, Reset | this browser |
| developer | Developer mode | one switch | this browser (parked on: Simple mode is off) |
| developer | Environment and log | 3 rows | no |
| developer | Gateway | 19 rows and two live rows (health, surfaces on) | no |
| developer | Backends and storage | 31 adapter rows, 1 timeout row, the live backend list | no |
| developer | Config file | the 54 rows as YAML text | no |
| foot | About and system | version, update check, health, shortcuts | no |

### Every hand-written row

All 54 are read only in the UI. "Row in GET /v1/settings" says whether the gateway lists that key (apply, and whether it can be edited when the gateway is writable). On a public server the list is the same but read only (`writable: false`, "settings are read only on a public gateway"), file paths are left out and `GetInfo.listen` is empty (Problem 7). The variable is `AHTO_` plus the key upper-cased, dots to underscores. The CLI and config set every real key through the config YAML or the variable, and a few through a flag (`--env`, `--log-level`, `--log-format`, `serve --listen`, `--lake`); `ahto config` prints what is in effect; there is no `ahto config set`, and a change saved from the web app goes to the saved settings file only.

| # | Pane | Label | Key | Help text as shown | Row in GET /v1/settings | Edit here |
|---|---|---|---|---|---|---|
| 1 | Environment and log | Environment | `env` | Picks the defaults below. Also --env or -e on the command line. | yes: restart, locked | no |
| 2 | Environment and log | Log level | `log.level` | The lowest level written. Also --log-level. | yes: live, editable | no |
| 3 | Environment and log | Log format | `log.format` | console for people, json for machines. Also --log-format. | yes: live, editable | no |
| 4 | Gateway | Listen address | `protocol.listen` | host:port the gateway serves every surface on. ahto serve --listen overrides it. | yes: restart, editable | no |
| 5 | Gateway | Accept remote calls | `protocol.allow_remote` | Off keeps the gateway on this machine. There is no sign-in: turn it on only behind TLS and a trusted network. | yes: restart, locked | no |
| 6 | Gateway | HTTPS | `protocol.tls` | On when both TLS files are set. Off serves plain HTTP with h2c. | no such key | no |
| 7 | Gateway | TLS certificate | `protocol.tls.cert_file` | PEM certificate file. Set it with key_file, or neither. | yes: restart, editable | no |
| 8 | Gateway | TLS key | `protocol.tls.key_file` | PEM private key file for the certificate. | yes: restart, editable | no |
| 9 | Gateway | REST | `protocol.surfaces.rest.enabled` | JSON over HTTP from the google.api.http rules. Default path / (protocol.surfaces.rest.path). | no such key | no |
| 10 | Gateway | MCP | `protocol.surfaces.mcp.enabled` | Model Context Protocol, one tool per RPC, for agents. Default path /mcp (protocol.surfaces.mcp.path). | no such key | no |
| 11 | Gateway | JSON-RPC | `protocol.surfaces.jsonrpc.enabled` | JSON-RPC 2.0, one method per RPC. Default path /rpc (protocol.surfaces.jsonrpc.path). | no such key | no |
| 12 | Gateway | OpenAPI | `protocol.surfaces.openapi.enabled` | The OpenAPI document of the REST routes. Default path /openapi.json (protocol.surfaces.openapi.path). | no such key | no |
| 13 | Gateway | WebSocket | `protocol.surfaces.ws.enabled` | Calls and streams over one WebSocket. Default path /ws (protocol.surfaces.ws.path). | no such key | no |
| 14 | Gateway | GraphQL | `protocol.surfaces.graphql.enabled` | A GraphQL schema built from the services. Default path /graphql (protocol.surfaces.graphql.path). | no such key | no |
| 15 | Gateway | MQTT | `protocol.surfaces.mqtt.enabled` | MQTT over WebSocket: publish to call, subscribe to streams. Default path /mqtt (protocol.surfaces.mqtt.path). | no such key | no |
| 16 | Gateway | gRPC | `protocol.surfaces.grpc.enabled` | Native gRPC and gRPC-Web on the same port. | no such key | no |
| 17 | Gateway | Allowed RPCs | `protocol.rpcs.allow` | Globs of full method names every surface may call. Empty allows all. | yes: restart, editable | no |
| 18 | Gateway | Denied RPCs | `protocol.rpcs.deny` | Globs of full method names no surface may call. Deny wins over allow. | yes: restart, editable | no |
| 19 | Gateway | Stream item limit | `protocol.streams.max_items` | The most items a server stream sends on a surface that collects them (REST, MCP). | yes: restart, editable | no |
| 20 | Gateway | Stream timeout | `protocol.streams.timeout` | How long a collected stream may run. | yes: restart, editable | no |
| 21 | Gateway | MCP tools allowed | `protocol.mcp.allow` | Globs of the RPCs MCP lists as tools. Empty lists all that rpcs allows. | yes: restart, editable | no |
| 22 | Gateway | MCP tools denied | `protocol.mcp.deny` | Globs of the RPCs MCP hides. | yes: restart, editable | no |
| 23 | Backends and storage | Backend call timeout | `protocol.services.<name>.timeout` | Bounds one unary call to a backend. Streams have none. Each backend also has an address and descriptors (reflection or embedded). | no such key | no |
| 24 | Backends and storage | PostgreSQL adapter | `adapters.postgres.kind` | kind: postgres under any name you choose. Shown here as postgres. | no such key | no |
| 25 | Backends and storage | PostgreSQL host | `adapters.postgres.host` | The server's host name. | no such key | no |
| 26 | Backends and storage | PostgreSQL port | `adapters.postgres.port` | The server's port. compose.yaml publishes AHTO_POSTGRES_PORT. | no such key | no |
| 27 | Backends and storage | PostgreSQL database | `adapters.postgres.database` | Required. | no such key | no |
| 28 | Backends and storage | PostgreSQL user | `adapters.postgres.user` | The role to sign in as. | no such key | no |
| 29 | Backends and storage | PostgreSQL password | `adapters.postgres.password` | A secret: {env:NAME} or {file:path}, never the password itself. | no such key | no |
| 30 | Backends and storage | PostgreSQL sSL mode | `adapters.postgres.sslmode` | disable, allow, prefer, require, verify-ca or verify-full. | no such key | no |
| 31 | Backends and storage | PostgreSQL connect timeout | `adapters.postgres.connect_timeout` | How long to wait for a connection. | no such key | no |
| 32 | Backends and storage | PostgreSQL open connections | `adapters.postgres.pool.max_open` | The most connections open at once. | no such key | no |
| 33 | Backends and storage | PostgreSQL idle connections | `adapters.postgres.pool.max_idle` | The most kept idle. | no such key | no |
| 34 | Backends and storage | PostgreSQL connection lifetime | `adapters.postgres.pool.max_lifetime` | A connection is closed after this long. | no such key | no |
| 35 | Backends and storage | PostgreSQL migrate on start | `adapters.postgres.migrations.auto` | Runs the pending migrations when the adapter opens. Off: ahto migrate up runs them. | no such key | no |
| 36 | Backends and storage | ClickHouse adapter | `adapters.clickhouse.kind` | kind: clickhouse under any name you choose. Shown here as clickhouse. | no such key | no |
| 37 | Backends and storage | ClickHouse addresses | `adapters.clickhouse.addresses` | host:port of each server. 9000 is native, 8123 is HTTP. | no such key | no |
| 38 | Backends and storage | ClickHouse protocol | `adapters.clickhouse.protocol` | native or http. | no such key | no |
| 39 | Backends and storage | ClickHouse database | `adapters.clickhouse.database` | The database to use. | no such key | no |
| 40 | Backends and storage | ClickHouse user | `adapters.clickhouse.user` | The user to sign in as. | no such key | no |
| 41 | Backends and storage | ClickHouse tLS | `adapters.clickhouse.tls` | Connect over TLS. | no such key | no |
| 42 | Backends and storage | ClickHouse compression | `adapters.clickhouse.compression` | How blocks are compressed on the wire. | no such key | no |
| 43 | Backends and storage | ClickHouse dial timeout | `adapters.clickhouse.dial_timeout` | How long to wait for a connection. | no such key | no |
| 44 | Backends and storage | ClickHouse read timeout | `adapters.clickhouse.read_timeout` | How long one query may read. | no such key | no |
| 45 | Backends and storage | DuckDB adapter | `adapters.duckdb.kind` | kind: duckdb under any name you choose. Shown here as duckdb. | no such key | no |
| 46 | Backends and storage | DuckDB database file | `adapters.duckdb.path` | Empty keeps the database in memory. | no such key | no |
| 47 | Backends and storage | DuckDB access mode | `adapters.duckdb.access_mode` | read_write or read_only. | no such key | no |
| 48 | Backends and storage | DuckDB memory limit | `adapters.duckdb.memory_limit` | DuckDB's own limit, for example 4GB. Empty is DuckDB's default. | no such key | no |
| 49 | Backends and storage | DuckDB extensions | `adapters.duckdb.extensions` | Extensions to load when it opens, for example httpfs. | no such key | no |
| 50 | Backends and storage | Parquet adapter | `adapters.parquet.kind` | kind: parquet under any name you choose. Shown here as parquet. | no such key | no |
| 51 | Backends and storage | Parquet directory | `adapters.parquet.dir` | Required. Where the files are written. | no such key | no |
| 52 | Backends and storage | Parquet create the directory | `adapters.parquet.create` | Makes the directory when it is missing. | no such key | no |
| 53 | Backends and storage | Parquet compression | `adapters.parquet.compression` | The codec of each column chunk. | no such key | no |
| 54 | Backends and storage | Parquet rows per group | `adapters.parquet.max_rows_per_group` | The most rows in one row group. | no such key | no |

Rows 1 to 3 have flags (`--env`, `--log-level`, `--log-format`). Row 4 has `ahto serve --listen`. Rows 1 (`env`) and 5 (`protocol.allow_remote`) are locked from the web app on purpose; `public` is locked too and has no row at all. Rows 24 to 54 are the PostgreSQL, ClickHouse, DuckDB and Parquet adapters of `docs/adapters.md`: the real key is the single map `adapters`, one entry per name the person chooses, so these rows are an example, not settings of this gateway.

### The other panes

| Where | Item | Label and help as shown | Gateway field | Writable here | Public server | CLI or config |
|---|---|---|---|---|---|---|
| Lake | Name | "Name": "What the lake is called." Always the text "Local lake". | none | no | same | none |
| Lake | Kept in | "Kept in": "The DuckDB database file (adapters.duckdb.path). Empty keeps the lake in memory, gone after a restart." | wrong key: the lake is Parquet under `lake.dir` | no | path hidden | `--lake`, `lake.dir` |
| Lake | Holds | "Holds": "Counted from the lake as it is now." | none (counted) | no | counts shown | `ahto repo`, `ahto storage` |
| Lake | Sync interval per repository | repository name; "Next sync ..." or "Sync is off for this repository; it is read only when asked." | `SetSyncSchedule` (the lake's `sync.json`); default `lake.sync_interval` | yes | refused | `lake.sync_interval` for the default only |
| Agents | Agents on or off | "Agents": "On. Only this machine can start a run." | `agents.enabled` | yes, live | refused: "This is a public ahto: its agents are set in its config file." | YAML, `AHTO_AGENTS_ENABLED` |
| Agents | Default agent | "Default" radio per agent | `agents.default` | yes, live | refused | same |
| Agents | Per agent: On or off, Sign in, Protocol, API key, Base URL, Sandbox, Model | as in the card | `agents.<name>.enabled, auth, protocol, api_key, base_url, sandbox, model` | yes; live except key, protocol, base URL, model ("after a restart") | refused; a key is only ever a fingerprint | YAML or `AHTO_AGENTS_<NAME>_...`; secrets, `binary` and `command` are not written while remote clients can reach it |
| Agents | Not shown: `ask_model`, `binary`, `timeout`, `models`, `agents.dispatch.*` (peers, accept, repos, egress, max runs, Firecracker) | none | about 40 keys | no | n/a | YAML only |
| Agents | Custom APIs: name, base URL, protocol, model, key | as in the form | `agents.custom.<name>.*` | yes | refused | YAML |
| Agents | MCP servers: name, type, command or URL, headers or environment | as in the form | `agents.mcp.servers.<name>.*` | yes | refused | YAML (`ahto setup` is another thing, Problem 12) |
| Appearance | Theme | "Theme": "Light, dark, or as this Mac is set." | browser `ahto.theme` | this browser | works | none |
| Appearance | Reset the layout | "Puts the theme, Developer mode and the workbench's inspector (⌘J) back to how they start, and forgets how long the lake took to read." | browser keys | this browser | works | none |
| Developer mode | Developer mode | "Shows every setting's key and Info panel, and the Gateway, Backends and Config file pages. Always on for now: Simple mode is parked." | browser `ahto.devmode` | no (parked on) | same | none |
| Config file | The file as text | "The settings as a config YAML, for --config or AHTO_CONFIG." | the 54 rows | no | same | `ahto config` prints all 205 keys |
| About and system | version, update check, health, shortcuts, links | see `views/about.tsx` | `GetInfo`, the update check | check only | same | `ahto version`, `ahto upgrade` |

### Browser-only preferences

| Key | What | Control in Settings | Cleared by Reset |
|---|---|---|---|
| `ahto.theme` | light, dark, system | Theme | yes |
| `ahto.devmode` | developer mode | Developer mode (parked) | yes |
| `ahto.workbench.inspector` | the inspector (⌘J) open or closed | none | yes |
| `ahto.lake.took` | how long the lake took to read | none | yes |
| `ahto.pins` | pinned items | none | yes |
| `ahto.agent.pick` | the agent picked in the ask bar | none | yes |
| `ahto.home.default` and the Home layouts | Home view and panel layout | none | yes |
| `ahto.search.mode` | ask bar mode | none | no |
| `ahto.workbench.explorer` | explorer panel open | none | no |
| `ahto.timebar.speed` | history playback speed | none | no |
| `ahto.canvas.tool` and the per-repository boards | canvas | none | no |
| `ahto.passkey`, `ahto.passkey.offer` | passkey registered here, offer dismissed | none | no |

The code view colours files with one highlighter (`code-highlight.ts`, about 190 languages, colours from the frame's tone tokens so light and dark repaint). There is no choice of code theme, font size, line height, wrap, line numbers or date format.

### Problems found

Wrong or stale:
1. 41 of 54 rows name a key the gateway does not have. The Config file pane writes them into a YAML that `--config` would not read as meant (`protocol.surfaces.rest.enabled`, `adapters.postgres.host`).
2. "Kept in" on Lake says the lake is a DuckDB file at `adapters.duckdb.path`, and "empty keeps the lake in memory". The lake is Parquet files under `lake.dir` (`--lake`); `adapters.duckdb.path` is unrelated. The Lake "Name" is a fixed string with no setting.
3. Labels made by lower-casing the first letter: "PostgreSQL sSL mode", "ClickHouse tLS" (`adapter()` in `settings-data.ts`).
4. Appearance's blurb says "This browser only: the layout." but it holds the theme; "Reset the layout" also resets the theme, Developer mode, pins, the agent pick and Home. The issue says there is no theme: there is (Light, Dark, System).
5. The lede says "Agents and connections are changed here" and "Most are read only"; it omits the repository sync interval, which also writes.
6. The header "54 settings · N live" counts the hand-written rows, not the gateway's 205 keys.
7. On a public server `GetInfo.listen` is empty, so "Listen address" shows `127.0.0.1:8080` tagged default: a guess that is wrong. The page cannot tell hidden from default. The demo also reports `allow_remote: true`, and the Needs strip is silenced for public on purpose.
8. "Accept remote calls" says "There is no sign-in"; the gateway has sign-in on a p2p authority member (`ahto serve --help`) and a write token.
9. The surface rows list 8 surfaces; the demo serves also `mcp_sse`, `llms`, `llms-full` and `agent`. The live "Surfaces on" row is right, the switch rows are not.
10. The Info panel says "Not read live: the gateway does not report this yet". It does: `GET /v1/settings` has the value in effect, the source and whether it needs a restart.
11. Help lines are cut to one line (`truncate`), so the second sentence of "Accept remote calls" ("There is no sign-in: turn it on only behind TLS and a trusted network.") is hidden unless Developer mode or the Info panel is open. "Backend call timeout" help mixes the timeout with "Each backend also has an address and descriptors".

Confusing:
12. "MCP" means three things: Gateway "MCP tools allowed and denied" (`protocol.mcp.allow` and `deny`, what the gateway lists to clients), Agents "MCP servers" (tools given to agents) and `ahto setup` (the gateway added to coding agents). `protocol.mcp.default_tools` and `?tools=` have no row.
13. "Allowed RPCs" against "MCP tools allowed", and "Gateway" against "Backends and storage": two panes for what is one server.
14. "ahto" against "developer": a person looking for memory, sign-in or tasks finds no pane; the groups name an audience, not a subject. Log level and format sit under "developer" though everyone changes them.
15. "Environment and log" puts `env` (locked, chosen by a flag) next to two live settings.

Duplicates (to fold):
16. Two models of a setting: `SettingRow` (hand-written, `settings-data.ts`) and `Setting` (the API row, `agents-settings.ts`). The Info panel text, `envVar()`, `change`, `used_by` and the "default" tag repeat what the API row says.
17. `yamlOf()` builds a config file from the 54 rows; `ahto config` prints the real one. One of them is wrong.
18. The Reset key list in `views/settings.tsx` is hand-kept and lags the keys the app writes (it never clears 5 of them).
19. `SURFACES` in `settings-data.ts` repeats `src/protocol/surface.go`.

Missing, from the issue, checked against the keys: Tasks and issue filing (`tasks.*`, 6 keys, among them `tasks.issues.repos`), Self-review (2), Runs and sandboxes (`runs.*` 4, `agents.dispatch.*` 17), Decisions (`decide.*` 11), Public mode (`public`), Network (`p2p.*` 13), Memory and limits (`lake.limits.query_memory`, `stage_memory`, `search_memory`, `answer_memory`, `query_threads`, `lake.parse.workers`; the Go memory limit is derived, not a key), Security (`lake.security.*` 2, `lake.webhook.secret_file`), MCP (`protocol.mcp.*`), the debugger (`debug.*` 6), what a crawl keeps (`lake.parse.*`, `lake.parquet.*`, `lake.content.*`). Updates exist already (About has the check, `ahto upgrade`). Not backed by any key: code theme, font size, density, wrap, line numbers, date and number format. People and sign-in (members, grants, sessions, passkeys) are identity RPCs and `signin.tsx`, not settings keys.

### Proposed structure

Panes in the order a person reads them, each built from the API rows (`GET /v1/settings`) filtered by key prefix, so a key can never be missing or wrong. Browser-only items live in Appearance.

| # | Pane | Holds | Keys or source |
|---|---|---|---|
| 1 | Appearance (this browser) | Theme; Code theme, Font size, Line height, Wrap and Line numbers for the file view (to add, browser keys); Developer mode; Reset, renamed "Reset browser preferences", listing what it clears | `ahto.*` browser keys |
| 2 | Lake and repositories | where it is kept (`lake.dir`, `lake.locations`), size, sync interval and per-repository schedule, what a crawl keeps (`lake.content.*`, `lake.parse.*`, `lake.derive.*`, `lake.parquet.*`), git (`lake.git.*`), webhook | `lake.*` except limits and security |
| 3 | Memory and limits | `lake.limits.*`, `lake.parse.workers`, `lake.parse.min_free_bytes`, each with what it means and what is in use now | `lake.limits.*` |
| 4 | Agents and MCP | what exists today; then the connected agents' `ahto setup` entry; `agents.dispatch.*` under "Run elsewhere"; the tools a connection lists | `agents.*`, `protocol.mcp.*` |
| 5 | Tasks, decisions and runs | tasks and issue filing, self-review, decide, runs | `tasks.*`, `self_review.*`, `decide.*`, `runs.*` |
| 6 | Security | advisory feeds, first sync, max age, what is ignored | `lake.security.*` |
| 7 | Network and sign-in | p2p node, peers, networks; members, grants, sessions | `p2p.*`, identity RPCs |
| 8 | Server | listen, remote calls, TLS, surfaces, allowed and denied RPCs, streams, rate limits, public mode, debugger, log level and format, environment, and one read-only "Adapters" table of the `adapters` map (link to `docs/adapters.md`) | `protocol.*`, `log.*`, `env`, `public`, `debug.*`, `adapters` |
| 9 | Config file and About | the real `ahto config` text; version, updates, health | `GET /v1/settings`, `GetInfo` |

Behaviour for every pane: one search over every key (label, key, variable, help); a "Changed from default" filter (source is not default); each row shows `apply` (live or needs a restart) and one list of pending restarts (the API's `pending` and `restart_needed`); reset to default per row (`UpdateSettings` `unset`); locked rows show `locked_reason`; a public server shows every row read only with one line saying why (`read_only_reason`), and a hidden value (`listen`) reads "hidden on a public server", never a default. Labels and help are written once per key in `settings-data.ts` (no values, no `change`, no `used_by`); a key without one falls back to the key and the API's text, so no key is ever unreachable.

Help style: one or two short sentences, the action first, units named, no "Also --flag" in the visible line (the flag and variable go in the Info panel); never cut a sentence with `truncate`, wrap to two lines.

## What it means

- The restructure is mostly deletion: the hand-written rows go, the panes show the API's rows, and the first chunk (Appearance) needs no gateway change.
- Questions for the maintainer: whether "developer" stays a group name; whether the nine panes are right; whether code theme and font size are browser-only (assumed yes: no gateway key).
- Nothing was built in this change. Per issue 1254 the proposal and a mock go to the maintainer for approval first; the chunks follow, each with light, dark and phone-width screenshots, Appearance first.
