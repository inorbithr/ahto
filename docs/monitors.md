# Monitors

A monitor checks an HTTP URL or a TCP `host:port` on a timer and says up or down. The gateway runs the
checks and keeps the last 14 days of results; people and agents read them through the API, MCP and
`ahto monitor`. Design: [RFC 0057](../atlas/rfc/0057-monitors-checks-as-data-run-on-the-gateway-kept-as-a-rolling-series.md).

| Want | Rpc | CLI | Grant |
|---|---|---|---|
| List, get, runs, series, summary | `ListMonitors`, `GetMonitor`, `ListRuns`, `GetSeries`, `GetSummary` | `ahto monitor list`, `runs`, `series`, `summary` | read |
| Add or remove a monitor | `AddMonitor`, `RemoveMonitor` | `ahto monitor add`, `remove` | network.admin |
| Check a monitor now | `RunOnce` (`POST /v1/monitors/{id}/run`) | `ahto monitor run <id or name>` | network.admin |
| Test an unsaved monitor | `TestMonitor` (`POST /v1/monitors:test`) | | network.admin |

A monitor needs an interval of 30 seconds or more, and a gateway holds at most 64 by default
(`monitors.max`). A loopback, private or link-local address is refused unless the monitor sets `private`
and the setting `monitors.allow_private` is on. A public gateway refuses every write.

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
identity is off or a config file defines the monitor. There is no edit, so it is also who last changed it.
It is returned by `GetMonitor` and `ListMonitors`, and on a public gateway only to an admin, like the target.
