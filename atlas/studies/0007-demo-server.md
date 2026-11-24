---
kind: study
number: 7
title: The demo server
status: running
date: 2026-11-24
public: false
summary: "A read-only ahto demo with the Linux kernel, Go and Rust on one Hetzner CPX42, and what the kernel crawl costs."
---

## Asked (owner, 2026-11-24)

A demo server for ahto, "most likely with few big repositories like kernel, go, rust", where a
visitor "cannot edit anything, see settings or things like that", and which hosts the site
too. Is a Hetzner CPX42 enough? Then, with the server in hand: "setup the server and lets just
get it working on it".

## Found

- The server: Ubuntu 26.04.1, kernel 7.0, 8 vCPU, 15 GiB RAM, 301 GB disk (a CPX42:
  8 vCPU, 16 GB, 320 GB). Measured 2026-11-24.
- ahto builds on it in 36 s with cgo and the duckdb_arrow tag (Go 1.27.4, gcc 15.2,
  git 2.53.0, DuckDB v2.0.1).
- Read-only needs no code. `protocol.rpcs.deny` removes an rpc from every surface (REST,
  JSON-RPC, MCP, gRPC, GraphQL, the function upload). Denying the seven rpcs that change
  the lake or run code leaves 27 of 34. Checked through Caddy on 2026-11-24:
  - `POST /v1/source/repositories`: 405, the route does not take POST;
  - `POST /v1/functions`: 405;
  - JSON-RPC `source.AddRepository`: "no rpc is named source.AddRepository".
- The query engine is already locked down (`LockDown` in `src/query/browse.go`): DuckDB
  reads only the lake directory, has no network, and cannot change its configuration.
  It has no memory or time limit of its own, so the systemd unit caps the process at
  10 GB.
- A crawl of torvalds/linux from the office Mac filled the shared office uplink in about
  2 minutes on 2026-11-24 (router RTT 847 ms, the website 12 s). Big crawls run on the
  server.
- Ports 80 and 443 are open in ufw, and Caddy answers on the server. From outside they
  time out, and tcpdump on the server sees no SYN. The block is upstream of the server,
  most likely a Hetzner Cloud Firewall that allows only ssh. The owner opened port 80 in
  the Hetzner console on 2026-11-24. After that, from outside: the UI 200, `base/info` 200,
  `ListRepositories` 200, and every write refused. Port 443 is still closed, which does
  not matter until there is a domain.

## Decided

- One lake, `/var/lib/ahto/lake`, for every demo repository: `ahto serve` reads one lake,
  and reading several lakes (lake locations) is not built.
- ahto listens on 127.0.0.1:8080 only. Caddy serves the built UI from `/opt/ahto/ui` and
  sends `/api/*` to ahto with the prefix stripped, the same as the vite dev proxy.
- `protocol.allow_remote: true`. The local-only guard checks the Host and Origin headers.
  Caddy passes on the visitor's, so with the guard on, every API call answered 403 (seen
  2026-11-24). The listener stays on loopback and ufw does not open 8080, so only Caddy
  reaches ahto.
- `public: true` and `AHTO_ENV=production`; `lake.git.allow_local: false` and
  `local_logins: false`, because the server crawls public repositories only.
- Plain HTTP on :80 until there is a domain. `DOMAIN=<name> scripts/demo-server.sh`
  then turns on Caddy's automatic HTTPS.
- `lake.sync_interval: 1h` and `lock_timeout: 6h`, so the server's sync waits for a crawl
  instead of failing.
- A CPX42 is enough to start with. The numbers below decide whether it stays enough.

## Built

`scripts/demo-server.sh` sets up a fresh server as root and can run again after any
change. It:
- creates the `ahto` system user and the lake;
- writes `/etc/ahto/ahto.yaml` with the deny list;
- writes the systemd unit, sandboxed (`ProtectSystem=strict`, `MemoryMax=10G`);
- writes the Caddyfile;
- turns on ufw for ssh, 80 and 443;
- starts both services.

The binary and the UI are copied over first: the source with rsync and `go build` on the
server, the UI dist from `ui/app`. `scripts/deploy.sh <user@host>` does this after every
change (owner, 2026-11-24: build locally, copy to the server, rebuild and restart): it sends
the checkout, builds with cgo and the `duckdb_arrow` tag on the server, swaps the binary,
restarts `ahto` and prints `systemctl is-active`. `UI=1` sends the built UI too. The host
is an argument and is never written in the repository.

The demo crawls run as the `ahto` user in the transient unit `ahto-crawl-demo`, one after
another: linux, then go, then rust. Each one writes `/usr/bin/time -v` and the lake size
next to the lake.

## Kernel crawl (2026-11-24)

Running. The fetch reached 6.2 GB of the mirror about 2 minutes after the start at
18:11:07Z.

## Not done

- A domain and HTTPS. That needs port 443 open in Hetzner's firewall too.
- The UI's read-only mode, which hides settings and edit controls. That is ahto-ui's
  work.
- A memory and time limit per SQL query.
- GetCommit, blame and owners still show author emails. They are public in git for these
  repositories, but they should be hidden on the demo like they are in query answers.
