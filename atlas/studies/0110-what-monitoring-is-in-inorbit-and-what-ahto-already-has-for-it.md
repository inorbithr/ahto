---
kind: study
number: 110
title: What monitoring is in InOrbit, and what ahto already has for it
status: done
date: 2026-12-14
public: true
summary: "InOrbit monitors are scheduled checks with a state, a run list and a bucketed series, feeding incidents, status pages and phone alerts. ahto has none of that as one thing, but it already has the loop (src/internal/tick), the health read (/healthz and GetInfo), scripts that probe by hand, the phone link and a signed log. Slice 1 can be small: HTTP and TCP checks defined as data, one gateway loop, a rolling series."
---

# What was asked

On 2026-12-14 the owner asked to start bringing InOrbit-style monitoring into ahto. No issue, PRD or RFC existed (searched `atlas/` and the open pull requests on 2026-12-14 for monitor, uptime, status page). Question: what does InOrbit's monitoring do, what does ahto already have that a monitor should extend, and where would a new version duplicate something.

# What InOrbit monitoring does

Read from the InOrbit tool descriptions and the public shape of its connections and incidents API on 2026-12-14. Described in plain words, no code copied.

- **A monitor** is one check kept running: a name, a target, an interval (with a floor), a failure threshold of 1 to 5 misses in a row before it counts as down, a state (active or paused) and a health (up, down, unknown). It has tags, a category (availability, transport, contract, security, performance, synthetic) and an optional availability objective.
- **Kinds of check**: an HTTP check against a path (expected status, a latency ceiling), checks a connection or agent declares, a contract probe and a certificate-expiry check. A monitor pauses itself, with a reason, when its target is blocked or unverified.
- **Where it runs**: from the cloud, or from an agent on the customer's side; the run says where it came from.
- **A run** keeps the time, pass or fail, latency, the HTTP status and an error class. Never a response body.
- **A series** is the same data in equal buckets (at most 500, 60 s or wider): runs, passes, failures, uptime, latency percentiles and failures by class. A summary gives uptime over 24 hours, 7 days and 30 days, latency percentiles and the last failure. Runs are kept for a number of days an account may choose within a bound.
- **Incidents** open when a monitor goes down: a title, severity 1 to 4, a status (investigating, identified, monitoring, resolved), the monitors touched, a timeline and a postmortem.
- **Status pages** group components, each measured by monitors, with a draft and a published version.
- **Paging** sends phone alerts (SMS or call) through a channel the person owns; off until an owner switches it on.
- On 2026-12-14 the account read through the tools listed no monitors, so the shapes above come from the tool descriptions and the schema, not from live data.

# What ahto already has

Read on 2026-12-14 against main `94b765f9`.

| Piece | Where | What a monitor takes from it |
| --- | --- | --- |
| `/healthz`, `/readyz`, `/healthz?verbose` | `src/protocol/http.go` (`healthz`), `docs/gateway.md` | The first target of a check; verbose carries start time, restarts and index builds (#1418). |
| Alert rules for a gateway | `scripts/health-probe.sh`, `scripts/probe-lib.sh`, a timer every 5 minutes | The rules and the startup grace (a warm-up 503 is not a failure). |
| Site probes | `scripts/apt-probe.sh`, `scripts/public-safety.sh`, `scripts/deploy-check.sh` | Checks of the public names (ahto.dev, ahto.sh) by hand. |
| One ticker loop | `src/internal/tick/tick.go` (`Every`, `Until`, `Sleep`) | The scheduler: calls never overlap, no call after the context ends. |
| Health records | `src/buildhealth`, `src/restartlog`, `src/nodestats` | Public-safe by construction (no error text, path or name): the model for what a run may keep. |
| Debugger telemetry | `src/debug/otlp.go`, `agentevents.go`, atlas PRD 0005, RFC 0021 | OTLP ingest of other programs' signals. A monitor is not that: it measures a target from outside. |
| Agent tap | `src/agenttap`, `src/debug/tap.go`, RFC 0045 | Not a monitor input. |
| Task op log, membership log | `src/task`, `src/p2p/logv2.go`, RFC 0049, RFC 0014 | Signed, applied-once operations: the home for a network-wide monitor list later. |
| Settings | `src/settings`, `src/config`, RFC 0011 | Definitions as data. The service edits only scalars and lists of scalars (`proto/ahto/settings/v1/settings.proto`, field `kind`), so a list of monitors needs its own add and remove calls. |
| Phone link | `proto/ahto/p2p/v1/phonelink.proto`, `src/p2p/phonelink.go`, RFC 0052, PRD 0013 | An alert is an item to the paired phone, masked, at most 160 characters. |
| Phone wake push | RFC 0048 (draft, #1643) | The way to wake a sleeping phone; not on main, not approved. |
| The dogfood network and its names | RFC 0055, study 0007 (the demo) | The first targets. |

Searched `src/` for monitor, probe, check, health, uptime and ticker. Findings:

- **No monitor, uptime or status code exists.** The word "monitor" appears only in agent sandbox and git code comments.
- **"probe" already means a debugger line probe** (`src/debug/probes.go`, `service_probes.go`, PRD 0005). The new feature says "monitor" and "check", never "probe", or the two get confused in the API and the UI.
- **`src/check`** is the repository checks runner (affected files, jobs), not a health check. Another name clash; the new package is `src/monitor`.
- **Duplicates to fold, not repeat.** `health-probe.sh` rule 1 (healthz not 200 twice) is a monitor done by hand. Three read paths for node health already exist (`/healthz?verbose`, `GetInfo`, `GetNodeStats`); a monitor reads the first and adds no parallel one. The script stays for its verbose rules (2 and 3) until a monitor kind reads them.
- Nothing else in `src/` loops over targets on a schedule. The tickers in `p2p`, `agent`, `syncer` and `protocol` are upkeep and leases, one job each, so none is a duplicate. The monitor loop uses `tick.Every`.

# What was decided

Build small. Slice 1 is HTTP and TCP checks defined as data, run by the gateway on `tick`, kept as a rolling series, read through API, MCP and CLI. Alerts, node-to-node checks and incidents are slice 2; the views are slice 3. Design in RFC 0057, requirements in PRD 0016.

# What stays unproven

The memory and CPU numbers in RFC 0057 are estimates from record sizes, not measurements. The first code PR must bench them and carry heap and goroutine profiles.
