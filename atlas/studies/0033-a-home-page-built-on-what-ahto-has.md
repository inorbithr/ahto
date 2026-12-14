---
kind: study
number: 33
title: A home page built on what ahto has
status: in progress
date: 2026-12-01
public: true
summary: "The app's home (/#/home) still opens on a SQL box and a few counts, while ahto now has peers, security posture, Debugger, tasks, functions and agents. Three chart-led layouts were mocked on the real design tokens and real lake numbers: a command center, a fleet view and a security and health view. Most panels can be fed today; peers, posture history and agent runs need APIs that do not exist yet. Seven chart pieces are built more than once in ui/app and should become one set first. Steps 1 and 2 are built: one chart set, and the three tabs with Organise, drag and a per-browser default tab, on real data only."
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

## What was built (2026-12-01)

Steps 1 and 2 of the order of work, in ui/app. Every box reads a call ui/app already makes; there are no
sample panels.

### The three tabs

- /#/home opens three tabs: Command center, Fleet, and Security and health. `#command`, `#fleet` and
  `#health` open one directly; with no hash, home opens on this browser's default tab. The default tab
  shows a star and "Opens by default"; the others offer "Set as default". On a phone the tab names shorten
  to Command, Fleet and Health.
- The boxes are 10 stat tiles and 18 panels (views/home-panels.tsx, `BOXES`), placed per tab by `BOARDS`.
  Command center has every family; Fleet is sync, agents, agent runs, repositories, commits and people;
  Security and health is posture by repository, findings by severity, the EPSS and known-exploited lists,
  advisory feeds, crashes and sync.
- Agent runs is a panel after all: the Debugger's ListRuns (`listRuns` in debug.ts) already lists the latest
  runs, so the panel shows them and links each to its run page. The per-day count and the run's prompt
  still wait on the fields named under "Data that has no API yet".
- Fleet is thinner than the mock: it has no peers, topology, replication or membership traffic, because
  `ahto.p2p.v1` does not exist yet. Findings over time is left out for want of a posture history call.

### Organise

- "Organise" turns into "Done organising". In it, each box gets a grip: drag it with a mouse or a finger
  (the board reflows live, Esc puts it back), or focus the grip and move it with the arrow keys. Tiles move
  among tiles and panels among panels (`withinGroup`).
- Each panel has a width chip (a third up to full width), chosen from the same list popover as the agent
  picker.
- "Panels list" opens a side sheet with a show or hide switch per box and "Reset to default".
- Order, hidden boxes and widths are kept per tab, and the default tab once, in this browser only, through
  local.ts (home-layout.ts: `readLayout`, `writeLayout`, `resetLayout`, `readDefaultView`). Settings' Reset
  layout clears them, and the agent pick, with the other per-browser choices. The open question above is
  answered for now by browser storage; following a person across machines still needs a settings field.

### The agent picker

- Home's ask bar has Search, SQL and Agent. Agent asks one agent through AgentService.Ask.
- The picker is a popover in place of a native select: each row shows the agent's mark, name, maker and a
  state dot with its reason. Arrows, Home, End, Enter and Esc work (listbox.ts `listKey`), with listbox and
  option roles. Under 640px it opens as a bottom sheet. Its foot, "Manage agents…", links to Settings ›
  Agents, the pane that turns agents on, keys and tests them.

### Duplicates folded

| Was | Now |
|---|---|
| `Bar` (home), `LoadBar` (lake), the bar inside `ShareBar` | one `Fill` in charts.tsx |
| `Spark` (lake) and the hand-drawn lines on home | `Trend` with `bare`, fed by `monthPoints`; `monthlyLine` returns points |
| `HBars`, `Columns`, `Trend`, `ShareBar`, `Kpi`, the tooltip (views/security-charts.tsx) | one chart set in charts.tsx; security-charts.tsx keeps only the Security lens's own charts |
| `Logo` (home) | the brand's `AhtoMark` |
| Home's own lake totals per month | `lakeMonths` in lake-data.ts |
| The posture numbers worked out in the findings check and again on home | `postureNumbers` in security-data.ts |
| The Debugger's link helpers, private to its page | `traceAt`, `crashAt` and `runPageAt` in debug.ts |
| Home's `Filled` and `Head` | `HomeBoard` |
| Two agent clients: Home's and the Agents pane's (`listAgents` twice, Ask twice) | agents.ts lists and asks; agents-settings.ts reuses it, and the pane's Test is `askAgent` with one turn |

Left for later: the workbench's `Bars` is a range selector, not a chart, and stays; the Debugger's agent
select is a run filter, not a picker, and stays native; `cached` lives in views/security-advisories.tsx and
could move to api.ts.

### Tests

- ui/app/test/home-layout.test.ts: the hash and default tab, a stored layout read back against a changed
  board, moving and stepping past hidden boxes, hiding, widths, the group rule and reset.
- ui/app/test/listbox.test.ts: the list keys.
- ui/app/test/lake-data.test.ts: `monthlyLine` as points.
- `pnpm typecheck` and `pnpm test` pass: 456 tests, 455 pass, 1 skipped, 0 fail. ui/app has no lint script.
- Screenshots at 1440 and 390 wide, light and dark, of each tab, Organise, the panels list and the picker:
  no page is wider than its screen.

