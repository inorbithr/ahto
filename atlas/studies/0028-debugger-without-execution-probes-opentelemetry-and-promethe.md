---
kind: study
number: 28
title: "Debugger without execution: probes, OpenTelemetry and Prometheus"
status: running
date: 2026-11-30
public: false
summary: "A design study for an ahto Debugger that reads state from running services the way GoLand or an MCP debugger does, without pausing or running anything: snapshot, logpoint and record probes, crash cores, OpenTelemetry (OTLP) and Prometheus ingest, debug tools for agents, and how an agent's sandbox run sends its data out. It is drawn on a design canvas. Nothing is built, and the gateway needs sign-in before any probe can be set."
---

## The question

The ask was a debugger that is practical for engineers and for AI agents, close to the GoLand
debugger or an MCP debugger: step through what happened, see variables and frames. For now nothing
may execute: the debugger never pauses a process, changes a variable or runs code. The owner also
asked whether OpenTelemetry and Prometheus should be supported, or at least whether ahto's client
should work with them.

An earlier draft of the canvas (profiles, flame graphs, a thread timeline) was turned down as not
creative and not useful for debugging. This study records the second design.

The design canvas: https://claude.ai/artifact/HQtdedAkt4s3p6Zyqd3tbx (private, version 14,
2026-11-30). It has 8 screens (Debugger, Add a probe, Snapshot, Step through a recording, Crash,
Agent session, Telemetry, Run) and 5 design boards (Probe SDK, Debugger architecture, MCP debug
tools, Research and decisions, Run data).

Version 14 added agent runs: an agent's work in a sandbox VM and how its data gets out. Run and
Run data are new. Agent session, Debugger architecture, MCP debug tools, Research and decisions
and Probe SDK were edited to match (see "Agent runs and their data" below).

## What we believed

- A debugger that cannot pause would only be a log viewer.
- ahto would need its own tracing format.
- ahto's gateway already had some kind of sign-in we could hang a "may set probes" scope on.

The first two turned out wrong, and so did the third.

## Method

Primary sources were read on 2026-11-30, and ahto's own code was read at cef3f67 on `main`.

| Source | What it gave |
| --- | --- |
| jetbrains.com/help/go/using-breakpoints.html | GoLand breakpoints with Suspend off and "Evaluate and log": non-pausing breakpoints already exist and engineers know them |
| jetbrains.com/help/go/examining-suspended-program.html | The Frames, Threads and Variables panes the Snapshot screen copies |
| jetbrains.com/help/go/exploring-go-core-dumps.html | GoLand opens cores with Run, Open Core Dump |
| go-delve docs, `dlv_core.md` | `dlv core` reads linux/amd64 and linux/arm64 cores and Windows minidumps |
| pkg.go.dev/runtime | `GOTRACEBACK=crash` raises SIGABRT on Unix, which leaves a core |
| pkg.go.dev/runtime/debug | `vcs.revision` in the build info maps a running binary to a commit in the lake |
| microsoft.github.io/debug-adapter-protocol/specification | DAP has `stepBack` and `reverseContinue` behind `supportsStepBack`; `setVariable` and `restartFrame` change the target |
| rr-project.org, pernos.co | Stepping back over a recording, done for whole programs |
| modelcontextprotocol.io/specification/latest (schema 2026-07-28) | Elicitation, for asking a person before an agent sets a probe |
| opentelemetry.io/docs/specs/otlp/ | OTLP on 4317 (gRPC) and 4318 (HTTP) |
| opentelemetry.io/docs/specs/status/ | Traces and logs are stable, the metrics SDK is mixed, profiles are in development |
| opentelemetry.io/docs/specs/otel/trace/api/ | Span attributes and links, used to tie a snapshot to its trace |
| pkg.go.dev/go.opentelemetry.io/otel/sdk/trace (v1.47.0 seen) | `SpanProcessor` (OnStart, OnEnd, Shutdown, ForceFlush), added with `WithSpanProcessor` |
| prometheus.io/docs/specs/prw/remote_write_spec/ and remote_write_spec_2_0/ | Remote write 1.0 (April 2023) has no exemplars; 2.0 has exemplars, metadata and native histograms but is still experimental (rc.6, October 2026) |
| OpenMetrics exposition format | Exemplars on scraped metrics carry a `trace_id` |
| mcp-debugger, Microsoft DebugMCP | DAP wrappers for agents already exist; both execute, which this design does not |

ahto's code:

| Place | What it shows |
| --- | --- |
| `docs/gateway.md:6` | "There is no authentication" on the MCP gateway today |
| `src/perf/perf.go:141-167` | net/http/pprof on its own mux, with no auth |
| `cli/cli.go:187` | `--pprof-listen` refuses a non-loopback address |
| `cli/cli.go:249` | `startPerf` does not check public mode |
| `cli/settings.go:32-35` | Where public mode is read |
| `src/adapters/duckdb/profile.go:14`, `src/query/query.go:381-425`, `cli/query.go:38` | The DuckDB query profile, a second profiling path next to pprof |
| `ui/app/src/app.tsx:71-87` | PAGES and NAV, where a Debugger rail entry would go |
| `ui/app/src/code-route.ts:8` | `#/code/<repo>/blob/<ref>/<path>#L<line>`, the route a probe opens from |
| `src/` functions `symbol_history`, `impact`, `explain_symbol` | Real ahto functions the agent tools reuse |

The agent-run part comes from the sandbox prototypes in the prototype folder, read on 2026-11-30:

| Prototype study | What it gave |
| --- | --- |
| 0006 | The guest agent: PID 1 in the VM, events as JSON lines over vsock, a patch or Git bundle as the result |
| 0009 | The design of the host side: the proxy, token scope and the revoke steps (designed, never prototyped) |
| 0010 | Measurements on the Linux test host: start-up, memory, stop, and one event record for host and guest |
| 0011 | Measurements in a nested VM on a Mac: boot times and snapshot restore |

