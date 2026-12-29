---
kind: adr
number: 60
title: ahto serve on a port listens once the heads are loaded
status: accepted
date: 2026-12-04
public: true
summary: "ahto serve on a port listened as soon as the manifest loaded, so the first calls shared the machine with the whole warm-up and the first explain_symbol took 9.4 s. It now listens once the heads of the first manifest are loaded (each repository's head, default branch chain, head_reach and Rust rows), capped by --warm-wait. Waiting for the whole warm-up was measured and rejected: the port opened after 23 s."
---

## Context

`Server.Start` loads the manifest and warms in two parts. `warmHeads` resolves each
repository's head and loads its default branch chain, `head_reach` and the Rust rows.
`warm` runs the security scans and builds the code and search indexes. Both ran after
`ahto serve` had opened its port, so the first calls ran beside all of it.

Measured on a laptop with a lake of 10 repositories, first calls on the ahto repository
after a restart (RFC 0043, Status log 2026-12-04):

| | Listen at once | Listen after the whole warm-up | Listen after the heads |
|---|---|---|---|
| Port opens after start | at once | 23.4 s | 2.5 to 2.6 s |
| First explain_symbol | 9,415 ms | 3,195 ms | 6,328 to 6,466 ms |
| Last of five first answers after start | | 31.1 s | 19.5 to 25.5 s |

Repeat calls answered in 1 to 5 ms in every setup.

## Decision

- `source.Server.Warmed()` returns a channel that closes when `warmHeads` of the first
  manifest ends, at once when there is no lake, and on `Close`. It logs
  `source: heads ready` with the time it took.
- `ahto serve` on a port waits for it before it listens, for at most `--warm-wait`
  (`AHTO_WARM_WAIT`, default 2m). `0` listens at once. When the cap passes it logs a
  warning and listens anyway. A stop during the wait exits cleanly.
- `ahto serve --stdio` does not wait: the agent that started it is already waiting on it.
- The security scans and the code and search indexes keep warming after the port opens.
  Later manifests warm beside the calls, as before.

## Consequences

- A client that connects in the first seconds after a restart is refused until the heads
  are loaded, so health checks and agents need to retry for a few seconds.
- Every answer that reads the default branch head has it once the port opens. The first
  calls are slower than after the whole warm-up because they run beside the scans and
  index builds; the answers still arrive 6 to 12 s sooner.
- Running the rest of the warm-up at a lower share of the machine while calls run is left
  open (RFC 0043 follow-up).
- A repository whose head does not resolve (its default branch points at a commit the lake
  does not have and it has more than one crawled tip) does not stop the warm-up (added
  2026-12-04). `Engine.WarmHeads` used to return at the first such repository, so every
  repository sorted after it, and the Rust rows, were left to the first calls, and the
  rows inherited from the previous lake version stayed in memory. It now walks every
  repository, returns their errors together and drops the inherited rows; `warmHeads` logs
  the error as a warning and goes on to the Rust rows.
  `TestWarmHeadsFailingRepoDoesNotStopOthers` fails on the old code and passes on the new.

## Update 2026-12-09 (#1422): the port opens at once, readiness waits for the heads

Asked: a restart of the public demo closed the API for two minutes. Found: the new process
logged `waiting for the heads before listening` at 22:15:26Z, hit the cap and listened at
22:17:26Z, and the heads were ready at 22:17:36Z (129 s, seven repositories, the Linux kernel
among them); the reverse proxy answered 502 for every call in between. The cap is not a fix:
a lake whose heads take longer than `--warm-wait` gets the closed port and then cold first
requests anyway.

Decided (smallest change that keeps "never a cold first request"):

- `--warm-wait` defaults to 0: the port opens at once. The flag stays; `--warm-wait 2m`
  gives the closed-port behaviour of this ADR for those who want it.
