---
kind: adr
number: 70
title: Tests of the lease run on the lease's own clock seam, not wall time
status: accepted
date: 2026-12-09
public: false
summary: "Lease tests drive the clock StartLease takes and advance it explicitly; no sleeps or retries for timing. The safety property is checked by TestModelLeases. TestLeaseFailoverDefaults stays wall-clock until #1351."
---

## Context

`TestLeaseFailover` failed under load three times (runs 47616432626, 48103298295, 48214800682), with 100 of 100 passes on an idle Mac before and after #1249. Its bounds (a leader within L/2, leases within L) were real time, so a starved runner failed a run that proved nothing about the protocol. A retry for starved runs (#1264) covered only part of it. Study 0023 has the measurements.

## Decision

- A test of the lease drives the clock that `StartLease` takes and advances it explicitly (`fakeCluster`, `advance` in `transport_test.go`). It waits on events with `testwait`, never on a sleep for timing, and never retries a failed run.
- The safety property (no two leaders hold a lease at once, old grants lapse before a new leader acts) is checked by `TestModelLeases`, not by a timing test.
- Raft's own timers are real time and stay so; how fast Raft elects is measured by `TestLeaseFailoverDefaults`.

## Consequences

- `TestLeaseFailover` no longer reads a real-time bound and does not flake with load.
- `TestLeaseFailoverDefaults` stays wall-clock until #1351 makes it load-tolerant.
- Production code is unchanged: the seam already existed.