## Result

**Not pausing is enough to debug.** Three probe kinds cover what engineers use a debugger for:

- A **snapshot** captures the frames and variables at a line, the first N times it is hit.
- A **logpoint** writes one formatted line with values, the way GoLand's "Evaluate and log" does.
- A **record** captures every step of one call, so the person, or an agent, can step forward and back
  over it afterwards. Nothing runs again.

Crashes come in as cores, read with Delve. GoLand stays the tool for a deep look at a core.

The proposed limits, which are defaults and were not measured:

| Limit | Value |
| --- | --- |
| Probes live at once | 2 |
| Hits per probe | 5 |
| Probe lifetime | 30 min |
| Variable depth | 3 |
| Snapshot size | 16 KB |
| String length | 256 bytes |
| Agent session | 16 KB a call, 256 KB a session |

Values are redacted inside the process before they leave it. A public gateway refuses probes, and
every probe is audited.

**OpenTelemetry and Prometheus: yes, both.** ahto does not need its own format.

- **OTLP ingest** on 4317 and 4318, for traces and logs, which are stable. Metrics come through OTLP
  too. Profiles wait until they are stable.
- **The Probe SDK is an OTel `SpanProcessor`.** A service that already runs OpenTelemetry adds one
  processor, and every snapshot carries the trace and span id of the request it came from.
- **Prometheus:** scrape with OpenMetrics exemplars, and accept **remote write 1.0**. Remote write
  2.0 comes once it leaves rc. Until then, scrape is what carries the exemplars that link a metric
  point to a trace and a snapshot.
- **pprof** becomes a Profiles tab, not a separate tool.

**Agents get MCP tools.** The tools board lists 23 tools: 16 `debug_*` and `telemetry_*` tools, 5
`run_*` tools for agent runs, and the reused `source_get_file` and `function_call`. They follow ahto's `_truncated` and `next_skip` rules. A
read-only DAP adapter, with `stepBack` and without `setVariable` or `restartFrame`, lets editors
read recordings.

**Sign-in comes first.** ahto has no authentication today (`docs/gateway.md:6`). The scopes on the
tools board (`debug:read`, `debug:probe`, `source:read`) are proposals that need sign-in, approval
and an audit log before any probe can be set.

**Found on the way:**

- **pprof has no auth.** pprof in `src/perf/perf.go:141-167` has no auth, and `startPerf`
  (`cli/cli.go:249`) does not check public mode. The loopback check on `--pprof-listen`
  (`cli/cli.go:187`) is the only guard. This was sent to the gateway side, which owns `src/` and
  `cli/`.
- **Two profiling paths.** pprof and the DuckDB query profile are separate paths to unify when the
  Profiles tab is built.

### Agent runs and their data

An agent can ask for a sandbox run: a fresh VM on a peer, which the person approves. The proposed
way the data gets out:

- **A guest agent, not the Probe SDK.** A small static Go binary runs as PID 1 in the VM. It has no
  network of its own and writes JSON lines over vsock to the host: processes, files, output and exit
  codes. At the end it hands back a patch or a Git bundle, which is applied in a fresh clone and
  never pushed.
- **One record for host and guest.** Each event row says whether the host or the guest wrote it.
  Host rows (timings, network, revoke) are evidence. Guest rows are a claim, and masking runs on the
  host before a row is written, because the guest is not trusted to mask.
- **Where it lands.** One Parquet table per run, beside the commits. Who keeps it, the peer that ran
  it or the server that asked, is an open question on the architecture board.
- **Tools.** `run_list`, `run_get`, `run_list_events` (filter by `source`), `run_get_result` under a
  proposed `run:read` scope, and `run_revoke` under `run:write`, which waits for the person.

Measured in the prototypes (not in ahto):

| Measure | Value | Where |
| --- | --- | --- |
| API ready | 2.0 and 2.2 ms | Linux test host, 256 MiB, 1 vCPU, 12 runs |
| First answer over vsock | 189.9 and 209.3 ms; 640.2 ms without the i8042 kernel arguments | same |
| Memory (PSS) | 58.0 MiB; 193.3 MiB with a 4 GiB VM | same |
| Stop | 40.2 ms; 46 of 46 stops graceful | same |
| Guest clock | about 194 ms behind the host | same |
| Boot | systemd 12.2 to 12.6 s; a static Go init 0.85 to 0.98 s | nested VM on a Mac, aarch64, 3 runs |
| Snapshot restore | API in 7 to 11 ms, first output in 64 to 68 ms | same |

What the prototypes also found:

- Events can arrive out of order, and one process exit was not explained, so the events are not
  trusted for audit yet.
- Vsock connections reset on a snapshot restore, so IDs and random state must be made again after a
  restore.
- The proxy and the revoke steps come from the 0009 design and were never prototyped.

## What it means

- **Nothing is built.** This is a design. The next step is a PRD once the owner picks it up.
- **Sign-in is the first dependency.** It is gateway work, not UI work.
- **The main open question** is how a Go line probe fires without pausing the process: eBPF uprobes,
  a Delve-based agent, or code the SDK places at build time. Python has `sys.monitoring` from 3.12.
- **Other open questions:** where the debug store lives (next to the lake or in its own files), and
  retention. The proposal is 7 days, and 30 for metrics. For agent runs: who keeps the events, and
  whether they share the debug store's limits and expiry.
- **Agent runs need the host side proved:** event order, the unexplained exit, the proxy and revoke,
  before run events can back an audit.
- **Not verified:** the limits above, the retention numbers, and every count and service name on the
  canvas screens (`checkout-api`, `inventory-svc` and `notify-worker` are made up).
