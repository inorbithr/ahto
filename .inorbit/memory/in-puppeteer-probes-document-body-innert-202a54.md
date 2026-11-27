---
id: in-puppeteer-probes-document-body-innert-202a54
kind: fact
scope: project
created: 2026-11-24T12:48:54.986271Z
updated: 2026-11-27T20:00:00Z
checked: 2026-11-27
why: A UI probe of the functions page failed twice on these (2026-11-24).
pinned: false
refs: []
---
In puppeteer probes, document.body.innerText returns CSS-uppercased text (the Sec headings in views/workbench.tsx), so match titles case-insensitively; and wait for a modal to close before trusting a 'just now' badge that may still show from the previous step.
