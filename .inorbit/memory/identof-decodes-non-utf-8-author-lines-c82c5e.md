---
id: identof-decodes-non-utf-8-author-lines-c82c5e
kind: fact
scope: project
created: 2026-11-27T10:30:14.042259Z
updated: 2026-11-27T20:00:00Z
checked: 2026-11-27
why: "Before the fix, on 2026-11-27, 108 linux commits had no author and showed 1970 dates, and 98 linux and 3802 php commits had empty names."
pinned: false
refs: []
---
identOf in src/crawl/ingest.go decodes an author or committer line with the commit's encoding header and keeps only author_raw when it still cannot be read; .mailmap is applied when people are listed (src/query/people.go). Both came with commit bc68a62.
