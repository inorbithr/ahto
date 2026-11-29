---
id: in-ahto-ui-app-cn-from-inorbithr-ui-fram-fc804a
kind: fact
scope: project
created: 2026-11-24T16:08:58.517098Z
updated: 2026-11-27T20:00:00Z
checked: 2026-11-27
why: The SQL designer's LIMIT field rendered full width (2026-11-24), and long package names overlapped the next columns on the Security tables (2026-11-25).
pinned: false
refs: []
---
In ahto ui/app, cn from @inorbithr/ui/frame/cn is clsx only: it joins class names and does not merge Tailwind classes, so a later class does not win. cn(FIELD, 'w-24 h-7') keeps FIELD's w-full h-8, and a later whitespace-normal loses to GRID.td's whitespace-nowrap. Spell a separate class string, or wrap long cell text in an inner span (block whitespace-normal [overflow-wrap:anywhere] plus a min-w floor).
