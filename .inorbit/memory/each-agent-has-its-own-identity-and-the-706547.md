---
id: each-agent-has-its-own-identity-and-the-706547
kind: fact
scope: project
created: 2026-11-22T14:21:30.845808Z
updated: 2026-11-22T14:21:30.845808Z
checked: 2026-11-06
why: seed from the Security role (catalogue v2); source https://genai.owasp.org/resource/owasp-top-10-for-agentic-applications-for-2026/
pinned: false
refs: []
---
Each agent has its own identity and the narrowest scopes, never a person's token or a wildcard scope. Nothing that deletes, sends, pays, changes access or reads personal data goes on an agent's allowlist; a person approves it each time.
