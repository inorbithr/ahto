---
id: ui-probes-that-write-sync-schedule-remov-edb81f
kind: fact
scope: project
created: 2026-11-24T13:22:26.37005Z
updated: 2026-11-27T20:00:00Z
checked: 2026-11-27
why: An early repositories probe matched the wrong row and removed golang/example from the live lake (2026-11-24).
pinned: false
refs: []
---
UI probes that write (sync, schedule, remove) must pick rows by their shown name (shortName, such as golang/example) and refuse to write unless the inspector's selected name is the expected one.
