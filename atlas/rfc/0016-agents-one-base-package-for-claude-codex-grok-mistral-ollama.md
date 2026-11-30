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
  claude:  {enabled: true, auth: subscription, model: "", sandbox: read_only, timeout: 10m}
  codex:   {enabled: true, auth: subscription, model: "", sandbox: read_only, timeout: 10m}
  grok:    {enabled: false, auth: api_key, model: grok-4, api_key: ""}
  mistral: {enabled: false, auth: api_key, model: devstral-medium-latest, api_key: ""}
  ollama:  {enabled: false, auth: none, model: qwen2.5-coder:7b, base_url: http://127.0.0.1:11434/v1}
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
