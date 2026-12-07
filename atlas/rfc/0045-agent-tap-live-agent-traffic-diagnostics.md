---
kind: rfc
number: 45
title: "Agent tap: live agent traffic diagnostics"
status: draft
date: 2026-12-04
public: false
summary: "A light, local tap in `ahto serve` that shows, live, what every agent on the machine sends to its model and what comes back: model requests and responses, tool calls, MCP calls and skill loads, with tokens, latency, cache reads and bytes. It works for any provider (Claude Code, Codex, Grok Build, a local LLM) because the primary capture is a base-URL gateway every one of them supports, built on the existing egress handler. The wire also names each skill loaded and each tool result's outcome; Claude's and Codex's own OpenTelemetry, hooks and transcripts fill in what it cannot say. Live over REST (SSE), WebSocket and an `ahto agent tap` CLI, with MCP and skill efficiency per tool. Everything stays on the machine, bodies are off by default, credentials are never recorded. Docs only until reviewed; the UI design is reviewed by the owner before anything ships."
---

# Agent tap: live agent traffic diagnostics

## Asked (owner, 2026-12-04)

A Wireshark for agents, started by `ahto serve`, very light. Live, over REST, WebSocket and the
CLI, it should show how the local agents work: inbound and outbound traffic, decoded. It must
work for any provider, a local LLM or a hosted one such as Claude; Claude Code, Codex and Grok
are the ones installed today. The point is to optimise ahto's own routes later and to know
whether agents really load and use skills and MCP tools, and how efficiently, rather than
only offering them.

The UI is designed first, as a design canvas the owner reviews in the browser, before anything
goes live. The UI lane owns it; this RFC owns capture, the event contract, the API and the CLI.

## What exists (read 2026-12-04, ahto main at 4ef70a49)

| Piece | Where | What it gives the tap |
|---|---|---|
| Egress handler | `src/egress/egress.go:75-148` (RFC 0022) | A `httputil.ReverseProxy` to one https upstream with `FlushInterval: -1`, a per-run token check and credential injection. It counts requests (`Sent()`) and records nothing else. The natural place for the tap. |
| Egress gate | `src/egress/gate.go` | A CONNECT allow-list proxy with a `Decided(host, port, allowed)` hook. It sees host and port only (no TLS interception). |
| OTLP receiver | `src/debug/otlp.go:44-47` | `POST /v1/traces` and `/v1/logs` on loopback into DuckDB; off in public or remote mode. No `/v1/metrics`. |
| Debugger | `debug.proto` `Span`, `SpanEvent`, `TraceSummary`; the UI's Debugger view | A trace and span model with a waterfall and a span inspector. The tap reuses it for a turn's timeline. |
| MCP call log | `src/protocol/calllog.go` (100 sessions, 1,000 calls, arguments cut at 2 KiB, results at 4 KiB, `maskJSON` masks secrets) | ahto's own MCP calls, seen from the server side. `ListAgentSessions` and `GetAgentSession` read it; MCP callers are refused. |
| Agent drivers | `src/agent/claude.go`, `codex.go`, `chat.go`, `process.go` | Runs ahto starts. Claude gets `ANTHROPIC_BASE_URL` from the credential proxy; Codex gets `CODEX_API_KEY`; chat agents speak the OpenAI API. Agents ahto did not start are not seen. |
| Run events | `agent.proto` `RunEvent`; `runs.duckdb` `run_events` | prompt, tool_call, tool_result, usage, answer, patch for ahto's own runs; `ListRunEvents` only, no watch. |
| Streams | `src/protocol/ws.go:22-35, 142-165`; REST SSE | A server stream goes out as SSE over REST and as WS `data`/`end`/`error` frames (64 calls per socket). `broadcast.Signal` is close-and-replace and the emitter blocks: there is no bounded queue or drop policy today. |
| CLI output | `cli/output.go`, `src/ui` | `-o text|json|jsonl|csv`; Auto, Plain, Fancy and JSON renderers on `golang.org/x/term`. `ahto agent run` and `ahto agent runs` exist; nothing follows live. |
| Setup | `cli/setup.go` | `ahto setup --agent` for claude, codex, grok, gemini, cursor and vscode; `--tap` points Claude Code and Codex at the tap (chunk 3c). |

### Duplicates and what unifies them

- **`RunEvent` and the tap's event.** Both say what an agent did. The tap's `AgentPacket` is the
  wider record; a run's tool_call, tool_result and usage events become packets with `run_id`
  set, so the tap shows ahto's own runs and outside agents in one stream. `RunEvent` stays as
  the stored run history and is not changed.
- **`AgentCall` (the MCP call log) and a packet of kind `mcp_call`.** The call log is the
  server's view of ahto's MCP tools; the tap sees the model asking for them. They join on
  tool name, arguments hash and time, so one MCP call shows both sides. No second MCP log.
- **The Debugger's spans and the turn timeline.** A turn's detail is returned as debug `Span`s
  with `SpanEvent`s (one per SSE event), so the existing waterfall and inspector draw it. No
  second trace model.

## How each provider can be seen (researched 2026-12-04)

