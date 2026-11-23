---
id: in-ui-app-buf-generate-resolves-buf-gen-c10d2b
kind: fact
scope: project
created: 2026-11-23T18:28:10.22991Z
updated: 2026-11-23T18:28:10.22991Z
checked: 2026-11-23
why: A hand run from the repo root wrote the generated TS to the wrong place on 2026-11-23
pinned: false
refs: []
---
In ui/app, buf generate resolves buf.gen.yaml paths relative to the current directory, so run 'mise run ui:proto' rather than buf by hand from another folder.
