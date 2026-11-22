---
id: fetching-a-url-for-a-user-or-a-model-htt-666263
kind: fact
scope: project
created: 2026-11-22T14:21:30.845825Z
updated: 2026-11-22T14:21:30.845825Z
checked: 2026-11-06
why: seed from the Security role (catalogue v2); source https://modelcontextprotocol.io/specification/latest/basic/security_best_practices
pinned: false
refs: []
---
Fetching a URL for a user or a model: HTTPS only, block private and link-local addresses, check every redirect target, and go through an egress proxy. Refuse javascript:, data: and file: URLs, and never open a URL through a shell.
