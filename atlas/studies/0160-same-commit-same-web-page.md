---
kind: study
number: 160
title: Same commit, same web page
status: built
date: 2027-01-01
public: true
summary: "The web build took its time from the clock, so two builds of one commit gave two different bundles and two different programs. It now takes the commit's time. The release overview check also refuses relative links, which lead nowhere on a release page."
---

## What was asked

1. The same commit must give the same web page.
2. The overview of a release must not carry a link that leads nowhere on its release page.

Diagram: art-e6a2edf0c22a28cc519d (artifacts/diagrams/same-commit-same-web-page.json)

## What was found (2027-01-01, main at 2252a5139)

**The build time.** The published 0.2.21 program and the rehearsed build of the same commit
differ only in build ids and in the web pages' own build time.

- `ui/app/vite.config.ts:158` defines `__UI_BUILT_AT__` as `new Date().toISOString()`.
- `ui/app/src/views/about.tsx:44` and `:285` show it: in the copied details and as "Built".
- The release builds the web app in its own job (`web-app` in `.github/workflows/release.yml`),
  once per run, so the rehearsal and the release each stamped their own time.
- The text sits in one chunk, and the file names carry content hashes. A changed time
  renames that chunk and everything that names it: two builds a few seconds apart differed
  in the names of many files under `assets/` and in the HTML pages.

**The link.** `docs/releases/v0.2.21.md:9` links `../security.md`. The file is right where it
lies in the repository. The release workflow publishes its text as the release notes, and
there the link leads nowhere. `scripts/release-overview-check.sh` checked the shape only.

## The repair

- `ui/app/vite.config.ts`: the time is `SOURCE_DATE_EPOCH` when it is set, else the commit
  time of `HEAD`, else the text `unknown`. The clock is not read. The release workflow is
  unchanged: its checkout has the commit.
- The image build has no `.git` in its context. `mise run docker:build` passes the commit
  time as the build argument `SOURCE_DATE_EPOCH`, beside the version it already passes, and
  `deploy/docker/Dockerfile` declares it in the stage that builds the web app. A plain
  `docker build` without it shows `unknown`.
- The About page says that the time is the commit's.
- `scripts/release-overview-check.sh` refuses a link that is not a full address, a `mailto:`
  or an anchor. The first job of the release runs it, the rehearsal's too. The link in
  `docs/releases/v0.2.21.md` is now the full address at the tag.
  Refusing was chosen over rewriting the links: rewriting needs a second copy of every
  overview and rules for each kind of target.

## Measured (2027-01-01, one Mac)

- Before: two builds of one commit, some seconds apart, differed (`diff -rq` listed 132 files
  or folders).
- After: two builds of one commit were equal byte for byte (`diff -r`, 241 files), and the
  build time in the bundle was the commit's.
- The extended script test fails with the former check (`rel should fail`) and passes with
  the new one.

## What is not proven

- Two builds were compared on one Mac. The same bytes on two different machines, and between
  two release runs, were not checked.
- The image was not built.
- The published notes of 0.2.21 still carry the relative link; this change does not edit a
  published release.
- A source tree without `.git` that lies inside another checkout takes that checkout's
  commit time.
