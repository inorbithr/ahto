---
id: an-mcp-proxy-asks-each-client-for-consen-4026d6
kind: fact
scope: project
created: 2026-11-22T14:21:30.845724Z
updated: 2026-11-22T14:21:30.845724Z
checked: 2026-11-06
why: seed from the Security role (catalogue v2); source https://modelcontextprotocol.io/specification/latest/basic/security_best_practices
pinned: false
refs: []
---
An MCP proxy asks each client for consent, against the confused deputy problem. A session id is not authentication: bind it to the verified user. A local MCP server shows the exact command before it first runs, and runs in a sandbox.
