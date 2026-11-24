---
id: in-puppeteer-probes-document-body-innert-202a54
kind: fact
scope: project
created: 2026-11-24T12:48:54.986271Z
updated: 2026-11-24T12:48:54.986271Z
checked: 2026-11-24
why: ahto-ui functions probe failed twice on these on 2026-11-24
pinned: false
refs: []
---
In puppeteer probes document.body.innerText returns CSS-uppercased text (Sec titles), so match titles case-insensitively; and wait for a modal to close before trusting a 'just now' badge that may still show from the previous step.
