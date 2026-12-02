---
kind: adr
number: 37
title: The speed scripts read the load average from one place
status: accepted
date: 2026-12-02
public: false
summary: "scripts/lib/host.sh holds loadavg(), sourced by speed.sh and speed-publish.sh. The macOS and Linux branches were copied in both."
---

## Context

`scripts/speed.sh` (`loadavg`) and `scripts/speed-publish.sh` (`load`) each carried the same
macOS (`sysctl -n vm.loadavg`) and Linux (`/proc/loadavg`) reader. CPU count and memory are
read only in `speed.sh`, so there was nothing else to share.

## Decision

`scripts/lib/host.sh` defines `loadavg()`. Both scripts source it by a path resolved from
the script's own location, so they work from any directory and from the checkout the
systemd and launchd jobs run in. Host facts that a second script needs later belong in the
same file.
