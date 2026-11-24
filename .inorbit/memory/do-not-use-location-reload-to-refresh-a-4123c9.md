---
id: do-not-use-location-reload-to-refresh-a-4123c9
kind: fact
scope: project
created: 2026-11-24T12:48:55.310981Z
updated: 2026-11-24T12:48:55.310981Z
checked: 2026-11-24
why: Replace on the function's own page lost its 'Replaced just now' line, 2026-11-24
pinned: false
refs: []
---
Do not use location.reload() to refresh a same-hash page in ahto ui: it wipes module-level state (lastAdded). Bump a stamp in a useSyncExternalStore store and key the view by it.
