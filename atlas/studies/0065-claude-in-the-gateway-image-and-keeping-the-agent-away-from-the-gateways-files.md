# The claude program in the gateway image, and keeping the agent away from the gateway's files

- Date: 2026-12-09
- Owner decision: put the claude program in the container and sign in to Claude inside it once, for the gateway on the owner's Mac, so local agent runs can start (part of the microVM and terminal goal)
- Fix: this change (PR to be numbered when opened)

## What was asked

1. Can the published image carry an agent program, and does the claude CLI run on Alpine (musl)?
2. Safety first: a run executes as the gateway's user and can read /data (node key, write token, sessions). What keeps the agent away from them today? If nothing, fix it before the image change ships. And how does a subscription sign-in work in a container with no browser, where is it stored, and how does it survive the image swap?
3. Draft the owner steps (nothing done).

## What was found (origin/main d1b1c443, 2026-12-09)

**The CLI runs on musl.** The vendor ships a musl build per architecture (`linux-x64-musl`, `linux-arm64-musl` in `https://downloads.claude.ai/claude-code-releases/<version>/manifest.json`; the vendor's install.sh picks it when it sees musl). Version 2.1.341 (build 2026-12-09) in a throwaway container from the new image target on Alpine 3.22, arm64: `claude --version` printed `2.1.341 (Claude Code)`; `ldd` shows only `/lib/ld-musl-aarch64.so.1`. It is a self-contained binary: no glibc, no Node. The only extra package is `bash` (the CLI needs bash or zsh; Alpine has neither, and the vendor's Alpine note says the same). Cost: the binary is 317 MB (arm64) or 296 MB (amd64); the image built from the v0.2.1 release archive is 730 MB with it (ahto binary 164 MB). Attack surface: one vendor binary we cannot audit, on the image only when the claude target is chosen; the default image is unchanged. Linux binaries are not individually code-signed; integrity comes from the SHA-256 in the signed manifest (the vendor documents a gpg-signed manifest from 2.1.89), which the Dockerfile pins.

