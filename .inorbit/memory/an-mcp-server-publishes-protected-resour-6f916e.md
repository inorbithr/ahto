---
id: an-mcp-server-publishes-protected-resour-6f916e
kind: fact
scope: project
created: 2026-11-22T14:21:30.845718Z
updated: 2026-11-22T14:21:30.845718Z
checked: 2026-11-06
why: seed from the Security role (catalogue v2); source https://modelcontextprotocol.io/specification/latest/basic/authorization
pinned: false
refs: []
---
An MCP server publishes Protected Resource Metadata (RFC 9728), checks that each token was issued for it, answers 401 to an invalid or expired token, and never passes a client's token on to another service. Clients send the RFC 8707 resource parameter and check the issuer (RFC 9207).
