---
kind: study
number: 61
title: The task board opened on root tasks only
status: built
date: 2026-12-09
public: true
summary: "With one root task and 22 children the Tasks board showed one card and five empty columns because it opened on Children under All tasks, which lists only roots; the fix (PR 1366) opens on the whole subtree when the level is small, explains empty columns and remembers the choice."
---

Links: Issue 1222 (the report), PR 1366 (the fix), PRD 0002 (the UI), RFC 0020 (tasks).

## What the board showed

On the Tasks page with one root task and 22 children, the board showed one card (progress 12/22) and five empty columns. All 22 tasks existed; none was lost.

## Why

- `Board` in `ui/app/src/views/tasks.tsx` opened with scope "Children" under "All tasks", and Children lists only the level below the scope, which here is the roots. The 22 tasks sit one level further down.
- The scope was kept only in component state (`useState<"children" | "tree">("children")` in `Board`), so a choice made once was forgotten and every visit started on Children.
- An empty column said "Nothing here" with no reason, though its tasks existed one level down.
- The child count on the card ("12/22") was easy to miss.

## Evidence

- Issue 1222: the owner's report, a screenshot of the Tasks page on a local gateway with one card and five empty columns, asking why only one task was there.
- For the fix, screenshots came from headless Chrome against Vite with the task calls faked: one root with 22 children across states, in light, dark and 390 px. No real gateway was used.

## The fix chosen in PR 1366, and why

- `defaultScope` (`ui/app/src/tasks.ts`): with no choice made, open on the whole subtree when the level below has at most 3 cards and one has tasks inside; otherwise on Children as before. A tree with one root then no longer looks like one task.
- `emptyText` and the `Empty` component: an empty column says "N done inside <card>" ("N done below" when they sit in several cards) and is a button that opens the subtree.
- Order of choice: `?show=` in the address first, then the stored choice (`ahto.tasks.scope`, through `local.ts`), then the default.
- Rejected: only a bolder child count on the card. The card already showed 12/22 and was missed; showing the tasks needs no click and no new control.

## Not proven

A real gateway with real tasks. The public demo has no task tree and refuses tasks, and the live watch was not exercised.
