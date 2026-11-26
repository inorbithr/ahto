---
kind: adr
number: 1
title: Keep project documents in atlas
status: accepted
date: 2026-11-22
public: false
summary: "The project's PRDs, RFCs, ADRs and studies live in the repository, under atlas/, versioned with the code."
remote_id: ldoc_01M81TZA3Y89ZJR9NQ64CZKNCS
remote_version: 2
remote_number: 1
remote_sha: 1b721228ad4f9ee60b1585d2db8e2fe8d17df99e0c91c72487d5e3f561a9d024
---

## Context

The project's documents are plain files in `atlas/`, so they are versioned with the code. They go to Decisions only when someone runs `iohr sync`.

## Decision

Every PRD, RFC, ADR and study of ahto is a Markdown file under `atlas/`, with front matter, committed with the code it is about. Chat, scratchpads and PR text do not count as the record.

## Consequences

- A change and the reason for it are reviewed and merged together, and `git log` shows both.
- Anyone with the source has the whole record, with no account.
- The files must be kept current by hand; a stale document is worse than none.

## Status log

- 2026-11-22: project made from the `blank` template, go by `iohr project init`.
- 2026-11-26: accepted; the stub text replaced.
