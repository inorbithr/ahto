---
id: in-react-effects-never-use-an-expression-ce65cd
kind: fact
scope: project
created: 2026-11-24T10:58:50.726182Z
updated: 2026-11-24T10:58:50.726182Z
checked: 2026-11-24
why: It crashed the search results list on the second keystroke (2026-11-24, chunk 17)
pinned: false
refs: []
---
In React effects, never use an expression body that returns element.scrollIntoView(...): Chrome now returns a Promise from it, React takes it for a clean-up and throws 'destroy is not a function'. Use a block body.
