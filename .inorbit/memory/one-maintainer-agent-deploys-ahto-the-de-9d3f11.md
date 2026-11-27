---
id: one-maintainer-agent-deploys-ahto-the-de-9d3f11
kind: fact
scope: project
created: 2026-11-26T10:38:40.070738Z
updated: 2026-11-27T20:00:00Z
checked: 2026-11-27
why: "Keeps the server address out of the repository and out of shared context (2026-11-26)."
pinned: false
refs: []
---
One maintainer agent deploys ahto (the demo and ahto.dev). The server address is never written into this repository, an issue or another agent's context; other agents send their deploy requests to that agent, which also does server package upgrades such as Caddy.
