---
kind: rfc
number: 45
title: "Agent tap: live agent traffic diagnostics"
status: draft
date: 2026-12-04
public: false
summary: "A light, local tap in `ahto serve` that shows, live, what every agent on the machine sends to its model and what comes back: model requests and responses, tool calls, MCP calls and skill loads, with tokens, latency, cache reads and bytes. It works for any provider (Claude Code, Codex, Grok Build, a local LLM) because the primary capture is a base-URL gateway every one of them supports, built on the existing egress handler; Claude's, Codex's and Grok's own OpenTelemetry, hooks and transcripts fill in what the wire cannot say (which skill loaded, which MCP server a tool came from). Live over REST (SSE), WebSocket and an `ahto agent tap` CLI, with MCP and skill efficiency per tool. Everything stays on the machine, bodies are off by default, credentials are never recorded. Docs only until reviewed; the UI design is reviewed by the owner before anything ships."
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
| Setup | `cli/setup.go` | `ahto setup --agent` for claude, codex, gemini, cursor and vscode. Grok is not covered. |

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
| Claude Code | `ANTHROPIC_BASE_URL` (Messages API at `/v1/messages`; a subscription sign-in keeps working through it; it sends `x-claude-code-session-id`) | OTel logs with `CLAUDE_CODE_ENABLE_TELEMETRY=1`: `api_request` carries tokens, cost, `skill.name`, `mcp_server.name`, `mcp_tool.name`; bodies only with `OTEL_LOG_RAW_API_BODIES` | PreToolUse, PostToolUse, SessionStart, InstructionsLoaded and more; HTTP hooks | one JSONL per session under the user's Claude folder |
| Codex | `openai_base_url` or a `[model_providers]` `base_url` (not from a project config); a ChatGPT sign-in uses the `backend-api/codex/responses` path, so the gateway passes paths through | `[otel]` events `codex.api_request`, `sse_event`, `tool_result` | `hooks.json`, `notify` | rollout JSONL per session |
| Grok Build | `GROK_XAI_API_BASE_URL`, or a per-model `base_url` with `api_backend` `chat_completions`, `responses` or `messages` | `GROK_EXTERNAL_OTEL=1`; events include `skill_activated` and `mcp_server_connection` | its own hooks folder; it also reads Claude's hooks | its own sessions folder |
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
   MCP server a tool belongs to. Claude, Codex and Grok emit it; the OTLP receiver already
   exists.
3. **Hooks (truth for skill loads and tool outcomes).** Claude's InstructionsLoaded and
   PostToolUse say what loaded and what a tool returned, at the moment it happens.
4. **Transcripts (backfill).** For sessions that started before the tap, or with no gateway.
5. **Not chosen:** a HTTPS MITM proxy (it needs a CA installed in every agent's trust store and
   breaks pinned clients), packet capture and dtrace (TLS hides the payload), and a macOS
   Network Extension (signing, entitlements, macOS only). Each source above is opt-in and
   reversible; none of these is.

## Design

### Capture: the gateway

- `ahto serve` mounts the tap gateway at `/tap/<provider>/...` on its own port, loopback only:
  `anthropic`, `openai`, `codex` (path-preserving, for a ChatGPT sign-in), `xai` and
  `local/<name>`, where a local upstream is named in config. The upstream set is fixed by
  config: the gateway is not an open proxy.
- It extends `egress.Handler` rather than adding a second proxy: a `Tap` option gives the
  handler a `ModifyResponse` that wraps the body in a decoding tee, and a request hook that
  reads the request's model, `tools` and sizes. With no tap set, the handler is unchanged.
- **Credentials pass through and are never recorded.** For an agent ahto did not start, the
  agent's own `Authorization`, `x-api-key` and `anthropic-beta` headers are forwarded as they
  are and dropped before anything is recorded. For ahto's own runs, the existing per-run token
  and credential injection stay as they are.
- **How an agent is pointed at it:**
  - Runs ahto starts are tapped by default when the tap is on: the drivers already set the base
    URL.
  - `ahto agent tap -- <command>` runs one agent with the base URL set for that process only
    (`ANTHROPIC_BASE_URL`, `OPENAI_BASE_URL` through a one-shot `-c openai_base_url=...` for
    Codex, `GROK_XAI_API_BASE_URL`). It changes no file. This is the first way in.
  - `ahto setup --agent <name> --tap` writes the same setting into the agent's user config
    and `ahto setup --agent <name> --tap=false` takes it out. Grok joins `ahto setup` here.
- **Streaming stays streaming.** The tee copies bytes through unchanged and decodes them on the
  side; the agent sees the same bytes at the same time. The decoder never blocks the copy.

### Capture: attribution

- **OTel:** the OTLP receiver maps the agents' own log events into packets: Claude's
  `api_request` (with `skill.name`, `mcp_server.name`, `mcp_tool.name`), Codex's
  `codex.api_request` and `tool_result`, Grok's `skill_activated` and
  `mcp_server_connection`. `ahto agent tap -- <command>` sets the OTLP endpoint for the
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
| `status` | string | HTTP status, or `ok` and `error` for a tool or hook. |
| `error` | string | The error, masked. |
| `source` | enum | `gateway`, `otel`, `hooks` or `transcript`. |
| `trace_id`, `span_id` | string | Links into the Debugger's trace model. |
| `body` | string | Only when bodies are on: masked with the call log's `maskJSON` and cut to 4 KiB. |
| `body_cut` | bool | True when the body was cut. |

