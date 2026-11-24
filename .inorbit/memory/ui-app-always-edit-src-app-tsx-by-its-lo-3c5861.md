---
id: ui-app-always-edit-src-app-tsx-by-its-lo-3c5861
kind: fact
scope: project
created: 2026-11-24T11:49:54.975448Z
updated: 2026-11-24T11:49:54.975448Z
checked: 2026-11-24
why: a fix did not show in preview because it was saved through App.tsx
pinned: false
refs: []
---
ui/app: always edit src/app.tsx by its lowercase path. On the case-insensitive Mac an edit through src/App.tsx writes the same file, but vite keeps serving the old module (touch does not help either)
