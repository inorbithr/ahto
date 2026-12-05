---
kind: rfc
number: 21
title: "Debugger backend: OTLP ingest, crashes and code mapping"
status: accepted
date: 2026-11-30
public: false
summary: "Chunk 1 of the Debugger (PRD 0005): a DebugService (targets, traces, logs, crashes) on REST, gRPC and MCP; an OTLP/HTTP receiver on a loopback port, 4318 by default, that is off in public mode and with allow_remote; a DuckDB store beside the lake with a 7-day retention; Go panic parsing and grouping by stack and build; and mapping of every build and code location to a commit and file of the lake. A public gateway, or one with allow_remote, refuses every debug call."
---

## Problem

PRD 0005 asks for a Debugger that reads what running services send, joins it to the code at
the build that ran, and never pauses or runs anything. Study 0028 compared the ways to get
that telemetry in (OpenTelemetry, Prometheus, probes) and recommended OpenTelemetry over
OTLP/HTTP first, with Go panics as plain text beside it.

What was asked for chunk 1 (2026-11-30):

- A `DebugService` with `ListTargets`, `FindTraces`, `GetTrace`, `ListLogs`, `ReportCrash`,
  `ListCrashes` and `GetCrash`, reaching REST, gRPC and MCP (`debug_*` tools) through the
  existing gateway, for the Debugger page the UI work builds at the same time.
- An OTLP/HTTP receiver for traces and logs, protobuf and JSON, on loopback only and never in
  public mode.
- A store outside the lake with a retention, on the DuckDB adapter.
- Code mapping: a build's `service.version` or `vcs.revision` to a lake commit, the `code.*`
  attributes to a code reference, panic frames to files by path suffix.
- Crashes: Go panic text parsed and grouped by stack and build; OTel exception events with
  `exception.stacktrace` taken too.
