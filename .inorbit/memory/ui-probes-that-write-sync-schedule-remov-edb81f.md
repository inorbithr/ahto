---
id: ui-probes-that-write-sync-schedule-remov-edb81f
kind: fact
scope: project
created: 2026-11-24T13:22:26.37005Z
updated: 2026-11-24T13:22:26.37005Z
checked: 2026-11-24
why: 2026-11-24 an early repos probe matched the wrong row and removed golang/example from the live lake
pinned: false
refs: []
---
UI probes that write (sync, schedule, remove) must pick rows by their shown name (shortName, e.g. 0x19/goesl) and refuse to write unless the inspector's SELECTED name is the expected one