A turn's header (`AgentTurn`) adds the turn's provider, total latency, TTFT, tokens,
cache reads, the tool-definition size, and the turn's packets. A turn's detail is returned as
debug `Span`s: one span for the request, one per tool call, one for the answer, with a
`SpanEvent` per SSE event, so the Debugger's waterfall draws it unchanged.

### Efficiency

Per tool, MCP tool and skill, over a window:

| Measure | How it is measured |
|---|---|
| offered | turns whose request listed it in `tools` (or, for a skill, listed it in the skills the agent advertises) |
| loaded | skill loads seen through OTel or hooks |
| called | `tool_call` and `mcp_call` packets |
| success % | calls whose result was not an error |
| retries | the same tool with the same arguments hash again in the same session within 3 turns |
| median tokens around a call | median of the calling turn's and the next turn's `tokens_in + tokens_out` |
| wasted: offered, unused | turns that offered it and never called it |
| wasted: errored | calls that failed |
| wasted: result ignored | a heuristic, labelled as one: the next turn's answer shares no 16-byte shingle with the result. Not in the first chunks. |
| tool-definition size per turn | bytes of the request's `tools` array, measured; a token figure only where the provider reports one, otherwise labelled an estimate |

These say whether an agent uses what ahto offers. They are the numbers ahto's own routes are
tuned against: a tool that is offered on every turn and never called costs input tokens every
turn.

### API

On `DebugService` (where `ListAgentSessions` already is), refused to MCP callers like the call
log, off when the gateway is public or remote callers are allowed, admin-only when identity is
on:

| RPC | REST | What |
|---|---|---|
| `WatchAgentTraffic` | `GET /v1/debug/agent-traffic:watch` (SSE; WS `data` frames) | Live packets, with filters by agent, session, kind and tool. Every frame carries `dropped`, the packets this subscriber missed. |
| `ListAgentTraffic` | `GET /v1/debug/agent-traffic` | The packets the ring still holds, newest first, with the same filters. |
| `GetAgentTurn` | `GET /v1/debug/agent-turns/{turn_id}` | A turn's header, packets and spans. |
| `GetAgentEfficiency` | `GET /v1/debug/agent-efficiency` | The efficiency table for a window and an agent. |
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
- `ahto agent tap turn <turn_id>`, `ahto agent tap efficiency`, `ahto agent tap sources`.
- The design canvas shows the command as `ahto agents tap --follow`; the command is
  `ahto agent tap`, beside `ahto agent run` and `ahto agent runs`.

### Privacy and security

- **Captured traffic is customer data.** It stays on the machine: in memory, on loopback, in
  no log, trace attribute, metric label or URL. It is never sent to a peer, the network view or
  any outside service.
- **Credentials are never recorded.** `Authorization`, `x-api-key`, `cookie` and
  `anthropic-beta` are removed before a packet exists. The gateway forwards them only to the
  fixed upstream of the route.
- **Bodies are off by default.** With `--tap-bodies` they are masked with `maskJSON`, cut to 4 KiB
  and held only in the ring.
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

## Not in scope

- Agents that do not take a base URL and emit no OTel. None of the four installed or researched
  ones are such.
- Changing what an agent does (blocking, rewriting or routing its calls). The tap watches; any
  later control is its own RFC.
- Sending tap data off the machine, to a peer or to InOrbit.

## Open questions for the owner

1. The UI design (the design canvas) is reviewed first; this RFC changes to match it.
2. Whether `ahto setup --agent ... --tap` may write the agent's user config, or the per-process
   `ahto agent tap -- <command>` is the only way in at first. Recommended: the per-process way
   first; setup in chunk 3.
3. The ring sizes and whether to persist at all.

## Chunk plan

| Chunk | What | Proof |
|---|---|---|
| 1 | The three SSE decoders and the request reader, as a package with no I/O | table tests from recorded streams with secrets removed, fuzz, `0 allocs/op` benchmarks |
| 2 | The `Tap` option on `egress.Handler`, the `/tap/...` routes, the ring, `ListAgentTraffic` and `WatchAgentTraffic`, `ahto agent tap` and `ahto agent tap -- <command>` | integration tests through a real gateway to a local fake upstream, the time-to-first-token benchmark, pprof |
| 3 | OTel mapping, hooks, `GetAgentTurn` spans, `GetAgentEfficiency`, `ahto setup --tap` and Grok in setup | tests per provider's event shapes, the efficiency table on a recorded session |
| 4 | The UI, after the owner approves the design; transcript backfill; opt-in persistence (migration 00014) | the UI lane's checks; migration up and down |

## Status log

- 2026-12-04: drafted from the research above. The UI lane's design canvas is with the owner.
  Nothing is built.
