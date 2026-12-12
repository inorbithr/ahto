# The claude program in the gateway image, and keeping the agent away from the gateway's files

- Date: 2026-12-09
- Owner decision: put the claude program in the container and sign in to Claude inside it once, for the gateway on the owner's Mac, so local agent runs can start (part of the microVM and terminal goal)
- Fix: PR #1411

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
- The container needs the gateway to switch user without being root. The image gives the `ahto` file the capabilities `cap_setuid,cap_setgid,cap_chown` (file capabilities, set with `setcap` in a stage of their own; BuildKit keeps them through `COPY --from`, checked). They are in the gateway process only: the child is started by an exec of a file with none, so it holds none, shown below. CAP_CHOWN is for the run's own working folder and the private MCP config file. It is not for the home: after the security review (below) the gateway never creates, chmods or chowns `/data/agent`.
- The sign-in home is `/data/agent` (user `agent`, uid 10002), on the volume, 0700, owned by `agent`, made by the Dockerfile as root (`install -d -o agent -g agent -m 0700`; a new volume copies it). The gateway cannot read it; `/data` stays traversable (0755) as the volume already is. At each run the gateway Lstat-checks it (`src/agent/runas_unix.go` `checkHome`): a symlink, a non-folder, a folder not owned by the run user or open to others is refused; nothing is followed or changed. A volume made by another image has none; make it once as root (docs/agents.md).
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

## Security review hold (2026-12-09) and what changed

The review held the first version for five reasons. Decided with the owner's supervisor the same day: keep the fixes any design needs, and decide the design (below) before more code.

Fixed in this PR (any design needs them), with tests in `src/agent/runas_test.go`:
- `lookupRunUser` refuses gid 0 and the gateway's own gid as well as uid 0 and its uid (`checkRunUser`, `src/agent/runas.go`).
- TMPDIR is dropped from the gateway's environment and set to the run's own folder (`runProcess`, `src/agent/process.go`); a gateway-set `CLAUDE_CONFIG_DIR` is dropped and the user's own, `<home>/.claude`, is set (`runUser.env`).
- The gateway no longer creates, chmods or chowns `/data/agent`, and never follows a symlink there (`checkHome`; test with a planted symlink).

