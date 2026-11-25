---
id: in-ahto-ui-app-cn-inorbithr-ui-frame-cn-cf180f
kind: fact
scope: project
created: 2026-11-25T12:17:09.125386Z
updated: 2026-11-25T12:17:09.125386Z
checked: 2026-11-25
why: Long package names overlapped the next columns on the Security tables (chunk 50)
pinned: false
refs: []
---
In ahto ui/app, cn (@inorbithr/ui/frame/cn) is clsx only and does not merge Tailwind classes: a later whitespace-normal loses to GRID.td's whitespace-nowrap. Wrap long cell text in an inner span (block whitespace-normal [overflow-wrap:anywhere] plus a min-w floor).
