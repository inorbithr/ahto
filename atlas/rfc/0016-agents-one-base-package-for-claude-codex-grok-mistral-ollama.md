---
kind: rfc
number: 16
title: "Agents: one base package for Claude, Codex, Grok, Mistral, Ollama and MCP"
status: accepted
date: 2026-11-27
public: false
summary: "Package src/agent runs coding agents behind one contract: Claude and Codex through their own CLIs on a subscription or a key, Grok, Mistral and Ollama through one chat client, MCP servers as tools, each switched on in the config and on the settings page."
---

## Problem

Asked by the owner on 2026-11-27: build "ahto agents". The `src/agent` package must be an
abstraction: one base agent, then one implementation each for Claude, Codex and Grok first,
with Mistral, Ollama and MCP servers in general too. The user picks a subscription or API keys.
Each agent can be switched on or off in the configuration and on the web.

What was in the repository on 2026-11-27: no agent, model or MCP-client code. A search for
`ollama`, `anthropic`, `codex` and `agent` in `src/` found only the gateway's MCP server
(`src/protocol/mcp.go`) and HTTP user agents. Nothing to fold in. The MCP Go SDK
(`github.com/modelcontextprotocol/go-sdk` v1.8.0) is already a direct module, and its client
side is used here.

What is installed (checked 2026-11-27):

| Agent | On the Mac | Notes |
|---|---|---|
| Claude | `claude` 2.1.332 | `-p --output-format stream-json --verbose` streams one JSON event per line |
| Codex | `codex-cli` 0.167.0 | `exec --json` streams one JSON event per line |
| Grok | no CLI found | the xAI API is OpenAI-style chat |
| Mistral | no CLI found | the Mistral API is OpenAI-style chat |
| Ollama | not on the Mac; installed on the build server, stopped, no models | OpenAI-style chat at `/v1` |

Smoke runs on 2026-11-27, in an empty folder, on the subscription:

- `claude -p --output-format stream-json --verbose --permission-mode dontAsk --strict-mcp-config --no-session-persistence --model haiku`
  read a file with its Read tool and answered. Lines seen: `system` (`hook_started`,
  `hook_response`, `init`, `thinking_tokens`), `assistant` (content `thinking`, `tool_use`,
  `text`), `rate_limit_event`, `user` (content `tool_result`), `result` (`result`, `is_error`,
  `num_turns`, `total_cost_usd`, `usage`).
- `codex exec --json -s read-only --skip-git-repo-check --ephemeral` ran `cat` and answered.
  Lines seen: `thread.started`, `turn.started`, `item.started` and `item.completed` with item
  types `agent_message`, `command_execution` and `error` (a warning about the user's hooks),
  `turn.completed` with `usage`.
- In subscription mode Claude runs the user's own hooks, because the subscription is read from
  the keychain and `--bare` skips the keychain. With a key, `--bare` is used and none of the
  user's hooks, plugins or memory files load.

## Proposal

### The contract (`src/agent/agent.go`)

```go
type Agent interface {
    Info() Info                                  // name, kind, auth, model, enabled
    Check(ctx context.Context) Status            // ready, or why not
    Run(ctx context.Context, t Task) (<-chan Event, error)
}

type Task struct {
    Prompt  string
    Model   string // empty: the agent's model
    Dir     string // the folder it works in
    System  string // extra system prompt, optional
    MaxTurns int   // tool rounds for the chat agents; 0 means 8
}

type Event struct {
    Kind   string    // text, tool_call, tool_result, usage, error, done
    Text   string
    Tool   *ToolCall // name, id, input JSON, output text, error flag
    Usage  *Usage    // input and output tokens, cost when the agent reports one
    Time   time.Time
}
```

A run ends with exactly one `done` event, after an `error` event if it failed, and then the
channel closes. Cancelling ctx stops the run. For a CLI agent that kills its whole process
group.

### The base (`src/agent/cli.go`, `process.go`, `chat.go`, `mcp.go`)

The CLI drivers embed `cliAgentBase` (`cli.go`), which holds the agent's settings and does the
ready check. The chat agents are one type, `chatAgent` (`chat.go`), set up per provider. There
are three transports:

- **Process**: starts a CLI in `Task.Dir` with an allow-listed environment: only the variables
  a list names pass from ahto's own environment (the basics a program needs, locale, XDG
  folders, certificates, proxies, the SSH agent and the Windows system variables), plus what
  the driver sets. A secret in ahto's environment, such as a cloud key or a forge token, never
  reaches the CLI. `src/internal/childenv` builds it, and the git package uses the same builder.
  It reads stdout as JSON lines and hands each line to the driver's parser, which turns it
  into events. It keeps the last 4 KiB of stderr for the error. Lines are capped at 8 MiB and
  the run at `timeout`. Cancel kills the process group.
