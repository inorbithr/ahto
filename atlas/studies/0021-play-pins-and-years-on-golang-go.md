---
kind: study
number: 21
title: Play, pins and years on golang/go
status: done
date: 2026-11-27
public: false
summary: "Measured in headless Chrome: Play now starts at golang/go's first commit (1972-07) with the marker at the left edge, waits for each frame, resumes after Pause; pins work on the demo; every year is reachable; the 1972 to 1988 commits are real history."
---

## Question

Do the fixes in RFC 0017 and ADR 0010 behave as the owner asked, on a large repository and on both
kinds of gateway? And are golang/go's 1972 dates a bug (owner, 2026-11-27: "how come on local machine
there are 1972 for code this is a straight forward bug for golang/go")?

## Method

- **Gateways.** The owner's Vite on :8081 talks to a local, private gateway. A preview Vite on :8095
  talks to the public demo API.
- **Driving the page.** A headless Chrome over CDP opened `#/code/github.com%2Fgolang%2Fgo` and read the
  time marker (`span[data-time-marker]`: its title and its `left` percentage), the Play button's label
  and the year select.
- **Checking the dates.** The 1972 dates were checked against GitHub:
  `gh api repos/golang/go/commits?until=2000-01-01`.

## Findings

All on 2026-11-27.

- **Play, :8081, golang/go at 79b2cf9.**
  - Before Play, the marker is at 2009-06 (13.27%).
  - 0.15 s after Play, the marker is at 1972-07, `left` 0.31%, the absolute beginning. The label reads
    "Reading the history…".
  - Frames went 1972-07 (7d7c6a9) → 1988-04 (t+4 s) → 2008-03 (t+7 s) → 2008-06 (t+12 s). Each one came
    after its reads, not on a fixed timer.
  - Pause at 2008-06 (0b6e6af), then Play: it went on 2008-07 (57fcdcc) → 2008-08 → 2008-10. The axis
    stayed put and there were no page errors.
- **Years, :8081, at the tip.**
  - The chips are All time, 2026, 2025, 2024, 2023 and 2022.
  - "Earlier years" lists 2021 back to 2008, then 1988, 1974 and 1972.
  - Picking 2012 shows Changes 3,753 and People 184.
- **Pins, :8095 (the public demo), dark.**
  - Pinning nodejs/node stores `["github.com/nodejs/node"]` in the browser.
  - Home then shows nodejs/node first, with "Unpin nodejs/node from Home".
- **Phone, 390 px, light, :8081.** `scrollWidth` is 390 on Code and Home, so nothing scrolls sideways.
  The pin buttons are present and the year chips wrap to two rows.
- **The 1972 dates are real.** golang/go's history begins with four commits before 2008:
  - 7d7c6a97f8, 1972-07-19, Brian Kernighan, "hello, world"
  - 0bb0b61d6a, 1974-01-20, "convert to C"
  - 0744ac9691, 1988-04-01, "convert to Draft-Proposed ANSI C"
  - d82b11e4a4, 1988-04-01, "last-minute fix: convert to ANSI C"

  The next commit is from 2008. The UI shows each commit's
  author date as recorded, so the dates stay.
- **Tests.** `npx tsc --noEmit -p .` is clean, and `npm test` passes 303 of 303. That includes
  `test/pins.test.ts` (parsing, toggling, the Home order).

## Conclusion

Every point the owner raised works on the private gateway, and pinning also works on the public one.
No change is needed for the 1972 dates. The time bar already squeezes the 1988 to 2008 gap, so those
four commits do not stretch the axis.
