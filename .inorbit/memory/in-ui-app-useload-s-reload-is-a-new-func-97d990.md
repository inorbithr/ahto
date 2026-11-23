---
id: in-ui-app-useload-s-reload-is-a-new-func-97d990
kind: fact
scope: project
created: 2026-11-23T18:28:10.558574Z
updated: 2026-11-23T18:28:10.558574Z
checked: 2026-11-23
why: Putting it in deps re-registered the header actions on every render while building the code browser on 2026-11-23
pinned: false
refs: []
---
In ui/app, useLoad's reload is a new function each render: keep it in a ref before passing it to useActions, never put it in useActions deps.
