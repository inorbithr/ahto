---
kind: rfc
number: 57
title: Monitors, checks as data run on the gateway and kept as a rolling series
status: accepted
date: 2026-12-14
public: true
summary: "A new package src/monitor runs HTTP and TCP checks defined in a monitors section of the saved settings, on the existing tick loop, with at most 8 checks in flight, and keeps each result as an 8-byte sample in a fixed-size ring file per monitor. A new MonitorService (list, get, add, remove, runs, series, summary) is served on every surface, with an MCP tool and an `ahto monitor` CLI. Slice 2 adds phone alerts through the phone link and peer checks over p2p; slice 3 the views. Slice 1 is built."
---

# Monitors, checks as data run on the gateway and kept as a rolling series

PRD 0016. Study 0110 (the inventory, the duplicates). Extends RFC 0011 (settings), RFC 0052 (the phone link, slice 2) and RFC 0049 (applied-once operations, slice 2). ADR 0008 (one binary): no new program. Status: proposed; nothing is built.

**In plain words.** The owner wants to know when the demo, the two public names or a node stops answering, and to see how often it did. A monitor is a small record that says what to check and how often. The gateway checks on a timer, keeps the last days of results in a tiny file and says up or down. People and agents read it the same way through the API, MCP and the CLI.

## Open questions for the owner

