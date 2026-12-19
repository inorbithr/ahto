---
kind: prd
number: 16
title: Monitors in ahto
status: draft
date: 2026-12-14
public: true
summary: "A person who runs ahto knows within a minute or two that something they depend on is down, and can see its uptime and latency over days, without a second tool. A monitor is a check (HTTP or TCP first) kept as data, run by the gateway on a schedule, kept as a small rolling series, read through API, MCP, CLI and later the web UI, Term and the phone, and alerting the phone through the phone link."
---

# PRD 0016: Monitors in ahto

No existing PRD covers this (searched `atlas/prd` for monitor, uptime, health and status on 2026-12-14; PRD 0005 is the debugger's telemetry, PRD 0013 the phone link). Facts and the inventory: study 0110. Design: RFC 0057.

## Asked (2026-12-14)

Start bringing InOrbit-style monitoring into ahto: checks that run on a schedule, an up or down state, history, and an alert to the phone.

## Who and what for

- The person who runs the demo and the two public names (ahto.dev and ahto.sh): learns that one is down before a visitor says so, today only by running `scripts/health-probe.sh` from a timer.
- The member of a network with several nodes: sees whether each node answers its `/healthz`, from the node next to it.
- An agent reading ahto through MCP: asks "is anything down" and gets the answer from the same data as the CLI.

## Slices

1. **Checks and a series.** HTTP and TCP checks defined as data, add, list and remove through API, MCP and CLI; the gateway runs them with bounded concurrency; each result is kept in a rolling series with an up or down state. First monitors: the demo, ahto.dev, ahto.sh and each dogfood node's `/healthz`. Read through API, MCP and CLI.
2. **Alerts and peers.** A change of state is an item to the paired phone through the phone link (RFC 0052), and nodes check each other over p2p.
3. **Views.** A monitors page in the web UI, Term and the phone, all from the one read API of slice 1.

## How we tell it is solved

Slice 1:

1. A monitor added through the API, an MCP tool or the CLI appears in the other two, survives a restart, and removing it stops its runs within one interval.
2. A target that stops answering is shown `down` after `fail_after` misses in a row (default 2) and `up` again after one pass; the series shows both changes with their times.
3. With 20 monitors at a 60 s interval the gateway holds one goroutine for the loop and at most 8 checks in flight, adds no allocation on the scheduling and recording path (the checks' own network calls are named), and keeps less than 250 KiB a day on disk.
4. A run never keeps a response body, a header, an error text, an address or a path beyond the monitor's own target string.
5. A target that resolves to a loopback, private or link-local address is refused unless the monitor says it is private and the caller may write settings.
6. With no monitors configured, the gateway behaves as before: no goroutine, no file.
7. `scripts/health-probe.sh` rule 1 is covered by a monitor on the node's own `/healthz`; the script's other rules are not removed.

Slice 2:

8. A node going `down` puts one item on the paired phone within one interval, repeated no more than once per hour while it stays down, and one on recovery.
9. A node that cannot reach a peer reports it over p2p without opening a new port.

Slice 3:

10. The web UI, Term and the phone show the same list, state and 24-hour series from the same read call.

## Not in this PRD

Incidents with postmortems, public status pages and SMS or voice paging (InOrbit has them; study 0110). They come after slice 3 and need their own RFC. Letter grades are never shown: a monitor is up, down, unknown or paused.