- **Chat**: an OpenAI-style `/chat/completions` client with streaming (server-sent events) and
  tool calls. Grok (xAI), Mistral and Ollama all speak it. When the model asks for a tool, the
  base calls the MCP tool, sends the answer back and continues, up to `MaxTurns` rounds.
- **MCP**: a client of the MCP servers named in `agents.mcp.servers` (a command over stdio, or
  a URL over streamable HTTP). It lists their tools and calls them for the chat agents. For
  Claude the same servers go in as `--mcp-config`, and for Codex as `-c mcp_servers.*`, so every
  agent sees the same tools.

### The drivers

| Name | Transport | Subscription | Key |
|---|---|---|---|
| `claude` | Process: `claude -p --output-format stream-json --verbose` | the signed-in CLI; its environment holds only the allow list in "Process" above, plus `CLAUDE_CONFIG_DIR` and `CLAUDE_CODE_OAUTH_TOKEN` | `--bare`; the key stays in ahto: a credential proxy on 127.0.0.1 (`src/egress`, RFC 0022) adds it, and the CLI gets `ANTHROPIC_BASE_URL` and the run's token as its key; the proxy serves only that token |
| `codex` | Process: `codex exec --json --skip-git-repo-check --ephemeral` | the signed-in CLI; its environment holds only the allow list in "Process" above, plus `CODEX_HOME` | the key stays in ahto: a credential proxy on 127.0.0.1 (RFC 0022) adds it as a bearer token; the CLI gets `-c model_provider="openai" -c openai_base_url=...` and the run's token in `CODEX_API_KEY`, and the proxy serves only that token; needs codex-cli 0.167.0 or newer, else the run is refused |
| `grok` | Chat at `https://api.x.ai/v1` | not offered: there is no Grok CLI here | `api_key` |
| `mistral` | Chat at `https://api.mistral.ai/v1` | not offered | `api_key` |
| `ollama` | Chat at `http://127.0.0.1:11434/v1` | not needed (`auth: none`) | optional, for a proxy in front |

A key never reaches the log, the settings page or an answer. The settings page shows it as a
fingerprint, because `api_key` joins the secret suffixes of `src/settings`. Each key can also
come from `AHTO_AGENTS_<NAME>_API_KEY`.

"One sub only" is read as: each agent runs on exactly one way of signing in, either its
subscription or its key, never a fallback from one to the other. Running out of a
subscription's limit is an error, not a silent switch to paid keys.

**Sandbox.** A CLI agent runs read only unless `sandbox: workspace_write` is set. For Claude
that is `--permission-mode dontAsk` (only tools that need no permission, such as Read and
Grep), or `acceptEdits` for workspace_write. For Codex it is `-s read-only` or
`-s workspace-write`. Nothing ever runs with the bypass flags.

### Settings (`agents:` in the config file, and on the settings page)

```yaml
agents:
  enabled: false          # the master switch; off by default
  default: claude         # the agent a run without a name uses
  claude:  {enabled: true, auth: subscription, model: claude-sonnet-5-5, ask_model: claude-haiku-5-5, models: [claude-haiku-5-5, claude-sonnet-5-5, claude-opus-5-5], sandbox: read_only, timeout: 10m}
  codex:   {enabled: true, auth: subscription, model: "", sandbox: read_only, timeout: 10m}
  grok:    {enabled: false, auth: api_key, model: grok-4, api_key: ""}
  mistral: {enabled: false, auth: api_key, model: devstral-medium-latest, api_key: ""}
  ollama:  {enabled: false, auth: none, model: qwen3-coder:30b, base_url: http://127.0.0.1:11434/v1}
  mcp:
    servers:              # attached as tools to every agent
      ahto: {command: [ahto, serve, --stdio]}
```