**Nothing kept the agent child away from /data.** `src/agent/process.go` `runProcess` starts the CLI with `exec.CommandContext` and no `SysProcAttr` credential: same uid as the gateway. The environment is scrubbed (`childEnv`, `src/internal/childenv`: an allow list, so keys in ahto's environment do not reach the child), but that list passes `HOME` and `XDG_*`, which in the image are `/data` and `/data/share`: the CLI's HOME was the gateway's data folder. The CLI's permission mode (`dontAsk`, `acceptEdits`) is the CLI's own rule, not the operating system's. Task.Sandboxed uses the CLI's sandbox, which on Linux needs tools the Alpine image does not have. The microVM path (`src/agent/sandboxed.go`, Firecracker) protects dispatched runs only; a local run is on the host path. `src/internal/confine` of PR #1373 is not on main, uses bubblewrap and user namespaces for the bench grader, and Docker's default seccomp profile refuses user namespaces to a process without CAP_SYS_ADMIN, so it would not work in the image either. What does protect the files: the gateway writes its secrets 0600 in 0700 folders (`src/p2p/key.go`, `src/settings/settings.go` WriteFile via atomicfile, `src/internal/datadir`), so a different user cannot read them. It had no other user to run as.

**Sign-in without a browser** (vendor docs, 2026-12-09, code.claude.com authentication and setup pages). `claude auth login` prints a login link; when the browser shows a code instead of redirecting, it is pasted at the terminal prompt `Paste code here if prompted`, so the browser can be on another machine. `claude setup-token` makes a one-year token to put in `CLAUDE_CODE_OAUTH_TOKEN` (not saved anywhere; subscription only); ahto already passes that variable through, but a token in the gateway's environment is a secret in the container's configuration, so the sign-in is preferred. On Linux the sign-in is stored in `~/.claude/.credentials.json`, mode 0600 (or under `CLAUDE_CONFIG_DIR` when set). `claude auth status --text` shows when it ends; a subscription sign-in is not forever. I did not perform any sign-in.

## What was decided

- One fix for the agent child, in the shared code path: a new setting `agents.run_as` (`AHTO_AGENTS_RUN_AS`), the user the CLI programs (claude, codex) run as. `runProcess` starts the child with that uid and gid and no supplementary groups; its HOME and `XDG_*` are replaced by that user's, so the CLI keeps its sign-in in its own home. No fallback: root, the gateway's own user, an unknown user, or a failed switch (missing capabilities) refuse the run (`ErrNotReady`); the CLI is never started as the gateway's user when `run_as` is set. Default empty, so nothing changes for a Mac or Linux install without it.
- The container needs the gateway to switch user without being root. The image gives the `ahto` file the capabilities `cap_setuid,cap_setgid,cap_chown` (file capabilities, set with `setcap` in a stage of their own; BuildKit keeps them through `COPY --from`, checked). They are in the gateway process only: the child is started by an exec of a file with none, so it holds none, shown below. CAP_CHOWN is for the agent's home on an existing volume (a named volume is filled from the image only when empty), the run's empty working folder and the private MCP config file.
- The sign-in home is `/data/agent` (user `agent`, uid 10002), on the volume, 0700, owned by `agent`. The gateway cannot read it; `/data` stays traversable (0755) as the volume already is.
- Image: two new targets, `claude-release` (from a release archive) and `claude-source`, with the program pinned by version and SHA-256 per architecture, a managed settings file (root-owned) turning off the CLI's self-update, `bash`, and `AHTO_AGENTS_RUN_AS=agent`. The default target and the `release` target are unchanged and last-stage order is kept (`source` last).
- Rejected: running the CLI under bubblewrap (needs user namespaces, refused by Docker's default profile); a setuid-root helper in the image (a bigger target, and it fails under `no-new-privileges` the same way file capabilities do); putting the sign-in in `CLAUDE_CODE_OAUTH_TOKEN` in the container's environment (a long-lived secret in `docker inspect`).

## What was built and proved

Code: `src/agent/runas.go` (resolve and refuse, environment, home), `src/internal/procgroup/runas_unix.go` and `runas_other.go` (`RunAs`), changes in `cli.go` (`start` resolves the user; `startAs`), `process.go`, `claude.go` (the private MCP config file is handed to the run user), `registry.go` (the setting reaches every CLI agent), `settings.go` (`RunAs`). Tests (`src/agent/runas_test.go`): refusals, environment, fail closed for claude and codex with the CLI never started, and a root-only test (`AHTO_TEST_RUN_AS`) that a run as another user is denied a 0700 folder and sees its own HOME. Go tests and golangci-lint pass on `src/agent` and `src/internal/procgroup`.

Throwaway containers on the image built from the v0.2.1 archive (the code under test was a small program holding the same `runas.go` code and the same `Credential` call, because the full gateway needs a cgo build; the real gateway with this code was not run in the image):

| Check | Result |
|---|---|
| `getcap /usr/local/bin/ahto` in the built image | `cap_chown,cap_setgid,cap_setuid=ep` (survived COPY --from) |
| gateway user reads a 0600 file in a 0700 folder | reads it |
| child as `agent`: `id`, `$HOME` | uid 10002, `/data/agent` |
| same child reads that file | `Permission denied` |
| same child writes its home | yes; `CapEff` and `CapPrm` are all zero in the child; no `XDG_*` |
| `/data/agent` after the first run | `drwx------ agent agent`; a second run works |
| `run_as` root, or `ahto` itself | refused |
| started with `--cap-drop ALL` | the file with capabilities does not start at all (exec: operation not permitted) |
| started with `no-new-privileges` | the capabilities are ignored; the switch fails (a run is refused) |

A bug the proof found: the first version chowned the home and then chmod-ed it, which the gateway cannot do after the handover; the order is now mode first, owner last, and a loose home that it no longer owns is refused.

## Limits

- Dir: a run in a folder the caller names (`Task.Dir`) now runs as `agent`, which must be able to read (and for `workspace_write`, write) that folder. That is the point, and a cost: such folders need the right owner or mode.
- Folders of the gateway that are not 0700 can be listed by `agent` (names only; the files that matter are 0600). A gateway config file or bearer token somebody wrote with a wider mode is readable. Keep secrets 0600.
- Capabilities: an operator who runs the claude image with `--cap-drop ALL` gets a gateway that does not start; with `no-new-privileges` it starts and every run is refused. Both fail closed. Defaults work.
- Compromise of the gateway process itself is still full compromise of the container (it holds CAP_SETUID); this change protects the gateway from its agent, not the reverse.
- The CLI and its sign-in are the vendor's; updates are by a new image tag (a bump of version and both checksums).
- The workflow that builds images (`.github`) is not changed here: the new targets are not built by CI yet. Adding them to the release job needs a workflow audit.

## DRAFT owner steps (nothing done; for the owner's decision)

1. Build the image with the claude target for the gateway's version (the update skill's build command with `--target claude-source` added; the tag is the owner's choice, for example `ahto:claude`). The default image is not changed.
2. Start the container from it with the same volume and the default capabilities. Environment: `AHTO_AGENTS_ENABLED=true`. `AHTO_AGENTS_RUN_AS=agent` is already set by the image. Nothing else is needed for claude: auth defaults to `subscription`, model `claude-sonnet-5-5`.
3. Sign in once, inside it: `docker exec -it -u agent <container> claude auth login`, open the link on any browser, paste the code. Check with `docker exec -u agent <container> claude auth status --text`.
4. Check: `GET /v1/agents` shows `claude` with ready true and the version `2.1.341 (Claude Code)`; start a short read-only ask.
5. A container swap that keeps the volume keeps the sign-in (`/data/agent`). When `auth status` says the sign-in ends, repeat step 3.
