---
kind: study
number: 33
title: A home page built on what ahto has
status: in progress
date: 2026-12-01
public: true
summary: "The app's home (/#/home) still opens on a SQL box and a few counts, while ahto now has peers, security posture, Debugger, tasks, functions and agents. Three chart-led layouts were mocked on the real design tokens and real lake numbers: a command center, a fleet view and a security and health view. Most panels can be fed today; peers, posture history and agent runs need APIs that do not exist yet. Seven chart pieces are built more than once in ui/app and should become one set first."
---

## What was asked

The home page of the app is out of date. It should show what ahto does now, not lead with SQL, and it
should let a person ask a question or start an agent from there. The ask was for real designs to choose
from, not a description of one.

## What was found

### The page today

`ui/app/src/views/home.tsx` shows a logo, a few lake counts with plain bars, and a link into the query
lens. The SQL box is the strongest thing on the page. Nothing on it shows peers, security, Debugger,
the task board, functions or agents, though each has its own page.

### Data the home can read today (lake, 2026-12-01)

| Panel | Source | Example value |
|---|---|---|
| Commits per week, 26 weeks | source_run_query over commits | 1,026 last week, 902 the week before |
| Active authors, 90 days | source_run_query | 250 |
| Commit heatmap by weekday and hour | source_run_query | 14,666 commits |
| Hot files, per repository table | source_list_file_stats, source_get_activity | |
| Findings by severity | security_get_posture | 1,128: critical 50, high 233, medium 530, low 181, unknown 134 |
| Grades per repository | security_get_posture | A 2, C 2, E 4, F 1 |
| KEV findings | security_list_findings | 4 |
| Advisory intake per month | security_get_sources | 728,141 records from 8 sources |
| Sync checks and commits found | source_list_sync_jobs | 27,665 checks over 8 days, 501 commits |
| Lake size | base_get_info | 656.5 MB, 26,444 files |
| Debugger crashes, traces, logs | debug_list_crashes, debug_find_traces | 2 crashes |
| Tasks, functions, agents | task_list_tasks, function_list, agent_list_agents | 22, 27, 5 |

### Data that has no API yet

| Panel | Needs |
|---|---|
| Peers, topology, replication matrix | `ahto.p2p.v1` ListPeers and WatchPeers (RFC 0008, study 0029) |
| Membership-log traffic | `ahto.p2p.v1` GetNetwork (RFC 0008) |
| Findings over time | a posture history call; security_get_posture answers only now |
| Agent runs per day, and a run's prompt, title and repository | an agent runs list with those fields, and a cancel call |
| Asking from the home with follow-ups | agent_ask streamed, with a thread id; agents are admin only today |

### Pieces built more than once in ui/app

| Piece | Copies |
|---|---|
| Horizontal bar | `Bar` (views/home.tsx), `LoadBar` (views/lake.tsx), `HBars` and `ShareBar` (views/security-charts.tsx) |
| Time series | `Trend` and `Columns` (views/security-charts.tsx), `Bars` (views/workbench.tsx), `Spark` (views/lake.tsx) |
| Stat tile | `Kpi` (views/security-charts.tsx) only; home and lake draw their own |
| Logo | `Logo` (views/home.tsx) beside `AhtoLogo` (brand.tsx) |
| Example questions | `questionsFor` (search.ts) beside the "Ask the lake" list (parts.tsx) |
| Run client | debug.ts keeps its own beside api.ts |

## Options mocked

All three use the `@inorbithr/ui` tokens and the existing class strings, in light and dark, at 1440 and 390
pixels wide. SQL stays reachable as an advanced link; there is no SQL box. Panels without an API are
labelled as samples in the mock.

1. **Command center.** One ask bar at the top that asks the lake or starts an agent. Under it: stat tiles
   with sparklines, commits per week, findings by severity, a runs timeline, hot files and repositories
   with inline bars, the commit heatmap, and short rows for tasks, functions, Debugger and sync.
2. **Fleet.** Peers first: the p2p topology with live peers, a peer list, replication per repository,
   membership-log traffic, then sync and agents. Depends on RFC 0008.
3. **Security and health.** Grades, the severity mix, KEV, advisory intake per month, findings over time,
   and Debugger crashes and traces.

## Decided

All three ship, as tabs on the home: Command center, Fleet, and Security and health.

- A person picks which tab the home opens on. The default is Command center. A link that names a tab
  (`#command`, `#fleet`, `#health`) still opens that tab.
- Every box can be dragged to a new place, with the mouse, by touch, or from the keyboard with its grip.
- An "Organise" mode lists every box with a switch to show or hide it, and has a reset to the default. It
  follows the Organise mode of the InOrbit Mac app's monitor board: one button that turns into "Done
  organising", and a per-person view kept on top of the default.
- Each person's order, hidden boxes and default tab are their own, kept per tab.

## Order of work

1. Fold the duplicates above into one chart set (bar, time series, stat tile, heatmap) and one logo.
2. Ship the three tabs on the data that exists, with no sample panels, along with the default tab, drag and
   drop, and Organise.
3. Add the ask bar on a streamed agent_ask with a thread id, and open it beyond admins.
4. Add the fleet panels when `ahto.p2p.v1` lands, and posture history when it exists.

Open: where the per-person layout lives. Browser storage is enough for one machine. Following a person
across machines needs a settings field, and that waits for step 2.
