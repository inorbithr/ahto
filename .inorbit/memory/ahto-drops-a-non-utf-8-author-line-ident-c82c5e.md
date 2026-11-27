---
id: ahto-drops-a-non-utf-8-author-line-ident-c82c5e
kind: fact
scope: project
created: 2026-11-27T10:30:14.042259Z
updated: 2026-11-27T10:30:14.042259Z
checked: 2026-11-27
why: "demo 2026-11-27: 108 linux commits had no author and showed 1970 dates, 98 linux and 3802 php commits had empty names, Niko Matsakis had no login"
pinned: false
refs: []
---
ahto drops a non-UTF-8 author line: identOf in src/crawl/ingest.go keeps only author_raw and NULLs name, email and time; ahto has no .mailmap support and takes GitHub logins only from noreply addresses