Installed here: Claude Code 2.1.336 and codex-cli 0.167.0. Grok Build (xAI's CLI) is not
installed; its docs were read.

| Provider | Base URL | Own telemetry | Hooks | Transcripts |
|---|---|---|---|---|
| Claude Code | `ANTHROPIC_BASE_URL` (Messages API at `/v1/messages`; a subscription sign-in keeps working through it; it sends `x-claude-code-session-id`) | OTel logs with `CLAUDE_CODE_ENABLE_TELEMETRY=1`: `api_request` carries tokens, cost, `skill.name`, `mcp_server.name`, `mcp_tool.name`; bodies only with `OTEL_LOG_RAW_API_BODIES`. Without `OTEL_LOG_TOOL_DETAILS` it reports every MCP tool as `mcp_tool` and every skill as `custom_skill` (checked 2026-12-06), so the wire names them better | PreToolUse, PostToolUse, SessionStart, InstructionsLoaded and more; HTTP hooks | one JSONL per session under the user's Claude folder |
| Codex | `openai_base_url` or a `[model_providers]` `base_url` (not from a project config); a ChatGPT sign-in uses the `backend-api/codex/responses` path, so the gateway passes paths through | `[otel]` events `codex.api_request`, `sse_event`, `tool_result` | `hooks.json`, `notify` | rollout JSONL per session |
| Grok Build | `GROK_XAI_API_BASE_URL`, or a per-model `base_url` with `api_backend` `chat_completions`, `responses` or `messages` | none documented (checked 2026-12-06; an earlier draft of this RFC named an OTel switch its docs do not have) | its own hooks folder; it also reads Claude's hooks | its own sessions folder |
| Local LLMs (Ollama, llama.cpp, vLLM, LM Studio) | the server's OpenAI-compatible base URL | usually none | none | none |

What the wire carries, decoded incrementally:

- **Anthropic Messages SSE:** `message_start` (model, input usage and cache reads),
  `content_block_start` (`tool_use` with name and id), `content_block_delta`
  (`input_json_delta` for tool arguments, `text_delta`), `message_delta` (output usage, stop
  reason), `message_stop`.
- **OpenAI Responses SSE:** `response.created`, `response.output_item.added` (a
  `function_call`), `response.function_call_arguments.delta` and `.done`, `response.completed`
  (usage).
- **OpenAI Chat Completions SSE:** `choices[].delta.tool_calls[]`, and a final usage chunk when
  the request sets `stream_options.include_usage`.
- **The request side** (outbound) of all three: the model, the `tools` array (what is offered),
  the system prompt's size and the messages' sizes.

### Ranked capture

1. **Base-URL gateway (primary).** Every provider above takes a base URL, so one reverse
   proxy sees every model request and every streamed answer, for any provider. It is the only
   source that is the same for all of them and it measures real latency and bytes.
2. **The agent's own OTel (attribution).** Only the agent knows which skill it loaded and which
   MCP server a tool belongs to. Claude and Codex emit it; Grok Build documents none. The OTLP
   receiver already exists. Since 2026-12-06 the wire itself names skill loads (the `Skill`
   tool's input) and tool outcomes (the results the next request hands back).
3. **Hooks (truth for skill loads and tool outcomes).** Claude's InstructionsLoaded and
   PostToolUse say what loaded and what a tool returned, at the moment it happens.
4. **Transcripts (backfill).** For sessions that started before the tap, or with no gateway.
5. **Not chosen:** a HTTPS MITM proxy (it needs a CA installed in every agent's trust store and
   breaks pinned clients), packet capture and dtrace (TLS hides the payload), and a macOS
   Network Extension (signing, entitlements, macOS only). Each source above is opt-in and
   reversible; none of these is.

## Design

### Capture: the gateway

- `ahto serve` starts the tap on its own loopback listener, like the OTLP receiver
  (`src/debug/otlp.go:60`), never on the gateway's mux: the UI server forwards `/api/*` to
  the gateway (`src/protocol/ui.go:46`), so a route there would be reachable from a public
  front. When the gateway is public or remote callers are allowed, the listener is not
  started, nothing is mounted and no ring is allocated, so an unused tap costs nothing.
- Routes on that listener: `/tap/anthropic/...`, `/tap/openai/...`, `/tap/codex/...`
  (path-preserving, for a ChatGPT sign-in), `/tap/xai/...` and `/tap/local/<name>/...`, where
  a local upstream is named in config. The upstream set is fixed by config: it is not an open
  proxy.
- **A new `egress.Passthrough` handler, sharing the tee with `egress.Handler`.**
  `egress.Handler` checks a per-run client token and injects ahto's credential
  (`egress.go:35, 97, 124`), the opposite of what an outside agent needs. Both handlers use one
  `ReverseProxy` setup and one decoding tee (a `ModifyResponse` that wraps the body, and a
  request reader for the model, `tools` and sizes), so there is one proxy core, not two.
  `egress.Handler` gains the tee for ahto's own runs; its token check and credential injection
  stay as they are.
- **The agent's own credentials pass through.** `Passthrough` forwards the agent's
  `Authorization` and `x-api-key` to the route's fixed upstream only. They are shown masked
  (below), never stored in clear.
- **Bounds:** the request body the tap reads is capped (the gateway's body cap,
  `src/protocol/http.go:203`), gzip and other encoded bodies are decoded on the tap's side
  only, within the same cap, and the listener has the gateway's rate limit.
- **How an agent is pointed at it:**
  - Runs ahto starts are tapped by default when the tap is on: the drivers already set the base
    URL.
  - `ahto agent tap -- <command>` runs one agent with the base URL set for that process only
    (`ANTHROPIC_BASE_URL`, `OPENAI_BASE_URL` through a one-shot `-c openai_base_url=...` for
    Codex, `GROK_XAI_API_BASE_URL`). It changes no file. This is the first way in.
  - `ahto setup --agent <name> --tap` writes the same setting into the agent's user config
    and `ahto setup --agent <name> --tap=false` takes it out: `env.ANTHROPIC_BASE_URL` in
    Claude Code's `~/.claude/settings.json`, the top-level `openai_base_url` in Codex's
    `~/.codex/config.toml`. A base URL of the person's own is left as it is, on and off.
    Grok Build reads its API address from its environment only, so it is tapped in wrap
    mode; `ahto setup` gives it the MCP server and the skill.
- **Streaming stays streaming.** The tee copies bytes through unchanged and decodes them on the
  side; the agent sees the same bytes at the same time. The decoder never blocks the copy.

### Capture: attribution

- **OTel:** the OTLP receiver maps the agents' own log events into packets: Claude's
  `api_request` (with `skill.name`, `mcp_server.name`, `mcp_tool.name`), Codex's
  `codex.api_request` and `tool_result`. Grok Build documents no OpenTelemetry export
  (checked 2026-12-06). `ahto agent tap -- <command>` sets the OTLP endpoint for the
  process too. Content opt-ins (`OTEL_LOG_RAW_API_BODIES` and the like) are never set by ahto.
- **Hooks:** `ahto setup --agent claude --tap` adds HTTP hooks for SessionStart,
  InstructionsLoaded, PreToolUse and PostToolUse that post to a loopback route on `ahto serve`.
  They carry names and outcomes; tool inputs and outputs are kept only when bodies are on.
- **Transcripts:** read on request (`ahto agent tap --backfill`), never watched in the
  background in the first chunks.

### The event: `AgentPacket`

One record per thing that crossed the tap. Fields cover the design canvas's columns.

| Field | Type | Meaning |
|---|---|---|
| `seq` | int64 | Order in this node's tap, from 1. |
| `time` | Timestamp | When the tap saw it. |
| `agent` | string | `claude`, `codex`, `grok` or `local/<name>`; from the route, the User-Agent or the OTel `service.name`. |
| `provider` | string | `anthropic`, `openai`, `openai-codex`, `xai` or `local`. |
| `session_id` | string | The agent's own session id where it sends one (`x-claude-code-session-id`, Codex's and Grok's OTel session), else one the tap assigns per connection. |
| `turn_id` | string | One model request and its answer. Tool calls and results carry the turn that asked for them. |
| `run_id` | string | Set for a run ahto started. |
| `dir` | enum | `out` (agent to model or tool) or `in` (model or tool to agent). |
| `kind` | enum | `model_request`, `model_response`, `tool_call`, `tool_result`, `mcp_call`, `skill_load`, `hook`. |
| `model` | string | The model asked for. |
| `tool`, `mcp_server`, `skill` | string | Set for a tool call, an MCP call or a skill load. |
| `tokens_in`, `tokens_out` | int64 | From the provider's usage, so these are measured, not estimated. |
| `cache_read_tokens`, `cache_write_tokens` | int64 | The provider's cache usage where it reports it. |
| `latency_ms`, `ttft_ms` | int64 | Request to last byte, and request to first content byte. |
| `bytes` | int64 | Bytes on the wire for this packet. |
| `tools_offered` | repeated (`name`, `mcp_server`, `bytes`) | On a `model_response`: the tools its request offered, each with the raw size of its definition. Shared, unchanged, by every turn that offered the same set (below). |
| `tool_bytes`, `system_bytes`, `message_bytes` | int64 | On a `model_response`: raw bytes of its request's tool definitions, system prompt and instructions, and conversation. |
| `status` | string | HTTP status, or `ok` and `error` for a tool or hook. |
| `error` | string | The error, masked. |
| `headers` | repeated `Attribute` | The request's and response's headers, names and values, with secret values masked (below). Always on; they carry no prompt content. |
| `source` | enum | `gateway`, `otel`, `hooks` or `transcript`. |
| `trace_id`, `span_id` | string | Links into the Debugger's trace model. |
| `body` | string | Only when bodies are on: masked (keys and values, below), then cut to 4 KiB. |
| `body_cut` | bool | True when the body was cut. |

The request's fields ride on the reply's packet, so one packet says what a turn cost and what
it spent its context on. Agents resend the same tool list every turn, so the tap interns it: a
set is keyed by a seeded hash of each tool's name, server and size, checked for equality on a
hit, and shared by pointer; the table holds at most 256 sets and is cleared when full. The
request is read by one reader per tap while the model thinks, so the reply never waits for the
parse; when that reader's queue is full or it has stopped, the request is read when the reply
ends.

A turn's header (`AgentTurn`) adds the turn's provider, total latency, TTFT, tokens,
cache reads, the tool-definition size, and the turn's packets. A turn's detail is returned as
debug `Span`s: one span for the request, one per tool call, one for the answer, with a
`SpanEvent` per SSE event, so the Debugger's waterfall draws it unchanged.

### Efficiency

Per tool, MCP tool and skill, over a window:

| Measure | How it is measured |
|---|---|
| offered | turns whose request listed it in `tools` (or, for a skill, listed it in the skills the agent advertises) |
| loaded | skill loads the agent reported itself over OTel, on the `Skill` row only and never added to called, so a load the wire also showed as a Skill call counts once as a call (built 2026-12-06, step 3p, for Claude Code) |
| called | `tool_call` and `mcp_call` packets |
| results, errors | results matched to the row's calls by `call_id`, each counted once whichever sources report it; errors are the ones that failed (built 2026-12-06, step 3n) |
| retries | the same tool with the same arguments hash again in the same session within 3 turns, the same turn included |
| median tokens around a call | median of the calling turn's and the next turn's `tokens_in + tokens_out` |
| wasted: offered, unused | turns that offered it and never called it |
| wasted: errored | calls that failed |
| wasted: result ignored | a heuristic, labelled as one: the next turn's answer shares no 16-byte shingle with the result. Not in the first chunks. |
| tool-definition size per turn | bytes of the request's `tools` array, measured; a token figure only where the provider reports one, otherwise labelled an estimate |
| latency P50, P95, P99 | of `latency_ms` and of `ttft_ms`, per model, tool, MCP server, skill and session, nearest-rank over the packets in the window |

Skills on the wire: a skill load is a call of the agent's `Skill` tool. Since 2026-12-06 the
tap reads the skill's name from that call's `skill` input, so a `skill_load` packet says which
skill loaded (`pdf`), and its table row stays the `Skill` tool's, since that is the tool the
request offered. A request's list of skills is not read, so the table still cannot tell a
request that offered no skills from a gateway that cannot see them, and adds no marker that
would claim more.

Percentiles are exact, not sketched: the ring holds at most 4,096 packets, so a sort of a
copied window costs microseconds and runs only when asked. `ListAgentTraffic` and every
`WatchAgentTraffic` summary frame carry the same three percentiles for the current filter. A
mergeable sketch (t-digest) is needed only once packets are persisted past the ring, and comes
with that chunk.

These say whether an agent uses what ahto offers. They are the numbers ahto's own routes are
tuned against: a tool that is offered on every turn and never called costs input tokens every
turn.

### API

On `DebugService` (where `ListAgentSessions` already is), behind `agentAllowed`
(`src/protocol/agent.go:22`) like the call log, off when the gateway is public or remote callers
are allowed, admin-only when identity is on. MCP refusal is a kept list
(`cli/settings.go:203`): all five RPCs go on it, with a test that fails if a `DebugService`
RPC is missing from it.

| RPC | REST | What |
|---|---|---|
| `WatchAgentTraffic` | `GET /v1/debug/agent/traffic/watch` (SSE; WS `data` frames) | Live packets, with filters by agent, session, kind and tool. Every frame carries `dropped`, the packets this subscriber missed. |
| `ListAgentTraffic` | `GET /v1/debug/agent/traffic` | The packets the ring still holds, newest first, with the same filters. |
| `GetAgentTurn` | `GET /v1/debug/agent/traffic/turns/{turn}?session=` | One exchange of a session (its request, the tool results it handed back, the reply and the calls the reply asked for), oldest first, with its OpenTelemetry span. Each result, call, MCP call and skill load is an event of the span; a failed result has `error.type=_OTHER`, a skill load `gen_ai.tool.name=Skill` and `ahto.skill.name`. A tool result with no turn number (pushed over OTLP, as Codex's tool events are, or a hook result posted before its session had a turn) joins the turn whose reply asked for its call, when its session is the turn's or none. The span carries `gen_ai.provider.name` for the built-in routes and `gen_ai.usage.cache_write.input_tokens` when non-zero. |
| `GetAgentEfficiency` | `GET /v1/debug/agent/efficiency` | The efficiency table over the packets the ring holds, for an agent and a session. |
| `ListAgentTapSources` | `GET /v1/debug/agent-tap/sources` | Each agent and session with its capture source and whether bodies are on. |

### Live delivery

- Packets go into a fixed-size ring (4,096 packets, 256 turns with their SSE timings by
  default; set in config). Nothing is written to disk in the first chunks.
- Each subscriber has its own bounded queue (1,024). A slow subscriber loses the oldest
  packets and is told how many through `dropped`; it never slows the tap or the agent. This is
  the bounded queue the current stream code lacks; it is written once and the existing streams
  can adopt it later.
- Persistence (a `agent_packets` table in migration 00014, the same 30-day retention as runs) is
  a later chunk and opt-in.

### CLI

- `ahto agent tap` prints packets as they come, one line each: time, agent, session, direction,
  kind, model or tool, tokens in and out, latency, bytes, status. It uses `src/ui`'s Auto,
  Plain, Fancy and JSON renderers and `-o jsonl` for scripts. `--follow` is the default when
  the output is a terminal.
- `ahto agent tap -- <command>` runs one agent through the tap (above).
- `ahto agent tap turn <turn_id>`, `ahto agent tap --efficiency`, `ahto agent tap sources`.
- The design canvas shows the command as `ahto agents tap --follow`; the command is
  `ahto agent tap`, beside `ahto agent run` and `ahto agent runs`.

### Privacy and security

- **Captured traffic is customer data.** It stays on the machine: in memory, on loopback, in
  no log, trace attribute, metric label or URL. It is never sent to a peer, the network view or
  any outside service.
- **Headers are shown; secrets in them are not.** Every header is shown by name. The values of
  `Authorization`, `Proxy-Authorization`, `x-api-key`, `Cookie`, `Set-Cookie` and any header
  whose name contains `token`, `key`, `secret` or `session` are masked before a packet exists:
  the scheme stays (`Bearer`) and the secret becomes a fixed mask, so a viewer sees that a key
  was sent and which kind, never the key. Other headers (`anthropic-beta`, `anthropic-version`,
  the User-Agent, the agent's session id) are shown as sent. The gateway forwards the clear
  values only to the fixed upstream of the route.
- **Bodies are off by default.** With `--tap-bodies` they are masked and then cut to 4 KiB, and
  held only in the ring. Masking is by key, as the call log's `maskJSON` does
  (`calllog.go:297`), and by value: a scrubber masks strings shaped like keys and tokens
  (provider key prefixes, JWTs, long high-entropy strings) under any key. The scrubber is
  written once and the call log uses it too. Masking runs before the cut, so a cut never leaves
  half a secret.
- **Access:** loopback only, like the OTLP receiver; refused to MCP callers; admin-only with
  identity on; off on a public or remote-allowed gateway.
- **Not an open proxy:** the upstream set is fixed per route by config.
- Turning the tap on or off for an agent is one command each way, and `ahto setup` shows what it
  changed.

### Speed

The tap sits between an agent and its model, so it is measured, not assumed:

- The SSE decoder works on the bytes in place: it splits lines and finds the JSON keys it
  needs without building a tree, and it allocates nothing per event once warm
  (`0 allocs/op` in its benchmarks).
- The tee adds no copy on the agent's path: bytes are written to the agent first and decoded
  after.
- Targets proven by benchmarks and pprof before the gateway ships: no measurable change to
  time to first token on loopback (p99 under 1 ms added), and a decode rate well above any
  model's output rate.
- Fuzz tests for the three decoders, since they read untrusted bytes.

Measured 2026-12-04 (`BenchmarkTap` against `BenchmarkPassthrough`, the same streamed
exchange to the same loopback upstream through the tap and through its bare route, 40,000
exchanges, one core):

| | Through the tap | Bare route |
|---|---|---|
| allocs per exchange | 117 | 117 |
| request p99 | 338 µs | 327 µs |
| last reply byte to return, p99 | 52 µs | 51 µs |

The tap's only allocations are the ring's first fill (one set of buffers per slot). With the
reader stopped, so every request is parsed after its reply, the last-byte-to-return p99 is
about 84 µs: reading off the agent's path saves about 30 µs per turn.

## Not in scope

- Agents that do not take a base URL and emit no OTel. None of the four installed or researched
  ones are such.
- Changing what an agent does (blocking, rewriting or routing its calls). The tap watches; any
  later control is its own RFC.
- Sending tap data off the machine, to a peer or to InOrbit.

## Decided (owner and review, 2026-12-04)

1. The per-process `ahto agent tap -- <command>` is the first way in; `ahto setup ... --tap`
   writes an agent's config later (chunk 3), reversibly.
2. The Debugger already exists and is not duplicated: the UI is an "Agent tap" tab in the
   Debugger, a turn is drawn by its waterfall and inspector from `Span` and `SpanEvent`, and the
   tap reuses the call log's masking, `broadcast.go:9` for wake-ups, the OTLP receiver's
   listener and its mapping code (`otlp.go:190`). No second trace model, proxy core or masker.
3. Headers are shown, with secret values masked.
4. Building starts now. The UI lane builds on sample data shaped like `AgentPacket` and wires
   to the backend as each chunk merges.
5. Review changes taken in: a loopback listener, not the gateway mux; `Passthrough` beside
   `egress.Handler` with a shared tee; the MCP refusal list with a test; masking by value
   before the cut; gzip, rate limit and body cap.

## Open questions

1. The ring sizes, and whether to persist at all (chunk 4).

## Chunk plan

| Chunk | What | Proof |
|---|---|---|
| 1 | The three SSE decoders and the request reader, as a package with no I/O | table tests from recorded streams with secrets removed, fuzz, `0 allocs/op` benchmarks |
| 2 | `egress.Passthrough` and the shared tee, the loopback listener and its `/tap/...` routes, header and value masking, the ring with percentiles, `ListAgentTraffic` and `WatchAgentTraffic`, `ahto agent tap` and `ahto agent tap -- <command>` | integration tests through a real gateway to a local fake upstream, the time-to-first-token benchmark, pprof |
| 3 | OTel mapping, hooks, `GetAgentTurn` spans, `GetAgentEfficiency`, `ahto setup --tap` and Grok in setup | tests per provider's event shapes, the efficiency table on a recorded session |
| 4 | The UI, after the owner approves the design; transcript backfill; opt-in persistence (migration 00014) | the UI lane's checks; migration up and down |

## Status log

- 2026-12-04: drafted from the research above. The UI lane's design canvas is with the owner.
  Nothing is built.
- 2026-12-04: review agreed with changes (taken in above); the owner approved the per-process
  wrapper first, asked for headers to be shown with secrets masked, for the Debugger to be
  reused rather than duplicated, and for latency P50, P95 and P99; building started (chunk 1).
- 2026-12-04: chunk 1 built (PR 694): `src/agenttap` reads Messages, Responses and Chat
  Completions streams and whole replies, and the request's tools and sizes. 0 allocs/op on
  200 KiB streams at about 630 to 1,400 MB/s on one core: 2.6× today's chat-agent loop on the
  same stream, and request reading 2.3× `encoding/json`. Six fuzz targets ran with no
  crashers. Found while building: the chat agent's SSE loop and four per-agent usage structs
  repeat what the package reads; both are follow-ups. Next is chunk 2, the gateway.
- 2026-12-04: chunk 2 built (the gateway, CLI and API; one pull request after PR 694).
  `ahto serve` runs the tap on `127.0.0.1:4319` (`--tap-listen off` turns it off,
  `--tap-bodies` keeps masked bodies) through the one loopback server the OTLP and pprof
  listeners now share. Its routes are the provider API roots (`/tap/anthropic`, `/tap/openai`,
  `/tap/codex`) and `local/<name>` for models on this machine, each a passthrough that keeps
  the agent's own credential. `ListAgentTraffic` and `WatchAgentTraffic` read the ring with
  P50, P95 and P99 and say where the tap listens; both are on the public deny list and, with
  sign-in on, admin only, as the agent service's runs are (a member was not refused before
  this chunk; a test row now fails without it). `ahto agent tap` lists the newest calls, oldest
  first, with the summary; `--follow` prints each call as it ends (opt-in, not the terminal
  default the CLI section above planned); `-o jsonl` and `csv` serve scripts; `ahto agent tap
  -- <command>` sets `ANTHROPIC_BASE_URL` and, for codex, `openai_base_url` by its sign-in, and
  returns the agent's exit code. Measured on one core: a watched packet goes from ring to wire
  in about 0.56 µs with 0 allocations; the default list page from a full ring takes about
  58 µs and 14 allocations; through the tap a streamed exchange allocates exactly what the bare
  route does (table above). Race tests passed 5 runs. Found while building: `ListAgentSessions`
  and `GetAgentSession` (the OTLP sessions, which can carry prompts) are not admin only, and
  three test buffers and a loopback check repeat shared helpers; all are follow-ups. Next is
  chunk 3: `GetAgentTurn`, the efficiency table, `ahto setup --tap` and Grok in wrap mode.
- 2026-12-06: main merged into chunk 2's branch. Main opened debug reads under
  `protocol.allow_remote` once sign-in is on. The debug server is marked remote on that path
  too, so the agent session log and the tap's traffic stay readable on this machine only. The
  tap does not start under `allow_remote` (`--tap-listen` set there is an error). The
  allow_remote sign-in test no longer marks the server itself and fails if the open path does
  not mark it. The side-listener server limits are folded into `loopback.Run`, the one server
  the OTLP receiver, the remote intake, the tap and pprof start, each with its write timeout
  (none for the tap and pprof, which stream).
- 2026-12-06: follow-ups after chunk 2 merged. The agent session log reads
  (`ListAgentSessions`, `GetAgentSession`) are now admin only when identity is on, the same rule
  as the agent traffic reads (`adminOnly` in `src/identity/authorize.go`), with member and admin
  rows in `TestAuthorize`. Three locked test log buffers fold onto `testwait.Buffer`. The bundle
  fetch already used `loopback.HTTPSOrLocal`, and `agent.Config.Local` is a different rule (any
  loopback host, no scheme check), so neither needed a change.
- 2026-12-06: chunk 3a built, `GetAgentTurn`. Asked: one exchange of a session with its
  span, so a slow or failed turn can be read whole. Found: a turn number is per session, and
  the tap's session map clears after 4,096 sessions, so a number can come round again; the
  OTLP receiver (`src/debug/otlp.go`) and the stored-span reader (`service.go`) build spans
  from OTLP and stored rows, not from tap packets, so neither is a duplicate. Decided: no
  turn id, the key is session and turn, and the newest exchange with that number wins (the
  scan runs newest first and stops at the request that opened it). The span follows the
  OpenTelemetry GenAI semantic conventions (development status): name `chat <model>`, kind
  client, `gen_ai.request.model`, `gen_ai.response.model`, `gen_ai.conversation.id`, the
  usage tokens, `http.response.status_code`, `error.type` on a failed reply, and an event for
  the first byte and for each call the reply asked for (`gen_ai.tool.name`,
  `ahto.mcp.server`); the span id is the request's packet sequence. No span until the reply
  has come. Built: the list and the turn share one backward ring scan; `ahto agent tap
  --session S --turn N` prints the exchange and a span line. The RPC is admin only and on
  the Debugger's list, as the list is. Measured on one core, a full ring of 1,024 exchanges
  over 8 sessions: about 124 µs and 33 allocations a turn (the list page: about 54 µs, 15
  allocations). Tests: `TestGetAgentTurn` (interleaved sessions, the span, an in-flight
  turn, a repeated number, not found, the tap off), `TestAgentTapTurn`, the identity and
  Debugger rows. Next: 3b, the efficiency table.
- 2026-12-06: chunk 3b built: `GetAgentEfficiency` (`GET /v1/debug/agent/efficiency`) and
  `ahto agent tap --efficiency`. One pass over the ring, oldest first, up to the newest packet
  when the call starts, gives per tool, MCP server and skill: offered (replies whose request
  listed it), called, offered and unused (offering replies none of whose calls used it),
  definition bytes and bytes offered in all, and the median tokens around a call (its reply's
  and the next reply's in the session, nearest rank); then each model's summary with the
  same P50, P95 and P99 as the traffic list. A whole MCP server offered counts as used when
  any of its tools is called. A request the tap cut at 256 tools is counted in
  `cut_requests`; past 1,024 tool rows or 32 models the rarest are left out and `rows_cut`
  says so. It reuses the traffic list's stats and ring reader, is admin only with identity
  on (rows in `TestAuthorize`) and on the MCP refusal list. Measured on one core over a full
  ring of 4,096 packets: about 465 µs and 7 allocations a call. Success %, retries, skill
  loads through OTel and latency per tool stay for later chunks. Next: `ahto setup --tap`
  and Grok in wrap mode (3c), then turn spans over OTLP (3d).
- 2026-12-06: chunk 3c, first part: Grok in wrap mode. `ahto agent tap -- grok ...` sets
  `GROK_XAI_API_BASE_URL` to the tap's xai route for that process, beside
  `ANTHROPIC_BASE_URL`. The route's upstream already ends in xAI's `/v1` (Grok's default
  base URL, docs.x.ai settings reference, checked 2026-12-06), so the variable carries no
  `/v1` and Grok's `/chat/completions` reaches `/v1/chat/completions`
  (`TestTapCommandGrok`, through a real tap). The efficiency section now says what the tap
  can and cannot say about skills. Next: `ahto setup --tap` and Grok in `ahto setup`.
- 2026-12-06: chunk 3c, second part: `ahto setup --tap`. `--tap` sets Claude Code's
  `env.ANTHROPIC_BASE_URL` and Codex's top-level `openai_base_url` to the tap's routes
  (Codex's ChatGPT route on a subscription, the OpenAI route on an API key), says so when
  it already does, and `--tap=false` takes out only a tap URL. A base URL of the person's
  own (a proxy, a gateway) is never changed or printed. Codex's TOML is edited by line, so
  its comments and order stay, and the result is read back; a file ahto cannot read safely
  is refused with a "set it there by hand" error. `--tap` with `--tap-listen off` is an
  error. Grok Build joins `ahto setup`: `grok mcp add --transport http ahto ...` (no scope
  flag; the server lands under `[mcp_servers.ahto]` in `~/.grok/config.toml`, which is how
  setup sees it is there) and the skill in `~/.grok/skills/`. Its base URL comes from
  `GROK_XAI_API_BASE_URL` in the environment only (docs.x.ai settings and settings
  reference, checked 2026-12-06), so `--tap` tells the person to run it as
  `ahto agent tap -- grok`. Known cost: rewriting Claude Code's settings re-sorts its keys,
  the same as setup already does for Cursor. Tests: `cli/setup_tap_test.go`. Next: turn
  spans over OTLP (3d), then Claude HTTP hooks.
- 2026-12-06: chunk 3c, third part: tool results and skill names from the wire. Found: every
  request repeats the whole conversation, so the results new in a request are the ones after
  the model's last turn (the whole input when there is none). The tap now reads them from the
  three request formats (Messages `tool_result` blocks, chat `tool` messages, Responses
  `function_call_output` and `custom_tool_call_output`) and pushes one `tool_result` packet
  each, between the request and the reply, named by the call it answers, with its size and
  error flag; its content is never kept. A `skill_load` now carries the skill's name from the
  `Skill` call's `skill` input, read whole or as it streams. Claude Code's own OTel says less
  here without `OTEL_LOG_TOOL_DETAILS` (`mcp_tool`, `custom_skill`; code.claude.com
  monitoring-usage, checked 2026-12-06), which ahto never sets, so the wire is the better
  source. Grok Build documents no OTel export (docs.x.ai, checked 2026-12-06); the provider
  table is corrected. `GetAgentTurn` turns results and skill loads into span events. Proof:
  `TestRequestRead` (results cases), `TestSkillName`, `TestGetAgentTurn`, the tap's packet order
  tests. Measured on one core: `ReadRequest` 45.5 µs on the same body as before (45.2 µs),
  0 allocations; a first version cost 19% more because it walked each message whole to find
  its role, and stopping at the role or a non-message type removed that. The profile is JSON
  skipping (`skipValue`, `IndexByte`), as before. Next: turn spans over OTLP (3d), then
  Claude HTTP hooks.
- 2026-12-06: review notes on the third part. A skill's name is kept only when it can be one
  (letters, digits, `-`, `_`, `.`, `:`, at most 128 bytes), so free text from a model never
  reaches a packet or `ahto.skill.name`; the streamed `Skill` input is cleared once the name
  is found. Span events are sorted by time: a result carries its request's time, before the
  first byte. Correction to the entry above: its "same body" was not, since the fixture had
  gained tool results. `BenchmarkReadRequest` now keeps the old body as `plain` beside
  `results`: plain 40.4 to 41.6 µs (the reviewer's base was 40.5 µs), results 45.5 µs on its
  larger body, both 0 allocations, so reading results costs nothing on the same body. Proof:
  `TestSkillName` (plugin name, not a name, too long, input cleared), `TestRequestRead` (no
  model turn in both formats, a prompt after answered and after unanswered results),
  `TestGetAgentTurn` (events in time order).
- 2026-12-06: chunk 3d: Claude Code's own OTel log events as tap packets. Found (code.claude.com
  monitoring-usage, checked 2026-12-06): Claude sends `hook_execution_complete` (hook event,
  name, counts of hooks that passed, blocked, failed or were cancelled, total duration) and
  `mcp_server_connection` (status, duration, error code, plugin name; the server name only with
  tool details on) as OTLP log records under service `claude-code`; the event name is the
  record's `event_name` or its `event.name` attribute, with or without the `claude_code.`
  prefix. Decided: only these two become packets (`hook`, new kind `mcp_connect`), because the
  wire already gives requests, tool calls, results and skill loads with more detail; Claude's
  other events stay log rows. Only the loopback receiver diverts them, never the remote intake,
  and only while the tap is on. Packets read known keys only, so the identity attributes
  Claude puts on every event (account, email, organization) never reach a packet; the log rows
  keep them, on this machine, for the store's retention. Wrap mode points `claude`'s log export
  at the receiver with a one-second interval, sets no content opt-in, turns metrics export off
  unless the person set one, and adds nothing when the person already exports Claude's logs.
  `ListAgentTraffic` now carries `otlp_address`, the receiver wrap mode points at, set only
  while the store that turns events into packets is open. Proof: `TestClaudeEvent`,
  `TestPushClaude` (outcomes, fallbacks, number formats, identity never in a packet),
  `TestIntValue`, `TestClaudeEventsDivert` (loopback, remote, another service, tap off),
  `TestListAgentTrafficOTLP`, `TestClaudeOTel`. `BenchmarkPushClaude` (an event to a packet in
  the ring) is 78 ns on one core, 0 allocations. Next: Claude HTTP hooks via `ahto setup --tap`.
- 2026-12-06: chunk 3e: Claude Code HTTP hooks as tool results. Found (code.claude.com/docs/en/hooks,
  read 2026-12-06): an `http` hook posts the event's JSON to a URL; a 2xx with an empty body is
  success and anything else a non-blocking error, so the tap's answer never changes what the
  agent does. `PostToolUse` carries the session, the tool, its input and response, the tool use
  id, `duration_ms` and, for an MCP tool, `mcp_server` (name and source, plugin servers
  included); `PostToolUseFailure` carries an error text instead of the response. Decided: the
  tap serves `/tap/hooks/claude` (no provider route may take the name `hooks`) and turns these
  two events into a `tool_result` with provider `hooks`: tool, MCP server (from the hook, else
  from the `mcp__server__tool` name), latency, the response's size and a failure flag. The
  input, the response and the error text are never kept, the same rule as wire results. The
  result joins the session's last turn, the one whose reply asked for the tool. Other events
  get a 204 and no packet. A post with an `Origin` header is refused (Claude never sends one,
  a browser page does), bodies over 1 MiB are refused, and the body is read into a pooled
  buffer with the same scanner as the wire, so the path allocates nothing. `ahto setup --tap`
  adds one hook per event (matcher `*`, timeout 2 s) beside the person's own, and touches only
  hooks whose URL is the tap's hooks route; a new tap address replaces it; `--tap=false`
  removes only those and the groups and events they alone filled; a hooks shape Claude would
  not read is refused before the base URL or anything else is written. The hooks do not need
  the base URL on the tap: they record tool runs when model traffic goes through a gateway of
  the person's own. Proof: `TestHook` (a run, a failure, the MCP server from the hook and from
  the name, a skill, a negative duration, another event, no event; a content marker in the
  input, response and error reaches no packet), `TestHookRefused` (path, method, Origin, size
  with and without a length, not an object, cut short, a route named `hooks`), `TestHookTurn`,
  `TestHookZeroAlloc`, `TestSetupTapClaudeHooks` (on, again, a new address, off restores the
  person's settings, off again), `TestSetupTapClaudeHooksRepaired` (twice over, under another
  event, beside the person's hook on and off), `TestSetupTapRefusesHooksItCannotRead`.
  `BenchmarkHook` (a 2 KiB MCP tool response to a packet in the ring) is 422 to 429 ns on one
  core, about 5.4 GB/s, 0 B and 0 allocations.
- 2026-12-06: chunk 3f: the tool call id. Found: with hooks on, one tool run gives two
  `tool_result` packets, the hook's and the wire's, told apart only by provider, and nothing
  tied a result to its call. Every provider already names each call: Anthropic's `tool_use.id`
  and `tool_result.tool_use_id`, OpenAI's `call_id` (Responses) and `tool_calls[].id` with
  `tool_call_id` (Chat Completions), and the hook's `tool_use_id`, the same id Claude sent the
  model. Decided: one field, `Packet.CallID`, on tool calls, MCP calls, skill loads and tool
  results from both sources; `AgentPacket.call_id` (27) on the API, and the
  `gen_ai.tool.call.id` attribute (OpenTelemetry GenAI semantic conventions) on the tool's span
  event in a turn's trace. A client joins a call, its wire result and its hook result by it.
  The id is copied into the packet's own buffer (cut at 1 KiB, as every field), and the debug
  service interns it like the other strings, so the hot paths stay at 0 allocations. Proof:
  `TestTapStreams` (the id on Anthropic, Responses and Chat Completions calls, MCP included),
  `TestRequestRead` (result ids), `TestTapOfferedTools` (the last result's id), `TestHook` (the
  id from the hook, and none when the hook has none), `TestGetAgentTurn` (the attribute set,
  and absent for a call with no id), `TestListAgentTrafficToolSetsAndFields`. `BenchmarkHook`
  is 452 ns on one core, 0 allocations; `BenchmarkReadRequest` 0 allocations.
- 2026-12-06: chunk 3g: Codex tool results from its own trace export. Found (Codex source,
  checked 2026-12-06): Codex exports OpenTelemetry traces when `otel.trace_exporter` is set,
  with service name `codex_cli_rs`, and records each tool run as a `codex.tool_result` event
  carrying `conversation.id`, `model`, `tool_name`, `tool_namespace`, `call_id`,
  `duration_ms`, `success`, `output_length`, `tool_origin` and `mcp_tool`, beside the tool's
  `arguments` and `output` and the signed-in identity. Decided: `ahto agent tap -- codex` adds
  one `-c otel.trace_exporter` override pointing at the OTLP receiver's `/v1/traces`, unless
  the person passed their own `otel` override or their config.toml already sets a trace
  exporter (or cannot be read); no content option is set. On the loopback receiver, with the tap
  on, each `codex.tool_result` event of a `codex` service becomes a `tool_result` packet
  (provider `otlp`, agent `codex`): the tool's name (an MCP tool as `mcp__<server>__<tool>`), its
  MCP server, `call_id`, latency, output size and failure. Only these fields are read;
  `arguments`, `output`, `error.message` and every identity attribute are never read, and the
  event leaves the span so the trace store does not keep it either. Remote intake and other
  services are unchanged. Proof: `TestCodexToolResult`, `TestPushCodex` (7 cases: builtin,
  function namespace, MCP namespace, MCP origin, failure as string and as bool, negative
  duration; markers in content and identity reach no field), `TestCodexEventsDivert`
  (loopback, remote, another service, tap off), `TestPushCodexZeroAlloc`, `TestCodexOTel`
  (the override, and each case that leaves the args alone). `BenchmarkPushCodex` is about
  105 ns on one core, 0 allocations; the profile is flat. Not yet proven: a live Codex run, and
  how long Codex's batch span export holds a result before it arrives. Follow-up: a person who
  points Codex's log exporter at the receiver sends records that may carry content into the
  local log store.
- 2026-12-06: chunk 3h: Codex's log export held to the trace rule. Found (Codex source,
  checked 2026-12-06): with `otel.exporter` set, Codex sends the same `codex.tool_result` event
  as a log record, with the tool's `arguments` and `output` on it, so a log export pointed at
  the receiver put that content in the local log store. Decided: on the loopback receiver with
  the tap on, a `codex` service's log record named `codex.tool_result` (by its event name or
  `event.name`) goes through the same matcher and mapper as the span event, becomes the same
  packet (timed by the record's time, else when it was observed) and is not stored. Codex's
  other log records are stored as before, as its other span events are. ahto still sets no
  log exporter and no content option. Proof: `TestCodexToolResult` (log record cases),
  `TestCodexLogsDivert` (loopback gives one packet with no content or identity and keeps only
  the other record; remote intake, another service and the tap off keep both and give no
  packet). The mapper is shared, so `BenchmarkPushCodex` and `TestPushCodexZeroAlloc` cover
  both paths.
- 2026-12-06: chunk 3i: one name for a Codex MCP tool. Found (review of chunk 3h): an MCP
  tool whose namespace came bare (`docs`, marked MCP by `tool_origin`) was named `docssearch`,
  the namespace and tool run together, so the name matched neither Claude's form nor the docs.
  Decided: an MCP tool is always `mcp__<server>__<tool>`, the namespace bare or prefixed; a
  tool in another namespace is `<namespace>__<tool>`; `functions` and no namespace leave the
  tool's own name. Proof: `TestPushCodex` (bare and prefixed MCP namespace, another
  namespace), `TestPushCodexZeroAlloc`; `BenchmarkPushCodex` about 95 ns on one core, 0
  allocations.
- 2026-12-06: chunk 3j: one writer for the MCP name. Found (follow-up of chunk 3i): the
  `mcp__<server>__<tool>` form was spelled in `pushCodex` by hand, apart from `SplitMCPName`,
  which reads it, and the server was then split back out of the name just written. Decided:
  `agenttap` owns the form (`MCPPrefix`, `MCPSep`, and `SetMCPName`, the writer beside
  `SplitMCPName`); `pushCodex` takes the server from the namespace once and writes the name
  with `SetMCPName`. A namespace that is only the prefix (`mcp__`) names no server and leaves
  the tool's own name; a server whose name holds `__` keeps it whole in the server field.
  Proof: `TestPushCodex` (a server named `mcp`, the prefix alone, a server with `__` in it,
  no tool name, another namespace ending in `__`), `TestSetMCPName` (round trip with
  `SplitMCPName`, the 1 KiB cut, 0 allocations), `TestPushCodexZeroAlloc`;
  `BenchmarkPushCodex` 85 to 90 ns on one core, 0 allocations.
- 2026-12-06: chunk 3k: the server from a namespace has one reader. Found (review of chunk
  3j): `pushCodex` trimmed the prefix and the trailing separator from the namespace by hand,
  and `TestSetMCPName` held no case for an empty server or a server with `__` in its name.
  Decided: `agenttap.MCPServer(namespace)` gives the server beside `SetMCPName` and
  `SplitMCPName`, and `pushCodex` calls it. The test now states the limit of the name form:
  `SetMCPName` writes an empty server or `a__b` as given, `SplitMCPName` refuses the first
  and cuts the second at its first `__`, so the packet's server field is the one to trust.
  Proof: `TestMCPServer` (bare, prefixed, trailing separator, `__` inside, prefix alone,
  empty; 0 allocations), `TestSetMCPName` (the two new cases), `TestPushCodex` unchanged and
  green, race tests green; `BenchmarkPushCodex` 82.6 to 83.2 ns on one core, 0 allocations.
- 2026-12-06: chunk 3l: an MCP-flagged tool in `functions` or in no namespace names no
  server. Found (review of chunk 3k): before chunk 3j, such a tool got the namespace as its
  server (`functions`), because the server fell back to the trimmed namespace whenever the
  name did not split; since 3j it gets none. Decided: keep none, since `functions` is Codex's
  own namespace, not an MCP server, and an empty namespace names nothing; pin it with a test
  and say it in `docs/debugger.md`. Proof: `TestPushCodex` rows for both cases.
- 2026-12-06: chunk 3m (issue 1034): three gaps in `GetAgentTurn`. Found: the span had no
  `gen_ai.provider.name` (Required in the GenAI client inference span, checked 2026-12-06),
  no `gen_ai.usage.cache_write.input_tokens` (Recommended) though the packet has the count,
  and tool results pushed over OTLP never joined a turn, because they carry no turn number.
  Decided: the route names the provider (`anthropic`; `openai` and `codex` give `openai`;
  `xai` gives `x_ai`; a model on this machine has no well-known value and names none). A
  pushed result joins the turn when its `call_id` is one of the calls the turn's reply asked
  for. The lookup runs only when the scan met a pushed result with an id, reads forward from
  the reply, since a result follows its call within the exporter's batch delay, and stops
  once each call has its result. A first version read back from the newest pushed result and
  cost 186 us a turn in the benchmark; reading forward costs 131 to 141 us. The match takes
  any tool result with no turn number whose session is the turn's or none, so a `call_id`
  reused by another conversation stays out; that covers Codex's OTLP results and a Claude
  Code hook result posted before its session had a turn. Claude Code's own
  `claude_code.tool_result` OTLP event also carries `tool_use_id`, which is not decoded yet,
  and is the next step. Proof: `TestGetAgentTurn` (the pushed result in seq
  order with its span event, a result for another call left out, the two new attributes, and
  neither on a turn without a route or cache write), `TestProviderName`,
  `TestGetAgentTurnAllocs` (34 blocks a wire turn, 50 with two pushed results), race tests
  green; `BenchmarkGetAgentTurn` 120.7 to 123.4 us on one core (main 119.6 to 124.4),
  `BenchmarkGetAgentTurnPushed` 131 to 141 us.
- 2026-12-06: chunk 3n (issue 1036): the four efficiency measures the table lacked. Found:
  the ring already holds each tool result's `call_id`, error and latency (from the wire,
  hooks and OTLP), but no packet carried anything to tell two calls' arguments apart.
  Decided: decode keeps a 64-bit hash of a tool call's arguments on the packet (`ArgsHash`),
  never the arguments; the hash reads the bytes in place and allocates nothing
  (`BenchmarkArgHash`, 0 allocations). The first version hashed byte by byte (FNV-1a), and
  the review's bench on the build host (pinned, 6 runs, against main) found the decode path
  slower for it: `BenchmarkDecoder` Anthropic +2.4%, Responses +4.6%, Chat Completions
  +1.9%, `ReadRequest` with results +2.1%. The hash now mixes 8 bytes at a time and finds a
  string's plain run with `bytes.IndexByte`; split anywhere, the same text gives the same
  hash. `BenchmarkArgHash` fell 78 to 80% against the byte version (raw 2592 to 573 ns,
  quoted 3209 to 640 ns a call, 10 interleaved runs, p < 0.01), still 0 allocations; the
  decoder against main is re-measured on the build host. The efficiency read matches each
  result to its call through one map keyed by a hash of the `call_id`, merges the wire's, a hook's and OTLP's reports of one result into one
  (failed if any says so, the longest latency), and skips a result whose session differs
  from its call's. A row now carries `results`, `errors`, `latency_p50_us`, `latency_p95_us`,
  `latency_p99_us` (nearest rank) and `retries` (the same tool, arguments hash and session
  within 3 turns of the call before, the same turn included, since two identical calls do the
  work twice); the response carries `unmatched_results`. The proto
  change is additive (new field numbers only). The latencies are packed as row and value in
  one integer and sorted once; the retry candidates are sorted by a hash of session,
  arguments and row and then compared exactly. Proof: `TestGetAgentEfficiencyResults`
  (merged sources, a failed result, percentiles, retries inside and outside 3 turns, in the same turn and
  across sessions, an unmatched result, a reused `call_id` from another session),
  `TestGetAgentEfficiencyCut`, the allocation test (at most 32 allocations for a full ring and no
  more than for 256 packets); `BenchmarkGetAgentEfficiency` on the build host 951 to 1062 us
  against main (+11.6%, 7 to 8 allocations). That bench compares two loads: this change's
  load adds a call id, arguments and a result to every exchange. On main's load the new code
  is within noise of main (514 against 532 us, n=8, p=1.0, 10 allocations both, 3.9 to 4.8
  KiB from the call index), so the 11.6% is the cost of reading results, which runs only
  when the table is asked for; `TestAgentTapEfficiency` for the
  CLI's columns. Skill loads reported through OTel stay out of scope.
- 2026-12-06: chunk 3o: Claude Code's own tool results match their calls. Found: Claude
  Code's `claude_code.tool_result` log event (code.claude.com/docs/en/monitoring-usage,
  checked 2026-12-06) carries `tool_use_id`, `tool_name`, `success`, `duration_ms` and
  `tool_result_size_bytes` without any opt-in, but the receiver stored it as a log, so a
  Claude result reached the efficiency table only through the wire (no latency) or a hook.
  Decided: the loopback receiver turns the event into a `tool_result` packet (provider
  `otlp`, agent `claude`) with the `tool_use_id` as `call_id`, the duration, the size and the
  failure flag, and takes an MCP tool's server from its `mcp__<server>__<tool>` name. The
  gated attributes (`tool_input`, `tool_parameters`, `error`) and the identity attributes are
  never read. Proof: `TestPushClaudeToolResult` (built-in and MCP tools, string and boolean
  `success`, a float duration, a bare `mcp__` prefix, no content or identity in any field),
  `TestPushClaudeToolResultZeroAlloc` (0 allocations), `TestClaudeEventsDivert` (the event is
  a packet and not stored); `BenchmarkPushClaudeToolResult` 109 to 120 ns, 0 allocations, on
  one core; a live smoke where an OTLP result timed a call seen on the wire.
- 2026-12-06: chunk 3o review: the Claude Code and Codex decoders each tested `success` as
  a string and as a boolean; one `isFalse` now reads both. The two attribute loops stay
  apart: their attribute names differ (`session.id` and `conversation.id`, `tool_use_id`
  and `call_id`, `tool_result_size_bytes` and `output_length`, hook counts only on Claude
  Code), and a shared key table would add an indirection to a 0-allocation path for no
  saved line. Both decoders still run at 0 allocations (112 and 83 ns on one core).
- 2026-12-06: chunk 3p: skill loads Claude Code reports itself (issue 1044). Found: Claude
  Code logs `claude_code.skill_activated` whenever a skill is invoked, with `skill.name`,
  but sends the placeholder `custom_skill` for a user's or a plugin's skill unless tool
  details are on (code.claude.com/docs/en/monitoring-usage, checked 2026-12-06). A slash
  command loads a skill with no call of the Skill tool, so the wire alone undercounts
  skills. Decided: the loopback receiver turns the event into a `skill_load` packet
  (provider `otlp`, agent `claude`), keeping the name only when it passes the same check a
  wire skill name does and is not the placeholder. `otlp` is a reserved route name, so a
  packet's provider says whether the agent reported it (`Packet.Reported`). A reported load
  counts in a new additive `loaded` field on the `Skill` row (proto field 16, `LOADED` in
  the CLI), never in `called` or the summary's tool calls: a load the model asked for shows
  both on the wire and in the report, and adding them would count it twice. Codex reports
  skill injection as a metric, not an event; that stays a follow-up. Proof:
  `TestPushClaudeSkillActivated` (a real name, a plugin name, the placeholder, a bad name and
  none; no identity in any field; 0 allocations), `TestGetAgentEfficiencyReportedSkills`
  (a wire Skill call and two reported loads give called 1, loaded 2, one tool call in the
  summary), the reserved-route test, and `TestAgentTapEfficiency` for the column and the
  JSON. A live smoke on a binary built from the branch: three `skill_activated` records
  sent to `/v1/logs` gave `LOADED` 3 and 0 tool calls, only `pdf` kept its name, MCP
  `tools/list` returned 17 tools as on main, and the server log held no session, skill name
  or identity.
- 2026-12-06: chunk 3q: skill loads Codex reports over OTLP. Found: Codex logs
  `codex.skill_invocation` with `skill.name`, `skill.scope`, `skill.plugin_id`,
  `skill.invocation_type`, `conversation.id`, `turn.id` and identity fields (`user.id`,
  `user.account_id`, `auth_mode`, `model`), and sends it only to its log exporter
  (`[otel] exporter`), never to the trace export (openai/codex, `codex-rs/otel/src/skill_invocation.rs`,
  main, checked 2026-12-06). The event name may come as the record's EventName or an
  `event.name` attribute. Decided: `ahto tap codex` also injects `-c otel.exporter` at the
  receiver's `/v1/logs`, built like the trace exporter and skipped by the same rules (any
  own `otel` override, an unreadable config, or a trace exporter or exporter in
  `config.toml`). The record becomes a `skill_load` packet (agent `codex`, provider `otlp`,
  session `conversation.id`, name from `skill.name` if `SkillName` accepts it), so it counts
  as `loaded` like Claude's. On the log path every other Codex record is dropped, not
  stored, a `codex.tool_result` included since the trace path counts it (this replaces the
  earlier rule that stored the other log records), which keeps Codex identity data out of the log
  store. One `eventName` helper strips the `claude_code.` or `codex.` prefix and reads
  EventName or `event.name` for both agents. Proof: `TestPushCodexSkill` (a real name, a
  plugin name, a bad name, an empty one, none, `event.name` as an attribute; no identity in
  any field; 0 allocations), `TestCodexLogsDivert` (the skill load is the only packet; the
  tool result and the other records leave no packet and no row; remote, other service and
  tap off keep rows), `TestCodexOTel` (both exporters injected, skipped for an own
  `exporter`), `TestGetAgentEfficiencyCodexReportedSkill` (loaded 1, called 0).
  `BenchmarkPushCodexSkill` 63.5 ns/op, 0 B/op, 0 allocs/op (`PushCodex` 88.5 ns, 0 allocs;
  `PushClaude` 97.1 ns, 0 allocs).