Every agent has the same keys (`enabled`, `auth`, `model`, `binary`, `base_url`, `api_key`,
`sandbox`, `timeout`). `Validate` refuses a key that does not apply, for example `binary` on
`mistral` or `auth: subscription` on `grok`, so the page never shows a setting that does
nothing. The `enabled`, `default`, `auth`, `model` and `sandbox` keys apply at once when saved
on the page; the registry is rebuilt from them. Keys, binaries, URLs and MCP servers apply
after a restart.

**Public mode** (`public: true`) and a gateway with `protocol.allow_remote` turn every agent
off. An agent runs commands on the host with the owner's subscription, so only a loopback
client may start one.

### The service (`ahto.agent.v1.AgentService`)

- `ListAgents` at `GET /v1/agents`: every agent with name, kind, auth, model, enabled, ready
  and why not.
- `Run` at `POST /v1/agents/{name}/runs`: a server stream of events. Over REST it arrives as
  server-sent events. Closing the stream cancels the run. There is no separate Cancel call.
- `Ask` at `POST /v1/agents/{name}/ask`: the same run, answered once at the end with the
  final text, the usage and every event except the text deltas. It suits a client that cannot
  read a stream.
- MCP tools `agent_list_agents`, `agent_run` and `agent_ask`, from the same table as every
  other backend.
- Errors: no prompt, a `dir` that is not absolute, or a negative `max_turns` give
  InvalidArgument. An unknown agent gives NotFound. A disabled agent, or one that is not ready,
  gives FailedPrecondition with the reason from its check. A run that fails gives Aborted from
  `Ask`, and an error event then the end of the stream from `Run`. Public mode and
  `allow_remote` give PermissionDenied on every call, listing included.

## Alternatives considered

- **The vendors' HTTP APIs for Claude and Codex.** A key would work, but a subscription
  cannot: Claude and ChatGPT subscriptions are signed in through their own CLIs. The owner
  wants the subscription, so the CLIs are the transport, and on a key the same CLIs take the
  key through their environment. That also avoids a second code path per vendor.
- **An agent framework** (for example a Go port of an agents SDK). The tool loop of a chat
  agent is about a hundred lines, and a framework would add a dependency for every provider
  and model change.
- **Reading the CLIs' stored tokens and calling the API with them.** Refused: it reads
  credentials the user gave to another program, and the vendors' terms tie a subscription to
  their own clients.

## Trade-offs

- A CLI's JSON event format can change between releases. The parsers ignore unknown lines and
  fields, and the tests replay the lines recorded above. A changed format shows up as runs
  with no text rather than as crashes.
- In subscription mode Claude runs with the user's own hooks and settings. A key with `--bare`
  is the isolated mode.
- Agents are off in public mode, so the demo cannot show a live run.

## Open questions

- A Grok or Mistral CLI with a subscription, once one is installed here: add it as a Process
  driver next to the chat one.
- Whether runs should be kept in the lake, with their events, for the UI's history.

## Decision

Accepted on 2026-11-27 and built as above, in chunks: base and contract, drivers, settings and
service, live checks.

## What was built (2026-11-27)

- `src/agent`: the contract (`agent.go`), the process runner with its guards (`process.go`),
  the CLI base and the Claude and Codex drivers (`cli.go`, `claude.go`, `codex.go`), the chat
  agent (`chat.go`), the MCP client (`mcp.go`), the settings (`settings.go`), the registry
  (`registry.go`) and the gateway service (`service.go`). The service is in
  `proto/ahto/agent/v1/agent.proto`.
- The gateway (`cli/settings.go`) builds the registry from `agents:`. A save of a live key on
  the settings page sets it with `Settings.SetLive`, checks the whole section with `Validate`,
  and swaps the agents with `Registry.Reload`. A bad value is refused before anything changes.
- Details that came out of the build:
  - **No nested agents.** A CLI agent's child process gets `AHTO_AGENT_RUN` in its
    environment. A registry that sees it turns every agent off. So an `ahto serve --stdio` that
    Claude starts as an MCP server cannot start another agent.
  - **Chat quirks per provider.** Mistral refuses `stream_options`, so usage is read without
    it. The Ollama ready check asks the server's model list and says when the model is not
    pulled. Grok and Mistral are ready when a key is set.
  - **Tool names.** MCP tools reach a chat model as `<server>__<tool>`, cut to the 64
    characters the chat APIs allow. An MCP server that does not start fails the run with its
    name, rather than running without its tools.
  - **A CLI with no result.** A CLI that stops before its result line fails the run. When it
    also exited non-zero, the error is its exit status and the last 4 KB of its stderr.

