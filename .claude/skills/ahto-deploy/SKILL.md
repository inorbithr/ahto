---
name: ahto-deploy
description: How and where ahto is deployed - the public demo (demo.ahto.dev) and the ahto.dev site. Use before any deploy, Caddy change, or question like "how/where is this deployed".
---

# Deploying ahto

## Only the ahto session deploys (owner, 2026-11-26)

- **The demo server's address stays with the ahto session.**
  - It never enters any other session, in any form: not as a shell variable, not in a message, file, commit, or skill.
  - Don't ask for it and don't look for it. Never read `~/.ssh/config`.
  - Mask IPs in anything you print.
- **Every other session sends its deploys to the ahto session** with `iohr-agents send <ahto session> "..."`. Run `iohr-agents list` to find it: it's the session in `~/development/projects/ahto`.
  - **Demo UI:** name the commit on ahto's `main` to ship. The ahto session builds it and runs `UI=1 scripts/deploy.sh`.
  - **ahto.dev site:** it deploys only from ahto-site's `main`. Merge the change there first, then ask the ahto session to deploy it.
- **Server upgrades are the agents' job, not the owner's** (owner, 2026-11-26).
  - When the server needs a package upgrade, such as Caddy, the ahto session does it.
  - Before the upgrade, it backs up the config. After, it validates the config and checks both sites.
  - Other sessions send the version and the feature it's needed for to the ahto session.

## The demo server (demo.ahto.dev)

- Hetzner CPX42, Ubuntu, root over ssh. Both ahto.dev and demo.ahto.dev sit behind Cloudflare.
- First-time setup is `scripts/demo-server.sh`, run on the server as root.
  - It installs Caddy and ufw.
  - It creates the `ahto` user and writes `/etc/ahto/ahto.yaml` with `public: true`.
  - ahto listens on 127.0.0.1:8080. Caddy serves the UI and proxies `/api/*` to ahto.
  - The proxy sends `X-Forwarded-Prefix /api`, so `/api/openapi.json`, `/api/llms.txt` and `/api/agent` give paths that resolve behind Caddy (`atlas/rfc/0012`). `deploy.sh` does not rewrite the Caddyfile: after a change to the Caddy block in `demo-server.sh`, the ahto session applies it on the server by hand (back up `/etc/caddy/Caddyfile`, edit, `caddy validate`, `systemctl reload caddy`, check both sites).
  - `/docs/*.md`, `/llms.txt` and `/llms-full.txt` (files in the UI's dist) have their own handle: a missing one is a 404, not `index.html`, and `.md` goes out as `text/markdown`. `try_files` in the main handle would rewrite them to `index.html` first, so this cannot be a matcher inside it.
- The ahto session runs every later deploy from this checkout. It rsyncs the source to `/opt/ahto/src`, builds there, and restarts ahto:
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
  - The Mac's rsync is openrsync. It has no `--chown` and no `--chmod`, and it would leave the Mac's uid on the files. Send with `rsync -rlt`, then on the server run `find /srv/ahto-site -path /srv/ahto-site/speed -prune -o -exec chown root:root {} +`. `speed/` stays owned by `ahto:ahto`.
  - Deploy from a fresh clone of ahto-site `main` in the scratchpad, never from the shared `../ahto-site` checkout.
- The Caddy site file is `deploy/ahto.dev.caddy`, imported from `/etc/caddy/sites/`. Run `caddy validate --config /etc/caddy/Caddyfile` before `systemctl reload caddy`.
- **The page needs Caddy 2.7.0 or later** for the `readFile` template function, which Caddy added in v2.7.0. It isn't in v2.6.2 or v2.6.4.
  - Since 2026-11-26 the server runs Caddy v2.11.9 from the official Caddy apt repository. Before that it ran Ubuntu's 2.6.2, where the page answered 500.
  - The ahto session does later Caddy upgrades from that repository.
  - Before deploying a page that uses `readFile`, the ahto session checks that `caddy version` reports 2.7.0 or later.
- Plan and history: `../ahto-site/atlas/prd/0001-ahto-dev-front-page-and-demo-hosting.md`.
- The decision record: `../ahto-site/atlas/adr/0001-ahto-dev-renders-live-speed-numbers-with-caddy-templates.md`.

## After every deploy

- Check that `https://demo.ahto.dev/` and `https://ahto.dev/` answer 200.
- Run the `ahto-public-safety` check on the live page and its bundle.
- Record what shipped (commit, time, checks) in the PRD or study that the change belongs to.

Keep this file current: when a path, command, or version above changes, edit it in the same PR.