- A public gateway, or one with `protocol.allow_remote` and no sign-in, refuses every debug call. With sign-in on, `allow_remote` opens reads to the signed-in roles (2026-12-04, issue #780; see the last section).

## What was found (2026-11-30)

- **Gateway.** Services reach every surface by being one `protocol.Local` in `cli/settings.go`
  `gateway()`, and the policy's `rpcs.deny` globs (`src/protocol/config.go`) refuse calls by
  short name. `base.GetInfo` lists what is denied as `denied_rpcs`. The task service
  (`cli/settings.go` `taskService`, RFC 0020) already opens a DuckDB store only for
  `ahto serve` and serves a closed server answering UNAVAILABLE otherwise.
- **DuckDB.** `src/adapters/duckdb` opens files and runs the goose set in `migrations/duckdb`
  for every DuckDB file. A new table set is one more numbered migration.
- **Loopback checks.** Three copies of "is this address loopback" existed: in
  `src/base/base.go`, `src/perf/perf.go` and `src/protocol/http.go`/`config.go`.
- **pprof.** `startPerf` in `cli/cli.go` served `--pprof-listen` without checking public mode.
- **OTLP protos.** `go.opentelemetry.io/proto/otlp` (v1.11.1, the latest on the proxy) has
  `TracesData` and `LogsData`, which carry the same fields as the collector's
  `Export*ServiceRequest`. The collector packages pull grpc-gateway in; the data packages
  do not.
- **Lake.** The source service answers `Resolve` (a revision to a commit) and `FindFiles`
  (files by name at a commit), which is all the mapping needs.

## Proposal (built)

```mermaid
flowchart LR
  svc[Running service] -->|OTLP HTTP traces and logs| rx[Receiver on loopback 4318]
  ops[Person or agent] -->|ReportCrash panic text| api[DebugService]
  rx --> st[(debug.duckdb)]
  api --> st
  st --> map[Mapper]
  map -->|Resolve and FindFiles| lake[Source service over the lake]
  api -->|REST gRPC MCP| ui[Debugger page and debug tools]
```

### Service and surfaces

`proto/ahto/debug/v1/debug.proto` defines `DebugService`. REST routes are
`GET /v1/debug/targets`, `/traces`, `/traces/{trace_id}`, `/logs`, `/crashes`,
`/crashes/{id}` and `POST /v1/debug/crashes`, with snake_case JSON. Lists page with
`page_size` and `page_token` and answer `next_page_token`. `ListLogs.min_severity` is a name
(`TRACE` to `FATAL`). The MCP tools are `debug_find_traces`, `debug_get_crash`,
`debug_get_trace`, `debug_list_crashes`, `debug_list_logs`, `debug_list_targets` and
`debug_report_crash`. `ListTargets` also says whether ingest is on, where, and the retention,
so the page can tell a person how to send data.

### Receiver

`src/debug/otlp.go` serves `POST /v1/traces` and `POST /v1/logs` on `--otlp-listen`
(`AHTO_OTLP_LISTEN`), default the OTLP/HTTP port 4318 on loopback, `off` to turn it off. It
takes `application/x-protobuf` and `application/json`, gzip or not, up to 8 MiB, and answers
an empty success as OTLP asks. A non-loopback address is refused at start. In public mode or
with `allow_remote`, an explicit `--otlp-listen` is an error and the default stays off: the
receiver has no sign-in. If the default port is taken, `ahto serve` logs a warning and goes
on without it; an explicit address that does not bind is an error.

### Store

`src/debug/store.go` keeps `debug_spans`, `debug_logs`, `debug_builds` and `debug_crashes`
(`migrations/duckdb/00003_debug.sql`) in `debug/debug.duckdb` in ahto's data folder
(`debug.path`), beside the lake and not in it: telemetry is not history. `debug.retention_days`
is 7 by default (1 to 90); `ahto serve` prunes every hour by received time. Only `ahto serve`
opens the file, so other commands never contend with it; one that fails to open serves the
service closed with the reason.

### Code mapping

`src/debug/code.go`. A build is (service, version). Its revisions are tried in order:
`vcs.revision`, the `+<rev>` or 12-hex suffix of a Go pseudo-version, then `service.version`
as sent. Each is resolved against the lake's repositories, the ones whose name matches the
service first. A build that maps to nothing is tried again after a minute, since the lake may
crawl the commit later. A file a service names (absolute build path or module relative) maps
to the file of that commit sharing the most trailing path elements, at least two (a relative
name may also be the file's whole path); a tie maps to nothing so a frame never points at the
wrong file. Go's own frames and dependencies never map: a file under a GOROOT
(`.../go/src/<std package>`, `libexec/src/`) or the module cache (`/pkg/mod/`), or a function
whose package path starts without a dot (`net/http.(*conn).serve`). Before this rule, a
`net/http/server.go` frame from a live crash mapped to the module's `src/protocol/server.go`
by base name alone (found on the dev gateway on 2026-11-30, fixed the same day). `code.filepath`/`code.file.path`,
`code.lineno`/`code.line.number` and `code.function`/`code.function.name` (old and new
semantic conventions) become a `CodeRef`.

### Crashes

`src/debug/crash.go` parses Go panic text: the panic value, each goroutine with its state and
wait, and frames with file, line and offset. A crash group is keyed by service, version and
the functions of the panicking goroutine's stack, so the same panic in another build is a new
group and a repeat raises the count. An OTel span event `exception` with
`exception.stacktrace` holding a Go stack is parsed the same way and joins the group a report
of the same stack made (`source` says `report` or `otel`). `Target.crashes` counts groups.

### Policy

With `public` or `protocol.allow_remote`, `gateway()` appends `debug.*` to the deny globs, so
every call is refused on every surface and `denied_rpcs` lists the seven methods; the store
is not opened at all. `startPerf` now refuses `--pprof-listen` in public mode for the same
reason (no sign-in).

## Alternatives considered

- **The collector's `Export*ServiceRequest` types.** Same wire format as `TracesData` and
  `LogsData`, but the packages need grpc-gateway. The data types decode the same bodies.
- **OTLP over gRPC on 4317.** One more listener and the HTTP form is what browser and most
  SDK exporters send by default; gRPC can come later on the same store.
- **Telemetry in the lake.** The lake is git history, crawled and immutable. Telemetry is
  short-lived, high-volume and pruned; a separate file keeps the lake's guarantees.
- **A separate DuckDB migration set for the debug store.** The shared set already makes the
  task tables in every DuckDB file; one set keeps one numbering. The cost is empty debug
  tables in other DuckDB files.

## Trade-offs

- No sign-in yet (that is chunk 2 of PRD 0005): the debugger is local only, so a public demo
  shows no Debugger data.
- Mapping by trailing path elements can miss a file that was renamed between the build and the
  lake's commit; the frame then keeps the path as sent.
- Grouping includes the version, so a panic that survives a release shows as a new group per
  build. That keeps "which builds crash" exact at the cost of a longer list.

## Duplicates found and what was done

1. Three loopback checks: folded into `src/internal/loopback` and used by base, perf,
   protocol and the receiver.
2. pprof and the DuckDB query profile both profile the process; left as they are (different
   audiences), noted for a later unification.
3. The shared `migrations/duckdb` set makes task and debug tables in every DuckDB file; kept
   (see Alternatives).
4. The OTLP collector request types duplicate `TracesData` and `LogsData`; only the data types
   are used.
5. `taskService` and `debugService` in `cli/settings.go` repeat the "open only for serve,
   else a closed server" pattern; a shared helper fits when a third store comes.

## Proof (2026-11-30)

- Tests: `go test -race -count=1 -tags=duckdb_arrow` over `src/debug`, `cli`, `src/perf`,
  `src/protocol/...`, `src/base`, `src/task`, `src/adapters/...` pass. `src/debug` covers panic
  parsing, revisions and suffix mapping, ingest of OTLP JSON and protobuf, the receiver
  refusing non-loopback, the policy deny in public and `allow_remote` mode, and REST. `cli`
  covers the new migration, the `debug_*` tool names, and public mode refusing
  `--pprof-listen` and `--otlp-listen`. `mise run lint`: 0 issues.
- End to end against a dev gateway started with `serve --otlp-listen` on loopback port 4318:
  an OTLP JSON trace posted to `/v1/traces` answered 200 and read back from
  `GET /v1/debug/traces` and `/v1/debug/traces/{trace_id}` with its `code.*` reference; a Go
  panic posted to `POST /v1/debug/crashes` answered 200 with its parsed top frame and read
  back from `/v1/debug/crashes`. A build stamped with a lake commit mapped to that repository
  and commit, and a CI build path of `src/source/service.go` mapped to that file in the lake, while the
  same crash's `net/http/server.go` and `runtime/netpoll.go` frames stayed unmapped.

## Open questions

- Sign-in for remote senders and readers (PRD 0005 chunk 2), after which the receiver and the
  service can open beyond loopback.
- OTLP metrics and gRPC ingest.

## Decision

Accepted and built as above on 2026-11-30 (chunk 1 of PRD 0005).

## Status log

- 2026-11-30: opened with `iohr atlas new`; chunk 1 built, tested and proven end to end.
- 2026-11-30: chunk 3 (probes) built on this store, adding no new one: a `debug_probes` table
  (migration `00005_debug_probes.sql`) in `debug.duckdb`; `CreateProbe`, `ApproveProbe`,
  `ListProbes` and `RemoveProbe` on the debug service (`ApproveProbe` needs a browser Origin
  and is denied on MCP); `GET /v1/probes?service=&version=` on this receiver, which the Go SDK
  `sdk/go/probe` polls; and hits that arrive through the receiver's `/v1/logs` as log records
  carrying `ahto.probe.id`, counted and cut off at the probe's hit limit. Probes past their
  time are expired before each probe read or write and on the store's prune path. Tests (`src/debug`, `cli`, `src/protocol`,
  `sdk/go/probe`) and the live proof are in PRD 0005's status log; how the build differs from
  the spike's plan is in Study 0030, "What was built".
- 2026-12-04: #762 fixed. `probebuild` with no `AHTO_PROBE_PACKAGES` rewrote the standard library: `toolexec.Selected` found `$GOROOT/src/go.mod` (`module std`) above `internal/abi` and took it for the main module, so the build died with an internal compiler error. `Selected` now never selects a `std` or `cmd` module. Tests: `TestBuildWithoutPackageList` (it fails on main on Linux CI too, run 47387795916: the module cache holds xxhash and protowire, each with its own `go.mod`, and each was taken for the main module and rewritten, ending in the same compiler error; the std fix alone does not cover that, so the main module is now read from the parent `go` process, see #784 below; `TestSelected` is the deterministic guard) and `module std` and `module cmd` cases in `TestSelected`. The module cache and local `replace` case (#784) is fixed in the same PR, see the next line.
- 2026-12-04: #784 fixed. The toolexec wrapper runs in each package's directory, so a module pulled in with a local `replace` looked like the main module on an empty package list and was rewritten. For a compile with no package list and no `AHTO_PROBE_MODULE`, the wrapper now reads the working directory of its parent and takes the nearest `go.mod` above it as the main module (`/proc/<ppid>/cwd` on Linux, `lsof` with a 2 s timeout elsewhere). It does so only when the parent executable is `go` (a forking wrapper such as `sh -c` in between keeps the old rule), once per process, and never for `-V=full`: the resolved directory is not part of `Config.String()`, so the tool version and the build cache stay shared across checkout paths. `RewriterVersion` is 6 so builds cached with a rewritten replaced module are not reused. A `go.work` (GOWORK set, or a `go.work` at or above the directory) keeps the old rule, since it has several main modules; name them with `AHTO_PROBE_PACKAGES`. `AHTO_PROBE_MODULE` still wins. Tests: `TestReplacedModuleNotSelected`, `TestMainModuleDir`, `TestParentProbes` (a real child process through `/proc`, `lsof` and `ps`).
- 2026-12-04: #763 fixed. A stack taken by a deferred recover (`runtime/debug.Stack`) starts with the handler, then `panic(`, then the frames that panicked; `crash.top()` took the first own frame, the handler. It now starts after the `panic(` frame when there is one. Test: `TestCrashTop` (panics in a function, recovers in a defer, checks the file and line of the panic).
- 2026-12-04 (review): nested panics. A deferred function that panics during a panic gives a stack of handler, `panic(` (second), the deferred function, `panic(` (first), original frames. `top()` starts after the first `panic(` frame, the nearest one, so it lands on the deferred function, which is the real crasher; skipping to the last `panic(` would blame the first, already handled panic. With no `panic(` frame, or only runtime frames after it, the old rules apply. `TestRecoveredPanicTopIsPanickingLine` became the table `TestCrashTop` (no `panic(` frame, `panic(` last, runtime frames only after it, handler then crasher, nested panic synthetic and recovered for real); files compare by base name so a `-trimpath` run passes.

## Remote ingest for containers and pods (2026-12-04, issue #764)

**Asked.** A service in another pod, container or host cannot send telemetry: the image and
the Helm chart set `protocol.allow_remote`, which closes the debug service and starts no
receiver, and `--otlp-listen` refuses a non-loopback address because the receiver has no
sign-in.

**Found (2026-12-04).** One ingest path exists: `Store.Handler()` in `src/debug/otlp.go`
(`/v1/traces`, `/v1/logs`, `/v1/sites`, and a `GET /v1/probes` read), started by
`otlpListen` in `cli/settings.go` and gated by a loopback Host check in `read`. The policy
deny of `debug.*` under `public` or `allow_remote` is in `cli/settings.go` `gateway()`.
Identity (RFC 0014) exists but the OTLP port is outside the gateway's authorizer, so using it
would mean a second authentication path on that port. No second receiver was found.

**Decided.**
- The same handler code serves a second, optional listener (`debug.ingest.listen`). It is off
  by default, never on in public mode, and registers the write routes only: no probe read,
  nothing else. Every request needs `Authorization: Bearer <token>` (constant-time compare);
  the loopback Host check is replaced by the token on this listener only.
- The shared token comes from `debug.ingest.token_file` or from the environment variable
  named in `debug.ingest.token_env`, exactly one of them; the token is never in config text,
  settings or logs. A listen address without a token is a config error, on any address, loopback or not; the token must be at least 16 bytes.
- Under `allow_remote` the debug service stays closed and `debug.*` stays denied, so no other
  rpc opens and nothing is readable remotely; the store is opened only to take writes.
- The image sets nothing; the chart adds the port, a Service and the env from a Secret only
  when `debugIngest.enabled` is set with a `tokenSecret.name`.
- Key-based identity for senders (a per-workload key admitted with `AdmitWorkload`) is not
  built: it needs a signed-request scheme on this port. It is a follow-up. A shared token is
  one secret for all senders and plain HTTP on the wire, so TLS must sit in front.

**Built.** `src/debug/ingest.go` (settings, token, `IngestHandler`, `ListenIngest`),
`debug.Settings.Ingest`, wiring in `debugService` for both the loopback and the `allow_remote`
case, the chart values, schema, Deployment env, `service-ingest.yaml` and
`ci/debug-ingest-values.yaml`, Dockerfile comment, `docs/debugger.md`. Tests:
`TestRemoteIngest` and `TestIngestSettings` in `src/debug/ingest_test.go`.

**Review changes (2026-12-04, PR #781 hold).** The loopback receiver and the intake now share
one `serve` helper in `src/debug/otlp.go` (listen, shutdown, and the server limits:
ReadHeaderTimeout, ReadTimeout, WriteTimeout, IdleTimeout, MaxHeaderBytes). `Token()` refuses a
token under 16 bytes, naming the file or variable, never the value. A missing or short token now
stops `ahto serve` at start on a loopback gateway too, not at the lazy store open. Tests added:
oversized and gzip bodies, GET and PUT refused, short token, public mode refusing the intake,
and `debug.*` staying denied under `allow_remote` with the intake on (`TestIngestRefuses`,
`TestIngestSettings`, `TestDebugIngestSettings`). 

**Second review (2026-12-04, PR #781 hold 2).** ahto has no metrics surface (no Prometheus,
expvar or OpenTelemetry metric; `src/perf` reads runtime/metrics for node stats only), and
ADR 0027 (#669) sets the monitor convention to a probe test on the built binary. So the intake
has a monitor, not counters: `TestIngestGateProbe` (src/protocol/writeprobe_test.go, mise task
`ingest-gate:probe`, check `ingest-gate:probe` in ci/checks.json) starts the built binary with
`debug.ingest` on, sends a trace with no, a wrong and a wrong-scheme token (each must be 401),
then the right one (200), and checks a GET on the intake is not served. It runs on every push
and pull request through ci/checks.json; the release job (`.github/workflows/release.yml`, as
`write gate probe` is) is a follow-up that needs a `.github` change. Counters for 401s stay
future work under issue #785, which waits for a metrics surface. Cleanups: one `startStore`
helper in `cli/settings.go` (prune and intake) serves both the loopback and the allow_remote
branch; the token is read once and passed to `ListenIngest`; the ingest tests reuse the
package's `post` helper. docs/debugger.md: `AHTO_PROBE_PACKAGES` is a comma list of
import-path prefixes (empty means the whole main module); the 5 s batch delay is the
OpenTelemetry SDK default.

**Intake counters and the 401 alert (2026-12-04, issue #785).** Found: no metrics registry
exists (checked `src/` and `cli/` for Prometheus, expvar and OpenTelemetry metrics; only
`src/perf` runtime/metrics and the signed node stats of RFC 0037). The smallest existing
surface is node stats, so the counters go there instead of a new metrics stack: `IngestStats`
in `src/debug/ingest.go` counts accepted, unauthorized and failed per route (any path outside
the three write routes is `other`, so a scan cannot grow the map) and node stats carry it as
`ingest` (`nodestats.Body.Ingest`, an optional field, so the schema stays v1). The alert is a
fixed one-minute window: above `debug.ingest.alert_401_per_minute` (default 30) the gateway
logs one warning per minute and node stats say `alerting`. Decided against a `/metrics` route on
the intake because it must answer no read. Not proven: an alert delivered outside the gateway
log; a Prometheus or OTel exporter is the follow-up if a scraper is wanted.

**Remote reads behind sign-in (2026-12-04, issue #780, PRD 0005 chunk 2).** Found: the
debugger was closed under `allow_remote` only because there was no sign-in (the refusal text
said so). With identity on (RFC 0014) the authorizer in `src/identity/authorize.go` is already
default-deny per service: an admin passes everything, a member only `ChangesNothing` reads,
and `ApproveProbe`, agent sessions and node stats follow their own rules; members already read
debug locally with identity on. Decided: no new rule. `debugService(..., signIn)` takes
`m != nil`; the closed branch applies to public mode, or `allow_remote` without sign-in;
`Server.store()` refuses a remote gateway only when `RequireSignIn` is off; `gateway()` appends
the `debug.*` deny only for public or `allow_remote` without identity. `debug.ApproveProbe`,
`ListAgentSessions` and `GetAgentSession` stay in the MCP deny. The call log stays off under
`allow_remote`. Tests: `TestDebugReadsUnderAllowRemoteNeedSignIn` (remote without sign-in
refused, with sign-in open, public refused), `TestDebugIngestSettings` (the intake case without
sign-in stays closed). Not proven live: a signed-in member over a real remote session.

**Per-sender intake credential (2026-12-04, issue #779): open decision, not built.** Found: a
workload is admitted with `AdmitWorkload` (a KindAdmit entry: peer id, name, role; no person),
roles come from `GrantRole`, and it can be revoked. The intake today takes one shared bearer
token. OTel SDK exporters can send only static headers, so a per-request signature
(signed-request scheme) cannot be sent by an unmodified exporter. Options:
(A) a signed-request scheme (each POST signed with the workload key; needs a helper or sidecar
on the sender side; strongest replay and body binding, heaviest to adopt);
(B) a short-lived bearer token minted and signed by the workload key (`ahto debug token`,
expiry of minutes, checked against the membership snapshot for admit and revoke; fits
static-header exporters, the sender refreshes the header by restart or a file the SDK rereads);
(C) keep the shared token and rotate it (no per-sender revoke, the status quo).
Recommendation: B, with the shared token kept during migration and a metric in the existing
intake counters (#785) for each credential kind. Still to decide by the owner: the grant a
workload needs (a new `debug.write` role versus admit alone), and how the intake listener
reaches the membership snapshot (it is a separate listener from the gateway). Nothing was
built for #779.

**Per-sender intake credential, built (2026-12-05, issue #779): option B.** Decided, least
new surface, both open choices:

- Grant: admit alone, no new role. The intake is write-only and the token's key must be a
  live workload in the log (`AdmitsAt`) whose grant names the peer itself as its person
  (`Grant.Person == peer id`, which only a workload has). That keeps a person's device key
  from writing telemetry without a `debug.write` role, which would add a role, a table entry
  and a migration for no check the admit does not already make. If a later need splits
  "may send telemetry" from "is a workload", a role can be added then without changing the
  token.
- Snapshot: the intake listener takes the gateway's own snapshot reader. `debugService` gets
  `m.log.Snapshot` (the method value the authorizer already uses), so there is one log, one
  snapshot, no second copy; each request reads the current one without a lock. Without
  identity (no member, or allow_remote without sign-in) there is no snapshot and only the
  shared token opens the intake.
- Token: `ahto1.<base64url body>.<base64url sig>`; body `{k: tagged ed25519 key, e: expiry}`;
  signed with `p2p.SignDomain` under its own domain, so no other signature of the node key
  can pass for it. The verifier derives the peer id from the key, refuses an expiry in the
  past or further than `MaxTokenTTL` (1 hour) from now whatever the sender signed, and
  asks the snapshot. The shared token is checked first and stays during migration.
- Sender side: `ahto debug-token [--ttl]` prints a token signed with the node key
  (`nodeKey`), for `OTEL_EXPORTER_OTLP_HEADERS`.
- Not built: the per-credential-kind counter in the #785 intake counters (it needs a proto
  field); filed as a follow-up. Replay inside the lifetime is possible (a bearer token), as
  with the shared token; the lifetime is the bound.
- Tests (`src/debug/intaketoken_test.go`): valid token accepted, expired refused, unadmitted
  key refused, revoked workload refused, a person's device refused, tampered and
  over-long tokens refused, shared token still accepted, all also over HTTP.
- Duplicates found: none for the token. `nodestats` and `identity` each sign with
  `p2p.SignDomain` (reused); `Ingest.Token`'s shared-token path is untouched.

**Credential kind counted, non-ed25519 refused (2026-12-05, issue #912, review of PR #913).** The #785 counter path (`IngestStats.count`, one call per request) now takes the credential that opened the request, and each `nodestats.IngestRoute` carries `accepted_shared` and `accepted_sender` next to `accepted` (their sum). No second counter was added and no proto mirrors `nodestats.Ingest` (the signed node-stats document is JSON), so nothing was regenerated. `ahto node stats` prints the split per route. This is the monitor for sender-token adoption: a sender count that stays zero after rollout means workloads still use the shared token. `MintToken`, and so `ahto debug-token`, refuses a node key that is not ed25519 (`p2p.KeyEd25519`, the only kind `VerifyToken` accepts) with a clear error, where before only the gateway refused such a token. The token has no clock-skew leeway: expiry and the one-hour cap are checked against the gateway's clock, so a sender with a wrong clock fails closed (also in `docs/debugger.md`).

**Third review (2026-12-04, PR #781 hold 3).** The hold was written against 52e252e5; head
539d6881 already holds the fixes, and this pass re-checked each against the code. Monitors:
the intake has the `ingest-gate:probe` monitor in this PR; the per-route accepted, 401 and
failed counts and the 401 alert are in PR #804 (issue #785), which merges in the same batch.
The "second call needs a session (401)" sentence is not in docs/debugger.md any more, so no
test is owed for it. No second token read or duplicate wiring is left: `startStore` is the
one prune-and-intake path, and the ingest tests call the package's `post` helper.

**Release gate for the intake (2026-12-04, issue #818).** Asked: the release workflow must run
`ingest-gate:probe` so a release whose intake accepts a wrong token, no token or a read cannot
ship. Found: `release.yml` already has the `write-gate` job, which installs the published
archive with `scripts/get.sh` and runs `TestWriteGateProbe` with `AHTO_PROBE_BIN` naming that
binary; `TestIngestGateProbe` reads the same variable (`probeBin`), so no new hook was needed.
Decided: reuse that job and that binary, with no second build and no new job, permission or
secret; the job's `go test -run` pattern now matches both probes
(`^Test(WriteGate|IngestGate)Probe`, the squatter test still included). Built: that one
pattern and the job comment. Run on a local build 2026-12-04: both probes and the squatter
test pass. The job runs after `publish`, so it flags a bad release; it does not block it
(the existing choice for the write gate, ADR 0027).

### Flaky sender-token tamper test (issue #950, 2026-12-05)

Asked: `TestSenderToken` failed at random. Found: it tampered with a token by setting its last
two characters to "AA". The token ends in a base64url signature; when it already ended in "AA"
the tamper changed nothing and the valid token was accepted. The last characters also carry
padding bits that RawURLEncoding decodes to the same bytes, so a tail edit can be harmless even
when it differs. Decided: flip one character inside the signature (to 'A', or 'B' if it is
already 'A'), so the token always differs and the signature always breaks. Built: that change in
`src/debug/intaketoken_test.go` only; no other test uses the constant-tail tamper (grep on
2026-12-05). Ran `-count=200` on the test and the package once with `-race`: pass.
