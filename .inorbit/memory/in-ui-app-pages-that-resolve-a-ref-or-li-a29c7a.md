---
id: in-ui-app-pages-that-resolve-a-ref-or-li-a29c7a
kind: fact
scope: project
created: 2026-11-23T18:37:56.852142Z
updated: 2026-11-23T18:37:56.852142Z
checked: 2026-11-23
why: Live updates and Reload both depend on it; a page using plain useLoad for a ref would never refresh when the lake moves.
pinned: false
refs: []
---
In ui/app, pages that resolve a ref or list repositories load through useSourceLoad (views/code.tsx), which keys useLoad on sourceGeneration(); refreshSource() in source.ts is the only way to make them read again, and it never drops the immutable cache.