- Not-ready is told, not hidden. `/healthz` stays 200 (alive). `/readyz` answers 503 until
  `Warmed` closes, with the reason in the `source` backend's `error` (`loading: reading the heads of
  the repositories (3 of 7)`; the text always starts with `loading:`, so a probe tells a start from a failure), through `protocol.Options.NotReady` and
  `source.Server.Loading`. Probes, `scripts/wait-ready.sh`, `scripts/deploy.sh` and the Helm
  readiness probe already wait on `/readyz`, so they now wait for the heads exactly as the
  closed port made them; the Docker HEALTHCHECK, the Helm startup and liveness probes and
  `serve -b` use `/healthz` and are satisfied at once.
- A call that names a repository whose head and default branch chain are not loaded yet
  answers `Unavailable` with the existing "ahto is still reading ... ask again in a minute"
  message (`state.repo`, on the first manifest of a start only), and every 503 problem
  carries `Retry-After: 10` only when it is that answer (a `google.rpc.RetryInfo` detail, `stillReading`, read by `protocol.FromError`); a permanent 503 (a refused client SQL, a rate limit) carries none. Repositories whose head is loaded,
  the agent card, OpenAPI, settings and health answer meanwhile. A later manifest never
  gates: it inherits the heads of unchanged repositories.
- Reads that name no repository are gated too (review of #1424, 2026-12-10), by one helper,
  `state.liveRepos` (the repositories whose head is in, and whether some are cold). While
  any is cold: a search of every repository, and the path or symbol lookups that pick the one
  repository of a call (`holdersOfPath`, `holdersOfName`), answer `stillReading("the
  repositories")` and keep nothing. Chosen over answering from the loaded repositories
  marked Partial, because Partial means a budget cut a repository short, so an answer from
  some would look complete, and a holder lookup from some can name the wrong repository.
  The board (`ListRepositories`) lists a cold repository without stats and default branch
  and gives no totals, reading nothing cold. `ListOutdated` with no repository lists a cold
  one as skipped; `SyncVersions` (it writes the lake) answers `stillReading`. `/readyz`
  follows the serving state's cold flag, so a second manifest during the load keeps it 503.
  `scripts/wait-ready.sh` waits 300 s by default (the demo's heads took 129 s).
- Probes: PR #1421's `scripts/health-probe.sh` treats a refused connection as "starting";
  with this change the port is open, so the probe must read a `/readyz` 503 whose body
  carries a backend whose `error` starts with `loading:` as "starting" too, and alert on any other 503.
  The `/readyz` body is JSON (`{"backends":[{"name":"base","ready":false,"error":"loading: ..."}]}`), so the
  probe reads it with `jq`; a check on the first characters of the body never matched it (found in the merge
  of #1424 with main, 2026-12-10, and fixed in `scripts/health-probe.sh`).

Built: `state.cold`, `state.loaded`, `Server.Loading`, `Options.NotReady`, the Retry-After.
Tests: `TestColdRepositoryAnswersUnavailable`, `TestStartMarksReposLoaded`,
`TestReadyzReportsLoading`.

Repeat work in the 129 s (not built, not measured): `warmHeads` rebuilds on every start what
the lake already determines: the heads, then per repository the commit graph and the
first-parent chain of the default branch (`WarmChain`, serial over the repositories by
`WarmEach`), then `head_reach` and the Rust rows. None of it is kept across a restart (only
across manifests of one process, `InheritHeads`). Keeping the chain and `head_reach` rows
by snapshot id in the lake, and running `WarmChain` with bounded parallelism, are the two
candidates; a `debug` timing per step (the log already has them) on the demo says which
part of the 129 s is which.

Review follow-up (2026-12-10): the still-reading answer is for the network surface of
`ahto serve`, whose port opens at once and has `/readyz`. Callers that have no probe and call
at once now wait for the heads (`Warmed`) instead of being answered Unavailable:
`ahto query-service` (`queryservice.Serve` takes calls only after `Warmed`; its connections
wait in the listener backlog; ahto-light is its client, and TestLightTypedCalls and
TestLightTypedReadRpcs failed on it), `ahto serve --stdio` and the bench's local gateway
(`awaitWarm`, 2 minutes, the old `--warm-wait` default). Not a test-only fixture issue.
The get_file benches wait for `Warmed` before the timed read.

Second review fixes (2026-12-10):
- `Warmed` closes only from the warm-up of the state that is serving (`warmHeads` checks `s.peek() == st`; `swap` closes it when the new state has no engine). A second manifest during the load replaces the first state, whose ended warm-up used to close `Warmed` while the new, cold state still read its heads, so `queryservice.Serve`, `serve --stdio` and the bench could take calls and answer still-reading. Test: `TestWarmedWaitsForServingState`.
- Client SQL (`RunQuery`, `StreamQuery`) that names `head_reach` or `commits_of` answers still-reading while the serving state is cold (`gateColdSQL`, `src/source/workbench.go`): the table holds rows only for the repositories filled so far, so `commits_of(NULL, 'head')` would answer short and look complete. SQL over the crawled tables is complete and runs at once. A public gateway runs client SQL in an isolated query worker, under the caps of one (`isolates`, `src/source/isolate.go:262-269`); it is not refused. It refuses only when the program cannot start a worker (`errNoWorker`, `src/source/isolate.go:255-257`). The cold gate answers before that, so it is what keeps a short head_reach answer from looking complete. Test: `TestColdSQLOverHeads`.
- `repo_summary` lists a repository whose head is loading with empty counts and `loading: ...` in `last_subject` (the existing shape; a new column would change the documented columns). Test: `TestRepoSummaryColdRowSaysLoading`.
- `scripts/health-probe.sh` stops with `jq is required` when `jq` is missing (the `loading:` 503 is read with it); `jq` is already in the deploy role's package list (`deploy/ansible/roles/ahto/defaults/main.yml`). Tested in `scripts/health-probe-test.sh`.
- What a client sees on still-reading: the MCP handler returns a tool result with `IsError` whose text is the problem JSON (`src/protocol/mcp.go`, `FromError`): status 503, code `unavailable`, message "ahto is still reading ...; ask again in a minute". The web UI retries a 503 read on its shared outage wait and shows "The server is restarting. Retrying..." (`ui/app/src/outage.ts`, `api.ts`), then the panel's failure once the tries are spent.

## Status log

- 2026-12-10: `warmHeads` logs one info line per repository and step (`source: head load step`: `step` is
  `resolve_heads`, `chain`, `head_reach` or `rust`, plus `repository` and `took`) and one `source: head load steps`
  line per start with the total and the per-step sums. They measure where the demo's restart time goes before any
  cache is built (#1427, #1422). No behaviour change; the graph load is inside `chain` and `head_reach`.
- 2026-12-10: the `rust` step also logs `rust_lock_wait`, `rust_count` and `rust_derive` per repository (and their sums in
  the summary line), and a tree with no `.rs` file no longer reads `parse_status` (Study 0007, "Why the Rust head-load step
  cost 38 to 48 s", #1427, #1429).
- 2026-12-10: the demo's first restart with these lines showed two defects, both fixed. (1) The summary's `took`
  (127403 ms) equalled the rust step's sum while `heads ready` said 145219 ms: `warmHeads` reuses `start` per
  phase, so the total ran from the rust phase; it now runs from the start of the head load (`loadStart`,
  `src/source/source.go`). (2) One `head_reach` line named a repository by its id: `Engine.revOids` opens the
  repository with `DisplayName: id`, and `Engine.Repo` stored that over the real name in `names`
  (`src/query/browse.go`); it now keeps a real name, and a repository no call has named is logged as
  `(unnamed repository)`, never an id. `TestHeadLoadStepsLogged` asserts total >= sum of steps and that no
  line names an id (#1427).
- 2026-12-10: the demo restart on main eba14560 logged a head load of 128.8 s, 112.6 s of it the Rust step: `rust_lock_wait`
  0.005 ms, `rust_count` 1.1 s, `rust_derive` 111.4 s (linux 42.4 s, ahto 38.1 s, node 31.6 s; trees with no `.rs` file 50 to
  280 ms). The derive's cost followed the lake, not the tree. `rustHiddenSQL` now cuts `imports` and `symbols` to the
  blob ids of the tree's `.rs` files (`rsb`, `rimp`, `rsym`) before any join; the derived rows are equal. Mac, three starts
  each, six repositories, 474 MB lake: summed `rust_derive` 914, 575, 590 ms before; 512, 393, 410 ms after
  (small-Rust trees about half). The demo's own number is for the next restart to say (Study 0007, #1427).


## Update 2026-12-10 (#1424)

Found by an independent check: `swap` read Warmed and set the state cold before it published the state, so a warm-up of the state being replaced that ended in between closed Warmed while the new, cold state was published. Now cold, the publish and the warm-up's "am I serving" check run under `s.mu` (`src/source/source.go`, `swap`, `warmHeads`). Test: `TestWarmedNotClosedUnderColdSwap` (a test-only `swapHook` forces the window; it fails on the old order). Every manifest that replaces a state whose heads still load logs `source: head load restarted by a new manifest` with `restarts` (count since start) and `manifest_seq`; there is no cap, so a sync loop that postpones readiness shows in the log. Test: `TestHeadLoadRestartsCounted`.

## Update 2026-12-29: a state that is open before the start is warmed too

Asked: after a restart some questions about a symbol answered `resource_exhausted` for minutes. Found: only `Start`
warms, and it warmed only a state it opened itself. A gateway with a `never_share` list asks the source service for its
repositories before `Start`, to log an entry that matches none. That question opens the lake; `Start` then finds the
manifest already served and opens nothing. The state stayed without its heads, head files and uses index (ADR 0061)
until the next new manifest, five and a half minutes in the case that was reported, and `/readyz` answered 200 all that
time. A question about a symbol then read whole tables, and for some names that took more than the engine's memory.
A start without the list was never affected. The fault is older than this month's releases: 0.2.17 and 0.2.18 both have it.

Decided: `Start` turns warming on through `warmOpened`, which warms the state that serves already, as `swap` does for a
new one (`beginWarm` is shared). `/readyz` answers 503 until its heads are loaded. The question before the start stays
where it is: whoever else asks early gets the same. A one-shot command still warms nothing.

Test: `TestStartWarmsAStateThatIsOpenAlready` (a call, then `Start`: `Warmed` closes and the uses index is there); it
fails without the change. Not changed here: a question that comes between a new manifest and its uses index still reads
the tables whole, for the seconds the build takes.

Diagram: art-292678160a5f2b4ec3ee (artifacts/diagrams/the-state-that-is-open-before-the-start-is-warmed.json)

## Update 2026-12-29: the pages and the security analyses of a start wait for the heads

Asked: a start on a copy of a lake with eleven repositories logged `source: security warmed` with `Unavailable`, "still
reading the head", for every one of them, and warmed them only with the next new manifest, 40 seconds later in that run.
Found: `warm` runs beside `warmHeads`. While the first heads of a start load, a repository whose head is not in answers
`stillReading`. The page's warm-up returned without a word, the security analysis logged the refusal, and neither was tried
again before the next manifest. On a gateway that gets no new commit the first visitor and the first security question
paid for it. 0.2.18 has it too.

Decided: `warm` waits for `Warmed` while the state is cold. A later manifest is never cold after that and waits for
nothing, as before. When a newer manifest replaces the state meanwhile, `warm` ends, and that manifest's own one runs.

Test: `TestWarmUpOfAStartWaitsForTheHeads`; without the wait it finds neither the page nor the analysis warmed.

Diagram: none (one wait in one function; the start is drawn in the section before).
