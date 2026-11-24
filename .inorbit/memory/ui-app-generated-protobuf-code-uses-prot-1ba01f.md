---
id: ui-app-generated-protobuf-code-uses-prot-1ba01f
kind: fact
scope: project
created: 2026-11-24T11:49:36.702379Z
updated: 2026-11-24T11:49:36.702379Z
checked: 2026-11-24
why: a regenerated enum broke three test files with ERR_UNSUPPORTED_TYPESCRIPT_SYNTAX
pinned: false
refs: []
---
ui/app generated protobuf code uses protoc-gen-es erasable_syntax=true: Node's test runner strips types only and refuses a TypeScript enum; enums are const objects, so get a wire name with XSchema.value[k]?.name