1. Where do definitions live? Recommendation: a `monitors:` list in the saved settings file (RFC 0011's layer), written by `AddMonitor` and `RemoveMonitor`, because the settings service edits only scalars and lists of scalars (`kind` in `ahto.settings.v1.Setting`); the Settings page shows the list read-only. A signed network-wide list on the membership log is slice 2 and optional.
2. Should a check be allowed to reach private addresses? Dogfood nodes sit on one. Recommendation: refuse loopback, private and link-local by default; a monitor sets `private: true`, honoured only when the writer may change settings, and the setting `monitors.allow_private` (default false) must also be on.
3. Floor on the interval and the per-gateway count? Recommendation: 30 s and 64 monitors (setting `monitors.max`), so the loop is bounded by construction.
4. Down after how many misses? Recommendation: `fail_after` default 2, range 1 to 5 as in InOrbit; recover after 1 pass.
5. How long to keep results? Recommendation: 14 days of samples (RFC section 4), uptime windows 24 h, 7 d, 14 d; no 30-day window in slice 1.
6. Does an alert repeat? Recommendation: one item on down, one on recovery, a reminder at most hourly.
7. Do the two public names run from every gateway or only one? Recommendation: only the demo's gateway lists them (the first monitors are data, not defaults compiled in); a fresh install has none.
8. Is the p2p peer check (slice 2) a new stream or the existing `members` stream's ping? Recommendation: decide in slice 2 after reading `src/p2p/memberlane.go`; no new port either way.

## 1. What is reused and what is new

| Need | Reused | New |
| --- | --- | --- |
| The loop | `tick.Every` (`src/internal/tick`) at a 1 s base, one goroutine | nothing |
| Definitions | the saved settings layer and its writer (`src/settings`, `src/config`) | the `monitors` section and its validation |
| Read surface | the proto, REST, gRPC, MCP and CLI generation (`mise run proto`, `proto:sdk`, `ui:proto`, `docs/grants.md`) | `proto/ahto/monitor/v1`, package `src/monitor` |
| Storage | `src/internal/atomicfile`, `src/internal/datadir` | a ring file per monitor |
| Public-safe records | the rule of `src/buildhealth` (kinds and counts, never a text) | the run record |
| Health of this node | `/healthz`, `/healthz?verbose` (`src/protocol/http.go`) | nothing: a monitor is a client of it |
| Alert (slice 2) | `PublishItems` of the phone link (`proto/ahto/p2p/v1/phonelink.proto`) | the item kind `monitor` |
| Peer checks (slice 2) | the p2p member streams | one method on the member lane |
| Scripts | `scripts/probe-lib.sh` host rules (the host name parser) | a Go port of its allowed-host rules, then one place for both |

Names: package `src/monitor`, words "monitor" and "check". Never "probe" (debugger probes, PRD 0005) and not `src/check` (repository checks).

## 2. The typed schema

The settings shape (each field a validated key; the list is read by `config`, saved by `AddMonitor`):

```yaml
monitors:
  max: 64               # monitors.max, live
  concurrency: 8        # monitors.concurrency, live, 1 to 32
  allow_private: false  # monitors.allow_private, live
  items:
    - id: mon_01...     # a ulid (src/internal/ulid), set on add
      name: demo        # at most 64 characters
      kind: http        # http | tcp
      target: https://demo.ahto.sh/healthz   # http: URL; tcp: host:port
      interval_secs: 60 # 30 to 86400
      timeout_ms: 5000  # 100 to 30000, at most the interval
      expect_status: 200  # http only; 0 means any 2xx
      max_ms: 0         # http and tcp: slower than this fails; 0 none
      fail_after: 2     # 1 to 5
      private: false
      paused: false
      tags: {site: public}   # at most 10, keys and values as in InOrbit's tag pattern
```

Every `AHTO_` name the new keys add goes in `.env.example`. The proto (new `ahto.monitor.v1`, annotations for REST like the other services):

```proto
service MonitorService {
  rpc ListMonitors(ListMonitorsRequest) returns (ListMonitorsResponse);   // paged (ADR 0004)
  rpc GetMonitor(GetMonitorRequest) returns (GetMonitorResponse);
  rpc AddMonitor(AddMonitorRequest) returns (AddMonitorResponse);        // idempotency key (RFC 0012)
  rpc RemoveMonitor(RemoveMonitorRequest) returns (RemoveMonitorResponse);
  rpc ListRuns(ListRunsRequest) returns (ListRunsResponse);              // newest first, paged
  rpc GetSeries(GetSeriesRequest) returns (GetSeriesResponse);           // buckets, at most 500
  rpc GetSummary(GetSummaryRequest) returns (GetSummaryResponse);        // uptime 24h/7d/14d, latency
}
enum MonitorKind { MONITOR_KIND_UNSPECIFIED = 0; MONITOR_KIND_HTTP = 1; MONITOR_KIND_TCP = 2; }
enum Health { HEALTH_UNSPECIFIED = 0; HEALTH_UP = 1; HEALTH_DOWN = 2; HEALTH_UNKNOWN = 3; HEALTH_PAUSED = 4; }
enum ErrorClass { ERROR_CLASS_NONE = 0; DNS = 1; REFUSED = 2; TIMEOUT = 3; TLS = 4; STATUS = 5; SLOW = 6; BLOCKED_ADDRESS = 7; OTHER = 8; }
message Monitor { string id; string name; MonitorKind kind; string target; uint32 interval_secs;
  uint32 timeout_ms; uint32 expect_status; uint32 max_ms; uint32 fail_after; bool private; bool paused;
  map<string,string> tags; Health health; google.protobuf.Timestamp last_run_at; google.protobuf.Timestamp next_run_at; }
message Run { google.protobuf.Timestamp at; bool ok; uint32 latency_ms; uint32 status_code; ErrorClass error_class; }
message Bucket { google.protobuf.Timestamp start; uint32 runs; uint32 passes; uint32 p50_ms; uint32 p95_ms; map<string,uint32> failures; }
```

Reads need the existing read grant; writes the settings-write rule of RFC 0035 (a write token on loopback with identity off). Public mode refuses writes like the settings service does. A target string is shown only to a caller who may read settings; others get the name and the health (the `base.WithoutNames` pattern of `/healthz?verbose`).

## 3. The hot path

The steady path is the once-a-second tick plus the recording of a result. It reads the clock once per tick and walks a slice of at most 64 monitors comparing `next_due` (an int64) with `now`: no heap, no timer per monitor, no allocation. A due monitor takes a slot of a 8-slot semaphore channel and runs in a goroutine from a fixed pool of `concurrency` workers started once (no goroutine per run). The first run of each monitor is offset by a hash of its id modulo its interval, so 64 monitors never fire in one second.

- **HTTP check.** One shared `http.Client` and `Transport` for the gateway: `DisableKeepAlives: true` (a monitor should measure a fresh connection, as a visitor sees), redirects not followed, body not read (`Head` is not used: some servers answer it differently; the body is closed after reading and dropping at most 512 bytes into a pooled buffer, never kept). Copies left on this path and why: `net/http` builds the request and reads headers (about 40 allocations per run, per the usual cost of a client call, to be measured), and the TLS handshake. These are the network call, not the monitor's own work, and are named here so the bench can show them separately.
- **TCP check.** `net.Dialer.DialContext` and an immediate close; latency is the connect time.
- **Recording.** One 8-byte sample written into a preallocated ring: time as uint32 seconds, latency as uint16 milliseconds (saturating), one byte holding the error class (low 4 bits) and the status class 2xx to 5xx (high 4 bits), and one flags byte. The exact expected status lives in the monitor, so the sample needs only its class. The state machine (`up`, `down`, `unknown`, consecutive misses) is two integers in the monitor's struct, updated under the monitor's own mutex, not a shared lock.
- **No wall-clock read** besides the one per tick and one per finished run (the run's own time, needed for the sample). Latency uses the monotonic clock.

Cost, estimated (to be proved by the first PR, with heap and CPU profiles and a soak under `-race` that returns goroutines to baseline):

| Quantity | At 60 s | At 30 s |
| --- | --- | --- |
| Memory per monitor (struct, strings, 14-day ring mapped from file read on demand) | about 1 KiB resident | the same |
| Samples per day | 1440 | 2880 |
| Bytes kept per day (8 bytes a sample) | 11.5 KiB | 23 KiB |
| Bytes kept for 14 days | 161 KiB | 323 KiB |
| 20 monitors, per day | 230 KiB | 460 KiB |
| CPU per run, excluding the network call | under 2 microseconds, no allocation | the same |

The PRD target (under 250 KiB a day for 20 monitors at 60 s) holds with 8-byte samples.

## 4. Storage

One file per monitor under the data directory (`monitors/<id>.ring`), a header (magic, version, sample size, capacity, write index) and a fixed ring of `14 days / interval` samples, written with `WriteAt` at the head and a header update every 64 samples or at close (a crash loses at most 64 samples, which the reader shows as a gap). No DuckDB: the light build has none (`mise run build:light`, study 0052). The series is computed on read by walking the ring (20 160 samples at 60 s for 14 days, 161 KiB read, a few hundred microseconds), bucketed into at most 500 buckets; nothing is precomputed or cached in slice 1. Removing a monitor deletes its file by exact path.

## 5. Slice 2 and 3

- **Alerts.** A change of state calls the phone link's `PublishItems` with an item of kind `monitor`: the name and the state, at most 160 characters, no target. The answers `seen` and `dismiss` of RFC 0052 are enough. Waking a sleeping phone is RFC 0048, still a draft (#1643); until it is approved the item shows when the phone connects.
- **Peers.** Each node can be asked, over the member lane, for its own monitors' health (a read of `GetSummary`, no target strings), and a node's monitor of a peer's `/healthz` runs over the p2p address rather than a public name. No new port.
- **Network-wide list (optional).** An applied-once operation (RFC 0049) on a log carrying `AddMonitor` and `RemoveMonitor`, signed by a member who may write.
- **Views.** The web UI page, Term and the phone call `ListMonitors`, `GetSummary` and `GetSeries`. No new read.

## 6. Order of the first PRs

1. `src/monitor` with the scheduler, the ring and a fake prober; benches and a soak test. Proof: ns/op, B/op, allocs/op of tick and record, heap and goroutine profiles, RSS.
2. The proto, the service, MCP tool, `ahto monitor add|list|remove|runs|series`, the settings section and `.env.example`; `mise run proto`, `proto:sdk`, `ui:proto`, `proto:check`.
3. The first monitors written as data on the demo's gateway, then `health-probe.sh` rule 1 replaced by a monitor.

## 7. Risks

- A monitor is an outbound request cannon: the floor on the interval, the count and the concurrency bound it, and the private-address refusal stops a monitor from being a way to reach inside the network.
- A target string can hold a secret in its query: refused with a message that never repeats it, and never logged or shown to a caller who may not read settings.
- A node that checks itself says nothing when it is down: slice 2 and the existing outside timer cover that.

## Built (slice 1, 2026-12-14)

Built: `src/monitor` (probe, runner on `tick.Every`, 8-byte ring file per monitor, state machine), `proto/ahto/monitor/v1` MonitorService with the generated SDKs, the `monitors:` settings list written through `src/settings/editlist.go`, MCP tools from the service grants, and `ahto monitor`. Defaults as approved: concurrency 8, fail after 2, up after 1 pass, 30 s floor, cap 64, private addresses refused unless `private: true` and `monitors.allow_private`, 14-day ring, HTTP and TCP only. Not built: phone alerts, peer checks, the UI page (slices 2 and 3).

## Built (the demo's own monitors, 2026-12-14)

Order step 3, first half, as checks-as-data: the ansible role renders a `monitors:` section into the demo's `ahto.yaml` from `ahto_monitors` and `ahto_monitors_allow_private` (role defaults, next to `public: true`; `ahto_monitors: []` leaves the section out). Four monitors: demo-healthz, site-ahto-dev, site-ahto-sh and node-healthz (the gateway's own loopback `ahto_listen`, the one item with `private: true`). An earlier try that added them with `ahto monitor add` after the deploy was dropped: AddMonitor refuses on a public gateway (src/monitor/service.go), and the demo is public. ahto.sh over HTTPS does not answer yet, so its monitor reads down until it does.

## Slice 2, part 1: run once and created by (2026-12-21)

Diagram: art-cdc370e54568a92da349

**Asked.** Term wants a Monitoring Center. The first gaps that do not depend on its look: run one monitor now and see the result, test an unsaved monitor before saving it, and know who made a monitor.

**Found.** (An earlier head keyed the limit on the monitor id and on the target string, which a different path, case or port bypassed; fixed in this PR.) `MonitorService` had list, get, add, remove, runs, series and summary (`proto/ahto/monitor/v1/monitor.proto`); there is no edit rpc. The scheduler's per-check path is `Runner.run`, which calls the `Prober` with the monitor's `private` flag and `monitors.allow_private`; the address rules live in `Item.normalize` (literal addresses, `localhost`) and the prober's dial guard (`egress.Special` at connect time). Other services read the caller's person from `protocol.FromGateway(ctx, protocol.MDPerson)`; tasks record the log peer, not the person, so the person metadata is the principal to record. Definitions are a YAML list in the saved settings, so `created_by` is a field of that item and needs no table, no column and no migration.

**Decided.**
- `RunOnce(id)` and `TestMonitor(monitor)`, both `NEED_ADMIN` (the grant of `AddMonitor`, which is the only way monitors are edited), `POST /v1/monitors/{id}/run` and `POST /v1/monitors:test`; the MCP tools and the SDKs follow from the proto, and `ahto monitor run` is the CLI.
- No second checker: `Runner.Once` and `Runner.Test` call the same `Prober` with the same private rule as `run`, and `TestMonitor` validates through the one `Service.spec` that `AddMonitor` now uses too (`Item.normalize`).
- `RunOnce` takes the monitor's `busy` flag, so it never overlaps a scheduled check of the same monitor, and records through `Runner.record` (ring and state machine) without touching `nextDue`. `scan` and `run` are unchanged.
- Rate limit: one key for both rpcs, the dial destination (`Item.dest`, built on the `Item.endpoint` that validation already uses): lower-cased host plus port, the scheme's default port when the URL has none. Another path, letter case, a trailing dot or `:443` is the same slot, and a dry run of a saved monitor's target shares the slot of `RunOnce`. One check per destination every 5 seconds, and at most 10 in 5 seconds across all destinations (`RunBurst`). Refused with `RESOURCE_EXHAUSTED` before any probe; a run refused as busy gives its slot back. The state is a small map and slice pruned on each call, so it holds only the last 5 seconds. `RunOnce` answers `NOT_FOUND` when the monitor was removed during the run. Public gateways refuse both, as they refuse `AddMonitor`.
- `created_by` is the person the gateway authorized, set on add and kept in the saved settings; a value in the request is ignored. Returned by Get and List, and on a public gateway only to an admin (the rule for `target`). Empty with identity off. Because there is no edit, it is also the last changer; an edit rpc would set it again.

**Built.** Proto fields and rpcs, `src/monitor` (`once_test.go`), `ahto monitor run`, `docs/monitors.md`. Bench against main with the existing benches, `ScanIdle64`, `ScanDue64` and `Record`: unchanged allocations (0 B/op, 0 allocs/op) and times within noise. Not built: peer checks, phone alerts, the Term page.

## Slice 2, part 2: watch monitors (2026-12-21)

Diagram: art-cdc370e54568a92da349

**Asked.** The Monitoring Center should update live instead of polling: each finished run, plus monitor added, changed and removed, for all monitors or one.

**Found.** Three watch patterns exist. `WatchRuns` (functions) and `WatchJoinRequests` (p2p) wake on a `broadcast.Signal` and re-read state, so they carry no events and cannot say where a run came from; a slow client only slows its own goroutine. `WatchRun` (agent) reads a table and polls. The phone link (`PhoneHub`, `src/p2p/phonelink.go`) fans events out through a bounded per-watcher queue with a non-blocking offer, so a slow phone never blocks the sender, and drops the slow one. Events need the second shape. The proto already has `long_lived` and `NEED_READ`, which give the SSE route, the MCP tool, the stream limit and the grant with no new code.

**Decided.**
- `WatchMonitors(id)` is `GET /v1/monitors:watch`, `NEED_READ`, `long_lived`; the grant of `ListMonitors`. A oneof: `snapshot` (each monitor with its latest run, `Ring.Latest` reads one slot), `run` (monitor after the run, the run, its source), `added`, `changed`, `removed` (the id).
- One fan-out, in the runner's one recording path. `Runner.keep` (what `record` and `Once` already call) emits a run event after the ring write and state move, and a `changed` event when `observe` reports that health moved; `Add` and `Remove` emit the other two. No second recording path.
- Sources: scheduled and run-once runs are sent, marked. `TestMonitor` is not: it saves nothing and has no monitor.
- The fan-out is an atomic pointer to a copy-on-write list. With no watcher `emit` is one atomic load, so the scheduler and `record` add no lock, clock read or allocation (events are values copied into queues). A watcher registers before it reads the snapshot, so nothing is lost; a run in between may be in both.
- Slow client, as the phone link: a queue of 256, a non-blocking offer, and a full queue closes the watcher's `cut` channel once. The stream then ends with `RESOURCE_EXHAUSTED` and the reason `watcher_too_slow` (`protocol.ReasonStatus`), and the client reconnects for a snapshot. The scheduler's worker never waits.
- One-id watch is filtered at the offer, so another monitor's events do not fill its queue; it ends after its `removed` event.
- A `changed` event means health moved, or that `UpdateMonitor` changed the monitor (since 29 December 2026).

**Built.** Proto, `src/monitor/watch.go` (fan-out), `Runner.keep`, `Ring.Latest`, `Service.WatchMonitors`, one shared `sampleRun` for `ListRuns` and the snapshot, tests in `src/monitor/watch_test.go` (scheduled run, run once marked, add, change, remove, one-id filter, snapshot, slow-client cut that leaves the scheduler running, public-gateway target hiding, grants, zero allocations with no watcher), `docs/monitors.md`. Benches against the base branch (Apple M-series, `-count=3`): `ScanDue64` ~109 to 130 µs/op, 0 allocs, on both; `Record` ~970 ns/op, 0 allocs, on both; `Record` with 10 draining watchers ~3.2 µs/op, 0 B/op, 0 allocs/op. Not built: the Term page, alerts, peer checks.

## 29 December 2026: the check just made is in the last bucket

Diagram: none (one line of one function)

**Found.** `GetSeries` cut its buckets so that the last one ended at the second it was read in, without that second. A
page that reads the series when a run is reported did not show that run until the next read.

**Built.** The last bucket has the current second in it, and the first one starts a second later. `TestSeriesHasTheCheckJustMade`.

## 29 December 2026: a saved monitor of a later kind does not stop ahto

Diagram: none (one rule in one package)

**Found.** A gRPC health check is planned as the third kind. `Settings.Validate` refuses a kind it does not know, so the program of 0.2.17, started with one saved monitor of kind `grpc`, ended at its start. Somebody who adds such a monitor and then goes back one release would have no gateway.

**Decided.** This ahto learns the name of the kind one release before the kind itself. A monitor of kind `grpc` in the settings is kept, listed as paused and never checked; the start logs its id. Its target is not read, every other field is checked as before. It can be removed, and a run-once is refused. `AddMonitor` and `TestMonitor` still refuse it. One rule follows for the later version: the kind adds no field to a saved monitor, because the settings refuse a field they do not know and a step back would then stop the start again. So the service name and TLS stand in the target. Only this name is let through: a misspelt kind in a config file stops the start as before, because a monitor that silently does not run is worse than an error.

**Built.** `Item.load` beside `Item.normalize` (`src/monitor/item.go`), `TestAMonitorOfALaterKindIsKeptAndNotChecked`. The scan is unchanged: such a monitor is paused.

## 29 December 2026: a monitor can be changed and paused

Diagram: art-7cffc952eeb7d20cd405 (artifacts/diagrams/changing-and-pausing-a-monitor.json)

**Asked.** The owner found the monitors half finished. The first gap: to change an interval or stop a monitor for a while, one had to remove it and add it again, and the history was lost.

**Decided.**
- One call, `UpdateMonitor(id, monitor, update_mask)`, `PATCH /v1/monitors/{id}`, like `UpdateTask`. Pausing is the field `paused`, not a call of its own. The kind stays: another kind is another check.
- The whole result goes through the rules of `AddMonitor`, so no change reaches what an add may not. It is saved first and takes effect then. A public gateway refuses it, and a monitor that a config file defines is changed there. The demo's list of refused calls names it too.
- `created_by` stays the person who added it. A field for who changed it last would be a new key in the saved settings, and an older ahto does not start with a key it does not know.
- A running monitor is never written to: a new one takes its place in the list, so the scan stays free of locks and allocations. The old one is marked gone, and a check that runs during the change is not kept.
- When the target, the timeout, the expected status, the slowest pass, the misses before down or `private` is different after the change, the health is unknown until the next check, also over a restart: the history file marks from where its checks count for the health. What the mask names but leaves as it was changes nothing, so a form may send every field. All else keeps the health and, but for the interval and the end of a pause, the next check's time.
- **The history stays, but not across targets.** Checks of two addresses in one line of bars would say something false, so another target starts a new history and deletes the old one. For every other change it goes on. The file had one size for its interval, and one of another size started empty, also when a config file changed the interval. Now a file with too little room grows and keeps its samples (a new file and a rename, so a crash loses neither), and one with more room than needed stays as it is. The file also names its target, as a hash, so a target changed in a config file starts anew too. So a monitor that is checked less often than before can hold more than 14 days. After a step back to 0.2.19 or older a file whose size does not fit starts empty there, as before.

**Built.** `Service.UpdateMonitor`, `Runner.Replace`, `Ring.Grow`; `ahto monitor change`, `pause` and `resume`; the tool `monitor_update_monitor`; `docs/monitors.md`. Tests: `TestUpdateMonitor`, `TestUpdateMonitorComparesAndIsRemembered`, `TestUpdateMonitorOfAConfigFile`, `TestUpdateMonitorIsWatched`, `TestACheckDuringAnUpdateIsNotKept`, `TestRunOnceOfAMonitorThatGoesMeanwhile`, `TestRingGrowsAndKeepsItsSamples`, and the restart in `TestMonitorsPersistThroughTheSettingsFile`. The built program in a throwaway home: add, run, pause, change, restart, go on, another target; a step back to 0.2.19 and forward again on the same history.

**Hot path.** The scan and the record of a check, against main 9b064413, best of three: 64 idle monitors 30 and 32 ns, 64 due 88 and 106 µs, one record 0.90 and 0.93 µs. No allocation in any of them.

**Next, in the owner's order.** The gRPC kind (next section); the last failed answer of a monitor, short and masked, and its times in parts; an expected line in the answer.

## 29 December 2026: a gRPC health check

Diagram: art-e5884f871949d92366df (artifacts/diagrams/a-grpc-health-check-as-a-monitor.json)

**Asked.** The owner wants monitors to test more than HTTP and named gRPC. The scope is the smallest form: an address, a service name if wanted, TLS or not, and only the standard health call, `grpc.health.v1.Health/Check`. Up means the answer is `SERVING`. No other method, no metadata, no body, and no command as a check.

**Found.**
- `Kind` is `http` or `tcp` (`src/monitor/item.go`). `google.golang.org/grpc` with its health messages is already a direct module, and `src/light/health.go` already makes this call for the query service. No new dependency.
- The settings refuse a field they do not know (`src/config/source.go`), and `Settings.Validate` refuses a kind it does not know. Tried with the program of 0.2.17: with one monitor of kind `grpc`, or with one unknown field in a monitor, `ahto serve` ends at its start. Somebody who adds a gRPC monitor and then goes back one release would have no gateway.

**Decided.**
1. **The address says everything, as for HTTP.** `grpc://host:port` is without TLS, `grpcs://host:port` with it, and `/name` behind it is the service asked for (`grpcs://api.example.com:443/shop.v1.Cart`). With no name the whole server is asked. So there is no new field in the settings, in `Monitor` or in the CLI; the only new value is `MONITOR_KIND_GRPC = 3`, kind `grpc`. `ahto monitor add` takes the kind from the scheme, as it does for `http://` and `https://`. A form with three inputs puts the address together itself.
2. **What an address may hold.** A host and a port, both required (gRPC has no port of its own); a service name of 1 to 200 letters, digits, `.`, `_` and `-`, and no second `/`. No user, no query, no fragment, no percent-encoding: a secret there would be kept and shown. `expect_status` is refused for this kind, since it would be ignored without a word.
3. **The same address rules.** The connection is made by the two dialers the other kinds use, so a special-purpose address is refused when it connects, after the name was resolved, and `private` with `monitors.allow_private` is the only way to one. The gRPC library gets no say in where it connects: the call's own dialer dials the host and the port of `Item.endpoint` and ignores the address the library hands it, so its name resolver, a `unix:` address and a proxy from the environment lead nowhere, also in later versions of it. `Item.endpoint` gives host and port, so the limit on out-of-schedule checks (one in 5 seconds for a destination, 10 in all) holds with no change.
4. **One call on one fresh connection.** The dialer gives one connection for a check and refuses a second. The library would dial again by itself after a failure, and turning its retries off does not stop the first silent one (read in grpc 1.86.0), so a server could cause more connections than the limit counts. Never kept open, as for HTTP. The time limit covers resolving, connecting, TLS and the answer. An answer is at most 4 KB and its headers 16 KB. TLS is checked against the system's roots and the host's name; there is no switch to leave that out.
5. **Why it failed.** The classes stay as they are, and no text of the server is kept or shown.

   | What happened | Class |
   | --- | --- |
   | An answer other than `SERVING`; the service is not known there; no health service; the server wants a sign-in | `STATUS` |
   | The address may not be reached | `BLOCKED_ADDRESS` |
   | No such name, refused, a TLS fault, no answer in time | `DNS`, `REFUSED`, `TLS`, `TIMEOUT` |
   | `SERVING`, but slower than `max_ms` | `SLOW` |
   | Anything else, such as a server that does not speak gRPC | `OTHER` |

   The library turns a failed connection into one status and drops the cause. So the dialer and the TLS step of the call note their own first error, and `classify` reads that one. `status_class` stays 0: it is a digit of an HTTP status.
6. **A step back must not stop ahto, so this ships in two releases.** First, on its own, ahto learns the name of the kind: a saved monitor of kind `grpc` is kept, listed as paused, not checked, and can be removed (its own section, `Item.load`). A misspelt kind still stops the start. One release later comes the kind itself. Going back further than one release needs the gRPC monitors removed first, and the release notes and `docs/monitors.md` say so.

**Left out.** Other methods, metadata, client certificates, a private certificate authority, the streaming `Watch` call, and naming the answer that came (that belongs to the wish for the whole status in a run).

**Hot path.** The scan and the record do not change. The new cost is in the worker that makes the call: against a server on the same Mac 0.24 ms, 121 KB and 828 allocations a check, mostly the library setting up a client. An HTTP check takes 0.10 ms and a TCP check 0.05 ms, both as on main.

**Read by the red team** on 29 December, before any code. Their two points are in 3 and 4: one connection for a check, and a dialer that knows its address itself. `STATUS` for "wants a sign-in" and "no health service" stays, it says less than the first digit of an HTTP status does. The service name may stand in the address; an error never repeats it, as with a URL.

**Built** the same day, after 0.2.19 had shipped the first step. `probeGRPC` and `Item.grpcTarget` in `src/monitor`; the special case for a later kind is gone. TLS is the library's own, with the reason of a failure noted. Two rules more came with it: a name ends the address, so a lone `/` is refused, and a server that says itself that the time is up is `OTHER`, not `TIMEOUT`. Tests: `TestGRPCHealth` has a case for each row of the table and for answers and headers that are too large; `TestGRPCMakesOneConnection`, `TestGRPCUsesNoProxy`, `TestGRPCTargets`, `TestGRPCLeavesNothingOpen` (a thousand checks), `TestASavedGRPCMonitorRuns`.

The review found three things, all repaired before the merge. The library stops connecting after 20 seconds of its own, so a monitor with a longer limit ended early as `OTHER`; the library gets the monitor's limit and five seconds more now, more so that the two do not race for the reason. A host with a control character is refused for gRPC, and for TCP when a monitor is added or changed (one saved before still loads). The limit of one check in five seconds counts the port as a number: `:0443` is `:443`.

## 29 December 2026: what a monitor said last, and an expected line (design)

Asked on 29 December: the last failed answer of each monitor, short and with secrets masked; the time of a check in parts; and a line the answer must hold.

**What changes in kind.** Today a check says up or down, and nothing of the answer is kept or shown. As soon as text of an answer is shown, the one who may add a monitor can read pages through the gateway. The limits below come from that.

### 1. The last failed answer

- `GetLastFailure(id)` answers for one monitor: when, the class, the whole HTTP status or the name of the gRPC code, the time in parts, and the text. It is not in a list, a watch or a series, so those stay small and nobody gets the text by the way.
- **The right.** It needs `network.admin`, as adding does, and a public gateway refuses it. It is declared as a call that is not read-only: with sign-in off a gateway lets every read through, and this one shall need the write token there, like `AddMonitor`. It is `secret`, so the call log and the kept answers hold nothing of it. It is not an MCP tool: the text is a stranger's.
- **The address.** No text of a monitor with `private`. And no text when the address of that very connection belongs to this machine, or lies in the network of one of its interfaces, also when it is a public one: a firewall may keep others out of it, and the gateway would read what only it reaches. Text and check come from one connection, so a name that changes between two checks gains nothing.
- **What is read.** At most 8 KB of the body, unpacked, and only `text/plain`, JSON and XML. Of HTML the title, its entities decoded. No header: cookies stand there. No message of a gRPC server.
- **Masked first, cut after.** The rules we have, `git.Redact` for addresses and `secscan.Redact` for the rest, run over all of it, and then it is cut to 512 bytes: a secret cut in half would not be found. For the same reason the last 4 KB are never shown when the body was longer than what was read. Only valid UTF-8. The escapes of a JSON string are read, control characters, those of the C1 block and all invisible ones go out, and then it is masked. One of them can stand in the middle of a secret, or be what sets it off from the word before, so it is masked in the other order too: where the two do not agree there is no text. A private key whose end was not read goes out from its first line on. All this happens before it is kept. A secret the rules do not know stays readable; that is why the right is narrow.
- It lives in memory, one for each monitor. A restart, any change or the removal of the monitor ends it, and a check that ends during a change keeps none. Nothing goes to the disk, a backup or a peer.
- The command line and the page say that the text is a stranger's. The guide says one thing more: a public page that lets in only this gateway's address becomes readable for an admin.

### 2. The time in parts

Name, connection, TLS, wait for the first byte, and the rest, in milliseconds. In `GetLastFailure`, and in the answers of `RunOnce` and `TestMonitor` when the request asks for it (`parts`), so that an older program never meets a field it does not know. The history keeps one number as before: eight bytes a check do not hold five.

### 3. The expected line

- `expect_text`, 1 to 200 characters without control characters, for an HTTP target. The check passes when the first 64 KB of the body hold it exactly as written. No pattern language: a pattern is a way to make a check expensive, and nobody has asked for one.
- **It is a question about a page, and enough questions read the page.** So it is refused with `private`, and a check that connects to an address of the kind above ends as `BLOCKED_ADDRESS`. Should the owner want it for a page of their own, then only from the settings file and never through a call.
- It is shown where the target is shown and nowhere else, and no error repeats it.
- Without it the body is dropped after 512 bytes, as today. With it the body is read in a buffer that the workers share, and reading ends with the first find. A body that is packed is unpacked by the library and the limit counts the unpacked bytes.
- A miss is the new class `TEXT`. A history file from before it reads as it did, and an older ahto shows the class as `OTHER`.

### 4. A saved monitor gets a format number

An ahto refuses settings with a key it does not know, and that is right for a mistyped key in a file. It also means that a monitor saved with a new field stops an older ahto at its start. For the gRPC kind 0.2.19 learned that one name. Once is enough:

- An item may hold `format`. It is written only when a monitor uses something newer than format 1, so all of today's monitors stay as they are.
- An ahto that meets a higher number than its own keeps the monitor with all its keys, shows it as paused and touches nothing in it. It can be removed, and not changed. An unknown key without such a number is refused as before. Its id and its name are checked all the same, because the id names a file. The ahto that knows the format checks the whole address when it loads it.
- **This comes one release before `expect_text`.** Going back further than that release means removing such monitors first, and the guide says so.

**Order.** The next release: parts 1, 2 and 4. The one after it: part 3.

**Hot path.** The scan and the record do not change. A check takes five time stamps more; the benchmarks of the HTTP and TCP checks must stay within 5 % of main. The masking runs only when a check has failed, at most once for each check.

**Read by the red team** on 29 December, before any code: the write token, the address of the connection, the order of masking and cutting, and the refusal of `expect_text` for private pages are theirs.

**Not in it.** An answer that passed is not kept. POST, headers and a body of the request, a command and an MCP tool as a monitor are later, and a command only after the red team has a rule for it.

**Built** the same day: parts 1, 2 and 4. `src/monitor/answer.go` holds the times and the text, `egress.HostNetwork` the networks of this machine, `Local.NoTools` keeps the call from the MCP tools, `Item.load` reads the format. The watchers get the eight bytes of a check and nothing of the answer; a first version sent them the pointer too, and a record with ten watchers took 5.3 µs instead of 2.9.

| On a Mac, against a server on it | Before | After |
|---|---|---|
| HTTP check | 0.10 ms, 121 allocations | 0.10 ms, 143 allocations |
| TCP check | 0.05 ms, 42 | 0.05 ms, 64 |
| gRPC check | 0.21 ms, 830 | 0.20 ms, 847 |
| A record; with ten watchers | 0.91 µs; 2.9 µs | 0.92 µs; 2.9 µs |
| The text of a failed check, 8 KB | | 0.4 ms, once for each failed check |

Tried with the built program: a real page with a wrong status answered its title, nothing of it stood in the log or on the disk, a call without the write token was refused, a mistyped key stopped the start with its name, and a monitor of format 2 was kept, paused, with its keys.

Diagram: art-682d4f87813daedb80a0 (artifacts/diagrams/what-a-monitor-said-last.json)
