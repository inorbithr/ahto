---
id: ui-app-pageboundary-must-be-keyed-by-the-c52991
kind: fact
scope: project
created: 2026-11-24T11:50:51.753255Z
updated: 2026-11-24T11:50:51.753255Z
checked: 2026-11-24
why: time bar Play did one hop and stopped
pinned: false
refs: []
---
ui/app PageBoundary must be keyed by the page, never the whole address: an address key remounts the workbench on every hash change and loses its state (Play stopped after one hop); it takes at to clear a caught error instead
