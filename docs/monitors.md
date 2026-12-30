# Monitors

A monitor checks an HTTP URL, a TCP `host:port` or a gRPC server on a timer and says up or down. The gateway runs the
checks and keeps at least the last 14 days of results; people and agents read them through the API, MCP and
`ahto monitor`. Design: [RFC 0057](../atlas/rfc/0057-monitors-checks-as-data-run-on-the-gateway-kept-as-a-rolling-series.md).

| Want | Rpc | CLI | Grant |
|---|---|---|---|
| List, get, runs, series, summary | `ListMonitors`, `GetMonitor`, `ListRuns`, `GetSeries`, `GetSummary` | `ahto monitor list`, `runs`, `series`, `summary` | read |
| Add or remove a monitor | `AddMonitor`, `RemoveMonitor` | `ahto monitor add`, `remove` | network.admin |
| Change, pause or go on | `UpdateMonitor` (`PATCH /v1/monitors/{id}`) | `ahto monitor change`, `pause`, `resume` | network.admin |
| Check a monitor now | `RunOnce` (`POST /v1/monitors/{id}/run`) | `ahto monitor run <id or name>` | network.admin |
| Test an unsaved monitor | `TestMonitor` (`POST /v1/monitors:test`) | | network.admin |
| Follow runs and changes live | `WatchMonitors` (`GET /v1/monitors:watch`, server-sent events) | | read |

A monitor needs an interval of 30 seconds or more, and a gateway holds at most 64 by default
(`monitors.max`). A loopback, private or link-local address is refused unless the monitor sets `private`
and the setting `monitors.allow_private` is on. A public gateway refuses every write.

## What a monitor checks

| Kind | Target | It passes when |
|---|---|---|
| HTTP | `https://example.com/healthz` | the answer to a GET is 2xx, or the expected status |
| TCP | `example.com:5432` | the connection is made |
| gRPC | `grpc://example.com:50051`, with TLS `grpcs://example.com:443` | the server answers `SERVING` to the standard health call, `grpc.health.v1.Health/Check` |

For gRPC the port is always written. A service name behind it asks for that service alone:
`grpcs://example.com:443/shop.v1.Cart`. A check makes one new connection, follows no proxy and checks the
certificate against the system's roots. A server without a health service, or one that wants a sign-in for it, fails
with the class `STATUS`. There is no expected status for this kind.

```sh
ahto monitor add cart grpcs://example.com:443/shop.v1.Cart --interval 60
```

## Change and pause

`UpdateMonitor` changes the fields `update_mask` names and leaves the rest: name, target, interval, timeout,
expected status, the slowest pass, misses before down, private, paused and tags. The kind stays: for another one
add another monitor. The same rules hold as for `AddMonitor`, and a refused change changes nothing. A monitor
that a config file defines is changed there.

- A paused monitor keeps its history and is not checked. It goes on with the next check within one interval.
- The history stays, also with another interval. Another target starts a new history and deletes the old one:
  its checks were of another address.
- After a change of the target or of what passes, the health is unknown until the next check. A check that runs during the change is not kept, and a `RunOnce` then answers `ABORTED`.

```sh
ahto monitor pause demo
ahto monitor change demo --interval 300 --max-ms 800
```

## Run once and test

`RunOnce` runs one monitor now, out of its schedule, and answers the result: pass or fail, latency in
milliseconds, the HTTP status class and the error class (never an error text). The run is kept in the
history like a scheduled one and moves the monitor's health; the next scheduled run does not move. `ABORTED` says a scheduled
check of it is running (that does not use up the limit), and `NOT_FOUND` that it was removed meanwhile.

`TestMonitor` takes the same monitor `AddMonitor` takes, validates it with the same rules and the same
errors, checks it once and answers the result. Nothing is saved or recorded. Both calls reach the target by the same address rules as the schedule, and
refuse on a public gateway.

Both calls share one limit, keyed by where the check connects: the lower-cased host and the port (the
scheme's default when the URL has none), so another path, letter case or `:443` is the same destination,
and a test of a saved monitor's target uses the slot of `RunOnce`. One check per destination every 5
seconds, and 10 in 5 seconds in all; over either is `RESOURCE_EXHAUSTED`.

## Created by

Every monitor added through the API carries `created_by`: the person the gateway authorized, empty when
identity is off or a config file defines the monitor. A change leaves it.
It is returned by `GetMonitor` and `ListMonitors`, and on a public gateway only to an admin, like the target.

## Watch

`WatchMonitors` is a server stream, so a page updates without polling. It needs the grant of
`ListMonitors` (read). Over REST it is a server-sent event stream at `GET /v1/monitors:watch`; as an MCP tool
(`monitor_watch_monitors`) it answers the events collected in the time and count the gateway allows.

- The first message is a `snapshot`: every monitor, in the order they were added, each with its latest run.
  No separate list call is needed.
- Then, as they happen: a `run` for each finished **scheduled** run and each **`RunOnce`** run, with its
  `source` (`RUN_SOURCE_SCHEDULED` or `RUN_SOURCE_RUN_ONCE`) and the monitor as it is after the run; `added`
  with the new monitor; `changed` with the monitor when its health moves (up, down), sent after the run
  that moved it, and when somebody changed it; and `removed` with the id.
- A `TestMonitor` check is **not** sent: it keeps nothing and belongs to no monitor.
- `id` (an id or a name) watches one monitor. The stream ends after its `removed` event, and an unknown id is
  `NOT_FOUND`.
- A run recorded while the snapshot is built can be in both the snapshot and a `run` event; compare `at`.
- Targets and `created_by` are shown on a public gateway only to an admin, as in `ListMonitors`.

The gateway never waits for a watcher. Each watcher has a queue of 256 events; one that falls further behind
is cut with `RESOURCE_EXHAUSTED` and the reason `watcher_too_slow`, and reconnects to get a fresh snapshot.
Each open watch counts against `protocol.limits.streams` like any long-lived stream. With no watcher the
scheduler pays nothing for the feature.

## Why it failed

```sh
ahto monitor last-failure cart      # the last failed check, its time in parts and what the server said
ahto monitor run cart --parts       # check now, and show the time in parts
```

`GetLastFailure` (`POST /v1/monitors/{id}/last-failure`) needs `network.admin`, and on a gateway without sign-in the
write token, as adding a monitor does. It is not an MCP tool.

- **The text is a stranger's.** It is what the watched server said: plain text, JSON or XML, and of an HTML page the
  title. It is at most 512 bytes, without headers, and the secrets ahto knows are masked. One it does not know stays
  readable.
- **There is no text** for a monitor with `private`, nor when the address belongs to the machine ahto runs on or to
  one of its networks. Time, class and status are there.
- ahto knows only the addresses of its own machine. In a container these are the container's: the public address of
  the host, or one that a router holds, counts as a stranger's. A public page that lets in only this gateway's address
  becomes readable for an admin in this way.
- It is kept in memory. A change of the monitor or a restart of ahto ends it.

## Before you go back to an older ahto

ahto 0.2.19 keeps a gRPC monitor, shows it as paused and checks it again after the update. Versions up to 0.2.18
do not start with one: remove the gRPC monitors before you go back to one of them.

From this version on ahto keeps a monitor that a later one saved with something new: it is shown as paused, nothing in it
is touched, and it can be removed.
