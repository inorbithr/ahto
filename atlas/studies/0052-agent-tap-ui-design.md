---
kind: study
number: 52
title: Agent Tap UI design
status: proposed
date: 2026-12-04
public: false
summary: "Design of the Agent Tap view, a Wireshark for coding agents, as a tab of the existing Debugger (not a new page), proven by a working prototype built from the Debugger's own parts; it waits for design approval and has no UI pull request yet."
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
- The footer says the lake is empty, because the mock API has no repositories.
- `SpanDetail` and `Legend` keep Debugger wording.
- Efficiency tiles lay out 3 + 2.
- On phone the table scrolls inside its card.

## Duplicates found (follow-ups, not fixed here)

Checked with grep in `ui/app/src` on 2026-12-04:

- `Seg` (segmented control) is defined twice: `parts.tsx:829` (exported, used by the tap tab) and `views/city.tsx:149` (local). Fold the city one into the shared one.
- Chip-style filters are separate per view: `views/query.tsx:1008` (`FilterChip`) and `views/docs.tsx:978` (`Chips`), next to `Pill` at `parts.tsx:297`. They differ in behaviour, so a shared chip needs a look before folding.
- `SORT_TEXT` is defined once, at `views/debugger.tsx:3823`, so no duplicate of it was found in this clone. It maps `SpanSort` (`debug.ts:1373`) to wording and is used at `debugger.tsx:3847` and `3876`; related wording sits in `debugger.tsx:302`. The tap tab should read it from there if it needs span-sort text.
- `TraceHead` (`views/debugger.tsx:3793`, used at `3757`) is not exported, so a turn header cannot reuse it; export it.
- The name `Frame` means three things: the imported `type Frame` (stack frame) at `views/debugger.tsx:111`, the local layout component `function Frame` at `views/debugger.tsx:219`, and an exported `Frame` at `views/lenses.tsx:164`. Rename the local layout component.

## Status

Awaiting the owner's design approval. No UI pull request until then.
