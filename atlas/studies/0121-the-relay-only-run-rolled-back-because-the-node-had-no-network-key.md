---
kind: study
number: 121
title: The relay-only run rolled back because the node had no key for the network
status: done
date: 2026-12-17
public: true
summary: "ahto refuses to start p2p on a network it has no key for. The relay-only deploy run (--tags ahto_relay) added the p2p block and restarted ahto without making that key, so ahto did not answer /healthz and the run restored the old config. The run now makes the key (ahto p2p init, as the service user, once) and prints the peer ID before it changes the config."
---

## What was asked

The relay-only run rolled back on a real demo host. Find why and fix the role (PRD 0013, RFC 0051, ADR 0008).

## What was found

- Reproduced 2026-12-17 with the p2p block and no key file: `p2p: no key at <data dir>/ahto/p2p/<network>.key; run ahto p2p init` (src/p2p/key.go:43).
- docs/p2p.md ("A demo organization", step 2) says the node makes its key with `ahto p2p init --network <id>`; the role never did.
- The key file sits in `<home>/.local/share/ahto/p2p/` (src/internal/datadir/datadir.go, src/p2p/settings.go KeyPath). The unit runs as `ahto` with no XDG_DATA_HOME, so systemd's HOME (the user's passwd home) decides it.
- `ahto p2p init --network <id>` works before the network is in the config and prints the peer ID and the file path, not its content.
- `init` is the right command for a CA-admitted network too: the key is the node's own, and the CA owner admits its peer ID.

## What was decided and built

tasks/relay.yml, before the config change: look up the service user's home, run `ahto p2p init --network <id>` as that user with `AHTO_ENV=production`, `HOME` set to that home and `XDG_DATA_HOME` empty (`creates:` the file, so a second run does nothing; no_log so none of its output is kept), then print `ahto p2p id --network <id>` as the peer ID. tests/relay-only.yml checks the command, flags, environment, path, idempotence and the peer ID against a stub `ahto`.

## What stays unproven

Not run on a real host: the switch to the `ahto` user through sudo, and the real binary under the unit's sandbox (ProtectHome, ReadWritePaths=/var/lib/ahto, which covers the path).