## Follow-up (2026-12-09): Home waited on every repository's reads (#1260, PR #1367)

### What happened

Home showed only the "Reading the lake" card until all 5 reads for every repository were done. On the public demo (7 repositories) the search card appeared after 19.1 s on a cold load and 6 to 7 s on a warm one.

### Why

`HomePage` was gated on `useLake()`, which waited on `readLake`'s `Promise.all` over every repository. About 44 `/api` requests started at once (files summary, history, authors and activity per repository, each near 10 s cold). The search card needs only the repository names from `ListRepositories`, not those reads.

### The fix

- `homeGate` has an `early` state: the list has answered, the reads have not. `HomeBoard` draws the heading, tabs and Ask bar over `listedLake` (names only) and keeps the loading card where the numbers and panels will be.
- `mapLimit` with `REPOS_AT_ONCE = 3` reads three repositories at a time; peak requests in flight fell from 28 to 12.
- The search card appeared at about 0.9 s in all three runs (886, 877 and 860 ms).
- Trade-off: on the cold run the whole board took 22.4 s against 19.1 s on main. That run hit a 10.5 s files summary, so the gateway's cold read dominates. Warm, the whole board was faster: 3.6 s against 6.9 s and 3.4 s against 6.2 s.

### The gateway-side remainder

Cold, `files/summary` takes 10 to 18 s (10.5 s for the Linux kernel, 17.7 s for rust-lang/rust), and `history` and `authors` for the largest repositories 10 to 17.7 s; warm they take 0.3 to 0.9 s. This is not a UI cost and is not fixed here; it was sent to the lead.

### Not proven

A 30 s cold load (the issue's report; the demo showed 19 s at worst), and whether the cap of three helps or hurts a cold load on a slower link.

### Scope of these numbers

These numbers are from the public demo, 7 large repositories. A lake with dozens of repositories was not measured. There, reads that ran side by side now run three at a time (`REPOS_AT_ONCE = 3`), so the time to a full board may grow with the repository count. Measuring that and revisiting the cap is issue #1370.

## Follow-up (2026-12-14): the cap of three, measured on a lake of 23 repositories (#1370)

### What was measured

The time from navigation to the last Home card the lake reads fill, on a scratch gateway (`ahto serve`, `--no-ui`, `GOMEMLIMIT=2GiB`, `query_memory` 2GB, `search_memory` 512MiB) over 23 public repositories (about 2.5 GB on disk, 100 MB of lake data in the Home totals: 39,120 changes, 8,779 files), on a 14-core Mac with 48 GB. Chrome driven by Playwright, a new browser context and the HTTP cache off for every run, the built app served by `vite preview` and proxied to the gateway.

The "board complete" marker: `#home-board` is on the page and holds no `aria-busy` element. The `early` board holds `LakeLoading` (`role="status"`, `aria-busy="true"`), which leaves when `homeGate` turns to `board`, that is when `readLake` has resolved for every repository. The cards fed by other reads (Findings, Known exploited) have their own loading text and are not part of the marker.

Variants: `REPOS_AT_ONCE` = 3 (main), 6, 12 and 999 (more than the repository count: every repository at once, the state before #1367). Cold is a freshly started gateway, warm is the same gateway after the cold run; 3 runs each. The operating system's file cache was not dropped (that needs root), so "cold" is cold in the gateway's own caches only.

### Results (milliseconds to the board, runs in order)

| Cap | Cold | Cold median | Warm | Warm median | Peak requests in flight |
|---|---|---|---|---|---|
| 3 | 1229, 1606, 1613 | 1606 | 269, 230, 214 | 230 | 15 to 16 |
| 6 | 1322, 1940, 1287 | 1322 | 183, 290, 208 | 208 | 30 to 33 |
| 12 | 1491, 1760, 1338 | 1491 | 215, 212, 264 | 215 | 60 to 63 |
| 999 (before #1367) | 1338, 1595, 1364 | 1364 | 207, 191, 216 | 207 | 113 to 116 |

Every load made 160 `/api` requests. During the cold run the gateway used 450 to 750 % CPU on average (peak 860 %, about 8.6 of 14 cores) and 1.0 to 1.1 GB resident, the same for every cap.

### Result

The cap does not change the time to the full board on this lake. The medians differ by less than the spread of the runs (cold 1.3 to 1.6 s, warm 0.2 s), and no cap is better in both modes. Peak concurrency scales with the cap (about 5 requests per repository in flight, so 3 gives 15 and 999 gives 115) and the gateway's CPU use is the same, so the reads here are limited by the gateway's CPU and cost a few milliseconds each, not by waiting. Nothing justifies a higher constant, a cap scaled by count or loading only the cards in view, so `REPOS_AT_ONCE = 3` stays.

### Not proven

These 23 repositories are small (39,120 changes together), so a cold read here takes milliseconds, not the 10 to 18 s of the demo's large repositories. The question left open is a lake with many repositories that are each slow to read cold, where waiting rather than CPU could dominate and a cap of three could cost time. The demo's numbers above (7 large repositories) are the only slow-read measurement; a lake of 20 or more large repositories was not measured, and neither was a slow link or a cold operating-system file cache.
