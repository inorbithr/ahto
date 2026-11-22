---
id: http-server-has-shutdown-ctx-to-stop-ser-e41374
kind: fact
scope: project
created: 2026-11-22T14:21:30.845843Z
updated: 2026-11-22T14:21:30.845843Z
checked: 2026-11-06
why: seed from the Go engineer role (catalogue v2); source https://pkg.go.dev/net/http#Server.Shutdown
pinned: false
refs: []
---
http.Server has Shutdown(ctx) to stop serving, and the race detector reports WARNING: DATA RACE with the stacks of both accesses.
