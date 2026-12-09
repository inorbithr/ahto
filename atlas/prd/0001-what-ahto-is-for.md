---
kind: prd
number: 1
title: What ahto is for
status: accepted
date: 2026-11-22
public: false
summary: Git analytics that runs on your machine, for people and their coding agents, with the whole history of a repository as tables on their own disk.
remote_id: ldoc_01M81TZ9P455S76VGPX09JBN3K
remote_version: 2
remote_number: 1
remote_sha: 8a2dd04c4f973befa4e3b4cb11b340a914a38a1f2d5bb5feffeda504b436a5b7
---

## Problem

Questions about a code base's history (who changed what, when, how it grew, where the risk
is) need either a hosted service that takes a copy of the code, or a pile of `git log`
scripts that are slow on a large repository and give a coding agent nothing to call.

## Users

- Engineers and leads who want answers about their own repositories without uploading them.
- Coding agents that need the history, the symbols and the risk of a repository as tools.
- Security people who want advisories, pinned packages and the code in one place.

## Goals

- One binary, no account and no server: the history of a repository as Parquet tables on
  the user's disk, queried with SQL through the DuckDB engine inside it.
- A second crawl adds only what is new, and a stopped crawl leaves the lake as it was.
- Source files parsed into symbols, imports, calls and syntax trees, in the languages of
  `docs/parsing.md`.
- One question can join any repositories you added, whichever lake holds each one: lake.dir
  and every lake location read as one set of tables, and a repository crawled into two lakes
  shows once (RFC 0004, "Reading several lakes"; ADR 0024).
- Advisories (OSV, CISA KEV, EPSS) next to the code, with the findings at any commit.
- One local gateway for people, programs and agents: MCP, REST, gRPC, JSON-RPC, GraphQL,
  WebSocket and MQTT.
- A web app to look around: code browser, 3D city, canvas, SQL workbench, security pages.

## Out of scope

- Hosting other people's code. The public demo is the one hosted instance, in public mode.
- Standard sign-in (passwords, accounts at a provider) on the gateway. Until 2026-11-26 there
  was no authentication at all: the gateway listens on 127.0.0.1 only, and a loopback caller
  still needs no sign-in. Since 2026-11-26 (the owner's call) members networks get their own
  key-based identity and sessions, designed in RFC 0014.

## Success

- Large public repositories crawl, parse and answer in the demo: Linux, Go, Rust, PHP and
  Node, 2.19 billion rows in 34 tables (demo.ahto.dev, 2026-11-26).
- A repeated crawl of an unchanged repository reports `unchanged` with 0 new objects.

## Status log

- 2026-11-22: project made from the `blank` template by `iohr project init`.
- 2026-11-26: the stub replaced with what ahto is for, from the README and ahto.dev.
- 2026-11-26: the owner lifted the earlier no-authentication limit for the P2P path. Members
  networks get key-based identity (RFC 0014, "completely enterprise", sessions never log
  out); it is not a standard sign-in, and the local gateway stays without one.
- 2026-12-01: joins across repositories in different lakes became a goal; built in RFC 0004,
  "Reading several lakes", with the ownership rule in ADR 0024.
- 2026-12-09: the Docker image runs ahto under tini (#1338). Found: `ahto serve` was PID 1
  (`ENTRYPOINT ["ahto"]`), so nothing reaped the git processes a crawl leaves and signals
  went to a process that had no default handlers as PID 1. Decided: tini from the Alpine 3.22
  package, pinned `tini=0.19.0-r3` (apk checks signature and checksum), in the image itself as
  `ENTRYPOINT ["/sbin/tini", "--", "ahto"]` so every way the image runs gets it, not only
  `docker run --init`; the query-service image does the same. Proved on the Mac with the
  image's runtime layer: PID 1 is tini, `docker stop` ended ahto in 0.3 s with exit 0 and
  `serve-starts.json` `clean:true`.
- 2026-12-09: the docs now say how to upgrade per install method: one "Upgrading" section in
  `docs/getting-started.md`, linked from `docs/commands.md` (`upgrade`), `docs/development.md`
  (release highlights end with an `Upgrade:` line that links it) and the v0.2.1 notes. Found
  (all run 2026-12-09, a throwaway debian container for apt, the released v0.2.0 and v0.2.1
  images and a copy of the v0.2.0 binary for Docker and `ahto upgrade`): the apt repository
  lists only 0.2.1 (the 0.2.0 package is gone, so apt cannot go back); the tap carries only the
  newest `ahto.rb`, no versioned formula; `ahto upgrade` refuses a Homebrew or apt binary and
  names `brew upgrade ahto` or `sudo apt upgrade ahto`; `ahto upgrade --version v0.2.0`
  downgrades a one-line install; image tags `:0.2.0` and `:0.2.1` exist, and recreating the
  container on the same volume kept the lake. `brew upgrade --dry-run` runs Homebrew's
  auto-update first. Decided: one section, not a new page, with the commands not tried listed in
  it. Tap PR #57 is a README change only; upgrades through the tap work without it.