- 2026-12-06: chunk 3r: one `pushSkill` for both agents, off the hot attribute loop. Cause:
  the `skill.name` case and `skill` variable added to `pushClaude`'s attribute loop cost
  every Claude event, not only skill loads (benchstat, count 10, one core: `PushClaude`
  86.5 to 92.3 ns, `PushClaudeToolResult` 109 to 116 ns, both +6.7%). Fix:
  `pushSkill(r, l, agent, sessionKey)` reads only the session attribute and `skill.name`,
  keeps a name only when `SkillName` accepts it and it is not `custom_skill` (the one rule
  now covers Codex too), and replaces `pushCodexSkill`; `pushClaude` hands
  `KindSkillLoad` to it first, so its loop is as before the skill change. Proof: the
  `src/debug`, `src/agenttap` and `cli` tap tests pass, 0 allocs. Against the
  pre-skill base `PushClaude` 86.5 to 87.6 ns (+1.2%), `PushClaudeToolResult` 109.0 to
  109.1 ns (~), `PushCodex` ~; against the skill change `PushClaude` -5.1%,
  `PushClaudeToolResult` -6.2%; `PushCodexSkill` 60.2 ns, 0 allocs.
- 2026-12-06: chunk 4a: transcript backfill, `ahto agent tap --backfill`. Found: Claude
  Code documents where its transcripts are but not their records ("internal ... changes
  between versions"); Codex's rollout line is `{timestamp, type, payload}` in `main`
  (`recorder.rs`, `rollout_payload.rs`), its tool outputs carry no success flag, and it has
  no Skill tool. Decided: the readers live in `agenttap` to reuse its walker and `argHash`;
  the CLI posts NDJSON of kept fields only to the reserved loopback route `transcript`; a
  failure is a flag, never text; sessions the tap holds (asked by `session`) are skipped.
  Proof: `src/agenttap` and `src/debug` tests on synthetic transcripts with
  `content-marker-4a` in every content position (no packet, wire line or log holds it),
  efficiency over a backfilled session (calls, results, errors, retries, skill load), the
  oversized line, the reserved name, the body limit, a 0-allocation line scan,
  `BenchmarkTranscriptLine` (0 B/op, 0 allocs/op, 350 to 770 ns per line), and a smoke
  through a real `ahto serve`.
- 2026-12-06: one loopback intake for hooks, transcripts and OTLP. Found: `serveTranscript`
  copied `serveHook`'s method, Origin and `MaxHook` guard and its pooled body read, and
  `debug/otlp.go` had its own loopback Host check, `http.MaxBytesReader` and `ReadAll`;
  `internal/loopback` already held `Host`, `Addr` and `Serve`, the one loopback check.
  Decided: `loopback.Intake` (`Admit`, `Body`, `Append`) in that package, the one place both
  `agenttap` and `debug` may import; each route gives its own limit and keeps its parsing.
  Behaviour kept: hooks and transcripts refuse an Origin and take no Host check beyond the
  listener's; OTLP checks the Host (not on the remote intake) and still does not refuse an
  Origin, a difference left as it was. Only the refusal wording is common now, and OTLP's
  compressed side is bounded by a `LimitReader` where `MaxBytesReader` was. Proof:
  `src/internal/loopback` table test (method, Origin, Host, over the limit with and without
  a length, exact limit, 0 allocations on a warm buffer), the hook, transcript and OTLP tests
  unchanged, the cli tap tests, `BenchmarkHook` 513 to 438 ns (1 B/op, 0 allocs/op) and
  `BenchmarkTranscriptLine` 0 allocs/op.
- 2026-12-07: chunk 3s: a line per route in the efficiency report, to tune ahto's own routes
  from measured numbers. Found: the scan grouped by model only; every packet carries the route
  it used as its provider (anthropic, openai, codex, xai, local/<agent>), and `ListAgentTraffic`
  has no provider filter to reuse, so `route` is new on `GetAgentEfficiencyRequest`. Packets
  with provider `otlp`, `hooks` or `transcript` (and none) are sources, not routes: they make
  no route line and `route=` leaves them out. Decided: no new data is kept; the model and
  route groupings are one `statGroup` (cap 32, most replies first, then name) and one
  `groupRows`; `AgentRouteEfficiency` mirrors `AgentModelEfficiency`; `--route` is refused
  without `--efficiency`; no MCP tool (agent-reading RPCs stay off MCP). Proof:
  `TestGetAgentEfficiencyRoutes` (two routes plus a reported, hook and transcript packet; per-route
  replies, errors, tokens, calls; the filter), `TestAgentTapEfficiency` (lines, JSON, flag),
  `TestGetAgentEfficiencyAllocs` unchanged at 7 allocs/op, `BenchmarkGetAgentEfficiency` 444 to
  449 us before and 457 to 462 us after.
- 2026-12-07: header names agents send skip the secret scan. Found: `Packet.AddHeader` ran
  `probe.Secret` on every name, and its `containsWord` scan was about 12% of the tap's
  in-process CPU in profiles. `probe.Secret` does no normalising of its own: it matches
  the name as given, ASCII case and any `-` or `_` ignored (a non-ASCII name is lower-cased
  first). Header names reach `AddHeader` in net/http's canonical form. Decided: a switch on
  the exact canonical spelling of ten names the tests, the RFC and the proxy already name
  (`Content-Type`, `Content-Length`, `Content-Encoding`, `Accept`, `Accept-Encoding`,
  `User-Agent`, `Anthropic-Version`, `Anthropic-Beta` plain; `Authorization`, `X-Api-Key`
  secret), and `probe.Secret` for every other name or spelling, so no case form can differ
  and `sdk/go/probe` is untouched. OpenAI and X-Stainless names are left to the fallback:
  nothing in the repo shows them. Proof: `TestKnownHeadersAgreeWithSecret` (each name in
  four cases equals `probe.Secret`, so the switch never says "not secret" for a secret
  name), `TestKnownHeadersListIsTheSwitch` (the list is the switch's cases),
  `TestAddHeaderFallbackMasks` (`x-custom-token`, `X-Goog-Api-Key`, `x-session-secret`, a
  mixed-case one mask through `AddHeader`; a plain unknown name keeps its value),
  `TestAddHeaderZeroAlloc`; `BenchmarkAddHeader` 569.6 ns to 25.9 ns (-95%, 0 allocs both),
  `BenchmarkTap` 128 to 135 us/op, 117 allocs/op.

## One SSE reader (issue 704, 2026-12-04)

Asked: the HTTP chat agent (`src/agent/chat.go`) had its own SSE loop (a `bufio.Scanner` with
`maxLine`, a `data:` cut, a `[DONE]` check) and its own usage struct. The review of chunk 1
also found two low notes: `[DONE]` was compared untrimmed, and a body with no `data:` lines
decodes to an empty turn.

Found: `agenttap.Decoder` only counts; it keeps no text and no tool arguments, which the chat
agent needs. So the chat loop cannot become a pure reader of the `Turn`. The overlap is the
framing (lines, comments, joined `data:` lines, `\r\n`, the end of the stream) and the usage.

Decided and built:

- `Decoder.Each` is an optional hook called with each event's data after the `Turn` has read
  it, except the event that ends the reply (`[DONE]`). `Decoder.Stream(r)` reads a body to its
  end, or until `Each` returns false or the reply ends, so a server that keeps the connection
  open after `[DONE]` does not hold the caller. The chat agent now reads its stream through
  these, and takes `InputTokens`, `OutputTokens` and `CacheReadTokens` from the `Turn`
  instead of its own `usage` struct. `chat.go` has no SSE code left.
- One line bound: the chat path used `maxLine` (8 MiB), the decoder uses `MaxEvent` (4 MiB).
  `MaxEvent` wins; an event over it now fails the chat run ("reading the stream") as the
  oversize line did before, only at the lower bound. `maxLine` stays for the CLI JSONL in
  `process.go`.
- Usage: a stream that sends usage twice was summed by the old loop; the `Turn` keeps the
  last. That is right for a provider that sends usage once, or as running totals; it would be
  wrong only for one that sends per-chunk deltas, and none is known. Usage is no longer added
  when the stream fails after a usage chunk (the run fails anyway). *Superseded 2026-12-04 (issue #800).* The `Turn` also reads
  `input_tokens`, `output_tokens` and `cache_read_input_tokens`, so a chat-compatible server
  that sends those counts them too. Each event is parsed twice (the `Turn`, then the hook),
  which is fine at chat volume.
- `[DONE]` is trimmed before the compare (a test pins a trailing space and a tab).
- `Turn.NotSSE()` is `Events == 0 && Bytes > 0`. The gateway (chunk 2) reads such a body again
  with `Body`. The chat agent keeps its old behaviour for this case.
- `claude.go` and `codex.go` read the CLI's JSONL results; their usage fields (Claude's
  `cache_creation`, Codex's `cached_input_tokens`) do not line up with a `Turn`, so they are
  left alone.

Proof: `TestChatStreamShapes` (CRLF, comments, `data:` without a space, padded `[DONE]`, an
open connection after the reply, bad JSON, oversize event) passes on the old loop except the
oversize case, which is the intended bound change, and passes on the new one. Race tests of
`src/agent` and `src/agenttap` ran on the build server.

- 2026-12-04 (issue #800): found, a chat stream that failed after a usage chunk dropped that
  usage, so a failed run was under-counted. Decided, the tokens were spent, so count them: no
  new API, the existing `Turn` fields are read right after `Stream` on every path. Built,
  `chatAgent.turn` adds input, output and cache-read tokens before it checks for a stream
  error, and `loop` sends one usage event for a failed turn. Test: `TestChatStreamShapes`
  (usage chunk, then a cut chunk).

## Transcript backfill (chunk 4a, 2026-12-06)

Asked: the efficiency table (`--efficiency`) should also cover sessions that ran without the
tap. `ahto agent tap --backfill [--agent claude|codex] [--session ID]` reads the agent's own
session files and adds them to the tap.

### The two formats (checked 2026-12-06)

- **Claude Code.** Source: code.claude.com/docs/en/sessions ("Where transcripts are stored")
  and /claude-directory. Transcripts are JSONL at `<config dir>/projects/<project>/<session-id>.jsonl`,
  the config dir being `CLAUDE_CONFIG_DIR` or `~/.claude`, `<project>` the working directory
  with every non-alphanumeric character replaced by `-` (a name over 200 characters is cut and
  given a suffix). Subagent transcripts are in `<session>/subagents/`. The location is
  documented. **The record format is not**: the page says each line is "a message, a tool use
  or result, a record of a request Claude Code sent the model, or a metadata entry", that the
  format "is internal to Claude Code and changes between versions" and that scripts parsing
  the files can break on any release. The reader therefore depends only on the members it
  names and ignores every other, and a line it cannot read is skipped and counted. The members
  are those of the Messages API inside the record's `message`: top level `type` (`assistant`,
  `user`), `timestamp`, `isApiErrorMessage`; in `message` `id`, `model`, `usage`
  (`input_tokens`, `output_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`)
  and `content`; in a block `type` (`tool_use`, `server_tool_use`, `mcp_tool_use`,
  `tool_result`), `id`, `name`, `input`, `tool_use_id`, `is_error` and `content`'s size. The
  Messages API shapes are documented (docs.anthropic.com, tool use); that Claude Code writes
  them under `message` and may split one reply into several records with one `message.id` is
  Claude Code's own behaviour, which this study could not observe (it reads no real
  transcript), so the reader groups records by `message.id` and takes the last record's
  `usage` whether a reply is one record or several. Fixtures are synthetic, built from these
  names.
- **Codex.** Source: openai/codex `main`, read through the GitHub API on 2026-12-06:
  `codex-rs/rollout/src/recorder.rs` (`RolloutLineRef`: `timestamp`, optional `ordinal`, then
  the item flattened; one JSON object per line, appended and flushed per item),
  `codex-rs/history/src/rollout_payload.rs` (`RolloutItemWire`, `#[serde(tag = "type",
  rename_all = "snake_case")]` with a `payload`), `codex-rs/protocol/src/models.rs`
  (`ResponseItem`, `FunctionCallOutputPayload`) and `codex-rs/protocol/src/protocol.rs`
  (`TokenUsage`, `TokenCountEvent`, `McpToolCallEndEvent`, `ExecCommandEndEvent`,
  `PatchApplyEndEvent`, `TurnContextItem`, `SessionMeta`). Rollouts are
  `$CODEX_HOME/sessions/YYYY/MM/DD/rollout-<UTC time>-<thread id>.jsonl` (`rollout_file_name.rs`),
  `CODEX_HOME` defaulting to `~/.codex`. This is source, not a documented contract. The
  reader names: `type` and `timestamp`; `session_meta` `id`; `turn_context` `model`;
  `response_item` `function_call` (`name`, `namespace`, `arguments`, `call_id`),
  `custom_tool_call` (`name`, `input`, `call_id`), `local_shell_call` (`call_id`) and the
  `function_call_output` and `custom_tool_call_output` items (`call_id`, `output`'s size);
  `event_msg` `token_count` (`info.last_token_usage`: `input_tokens`, `cached_input_tokens`,
  `cache_write_input_tokens`, `output_tokens`; `info.total_token_usage.total_tokens`),
  `mcp_tool_call_end` (`call_id`, `result`: `{"Err": ...}` or `{"Ok": {"is_error"}}`),
  `exec_command_end` (`call_id`, `exit_code`) and `patch_apply_end` (`call_id`, `success`). A
  `function_call_output` carries no success flag on the wire (`success` is not serialized),
  so a failure comes from the matching end event, posted as a second result report of the
  same `call_id` (the efficiency table merges reports of one call by `call_id`). Codex has no
  Skill tool: a skill it loads is a file read, and only its OpenTelemetry log reports it
  (chunk 3), so a rollout makes no skill load.

### Design

- **CLI only reads files.** `agenttap.Backfill` (`src/agenttap/transcript_read.go`) lives in
  the `agenttap` package, not a subpackage, because it reuses the package's own in-place
  JSON walker, `ToolCall`, `argHash`, `CallKind` and `SkillName`, none exported; exporting
  them to a new package would widen the API for one caller. The server never opens a file:
  the reader is called from `cli/tap_backfill.go` only.
- **Per line, bounded, no tree.** `Backfill.Read` takes lines with `bufio.Reader.ReadSlice` on a
  pooled 4 MiB buffer (`MaxTranscriptLine`); a longer line is skipped and counted and the rest
  of it dropped, then the read goes on. Each line is walked member by member into byte slices
  of the named members; there is no `map[string]any` and no struct holding content. A line
  costs 0 allocations once the buffers are grown (`TestBackfillScanAllocs`).
- **Packets.** A reply (Claude: the records of one `message.id`; Codex: up to a `token_count`
  that changed the total) gives a `model_response` with the model and the four token counts,
  then its calls (`tool_call`, `mcp_call`, `skill_load`) with `call_id`, size and `ArgsHash`
  from the same `argHash` the wire path uses (`raw` over a Claude input, `quoted` over a Codex
  argument string), then, as they come, `tool_result`s with `call_id`, the size in bytes of
  the output as written, the failed flag and the name of the call they answer. The response is
  emitted before its calls, so the efficiency scan finds the turn when it reaches the call. The
  turn is the reply's number in the session. The packet builder `Packet.setCall` is now shared
  with the wire path in `tap.go`.
- **Wire.** The CLI posts NDJSON, one `WireLine` per packet, to `POST /tap/transcript/packets`
  on the tap's loopback listener, in posts under half of `MaxHook` (1 MiB, the hooks route's
  bound; the server refuses a longer body, with or without a length, and a line over 64 KiB).
  `transcript` is reserved beside `hooks` and `otlp`: no route may take it, and the provider of
  every such packet is `transcript`. The server takes only agents `claude` and `codex`, kinds
  `model_response`, `tool_call`, `mcp_call`, `skill_load` (name checked by `SkillName`) and
  `tool_result`, and a post from a page (an `Origin` header) is refused. A failure is a
  boolean the server turns into the fixed `ToolFailed` text, so the wire has no field that can
  carry an agent's text. It replies `{"packets":N,"skipped":M}`.
- **Dedup.** The CLI asks the gateway, through `ListAgentTraffic` filtered by `session` (page
  size 1), whether the tap already holds the session, from the wire or an earlier backfill,
  and skips it. A session whose packets left the 4096-packet ring is not seen as held and is
  read again; a Codex session id from the file name may differ from the one the wire route
  saw, then both are held.
- **Which sessions.** The newest 20 by modification time (`--sessions N`): Claude's in the
  current directory's project, Codex's rollouts anywhere. `--session ID` finds one session,
  for Claude in any project. It prints sessions read, sessions already in the tap, packets sent
  and lines skipped, never content. It runs once, on request, and never watches.

### Privacy rule

Kept: the model; tokens in, out, cache read and cache write; tool and MCP calls with `call_id`
and name (an MCP tool's server comes from its `mcp__server__tool` name, or from a Codex
namespace); results with the failed flag and the size in bytes; skill loads (a Skill call whose
skill name `SkillName` accepts). Arguments are kept only as the 64-bit hash. A prompt, a
reply, a tool's input, a tool's output and an error's text are never read into a field, kept
or sent. `user.email`, `user.id`, `user.account_id` and `auth_mode` are never read. Proof: every
fixture line carries `content-marker-4a` in a prompt, reply, input, output or error, and the
tests find it in no packet field, no wire line and no server log.

## UI (2026-12-06)

The UI is a tab of the Debugger, `#/debugger?tab=tap` (study 0054, PRD 0002 chunk 100), on these calls only:

| View | Call |
| --- | --- |
| Packets, follow | `ListAgentTraffic`, `WatchAgentTraffic` (polls when the watch is unserved) |
| Turn page: timeline, tool calls, raw | `GetAgentTurn` |
| Efficiency | `GetAgentEfficiency`, plus percentiles worked out from the packets held |
| Sessions | none of its own: grouped from the packets held |

It renders `tool_result`, `skill_load`, `mcp_connect` and `hook` packets, shows the provider as sent (so
`hooks` appears as it is), and shows `otlp_address`. Bodies are never shown. A public gateway refuses every tap rpc
and hides the Debugger. Not yet proven live: the OpenAI Responses route and a real Claude Code session.

- 2026-12-07: the tap's JSON scanner is fuzzed against encoding/json (`FuzzSkipValue`, `src/agenttap/json_fuzz_test.go`). Property: on valid JSON, `skipValue` ends exactly where the value ends (trailing whitespace excluded) and `members` and `elements` yield the same keys (as written) and compact raw values, in order, as a `json.Decoder` walk, never bad; on any other input the scanner returns -1 or a position inside the input, and every walk ends within len+1 steps with slices inside the input (json.go claims only to find a value's end, not to reject bad input). Seeds: every JSON body in the stream and transcript fixtures, the first 300 prefixes of one of them, escaped quotes, backslash runs, `\u` escapes (surrogate pairs, lone and invalid), 1,000-level nesting, 70 KiB strings, empty, whitespace and scalar inputs. The scanner has no depth or length limit (a counter, not recursion). Run: 3 minutes on one core, 1,837,100 executions, 160 new interesting inputs, no failure.
- 2026-12-07: one pass over a JSON string for its quote or escape, measured and not taken. Found: `skipString` in `src/agenttap/json.go` is 30 to 40% of the decoders' CPU in a profile, but it already makes one `bytes.IndexByte` per string; the backward backslash count runs only after a quote and costs a few bytes. Decided: keep `skipString` as it is. Two candidates were measured against it on a new `BenchmarkSkipString` (a long plain prompt, an escape-dense tool result, a short key) and `BenchmarkSkipValue` (a 50-tool request), count 5 against count 10 on Apple M4 Pro: (A) one quote search, then a bounded backslash search before it, skipping the escaped byte: slower everywhere, long string 57 ns to 122 ns, escaped 763 ns to 2532 ns, key 2.8 ns to 4.7 ns, SkipValue +7%, decoders +7%; (B) a byte loop: escaped 763 ns to 639 ns (-16%), but long 57 ns to 1622 ns (SIMD lost), key 2.8 ns to 5.5 ns, SkipValue +13%, ReadRequest/plain +16%. `IndexAny` was not tried, as it builds an ASCII set per call and cannot beat a single SIMD `IndexByte` on the common plain string. Proof: allocations stay 0 B/op in every variant; the benchmarks are kept so a later idea is measured on the same inputs. No code change, so no new fuzz run (`FuzzSkipValue` seeds pass as tests).
- 2026-12-07: one fuzz target for the JSON scanner. `FuzzWalk` and `FuzzSkipValue` both compared the scanner's walk of valid input with encoding/json, and `FuzzSkipValue` already covered everything `FuzzWalk` checked (the end of the value, every member and element in order, `bad` never set) on a wider input set, so `FuzzWalk` is deleted. Its three object and array seeds moved into `FuzzSkipValue`; its recorded request body seed was already there, and it had no corpus under `testdata/fuzz`. The helpers `compact` and `walkJSON` now live beside `FuzzSkipValue` in `src/agenttap/json_fuzz_test.go`. A 2 minute run of `FuzzSkipValue` made 1345108 executions and found nothing.
- 2026-12-07: a profile under real sessions, and lists that filter before they copy. Setup: a throwaway `ahto serve` built from main def7a05b, on its own ports with an empty lake, and `ahto agent tap -- claude -p` with a small model, 15 runs in all, each making a Read and a Bash call over two model turns. CPU: 120 ms in 75 s across three sessions (0.16%), and no tap or egress function in a single 10 ms sample; the model's 2 to 3 s latency dominates by about four orders of magnitude. Allocations, from a diff of `allocs?gc=1` snapshots around three sessions (without `gc=1` the diff also catches startup work published by a later collection): 8.9 MB in 35k objects. The proxy path (`Tap.ServeHTTP` and egress) was 10% of the objects; 66% was the read side, `ListAgentTraffic` through `scanBack`, `Ring.Since` and `Packet.copyTo`. `scanBack` copied every packet of a chunk out of the ring and filtered after, so a list for one session cost what the whole ring holds, up to 4,096 packets. The scan's buffers live in a `sync.Pool` that every collection empties, so at real call rates the reuse often misses, which a warm benchmark loop does not show. Change: `Ring.SinceKept(from, to, dst, keep)` runs `keep` on each packet in place under the lock `Since` already holds, copies only what it keeps, reads no further than `to`, and `Since` is it with no keep. `scanBack` (the list) and `GetAgentEfficiency` pass the request's filter (`trafficFilter.keep`, nil when the filter passes everything); the turn view passes none, since it needs every packet. Proof: `TestSinceKeptIsSinceThenFilter` (a wrapped ring, every from, to and dst size), `TestFilteredListIsCopyThenFilter` (session, agent, kinds, name, a combination, no match and none; small and full pages; from the newest and from before_seq) and `TestFilteredEfficiencyIsCopyThenFilter` (route, agent, session and a combination, against a report over only the passing packets). `go test -race` passes on agenttap and debug. benchstat at count 10 on one core: `ListAgentTrafficFiltered` (a full ring of 100 sessions, one session asked for, 41 packets) 281.0 to 39.46 µs (−85.96%); the unfiltered 200-packet page 53.03 to 52.30 µs (no change); `GetAgentEfficiency` −1.27%; `RingSince` and `RingPush` no change; B/op and allocs/op the same in every one.
- 2026-12-07: a table test of the tap's filter itself. The equivalence tests of the filter-before-copy change use `trafficFilter.pass` as their oracle, so dropping one of its clauses failed no test. `TestTrafficFilterPass` holds every clause on its own, a match and a miss each for session, agent, kind, name and route, plus no filter and a route asked of a packet off the routes (OTLP). Mutation check: each of the six clauses (the kind, agent, session and name comparisons, the route's `OnRoute` check and its provider comparison) dropped one at a time fails the test.
