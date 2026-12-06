---
kind: study
number: 54
title: Agent Tap UI design
status: built
date: 2026-12-04
public: false
summary: "Design of the Agent Tap view, a Wireshark for coding agents, as a tab of the existing Debugger (not a new page), proven first by a prototype and now built on the gateway API."
---

Links: RFC 0045 (agent tap, the backend; open pull request #686 when this was written), PRD 0002 (ahto UI).

## The question

What should the view for Agent Tap look like in `ahto serve`, and how little new UI does it need?

## What was asked

A "Wireshark for agents" view: watch every model request and response, tool call, MCP call, skill load and hook from coding agents (Claude, Codex, Grok, local models), per session and per turn, with token, cache, latency and efficiency numbers.

The backend is RFC 0045:

- A capture gateway at `/tap/<provider>/` with SSE decoders.
- Attribution from OTel, hooks and transcripts.
- DebugService RPCs `WatchAgentTraffic`, `ListAgentTraffic`, `GetAgentTurn`, `GetAgentEfficiency` and `ListAgentTapSources`.
- Loopback only, off on public servers.
- CLI `ahto agent tap [--follow]` and `ahto agent tap -- <cmd>`.
- Bodies are off by default; `--tap-bodies` turns on masked bodies of 4 KiB.

## What was found

- No earlier study or PRD about Agent Tap existed in `atlas/` (searched 2026-12-04). RFC 0045 was only on pull request #686, not yet in `atlas/rfc/`.
- A first design canvas, drawn from scratch, looked nothing like ahto and was rejected.
- The design was redone as a working prototype inside the real app, so every screen is ahto's own UI.

## What was decided and why

Agent Tap is a tab of the Debugger ("Agent tap"), not a new top-level page. A turn is a trace, so the tab reuses the Debugger's waterfall, span inspector, legend, tables, search box, side list and workspace layout unchanged, as RFC 0045 intends. Nothing is copied: the Debugger exports the parts and the tab imports them.

Routes:

- `#/debugger?tab=tap&view=packets|sessions|efficiency&packet=N`
- `#/debugger/turn/<id>?view=timeline|tools|sse|raw&bodies=masked`

## What was built (prototype only)

Commit 72a79651 on branch `proto/agent-tap` (local, not pushed), four files, 741 insertions and 23 deletions:

- `ui/app/src/agent-tap-sample.ts` (new): sample data shaped like RFC 0045 packets and the Debugger's `Span` and `SpanEvent`.
- `ui/app/src/views/agent-tap.tsx` (new): `TapTab` and `TurnView`.
- `ui/app/src/debug.ts`: adds the `"tap"` tab key and `turnAt()`.
- `ui/app/src/views/debugger.tsx`: now exports `TABLE`, `HEAD`, `ROW`, `LINK`, `Back`, `Workspace`, `SearchBox`, `SideList`, `When`, `Waterfall`, `Legend` and `SpanDetail` instead of copying them.

Screens shown for review: packets (light, dark, row selected); turn timeline; tool calls; SSE events (light, dark); raw with bodies off and masked; efficiency; sessions and capture; phone width; and the terminal `ahto agent tap --follow`.

## Known gaps of the prototype

- Sample data only, not live capture.
- Every turn id shows the same sample turn.
- Follow/Pause and the time window are cosmetic.
- The footer and every non-tap page now come from a real scratch gateway, not the mock.
- `SpanDetail` and `Legend` keep Debugger wording.
- On phone the Sessions and Efficiency tables still scroll sideways inside their card; the Packets table no longer does.

## Duplicates found (follow-ups, not fixed here)

Checked with grep in `ui/app/src` on 2026-12-04:

- `Seg` (segmented control) is defined twice: `parts.tsx:829` (exported, used by the tap tab) and `views/city.tsx:149` (local). Fold the city one into the shared one.
- Chip-style filters are separate per view: `views/query.tsx:1008` (`FilterChip`) and `views/docs.tsx:978` (`Chips`), next to `Pill` at `parts.tsx:297`. They differ in behaviour, so a shared chip needs a look before folding.
- `SORT_TEXT` is defined once, at `views/debugger.tsx:3823`, so no duplicate of it was found in this clone. It maps `SpanSort` (`debug.ts:1373`) to wording and is used at `debugger.tsx:3847` and `3876`; related wording sits in `debugger.tsx:302`. The tap tab should read it from there if it needs span-sort text.
- `TraceHead` (`views/debugger.tsx:3793`, used at `3757`) is not exported, so a turn header cannot reuse it; export it.
- The name `Frame` means three things: the imported `type Frame` (stack frame) at `views/debugger.tsx:111`, the local layout component `function Frame` at `views/debugger.tsx:219`, and an exported `Frame` at `views/lenses.tsx:164`. Rename the local layout component.

## Latency percentiles (requirement and method, 2026-12-04)

Requirement (2026-12-04): show P50, P95 and P99 for latency.

- **Metrics:** `latency_ms` (every packet that took time) and `ttft_ms` (time to first token, streamed model responses only). Calls with no time are left out, not counted as zero.
- **Method:** nearest rank. Sort ascending, take the value at rank `ceil(p/100 * n)`. The answer is always a value that was measured, nothing is interpolated, and a small group of two or three calls still gives a number a person can find in the table. A tail percentile over very few calls equals the maximum; the Calls column shows `n` so that is visible.
- **One helper:** `percentile` and `latencyText` in `ui/app/src/format.ts` (no percentile helper existed in the UI). `tapStats` in `ui/app/src/agent-tap-sample.ts` builds every number from the packets. The Go CLI `cmd/tapproto` reads the same packets as JSON and has its own nearest-rank function, the one unavoidable duplicate across languages.
- **Views:**
  - Packets: a stat strip above the table (count, latency p50/p95/p99, first token p50/p95/p99) that follows the filter.
  - Efficiency: a table per model, tool, MCP server and skill, with sortable p50/p95/p99 and first-token columns.
  - Sessions: per-session p50/p95/p99 latency.
  - Turn header: tool-call latency over the session's tool packets (a turn has two tool calls, too few for a percentile).
  - CLI: a summary line after the table.
- **Sample:** 546 packets, 520 generated from a seeded log-normal draw so there is a long tail and P99 differs from P95. Tests in `ui/app/test/agent-tap.test.ts` assert p50 < p95 < p99.
- **Layout fixes:** the five Efficiency tiles are one even row (two columns with a full-width last tile on narrow cards); the Packets table hides Time, Agent, Session, Dir, Model, In, Out and Bytes below `md`, so it no longer scrolls inside its card on a phone.

## Headers and the backend summary (2026-12-04)

- **Shape:** RFC 0045 adds `AgentPacket.headers`, a repeated Attribute `{name, value}`. The sample gives every packet realistic headers per provider (Anthropic Messages, OpenAI Responses and Chat, xAI, local Ollama and llama.cpp), built by `headersOf` in `ui/app/src/agent-tap-sample.ts`.
- **Masking is in the data, never in the UI:** authorization, x-api-key, cookies and token-like values arrive as `Bearer <masked>`, `<masked>` or `_cfuvid=<masked>; ...`. The UI has no unmask path and no reveal control. `anthropic-beta`, `anthropic-version`, `user-agent` and the session id header are shown as sent. A test asserts no secret-looking value reaches the sample.
- **Where shown:** the Packet inspector (a "Request headers" section for outbound packets, "Response headers" for inbound, labelled "secrets masked") and the turn's Raw view (request and response cards). Both use the existing `Facts` piece from `parts.tsx` in its `wrap` mode, so long names such as `anthropic-ratelimit-requests-remaining` are not cut; the `keys` mode has a fixed 8rem column that truncated them. No parallel table was added. The Raw view lost its hard-coded "Request headers" entry.
- **Summary mirror:** the backend computes exact nearest-rank p50/p95/p99 over a 4,096-packet ring, in GetAgentEfficiency rows, ListAgentTraffic and every WatchAgentTraffic summary frame. The sample now has `SUMMARY` (`AgentSummary`, p50/p95/p99 for `latency_ms` and `ttft_ms`). `tapStats(packets, summary?)` reads the summary when present and falls back to the shared `percentile` helper otherwise; the stat strip uses the summary for the unfiltered set and the helper once a filter is on. Tests cover both paths.
- **Duplicates checked:** the no-op `when` was dropped. The provider mapping was folded into one `providerOf`. `pct` (agent-tap.tsx vs city.tsx) and `dash` (agent-tap.tsx vs lenses.tsx) differ in behaviour, so they were not folded. Still standing: the Go percentile in `cmd/tapproto`, `Seg` in `parts.tsx` and `city.tsx`, the unexported `TraceHead` in `debugger.tsx`, `TABLE`'s hard-coded min width, and `attrRows` in `debug.ts`.

## What runs on localhost (2026-12-04, replaced 2026-12-06)

Earlier a Vite config answered the tap paths from a mock because the capture backend was not merged. It is merged
(RFC 0045), the mock and the sample data are gone, and the dev server proxies every call, tap included, to a real
gateway (`ahto serve` with its tap listener on).

## Status

Built on the real API in a draft pull request (2026-12-06).

## Packets table fit (2026-12-04)

Cause of the right-hand clip: the shared `TABLE` const hard-codes `min-w-[820px]` (and the packets view added a wider override), so with the inspector open the table (about 752 px card at 1440, 592 px at 1280) was wider than its card and scrolled, cutting the Model column. Fix: the card is a container (`@container`), the table takes `min-w-0!`, and columns drop by card width (Session, In, Out, Bytes below 56rem; Agent below 48rem; Dir below 42rem; the agent name moves into the summary line). Model truncates with an ellipsis and a title tooltip. The phone layout (below md) is unchanged. Checked at 1440, 1280 and 390 px, light and dark.

### Second pass (2026-12-04)

Model ids are never truncated: the Model cell is nowrap and the Kind detail line gives the space (it truncates instead). Headers stack name over value in the inspector and use a 14rem name column in the Raw view; a comma list (anthropic-beta) takes one item per line, and values break at spaces or hyphens, anywhere only when a single word is wider than the column. The Sessions card is a `@container` too: Provider goes below 80rem, Started below 64rem, and the three latency cells merge into one "p50 · p95 · p99" cell below 72rem; no horizontal scroll at 1440 or 1280.

## Built on the real API (2026-12-06)

The prototype's sample data is gone. The tab reads the gateway: packets from `ListAgentTraffic` and
`WatchAgentTraffic`, a turn from `GetAgentTurn`, tool-definition cost and unused tools from `GetAgentEfficiency`.
Sessions and every latency percentile that the efficiency rpc does not give (per tool, MCP server, skill, hook) are
computed in the view from the packets held, by nearest rank, in microseconds like the server. Rows now carry
`tool_result` (status from the next request's tail), `skill_load`, `mcp_connect` and `hook` packets, and the
provider column is generic. The `otlp_address` of the tap info is shown beside the tap address.

Checked against a real gateway built from this branch, with a stand-in model API behind the tap and three sessions,
tool results (one an error), an MCP tool and a Skill call: packets, sessions, efficiency and turn pages, light and
dark at 1440 px, and at 390 px, with no horizontal overflow at either width. One fit fix came out of it: the
Kind detail line is capped narrower at wide container sizes so the Status column is not clipped.

Table fit (2026-12-06): the packets table must fit its card at 1440 and 1280 px, light and dark. Measured table
scrollWidth against card clientWidth: 1440 px 1094 against 1094, 1280 px 934 against 934 (it was 1049 against 934
before). Dir, Provider and Bytes hide below 64rem of card width, Session and the token counts below 56rem. The
`toolLabel` helper shows an MCP call as "server · tool" without the `mcp__<server>__` prefix. The empty state was
shot on a fresh gateway with an empty tap (shown with the setup commands and routes).

Not proven: the OpenAI Responses route (404 from the driver) and a real Claude Code session.