## Proof (2026-11-27)

- Unit tests (`go test -race ./src/agent/ ./cli/ ./src/settings/`). They cover the parsers on
  recorded CLI lines, the arguments and environment of each CLI and subscription mode, fake
  CLI runs, the chat tool loop against a fake chat server and a real MCP server over HTTP,
  provider quirks and errors, the registry, the gateway service over gRPC with every error
  code, the live keys, and the gateway's tool table (`agent_ask`, `agent_list_agents`,
  `agent_run`).
- Live tests (`src/agent/live_test.go`, skipped unless a variable is set):
  - Ollama 0.34.3 on the build server, loopback only, on CPU, with `qwen2.5:0.5b`. A missing
    model is not ready. A plain run streamed `PONG!` with usage. A tool run called `calc__add`
    over MCP, got 42, and answered with it in two turns. The GPU had no free memory at the time,
    and Ollama's own out-of-memory error came back as the run's error.
  - The local `claude` and `codex` CLIs on their subscriptions both answered `pong`, with
    usage. The Claude run read about 22 thousand input tokens,
    because in subscription mode the CLI loads the user's own instructions.
- No Grok CLI is installed here, so `grok` runs through the xAI API with a key, as the table
  says. It was not run live because no key is set.

## Amendment: connections (2026-12-01)

### Asked

People connect agents three ways: a subscription (the `claude` or `codex` program, the
default), an Anthropic or OpenAI API key, or a custom API. They also add their own MCP
servers, with headers, and turn each on or off. All of it is managed on the app's settings
page. Grok, Mistral and Ollama stay as they are.

### Found

- Agents were set in the config file only. The settings API (RFC 0011) listed them but
  locked every map and every secret, so the UI could not add an agent or a key.
- `base_url` was refused for `claude` and `codex`, so a key could not go to another host.
- An MCP server took `command`, `url` and `env`; a URL server could not send a header, so a
  server behind a token could not be used. It could not be turned off without removing it.
- The UI had no settings client: the Settings view read `GET /v1/settings` for display only.
- DeepSeek (checked 2026-12-01, api-docs.deepseek.com, "Anthropic API" guide) serves an
  Anthropic-compatible endpoint at `https://api.deepseek.com/anthropic` that takes tool
  use, so the `claude` program can run against it. Its current models are `deepseek-flash`
  and `deepseek-v4-pro`.

### Decided

- One code path per protocol, no second driver. An API agent has a `protocol`:
  - `anthropic`: the claude driver, with the agent's `base_url`, model and key through the
    key proxy (RFC 0022). The run gets the `claude` program's tools and MCP.
  - `openai`: the existing chat driver and its tool loop.
- `deepseek` is a built-in, on by default and ready as soon as a key is set
  (`AHTO_AGENTS_DEEPSEEK_API_KEY`), `anthropic` by default.
- `agents.custom.<name>` adds an API agent with the same keys. It prefers `anthropic`.
- Grok, Mistral and Ollama keep `openai` and their drivers. Their `protocol` row exists and
  stays at the `openai` default.
- `claude` and `codex` take `base_url` in `api_key` mode, through the same key proxy.
- An MCP server takes `headers` (URL servers) and `enabled` (unset means on). Header values
  are secrets, like keys.
- The settings API edits `agents.custom` and `agents.mcp.servers` one entry at a time, and
  saves secrets write-only: never logged, never in an answer, shown as a fingerprint. It
  does this only while no remote client can reach the gateway (ADR 0022, RFC 0011).
- The page is Settings, Agents and connections (`#/settings?pane=agents`), as in the
  approved home mock: tabs for agents, custom APIs and MCP servers.
- Test reuses the ordinary ask (`POST /v1/agents/{name}/ask`) with a one-word prompt, so a
  test is a run in the run table, not a new endpoint. There is no restart button: the page
  says which changes wait for `ahto serve` to start again.

### Built

- `src/agent`: the `protocol` key, `agents.custom`, the DeepSeek built-in, `base_url` for the
  CLIs in key mode, MCP `headers` and `enabled`, and the registry building custom agents.
  An `anthropic` agent reports the `claude` program's version; an `openai` custom agent
  reports its base URL.
