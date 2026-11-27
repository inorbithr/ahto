---
id: project-skills-for-ahto-live-in-claude-s-6b60a6
kind: fact
scope: project
created: 2026-11-26T10:27:13.676942Z
updated: 2026-11-27T20:00:00Z
checked: 2026-11-27
why: Agents forgot deploy, CI and privacy facts when skills drifted from the code (2026-11-26).
pinned: false
refs: []
---
The shared agent skill for ahto is .claude/skills/ahto-mcp, linked from .agents/skills; any other skill under .claude/skills stays local and is not committed. When a fact in a skill changes, edit the skill in the same PR.
