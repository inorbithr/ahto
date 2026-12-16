---
kind: adr
number: 80
title: Agent programs run as their own user, and the claude image is an opt-in target
status: accepted
date: 2026-12-16
public: false
summary: "A local agent run starts its program as the configured run_as user, never as the gateway's user; the image carries the claude program only in its own targets."
---

## Context

A local agent run started the CLI with the gateway's uid, so the program could read the gateway's node key, write token and sessions, and its HOME was the gateway's data folder. Study 0065 holds the evidence (2026-12-09).

## Decision

1. A new setting `agents.run_as` names the user the claude and codex programs run as. Empty keeps today's behaviour. When set, root, the gateway's own uid or gid, an unknown user or a failed switch refuse the run; the program is never started as the gateway's user.
2. The child gets that user's HOME, a TMPDIR in its own run folder and its own CLAUDE_CONFIG_DIR. The gateway only checks the sign-in home with Lstat (no symlink followed) and never creates, chmods or chowns it.
3. The image gets two extra targets, `claude-release` and `claude-source`, with the vendor program pinned by version and SHA-256 and its self-update off. The default and `release` targets are unchanged.
4. Folding the switch into a smaller helper, and closing the loopback route to the gateway API, are open for the owner (Study 0065, options 1 and 2); nothing of them is in this change.

The binary that holds the capabilities is `root:ahto 0750` and the agent user is outside group ahto, so the agent cannot start it; `/data` is 0711. A test reads the Dockerfile for both (`src/agent/image_test.go`).

## Alternatives rejected

- bubblewrap around the program: needs user namespaces, refused by the default container profile.
- A setuid-root helper in the image: a bigger target, fails under `no-new-privileges` the same way file capabilities do.
- A long-lived OAuth token in the container environment: a secret in the container's configuration.

## Update 2026-12-16

- run_as may not be the data folder's owner: `checkRunUser` takes the uid that owns the gateway's data folder (`dataOwner`, from `datadir.Join`, -1 when unknown) and refuses a run user with that uid, as it does the gateway's own uid.
- Chown through the open file: the MCP config is handed over with `f.Chown` on the open file, and the run folder is opened with `O_DIRECTORY|O_NOFOLLOW` and handed over with `Fchown` on that descriptor (`chownDir`, in `runas_unix.go` with a stub in `runas_other.go`), so a link in place of the path is refused, not followed.