Not fixed here, open for the owner (the review's other points): the gateway still holds `cap_setuid,cap_setgid,cap_chown` in this version; the run folder is still made by the gateway under its temp folder and chowned (so a file the agent wrote there can be left undeletable by the gateway); the private MCP config is a gateway-made file. A prototype that moves the switch into a tiny helper (`ahto-runas`, `root:ahto 0750`, caps `cap_setuid,cap_setgid` only, fixed user from a root-owned file, fixed environment, run folder and MCP config under `/data/agent/runs/<id>` made and removed by the helper, the MCP config on a pipe) was built and its unit tests passed in a throwaway Alpine container; it is not shipped. It stays on a local branch only and is described in option 1 below.

## The loopback is a hard requirement

Facts (code at this PR's base, 2026-12-09):
- The agent's program shares the container's network with the gateway. A gateway with sign-in off treats a loopback socket as this machine (`src/protocol/http.go` `guard`, `Caller.Loopback`); a write is then let in by `allowWrite` (`src/protocol/invoke.go:64-79`): with `allow_remote` and a non-loopback bind (the image) no write token is minted and a loopback caller writes freely; with a token, the gateway's own page hands it to any GET of `/` (`src/protocol/ui.go:36-41,150-156`). So today an agent run can call every API of the gateway as a trusted local caller, writes included. The write token and the `agents.run_as` uid do not close it.
- The existing per-run credential for the MCP route (`cli/mcpheaders.go:314` `runCredential`, `agent.Dispatch.MCPCredential` at `src/agent/dispatch.go:77`) is used only for sandboxed (microVM) runs (`src/agent/sandboxed.go:484`); a local CLI run uses the saved MCP servers (`src/agent/claude.go` `privateMCPConfig`). It limits what the MCP route lets that run do; it does not stop a direct call to the REST or gRPC routes from the same socket.
- The owner's Mac runs Docker with no KVM, so the Firecracker provider (`src/sandbox/firecracker`, `cli/sandbox.go:91`) cannot run there. The provider interface is `src/sandbox/sandbox.go:32`; no other provider exists.

### Option 1: same container, the gateway holds nothing

Build: the helper above (prototype exists, about 400 lines with tests: `src/runas`, `entrypoint/runas`), a Dockerfile stage for it, gateway side `src/agent/{cli,process,claude,runas}.go` (reuse `procgroup`, `childenv`). To close the loopback, one of:
- (a) a network namespace per run: the helper would `unshare(CLONE_NEWNET)` for the program, which needs `CAP_SYS_ADMIN` that Docker's default profile withholds; or a veth pair needs `CAP_NET_ADMIN`. Not available with the default capability set; adding them widens the container. Rejected unless the owner accepts that.
- (b) the gateway treats the agent uid's connections as remote. On TCP the kernel table `/proc/net/tcp` gives the owner uid of a loopback peer; a prototype (`src/internal/peeruid`, `protocol.Options.RefuseWriteFrom`, `agent.RefuseWriteFrom`, tests pass) refuses writes from that uid or from a peer it cannot place. A unix socket with SO_PEERCRED is cleaner (kernel-given, no table scan) but needs the gateway and every client (the CLI, the UI proxy, `docker exec ahto ...`) to speak a unix socket: `src/protocol` listens on TCP only (`src/internal/loopback` `Serve`); that is new work in the shared listener. Reads stay open under both: everything the repositories hold is readable by the agent.
- (c) a per-run token with read-only scope: the run's MCP credential exists (above) but the REST and gRPC routes would still answer to the loopback socket without it, so this closes the hole only together with (b) or by turning loopback trust off for the run user's uid.
Owner does: rebuild the claude image, create `/data/agent` once on an old volume, start with `--cap-add SETUID --cap-add SETGID` if dropping capabilities, never `no-new-privileges`. Stays exposed: the agent reads the gateway's API; a compromise of the helper or a kernel bug is container-wide; the image carries two file-capability programs only if option 1(a)/(b) is built as above.

### Option 2: a second container holds only the claude program and its sign-in

Build: a small agent container (the `claude-*` Dockerfile target without the ahto binary, with the `agent` home and sign-in volume of its own), and a provider for the existing dispatch path: `Provider` (`src/sandbox/sandbox.go:32`) with `Exec` calls to the agent container over a small authenticated API; the run flow (`src/agent/sandboxed.go:304` `agentRun`, `exec`) and the egress gate (`src/egress/gate.go`) already carry the credential-never-enters-the-sandbox rule, so a provider that is a container instead of a microVM is the smaller part (the Firecracker provider is a big one; a container provider has no image build or KVM). Repositories are mounted read-only into it; no Docker socket in either container (the gateway asks the agent container over a plain API, it does not start containers). Its calls to the gateway come from the other container's address, so they are not loopback and fall under the remote-write rule (`src/protocol/invoke.go:68-73`, `errRemoteWrite`; supervisor's #1382): writes from it are refused unless sign-in is on, and the per-run MCP credential (`cli/mcpheaders.go:314`) is what lets it use the MCP route.
Owner does: run two containers (compose file or two `docker run`), create the sign-in volume, sign in inside the agent container, start the gateway with the provider setting. Stays exposed: reads of anything the gateway serves without sign-in (the agent's address is a remote one, so reads need no token either; a gateway with sign-in on closes that); the agent container reaches the internet and the gateway's network; a kernel escape from either container. Cost: more to build than option 1(b), but the loopback hole is closed by the network address, not by a uid check, and the gateway holds no capability at all.

Recommendation for the owner: option 2 for untrusted repositories, since it closes the loopback by design; option 1(b) only as the cheaper, weaker step for the owner's own repositories, with the reads staying open. Nothing of option 1 or 2 beyond the fixes above is in this PR.

## Limits

- Dir: a run in a folder the caller names (`Task.Dir`) now runs as `agent`, which must be able to read (and for `workspace_write`, write) that folder. That is the point, and a cost: such folders need the right owner or mode.
- Folders of the gateway that are not 0700 can be listed by `agent` (names only; the files that matter are 0600). A gateway config file or bearer token somebody wrote with a wider mode is readable. Keep secrets 0600.
- Capabilities (this version): an operator who runs the claude image with `--cap-drop ALL` gets a gateway that does not start; with `no-new-privileges` it starts and every run is refused. Both fail closed. Defaults work.
- Compromise of the gateway process itself is still full compromise of the container (it holds CAP_SETUID and CAP_CHOWN in this version); this change protects the gateway from its agent, not the reverse. `no-new-privileges` cannot be used with this image, and `--cap-drop ALL` must keep SETUID, SETGID and CHOWN.
- The loopback: see the section above. The agent can call the gateway API as a local caller.
- The CLI and its sign-in are the vendor's; updates are by a new image tag (a bump of version and both checksums).
- The workflow that builds images (`.github`) is not changed here: the new targets are not built by CI yet. Adding them to the release job needs a workflow audit.

## DRAFT owner steps (nothing done; for the owner's decision)

1. Build the image with the claude target for the gateway's version (the update skill's build command with `--target claude-source` added; the tag is the owner's choice, for example `ahto:claude`). The default image is not changed.
2. Start the container from it with the same volume and the default capabilities. Environment: `AHTO_AGENTS_ENABLED=true`. `AHTO_AGENTS_RUN_AS=agent` is already set by the image. Nothing else is needed for claude: auth defaults to `subscription`, model `claude-sonnet-5-5`.
3. Sign in once, inside it: `docker exec -it -u agent <container> claude auth login`, open the link on any browser, paste the code. Check with `docker exec -u agent <container> claude auth status --text`.
4. Check: `GET /v1/agents` shows `claude` with ready true and the version `2.1.341 (Claude Code)`; start a short read-only ask.
5. A container swap that keeps the volume keeps the sign-in (`/data/agent`). When `auth status` says the sign-in ends, repeat step 3.
