---
name: ahto-deploy
description: How and where ahto is deployed - the public demo (demo.ahto.dev) and the ahto.dev site. Use before any deploy, Caddy change, or question like "how/where is this deployed".
---

# Deploying ahto

## The host is never written down

- The demo server's address is passed as an argument and never written to a file, commit, message, or skill. That's the owner's rule, and `scripts/deploy.sh` follows it.
- If you don't have the address, ask the owner to run the command with `! <command>`. The ahto agent won't share it either.
- When you have it, keep it in a shell variable only, and mask IPs in anything you print. Never read `~/.ssh/config`.

## The demo server (demo.ahto.dev)

- Hetzner CPX42, Ubuntu, root over ssh. Both ahto.dev and demo.ahto.dev sit behind Cloudflare.
- First-time setup is `scripts/demo-server.sh`, run on the server as root.
  - It installs Caddy and ufw.
  - It creates the `ahto` user and writes `/etc/ahto/ahto.yaml` with `public: true`.
  - ahto listens on 127.0.0.1:8080. Caddy serves the UI and proxies `/api/*` to ahto.
- Every later deploy runs from this checkout. It rsyncs the source to `/opt/ahto/src`, builds there, and restarts ahto:
  - `scripts/deploy.sh root@<host>`: source only.
  - `UI=1 scripts/deploy.sh root@<host>`: also ships `ui/app/dist`.
  - `UI=1 UI_DIST=<dir> scripts/deploy.sh root@<host>`: ships a UI you built elsewhere. Prefer a clean `git archive` export of the pushed commit, because the shared checkout carries other people's edits.
- UI assets go first and without `--delete`, so open tabs keep their lazy chunks. Assets older than 7 days are pruned.
- Background: `atlas/studies/0007-demo-server.md`.

## The ahto.dev site (repo inorbithr/ahto-site, checkout ../ahto-site)

- Built with `mise run build` into `dist/`. Tests: `mise run check`. Preview locally with `mise run serve` (port 8094, fixtures).
- The live files are in `/srv/ahto-site`. The live speed numbers are in `/srv/ahto-site/speed/` and are written on the server. **Never delete `/srv/ahto-site/speed`.**
  - Send `dist/assets` without `--delete` first.
  - Then send the rest with `--delete --exclude /assets --exclude /speed`.
- The Caddy site file is `deploy/ahto.dev.caddy`, imported from `/etc/caddy/sites/`. Run `caddy validate --config /etc/caddy/Caddyfile` before `systemctl reload caddy`.
- The page uses Caddy's `readFile` template, which needs Caddy 2.7 or later. The Ubuntu package is 2.6.2, where the page answers 500.
  - Upgrade from the official Caddy apt repository (the cloudsmith stable repo).
  - Check that `caddy version` is 2.7 or later before you ship a page that uses `readFile`.
- Plan and history: `../ahto-site/atlas/prd/0001-ahto-dev-front-page-and-demo-hosting.md`.

## After every deploy

- Check that `https://demo.ahto.dev/` and `https://ahto.dev/` answer 200.
- Run the `ahto-public-safety` check on the live page and its bundle.
- Record what shipped (commit, time, checks) in the PRD or study that the change belongs to.

Keep this file current: when a path, command, or version above changes, edit it in the same PR.
