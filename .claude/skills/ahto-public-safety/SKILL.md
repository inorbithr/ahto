---
name: ahto-public-safety
description: What must never appear on the public demo or ahto.dev, and how to check a build or a live page for it. Use before shipping any UI or site change and after every deploy.
---

# Nothing private on public pages

## Never show or ship these

- **The repository.** It's private. Never link it, never ship its URL, and never call ahto open source.
- **Other private links and places.** `pages.dev` preview links, server hosts and IPs, and local paths.
- **Personal data.** Emails, and anyone's name or address taken from git data, unless the owner has decided that view may show it.
- **Secrets.** Tokens and keys.
- **Made-up numbers.** Every number on a page comes from a real measurement.

## Rules (ADR 0005, Study 0017)

1. **A constant in UI source ships in the bundle**, even when the page hides it. So a private value never goes into `ui/app/src` at all. If a private server needs one, the gateway serves it at run time.
2. **"Is this server public?" comes from `GetInfo.public` only.** A view that behaves differently on a public server waits for GetInfo first.
3. **The server enforces public mode too.** `GetInfo` empties `listen`, `GET /v1/base/update` answers 403, and settings saves are refused. The UI must not offer anything the public server refuses.

## Docs pages

The web app's docs come from `README.md` and `docs/*.md`. A line between
`<!-- private:start -->` and `<!-- private:end -->` never leaves the repository, and the UI
build fails on a kept line that names the repository or a `pages.dev` host. Images and
links to files that are not docs pages keep only their text.

## Check a build (run this before every deploy)

```sh
grep -rlE '0x19|pages\.dev' ui/app/dist && echo LEAK
grep -rhoE '[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[a-z]{2,}' ui/app/dist | sort -u   # review every hit
```

For the site, run the same two checks on `../ahto-site/dist`.

## Check the live page

- Fetch the page, its main bundle, and every chunk it loads, and run the same greps on them.
- On the demo, open About and Settings in headless Chrome. There should be:
  - no update button;
  - no `/base/update` request;
  - no repository link and no host address.
- Mask IPs in any output you print.

Keep this file current: when a new kind of leak is found, add it here and to the study that records it.