- `src/settings`: `Options.Entries` (maps edited one entry at a time; unsetting an entry's
  key removes it) and `Options.WriteSecrets`. `config.At` is exported for it.
- `cli/settings.go` turns both on for agents, and `WriteSecrets` only when
  `protocol.allow_remote` is off.
- `ui/app/src/agents-settings.ts` (the rows, grouped, and the saves) and
  `ui/app/src/views/agents-pane.tsx` (the pane), routed from `views/settings.tsx`.

### Proof (2026-12-01)

- `go test -tags duckdb_arrow ./src/agent/... ./src/settings/...` and golangci-lint pass.
  `src/agent/connections_test.go` covers the protocols, custom agents, DeepSeek, `base_url`
  through the proxy, MCP headers in both CLIs' formats and `enabled`. The settings tests
  cover entries, removal, write-only secrets and the refusal when remote clients can call.
- The UI: typecheck, build and `test/agents-settings.test.ts` (grouping, protocols, YAML
  spelling, names, pending rows, the read-only reasons) pass.
- The pane ran against a gateway built from this branch with a demo config and fake keys:
  screenshots at 1280 and 390 pixels, light and dark, of each tab. A save of a custom agent
  and an MCP server with a header showed the fingerprint and the restart note.

## Pinned models per job kind (2026-12-01)

**Problem.** `agents.claude.model` was empty, so the claude program chose its own model and
could drift. A caller's `--model` was a free string that a peer used unchecked, so any caller
could ask a peer for the dearest model. The run row had no model, and tokens and cost lived
only as text in an event, so cost per run could not be queried.

**Rule.** The cheapest model that does the job well, always a full id, never a floating alias:
`claude-haiku-5-5` for `ask` (read-only questions), `claude-sonnet-5-5` for `run` (edits code,
local or dispatched), `claude-opus-5-5` only when asked for. Evidence for the cheaper model:
study 0009 and RFC 0031 scored haiku the same as sonnet (8 of 8, about $0.05 a run) on the
tasks measured.

**Config shape.** `models` (the allowed ids) and `ask_model` sit next to `model` (the default,
used for `run`). Smallest shape that fits `Config`: two keys, no map. The allowed list is
`models`, or `[model]` when it is empty, so the other agents keep their defaults with a
one-entry list. Validation refuses a default or `ask_model` outside the list, a blank or
repeated entry, and a claude with no model. `ask_model` applies at once when saved.

**Checks.** One path: the service's `start`, shared by the CLI, REST, gRPC and MCP `agent_run`
and `agent_ask`. A model outside the list is `InvalidArgument` before any row. An empty
model resolves to the default for the kind. The `claude` program always gets `--model`; an
empty resolved model is an error. Dispatch is in RFC 0030. Codex is pinned the same way
(2026-12-01): `gpt-6.1-sol` by default, `gpt-6.1-terra` allowed, the ids the codex CLI
(0.167.0) lists in its own model catalog; a codex with no model fails validation. A
dispatched run: the peer sends the model it resolved on the first Dispatch message
(`DispatchResponse.model`), and the caller writes it to its row when the run starts.

**Recorded.** The runs table has `model`, `input_tokens`, `output_tokens`, `cached_tokens`,
`cost_usd` and `turns` (migration 00007), set when the run ends; the Run message has the same
fields (16 to 21). The `runs` and `run_changes` views and the `run_summary` function expose
them, so `SELECT model, sum(cost_usd) FROM runs GROUP BY model` works with no lake. The
free-text usage event and the model in the started text are gone; the live stream still
carries usage for the CLI.

**Proof.** Tests: an unlisted model is `InvalidArgument`; an empty model resolves to haiku
for ask and sonnet for run and the claude argv carries `--model`; a finished run's model,
tokens and cost read back over SQL.

**Limits.** `run_summary` is a function, not a view; the SQL form queries `runs`. The
caller's own row of a dispatched run keeps the requested model (empty when the peer's default
was used); the peer's row has the resolved one. Whether the pinned claude CLI (2.1.332)
accepts these full ids was not run: it ships its binary in a platform package, and no live
run was made, so it is unverified.

## Status log

- 2026-11-27: opened, design shown to the owner as a page, then built.
- 2026-11-27: built and proved. The live Ollama, Claude and Codex runs passed. The Grok and
  Mistral keys are not set, so those two are proved against the fake chat server only.
