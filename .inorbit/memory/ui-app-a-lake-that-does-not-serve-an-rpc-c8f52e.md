---
id: ui-app-a-lake-that-does-not-serve-an-rpc-c8f52e
kind: fact
scope: project
created: 2026-11-24T11:49:38.014485Z
updated: 2026-11-24T11:49:38.014485Z
checked: 2026-11-24
why: search-probe failed on a 404 per keystroke while serve ran without Search
pinned: false
refs: []
---
ui/app: a lake that does not serve an RPC yet answers 404 no route matches; the UI falls back and remembers it (Search: a minute) instead of asking on every key, which floods the console with 404s
