---
kind: study
number: 158
title: A partial search looked like a whole one
status: built
date: 2027-01-01
public: false
summary: "A search answer says which repositories a kind of search did not get through (partial, partial_repos). The web page's search field and `ahto search` as text dropped both fields, so a cut search could read as \"Nothing in the lake matches\". Both readers now name the repositories, the first three and a count, and the page says nothing matches only for a whole answer."
---

# What was asked

Diagram: art-c3745b234a366a4e344d (artifacts/diagrams/a-partial-search-says-so.json)

Why can a search that stopped early look like a search that found nothing, and make the two readers say it.

# How it was measured

Read the code at `662ae086` on 2027-01-01, and made a search partial in a test: two crawled repositories, a word outside
ASCII (so `git grep` on the lake's mirror answers, not the index in memory), then the mirrors removed.

# What was found

**What broke.** `SearchGroup.partial` and `partial_repos` (`proto/ahto/source/v1/source.proto:1704-1740`, filled in
`src/source/search.go:263-273`) were dropped by two readers:

- The page's search field sends a code search with a limit of 150 ms, so that typing stays quick
  (`ui/app/src/source.ts:469-479`). Nothing read `partial`: `ui/app/src/views/search.tsx:327` wrote "Nothing matches" and
  line 441 "Nothing in the lake matches" whenever there were no hits.
- `ahto search` as text printed the hits and returned (`cli/sourceread.go:250`).

**Why.** The page's field is from 2026-11-24 (`7f5dae481`), the field `partial_repos` from 2026-11-27 (`73d7c8aaa`), the
150 ms limit from 2026-12-03 (`fd65a3a9d`) and the command from 2026-12-07 (`a6871d156`). The later changes added a way to
cut an answer, or a new reader of it, and no test made an answer partial for the page or the command.

**The fix.**

- The page: one line, "The search of code did not get through: a, b, c and 2 more" ("The search" if another kind is cut
  too), in the footer of the ⌘K box and of the box on Home. It is there with and without hits. "Nothing matches" and
  "Nothing in the lake matches" are left out while it is there. The line goes with the next whole answer.
- `ahto search`: the same words after "note: ", one line on the error output, for every format but `json`, which carries
  the fields itself. Rows on the standard output are unchanged.
- The server does not change.

**Tests.** `TestSearchTextSaysPartial` (`cli/sourceread_test.go`) and `ui/app/test/search-partial.test.ts`. Both fail
without the change: the command wrote nothing on the error output, and the box said "Nothing in the lake matches".

**The look in a browser** (2027-01-01, the page on a stub that answers a cut search, Chrome, 390 and 1440 px). Two faults in
the footer, both repaired: without hits its top border lay on the border of the box, two lines instead of one; and a long
name without a hyphen was cut off at 390 px (485 px of text in 318). The box on Home and the ⌘K box wrote the same footer
each for itself; both use `HitsFooter` now (`ui/app/src/views/workbench.tsx`), with no border when it is first, and it
breaks long names.

**Not proven.** No run against a large lake where the 150 ms limit cuts the search. The field does not ask again with more
time, so the line stays until the words change. A question about commits is offered for three
or more letters, so a box without any hit comes only with one or two.

**Left as found.** When the gateway has no search service the field falls back to a file search per repository and takes a
failed one as no files (`ui/app/src/views/search.tsx`, `findFiles`).
