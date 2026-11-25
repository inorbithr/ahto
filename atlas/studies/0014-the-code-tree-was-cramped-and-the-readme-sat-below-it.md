---
kind: study
number: 14
title: The code tree was cramped and the README sat below it
status: done
date: 2026-11-25
public: false
summary: "A folder's file list was a tight table with no dividers and its README sat far below it with raw reference links; the list is now padded rows with dividers and a latest-commit bar, the README stands beside it when the pane is wide, and reference links render."
---

## The question

On 2026-11-25 the owner sent a screenshot of a folder in the code tree (nodejs/node). They said: "we need more spaces between file and directories with some hr styled … so we have borders and padding … Readme is down bellow … it's just not usable". They also asked to switch between branches, tags and releases.

## What we believed

We thought it was spacing only.

## Method

- Read `FolderView` and `Listing` in `ui/app/src/views/code.tsx` (main 44c92d0). The old layout was:
  - a 13 px table inside a `Card` with `px-2 py-1`;
  - rows padded 6 px, with no dividers;
  - the README `Card` stacked under the whole list.
- Measured the pane. At a 1440 px window the code pane is about 770 px wide, because the explorer and inspector take the rest. A viewport breakpoint such as `xl:` would put two columns in 770 px.
- Rendered nodejs/node's README through `renderMarkdown` (`ui/app/src/markdown-render.ts`). Its links are reference links (`[text][label]` with `[label]: url` lower down). The renderer showed them as raw brackets.
- Took screenshots on a local Vite (:8095) against the demo API. Routes: `#/code/github.com%2Fnodejs%2Fnode/tree/HEAD/src` and `…/tree/HEAD/src/api`. Sizes: 1440, 390 and 2200 px, dark and light.

## Result

- The old list had three problems:
  - the rows ran together;
  - nothing said which commit last touched the folder;
  - the README needed a long scroll to reach.
- Raw `[text][label]` links made the README hard to read.
- When the README was beside the list, the list was too narrow below about 68rem of pane width. When there was one column, the list overflowed its pane: a one-column grid sized itself to its content.
- The data was complete. The lake has no refs listing yet, so the ref box cannot offer branches, tags or releases to pick from.

## What it means

- **List.** The folder list is a bordered section.
  - It has a head bar with the latest commit: the author's avatar and name, the subject, the short id, when, and "N folders, M files".
  - Below it are rows with dividers and 10 px of vertical padding. Each row shows the icon, the name, the last change's subject, when, the size and the lines.
  - On phones, when moves under the subject, and lines are hidden.
  - A skeleton of the same shape replaces "Reading the folder…".
- **Columns.** `@container` queries set the columns from the pane's width, not the window's.
  - From 68rem of pane the README stands beside the list and stays in view while scrolling (`sticky`).
  - Below that, `grid-cols-1` keeps one column within the pane.
- **README links.** Reference links render: full, collapsed and shortcut forms, with titles.
  - Definitions inside code fences stay code. Footnotes and image references stay text, since images are never fetched.
  - Definition lines become empty lines, so the table of contents keeps its line numbers.
- **Names.** People's names link to their GitHub or GitLab profiles (`PersonName` in parts.tsx, `profileUrl` in format.ts). A link is made only when the URL is on that forge's own host and has no query, so the page never links elsewhere.
- **Refs.** Switching between branches, tags and releases waits for a `ListRefs` call in the engine, asked of the ahto agent on 2026-11-25. Until then the typed ref box stays, and no list is faked.
