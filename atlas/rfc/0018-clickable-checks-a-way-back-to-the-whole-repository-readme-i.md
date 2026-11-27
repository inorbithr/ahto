---
kind: rfc
number: 18
title: Clickable checks, a way back to the whole repository, README images and same-day times
status: accepted
date: 2026-11-27
public: false
summary: "Each Security check opens its evidence, the Explorer and the lens breadcrumb lead back to the whole repository, README images are drawn (repository files from /raw, outside ones on a click), same-day history rows show the minute and history is dated by when each commit landed."
---

## Problem

Five reports from the owner on 2026-11-27, each with a screenshot:

1. **Security.** On the safety level card: "i hate that this is not clickable". The five checks
   (Known vulnerabilities, Maintenance, Ownership, Code, Advisory feeds) were plain text.
2. **No way back.** "i cannot by any means go back to all and whole overview of the priject after I click
   file or folder". The Explorer had no row for the repository itself. The lens breadcrumb began at the
   first folder, so once a path was open, nothing led back to the root.
3. **Images.** "can we display images like in this case Gopher image". READMEs showed `[image: …]` where
   GitHub draws the picture.
4. **History.** "history is sorted badly lol". The rows read 2018-02-12 three times in a row. Study 0022
   shows the order is right (newest first, as on GitHub), but three rows with the same day look like they
   are in no order.
5. **Months that repeat.** "november october november this is fucking confusing". On golang/go the month
   headers read November, October, November. Rows come in the order commits landed, but they were grouped
   and dated by author time. golang/go reviews on Gerrit, so a change can land months after it was written
   (Study 0022).

## Proposal

- **Checks open their evidence.** `checkHref(base, key, byKind)` in `views/security-overview.tsx` maps
  each check to the tab that holds its evidence:
  - Known vulnerabilities → Findings.
  - Code → Findings, filtered to secrets (or to sensitive files, when there are no secrets).
  - Advisory feeds → Sources.
  - Maintenance and Ownership → Maintenance.

  Each row is an `<a data-check>`, with a hover underline, an arrow and a focus ring. The code lens's
  Security summary uses the same component, so it is clickable too.
- **A way back.**
  - The Explorer's first row is the repository (`[data-tree-root]`). It leads to the root folder, and is
    marked current when the root is open.
  - The lens breadcrumb begins with the repository name (`[data-crumb-root]`), which opens the same lens
    at the root.
  - `LENS_VIEW` had the key "Security posture" while the Security page calls its frame "Security", so
    every Security breadcrumb led to Overview. The key is now "Security".
- **README images** (ADR 0011):
  - An image whose address is a file of the repository is drawn from the gateway's `/raw`, at the
    commit on show.
  - An http(s) image from anywhere else shows "Show image from <host>" and loads only when pressed,
    with no referrer.
  - A linked badge stays a text link.
- **Same-day times.** `whenText(at, now, clock)` gains `clock`. When a day has more than one commit, the
  history shows those rows with the minute (`2018-02-12 20:13`).
- **Dated by when a commit landed.** `CommitSummary` gains `commit_time = 6` (the committer time), filled
  in ListHistory and StreamHistory from `commits.committer_ts`. The UI's `landedMs(c)` takes it, or the
  author time when a gateway does not send it. History's months, busy days and row dates use it, and so do
  the lake's latest changes, the Overview's "Lately" list and the workbench's commit header. Hovering a
  row's date shows "Landed … · written …" when the two differ. Date ranges still filter on author time.

## Out of scope

- **SVG from /raw.** The gateway sends SVG as `text/plain` with `nosniff` (`served` in
  `src/source/raw.go`), so an SVG in a README shows its alt text. Changing that is the gateway's call.
  It was asked of the ahto session on 2026-11-27; the UI does not work around it.
- **Which commits a history lists.** `ListHistory` follows first parents (Study 0022), so a commit
  that only a side branch holds is not listed. Changing that is engine work and was passed to the ahto
  session as information.
- **A gateway image proxy** for outside images. It is not built.
