---
kind: study
number: 22
title: Clickable checks, root links, README images and history order on golang/go
status: done
date: 2026-11-27
public: false
summary: "On golang/go and ahto, measured 2026-11-27 on a private and the public demo gateway: the five checks open their evidence, the Explorer and breadcrumb lead back to the root, repository and outside README images draw (SVG waits on the gateway), and the history order was already right, newest first, apart from one commit that first-parent history leaves out."
---

## The question

Four reports from the owner on 2026-11-27 (RFC 0018):

1. Can each Security check open its evidence?
2. Is there a way back to the whole repository from any file or folder?
3. Can README images be drawn without the page contacting a third party by itself?
4. Is the history really sorted wrong?

## What we believed

- For 1 to 3, these were gaps in the UI.
- For 4, a bug in the order.

## Method

- **The build.** The working tree of ui/app on 2026-11-27, served by Vite against two gateways:
  - :8081 is the owner's private gateway.
  - :8095 is the public demo API at demo.ahto.dev/api.
- **The pages.** A headless Chrome over CDP drove `#/code/github.com/golang/go/...`: `overview`, `tree/HEAD`, `tree/HEAD/src/fmt`, `security/HEAD` and `commits/HEAD`. It also opened ahto's own README on :8081.
  - Dark theme, at 1280 px (:8081) and 390 px (:8095).
  - Each check reads the DOM (hrefs, `aria-current`, `naturalWidth`, `referrerPolicy`, `scrollWidth`) and takes a screenshot.
- **History.** The rows of the README's history were compared with GitHub's commit list for the same file. The parents of the commits that differ were read with `gh api repos/golang/go/commits/<sha>`. b83d7f72 (2018-02-12 20:05) is a merge, with parents 20e228f2 and 74b56022. d814c2be (2018-02-08) has the single parent 104445e3.
- **Tests.** `npx tsc --noEmit` and `npm test` in ui/app.

## Result

- **Checks.** The safety level card has 5 rows, each an `<a data-check>` (both gateways):
  - Known vulnerabilities and Code lead to Findings.
  - Advisory feeds leads to Sources.
  - Maintenance and Ownership lead to Maintenance.
- **Way back.**
  - **Explorer.** The `[data-tree-root]` row leads to `tree/HEAD`. It has `aria-current="page"` at the root and none inside `src/fmt`.
  - **Breadcrumb.** The first preview showed the Security breadcrumb root leading to `overview/HEAD`. The cause: `LENS_VIEW` was keyed "Security posture", but the frame is called "Security". After the fix, it leads to `#/code/github.com/golang/go/security/HEAD` on both gateways.
- **Images.**
  - **ahto's own README.** Its webp and png load from `/api/raw/v1/.../blob/<oid>`, with naturalWidth 2000 and 1600. They are lazy, so the check scrolls to them first.
  - **golang/go's Gopher image.** It is an outside image. Before a click, it shows "Show image from golang.org". After a click it is an `img.md-img` with `referrerPolicy="no-referrer"`, drawn 244 px wide at 390 px. The demo sends no CSP that blocks it.
  - **SVG from the repository.** It shows its alt text. `/raw` sends SVG as `text/plain` with `nosniff`, because `served` in `src/source/raw.go` lists no SVG type. This was asked of the ahto session on 2026-11-27.
- **History order.**
  - **The order is right.** The rows are newest first and match GitHub's order. Three rows in a row read 2018-02-12 because three commits landed that day. With the minute shown, they read 20:13, 20:09 and 20:05.
  - **One difference from GitHub.** d814c2be is listed on GitHub but not by ahto. `ListHistory` follows first parents, and d814c2be reached the line only through the second parent of merge b83d7f72. Passed to the ahto session as information.
  - **The Explorer's "42".** It is the line count of the open file, not a commit count.
- **Layout.** `scrollWidth` was 390 at 390 px on every page, and there were no page errors.
- **One transient 502.** It came on the demo's first folder-level grade, for `src/fmt`. A retry graded fine on both gateways; it came from the cold load.
- **Tests.** tsc is clean, and `npm test` passed 305 with 0 failing.

## What it means

- Reports 1 to 3 were UI gaps and are fixed.
- Report 4 was not a sorting bug. Same-day rows now show the minute, so their order reads as one.
- Two things are the gateway's to change, not the UI's:
  - SVG on `/raw`.
  - Whether the history should list commits that only side branches hold.