- 2026-11-30: the CLI environment changed from a deny list to an allow list ("Process" above).
  A test sets a cloud secret and a forge token in ahto's environment and checks that neither
  reaches a Claude, Codex or MCP server process, unless an MCP server's config names it.
- 2026-11-30: in API key mode the Claude key no longer enters the CLI's environment. Each run
  starts a credential proxy on 127.0.0.1 that sets the real key on the way to the API; the CLI
  holds a placeholder (RFC 0022).
- 2026-11-30: in API key mode the CLI holds the run's token in place of the placeholder, and
  the credential proxy serves only that token. Codex also gets `-c model_provider="openai"`
  and is refused in API key mode below codex-cli 0.167.0 (RFC 0022).
- 2026-12-01: connections: custom API agents, a protocol per API agent, DeepSeek, `base_url`
  for the CLIs, MCP headers and `enabled`, and the Agents and connections settings page
  (above, and ADR 0022).
- 2026-12-01: pinned models per job kind, checked on dispatch and recorded per run (above).
- 2026-12-04 (issue 794): the default ollama model changed from `qwen2.5-coder:7b` to
  `qwen3-coder:30b` (`agent.OllamaDefault`, the only place the name is set in code). Found: on
  Ollama 0.40.21 `qwen2.5-coder:7b` and `:1.5b` return the tool call as JSON text, not as
  `tool_calls`, so the tool loop ended the run with that text; `qwen3:1.7b` and `qwen3-coder:30b`
  make structured calls. The ollama.com library lists `tools` for qwen3 and qwen3-coder
  (checked 2026-12-04). Chosen: qwen3-coder:30b (Apache-2.0, 3.3B active parameters, runs on a
  CPU); `qwen3:1.7b` is named in the docs for a small machine. Built: `Check` asks `/api/show`
  and reports "no tool calling" when the model lists capabilities without `tools` (an older
  server that lists none is not blamed). Limit, found live: `/api/show` lists `tools` for `qwen2.5-coder:7b` too, so the check cannot catch that model; only the live test (`TestLiveOllama`) does. Proved live 2026-12-04 (Ollama 0.40.21, CPU): `TestLiveOllama` passes for `qwen3-coder:30b` (tool_call, tool_result, answer 42, 2 turns, 56 s) and `qwen3:1.7b`, fails for `qwen2.5-coder:7b`. Overlap: PR 789 edits `chat.go` (the stream loop,
  `turn`) and PR 793 edits `claude.go`, `dispatch.go`, `settings.go` (`httpsURL`); this change
  touches `Check` and the `defaults` map only, so the hunks do not meet.
- 2026-12-09 (issue 1329, gateway half): `AgentService.TestMCPServer` (NEED_ADMIN) tests one
  server of `agents.mcp.servers`. Found: the Settings MCP card says "On" without checking the
  server, and there was no agent Test rpc (the agent card's Test is an Ask); the chat driver's
  `openTools` already connects, initializes and lists tools, so the call reuses it with one
  server. Decided: a failing server is an answer (`ok` false, `error`), not a gRPC error;
  unknown name is NOT_FOUND; public and remote-without-person use the service's `Refuse`; 10 s
  bound; `openTools` now follows `redirect.Policy{}` (same host only), which also hardens the
  chat agent. Secrets: every header and env value, and the words of a value (a bearer token),
  are replaced by `***` before `redact.Text`. Follow-up: switch to `redact.Values` once PR 1325
  is on main. The Test button is the UI half (issue 1329).
- 2026-12-09 (issue 1329, UI half): the Settings MCP server card has a Test button, shown only
  when `AgentService.TestMCPServer` is not in `denied_rpcs`, the gateway is not public and the
  server's row is not locked (`lockOf`); it needs no chat agent. The line under it is
  "N tools: a, b, c" or "Failed: <error>". Found live against a scratch gateway: the call read
  the servers of the last agent reload, so a server just added said "no MCP server named", and
  a header just replaced was not the one tested. Decided: `Options.SavedMCP` (cli `savedMCP`)
  reads `agents.mcp.servers` through the settings tracer, so Test opens what a restart will
  run; without it the registry's own servers are used. The response gained `tools`, the first
  eight names, for the line.
