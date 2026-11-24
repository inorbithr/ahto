---
id: in-ahto-ui-app-cn-from-inorbithr-ui-fram-fc804a
kind: fact
scope: project
created: 2026-11-24T16:08:58.517098Z
updated: 2026-11-24T16:08:58.517098Z
checked: 2026-11-24
why: The SQL designer's LIMIT field rendered full width on 2026-11-24 because of this.
pinned: false
refs: []
---
In ahto ui/app, cn from @inorbithr/ui/frame/cn only joins class names (no tailwind-merge), so cn(FIELD, 'w-24 h-7') does not override FIELD's w-full h-8; spell a separate class string instead.
