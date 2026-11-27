---
kind: adr
number: 11
title: README images come from raw and outside images load only on a click
status: accepted
date: 2026-11-27
public: false
summary: "Markdown images that are files of the repository load from the gateway's /raw; images from other hosts wait behind a 'Show image from <host>' button and load without a referrer, so opening a README never contacts a third party by itself."
---

## Context

- The owner, 2026-11-27, on golang/go's README: "can we display images like in this case Gopher image".
  The UI showed `[image: Gopher image]`.
- ahto runs on a person's machine and promises "Nothing uploaded". If a README loaded every image it
  names, opening a private repository could tell a third party its name (in the Referer) and the
  reader's address.
- The gateway already serves blobs at `/raw/v1/<repo>/blob/<oid>`. Those responses carry
  `Content-Security-Policy: default-src 'none'; sandbox` and `nosniff`, and use only the image types
  listed in `served` (`src/source/raw.go`).

## Decision

- **Repository files.** An image whose address resolves to a file of the repository (by `IMAGE_FILE`,
  relative to the Markdown file) becomes a `data-repo-image` placeholder. `useImages` looks up the file
  at the commit on show (`commitOf`, `getFile`) and draws it from `rawHref(rawUrl)`. If it fails to load,
  the placeholder and its alt text come back.
- **Other hosts.** An http(s) image from anywhere else becomes a `data-outside-image` placeholder with a
  "Show image from <host>" button. Only pressing it loads the image, with `referrerPolicy="no-referrer"`.
  Once pressed, that address stays shown for the rest of the page's life.
- **Everything else.** Any other address (`javascript:`, `data:`, an unknown scheme) stays alt text.
- **Badges.** An image inside a link stays a text link. Pressing the button inside one shows the image
  and does not follow the link.

## Consequences

- No image from another host loads by itself. A badge that is not linked, such as solgo's build status,
  shows a "Show image from github.com" button rather than the badge.
- An SVG in the repository shows its alt text until the gateway serves `image/svg+xml`. That is asked of
  the ahto session; the UI does not turn the text into a blob to get around the gateway's choice.
- On the public demo, outside images load from the reader's browser and not through the gateway. The
  demo sends no CSP that would block them (checked 2026-11-27: the Gopher image loads on :8095).
