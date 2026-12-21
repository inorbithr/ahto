---
kind: study
number: 141
title: The tester link tag never wrote ahto's tester proxy setting
status: built
date: 2026-12-21
public: true
summary: "The ahto_tester_link tag configured only Caddy: the ahto.yaml task is tagged ahto_config, so ahto never trusted the proxy's header. The tag now adds or removes its own marked block under the one protocol.limits of the existing file."
---

# What was asked

Make `--tags ahto_tester_link` turn the temporary tester link on at an existing host without wiping the sign-in blocks (PRD 0017, RFC 0032, ADR 0090).

Diagram: art-4bcbc7a3d18c1b369c57

# What was found

- `roles/ahto/tasks/main.yml` tags "Write /etc/ahto/ahto.yaml" `ahto_config` only, so the tester link tag never set `protocol.limits.tester_proxy` and ahto would not trust the header (2026-12-21).
- `--tags ahto_config` re-renders the whole file, which on an existing host drops the identity block (`identity.yml`, blockinfile) and the p2p block (`p2p_block.yml`) and so switches sign-in off.
- The identity block already holds `protocol.limits`; a second `limits:` is a duplicate key and stops ahto.

# What was decided

The tag edits only its own marked block with `blockinfile`, as identity and p2p do: before the identity block's own end marker (inside its `limits:`), or under `protocol:` with its own `limits:`, decided from the parsed file (the real file has a `lake.limits` too, so a bare `limits:` line must never be the anchor); a `protocol.limits` of anyone else stops the run before the write; the write is checked by a parse that refuses a repeated key; a setting already outside the block is kept; off removes only the block; the play asserts from the parsed file that `protocol.limits.tester_proxy` is as asked and `lake.limits` and `protocol.limits.tester` did not move.

# What was built

`tasks/tester_link_config.yml`, `tests/tester-link-config.yml` (in `scripts/deploy-check.sh`), README and ADR 0090 notes.

# What stays unproven

Not run on a host (restart, ownership, a hand-written `limits:` with other indentation). Only a scratch file was tested on the Mac.
