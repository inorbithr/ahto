---
kind: adr
number: 40
title: The README opens with one measured agent call, and its headings are addresses
status: accepted
date: 2026-12-02
public: false
summary: "The README's first screen shows one real MCP call and the time it took, measured and dated in study 0020; its level-2 headings stay fixed because the in-app docs cut pages from them."
---

## Context

- The README's first screen (title to "Quick start") was 38 lines about what ahto is made
  of. It showed no agent question and no answer (study 0020, sixth pass).
- The in-app docs cut the README at each `## ` heading into a page with a fixed slug
  (`ui/app/src/docs-data.ts`: `quick-start`, `what-you-get`, `the-api`, `languages`,
  `licence`), and `docs/parsing.md` links to `../README.md#languages`. A renamed heading
  changes a published address.
- Everything the long sections said is already held by a page under `docs/`.

## Decision

- The first screen holds a title, the problem in one line, what ahto keeps, one worked MCP
  `function_call` (`explain_symbol`) with a cut of its real answer and its measured first-call
  time, what it needs, and two links.
- Any number on that screen comes from a measurement written down in study 0020 with its
  method, machine, version and date. When the call or its time changes, the study gets a new
  pass first and the README follows it.
- The level-2 headings (Quick start, What you get, The API, Languages, More, Licence) keep
  their names. A section is shortened by linking to the `docs/` page that holds the detail,
  never by renaming or merging headings.

## Consequences

- A reader sees what an agent gets before the install steps.
- The README's time is the small-repository first call (55 to 88 ms on golang/example with
  v0.1.4-31; a v0.2.2 run on 2026-12-10 was taken on a loaded machine and is kept in study 0020 only). It
  says nothing about large histories; `scripts/speed.sh` and its studies stay the source for
  those.
- Renaming a heading needs a matching change in `ui/app/src/docs-data.ts` and every link to
  its anchor, in the same PR.

## Added 2026-12-23: the pictures at the top

Diagram: art-b0f7b959b402671aa667 (artifacts/diagrams/ahto-readme-how-its-top-is-made.json)

- The banner and the four steps above the link line follow the same rule as the example: every word is from a real answer
  that study 0020 records with its version and repository (eleventh pass). They give no time.
- When a release answers differently, the study gets a new pass, then `docs/images/draw.mjs` and the line under the
  pictures change with it.
