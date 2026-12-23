---
kind: study
number: 147
title: A client that resumes a task stream missed changes that arrived late
status: done
date: 2026-12-23
public: true
summary: "WatchTasks and WatchArtifacts resumed by clock only. A change of another node that arrived late, with an older clock value than the last one the client saw, was left out for good. A resume now also sends what reached the node after that last change."
---

Diagram: art-d62f7ce79c2373cab943 (artifacts/diagrams/watch-late-changes.json)

## What was reported

Read from the code by a client's author on 2026-12-23: a client that stays connected gets each op when it
reaches the node, in the order of arrival. A client that reconnects with `after_hlc` got the ops whose
clock value is higher. Another node may have been offline: its op arrives now and carries the time it was
written. The connected client gets it, the one that reconnects never does.

## What was built

- `Store.follow` (`src/task/query.go`) looks up where the op of `after_hlc` is in the node's log. It
  replays the ops with a higher clock value and those that reached the node after it, in clock order.
- `WatchTasks` and `WatchArtifacts` both read through it, so both have the fix.
- A clock value this node does not hold compares by clock only, as before.
- A stream still sends an op once. A client that stayed connected for a late op and resumes from the
  highest value it saw may be sent that op again. `op_id` names it, and applying it twice changes nothing.

`TestWatchTasksResumeSendsLateOps` fails without the change.

## Measured

`BenchmarkWatchResume`: one resume, one op behind the newest of 100,000. Four runs of 200, medians: 2.7 ms
before, 6.2 ms after; 162 and 211 allocations. It is paid once per reconnect. A live op costs what it did.
