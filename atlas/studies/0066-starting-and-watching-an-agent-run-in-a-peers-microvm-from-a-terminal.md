# Starting and watching an agent run in a peer's microVM from a terminal

- Date: 2026-12-10
- Issues: #1253, #1220
- Read at: origin/main d8271963 (2026-12-10). Read-only: no code changed, nothing run on a Linux host or a peer, no VM or gateway started.
- Related: RFC 0030 (agent dispatch), RFC 0028 (sandbox provider and Firecracker), RFC 0025 (vsock forwarder), RFC 0022 (egress credential proxy), RFC 0045 (agent tap), PRD 0008, ADR 0062

## What was asked

A terminal program, built separately and today starting Claude Code directly on the Mac, should be able to START an agent run in the microVM sandbox of a PEER machine through ahto, and WATCH it: the events, the output, the end state, and a STOP. This study answers seven things: today's path with file and line, what has run for real, the gaps in order, a contract for the terminal, questions for the terminal side, whether #1253 can close, and the smallest real proof.

## Short answer

- The path exists end to end and has run for real: a Mac caller, a peer on a Linux host with KVM, a real Firecracker VM, the real `claude` CLI and a real model (2026-12-01, RFC 0030). A start (`AgentService.Run`), a watch (the `Run` stream, then `GetRun` and `ListRunEvents`) and a stop (end the call) all exist.
- What the terminal gets is a coarse, one-shot run: a committed repository URL and commit go in, whole-message events and a diff come out. There is no folder of the Mac in the VM, no PTY, no input after the prompt, no named stop, and no way to attach to a run from a new connection.
- Nothing has run live since the MCP route (#1301, #1307, #1313) and the per-run credential were built, and no real model has run over the https LAN path. Those are the proofs left.

## 1. Today's path, with file and line

All lines are on origin/main d8271963 (2026-12-10).

| Step | What it does | Where | Status |
|---|---|---|---|
| Start call | `AgentService.Run` (server stream; REST `POST /v1/agents/{name}/runs` as server-sent events; WebSocket call; MCP tool `agent_run`) and `Ask` (one reply, `POST /v1/agents/{name}/ask`) | `proto/ahto/agent/v1/agent.proto:48` (Run), `:58` (Ask), `RunRequest` `:174`, `AskRequest` `:220` | exists |
| Run fields for a peer | `on` (peer name), `provider` (firecracker), `repo_url`, `commit` (full hash), `egress_hosts`, `edit_paths`, `mcp`, plus `name`, `prompt`, `model`, `system`, `max_turns`; `dir` is refused with `on` | `agent.proto:174-206`, `src/agent/dispatch.go:120` `checkDispatch` | exists |
| Server entry | `Server.start` checks the caller (`Refuse`), refuses a remote caller for a local run, sends `on` to `dispatchTo` | `src/agent/service.go:142`, `Run` `:200`, `Ask` `:218` | exists |
| CLI | `ahto agent run <agent> <repo> "<task>" --on <peer> [--provider --commit --egress-host --edit-path --mcp --patch --apply]`, `ahto agent runs [id]`, `ahto agent tap` | `cli/agent.go:47` `agentRun`, `:72` `runAgent`, `:153` `runRequest`, `:279` `agentRuns`; `cli/tap.go:94` | exists |
| Peer dispatch, caller side | Looks the peer up in `agents.dispatch.peers`, signs in at the peer with the node key, opens `Dispatch`, reads `accepted`, then forwards events; no message for a whole lease means the peer is gone | `src/agent/dispatch.go:184` `dispatchTo`; sign-in hook `cli/settings.go:490` | exists |
| Peer dispatch, peer side | `Server.Dispatch`: accept setting, provider, signed-in admin, lease, repo in `agents.dispatch.repos` and shared at `run` access, egress hosts, model from the peer's own list, credential, MCP opt-in (AND), `max_runs`; sends `accepted` (run id, peer, model), heartbeats, events, `patch`, end; rechecks the caller at every heartbeat | `src/agent/dispatch.go:345` | exists |
| Sandbox provider | `sandbox.Provider` / `Sandbox` (Create, Exec, CopyIn, CopyOut, Stop, Destroy); Exec has argv, env and a timeout, no stdin and no PTY | `src/sandbox/sandbox.go:25` and following | exists |
| Firecracker | Jailer, one uid per VM, cgroup v2, no network device, a root-owned sandbox host (`ahto sandbox host`) so the gateway runs as a user | `src/sandbox/firecracker/provider.go`, `provider_linux.go`, `host_linux.go`, `remote.go` | exists, ran live |
| vsock forwarder | The guest agent listens on `127.0.0.1:3128` and splices to host vsock port 1027; the host forwarder hands that to the sandbox's gate | `src/sandbox/wire/wire.go:17-27`, `src/sandbox/guest/agent_linux.go`, `src/vsock/forward.go:111`, `src/sandbox/firecracker/provider_linux.go:469` `startGate`, `:484` `forwardEgress` | exists, ran live |
| Egress and credential proxy | The gate allows CONNECT to listed hosts only; the model API is an `egress.Handler` with a per-run token, adding the real credential on the host; the guest never holds it | `src/egress/gate.go`, `src/egress/egress.go:100` `NewHandler`, `src/agent/sandboxed.go:171` | exists, ran live |
| One sandboxed run | Fetch the tree on the peer, make the route, boot the VM, copy in tree and prompt, `git init` a base commit, run `claude -p --output-format stream-json` as uid 1000 with `bypassPermissions`, collect the diff, send the `patch` event, destroy the VM | `src/agent/sandboxed.go:134` `sandboxed`, `:147` `run`, `:343` `agentRun`; flags `src/agent/claude.go:116` `args` | exists, ran live |
| MCP in the guest (#1313) | Opt-in: the run asks (`mcp`, `--mcp`) AND the peer allows (`agents.claude.sandbox_mcp`). Then the gate adds a path route `/ahto/` (`egress.Mux`), the guest's `claude` gets one MCP server `ahto` at `http://127.0.0.1:3128/ahto/mcp` with the route token, pinned read-only to the run's one repository (`?pin=1`) | `src/agent/dispatch.go:433-438`, `src/agent/sandboxed.go:629` `mcpPrefix`, `:643` `mcpRoute`, `src/egress/egress.go:199` `Mux`, `cli/mcpheaders.go:500` `sandboxMCP` | exists, fixtures only |
| Per-run credential (#1307) | With sign-in on, a new person that reads only the run's repository, expiring by itself (ttl = run timeout + 2 setup steps + 5 min), revoked at the end; the session is on the scrub list | `cli/mcpheaders.go:322` `runCredential`, `src/agent/sandboxed.go:125` `RunCredentialTTL` | exists, fixtures only |
| Watch: the stream | `Run` sends one `RunResponse{event, run_id}` per event. Kinds: `text`, `tool_call`, `tool_result`, `usage`, `error`, `done`, `patch` (`Event.patch` holds files, commands, hosts, refused hosts, diff up to 16 MiB with its sha256). Claude emits whole messages: no `delta` events, no raw stdout | `agent.proto:212`, `:264`; `src/agent/service.go:200`; `src/agent/sandboxed.go:465` `sandboxParser` | exists |
| Watch: the run table | `GetRun` (state `queued, assigned, running, finished, failed, lost`, exit code, error, tokens, cost, turns, tool counts), `ListRuns` (filters agent, peer, state), `ListRunEvents` (poll with `after_seq`; kinds `state, prompt, tool_call, tool_result, usage, answer, patch`, text cut to 8 KiB) | `agent.proto:69-84`, `:363-436`, `src/agent/runs.go:173` `follow`, `:444`, `:466` | exists; poll only, no stream |
| Watch: the agent tap | Live packets of model requests, replies and tool calls (`WatchAgentTraffic`, `ahto agent tap`), from a loopback listener of the gateway where an agent is pointed at it | `proto/ahto/debug/v1/debug.proto` (`ListAgentTraffic`, `WatchAgentTraffic`), `cli/tap.go:63`, `:94`, RFC 0045 (status draft) | exists for local agents; does not see a sandboxed run (below) |
| Stop | End the call: cancel the gRPC context, close the SSE connection, or send a WebSocket `cancel` frame. On the caller, `dispatchTo` sees the context end and the stream to the peer ends; on the peer, the context cancel reaches `Exec`, which kills the guest command's cgroup, and the VM is destroyed | `src/agent/dispatch.go:294` (caller left), `src/agent/sandboxed.go:134-145`, `src/protocol/ws.go:26` `FrameCancel`, `src/sandbox/guest/server.go:297-330` | exists; by connection only; no test cancels a run in a real VM |

### What the tap does not see

The tap listens on the gateway's own loopback address and is reached by an agent whose model base URL points at it (RFC 0045, "Capture: the gateway"). A sandboxed run sends its model calls through the peer's `egress.Handler` route, which has no tap hook (`src/egress/egress.go`, no reference to `agenttap`; `src/agenttap` is used by `src/agent/chat.go` and `cli/tap.go` only). So for a peer run the terminal's watch is the run stream and the run table, not the tap. For a Claude Code the terminal starts itself on the Mac, `ahto agent tap -- claude` already works (`cli/tap.go:94`).

### Where a run cannot go

- The VM works on a repository the peer fetches by URL at a commit, never on a folder of the Mac: `dir` with `on` is refused (`dispatch.go:120`). Uncommitted changes stay on the Mac and the CLI says so (`cli/agent.go:153`).
- Only `claude` runs in a sandbox (`dispatch.go:409`, "agent codex does not run in a sandbox").
- The prompt is copied to a file and fed to `claude -p` on stdin (`sandboxed.go:343`). No input follows. There is no PTY.
- ahto's MCP is refused when the peer's gateway is not plain http on a loopback address (`cli/mcpheaders.go:500`, error at `dispatch.go:438`). A peer reached over https on the LAN, which `dialPeer` requires for any non-loopback address (`dispatch.go:86`), cannot give a run MCP. A peer reached through a forwarded loopback port can.
- The run's repository must already be in the peer's lake for the MCP tools to answer anything about it (RFC 0030, 2026-12-08 "Found").

## 2. What has run for real, and what has not

Evidence is the RFC 0030 log and the PR bodies, read 2026-12-10. This corrects the brief: a real peer, a real Firecracker VM and a real model did run once, on 2026-12-01.

| Piece | Run for real? | Evidence |
|---|---|---|
| Firecracker VM boot, exec, copy, egress refusal, jail, cgroup, cleanup | yes | `TestLive`, `TestLiveHost` on a Linux KVM host (RFC 0028; boot p50 about 205 ms, 5 boots; again 2026-12-03, kernel 6.14) |
| Dispatch with the real `claude` CLI in the VM, a made-up key | yes | `TestDispatchLive` 2026-11-30 and 2026-12-03: reached `api.anthropic.com` through the route, ended "Invalid API key", key in no event |
| Mac caller to a Linux peer, real VM, real model | yes, once | RFC 0030 "The real claude run (2026-12-01, later)", build 7141e28: subscription token on the peer, run finished, README patch, 17459 input and 252 output tokens, 3 turns, queued to finished 5.4 s; credential not found in the guest by three checks. The Mac reached the peer through a forwarded loopback port |
| https path with `ca_file`, rogue CA refused, sign-in, VM run on a LAN peer | yes, without a model | RFC 0030 "A dispatch over a direct LAN path" (2026-12-03): made-up key, run ended "Invalid API key". "Not proven: an answer from a real model" is in the text |
| Local model on the peer's loopback | partly | docs/agents.md recipe; #1220 research 2026-12-08, one trial at about 10 tokens a second took 815 s; the run itself is on #1220 |
| The `/ahto/` route, the pin, the per-run credential, the opt-in, the guest's `--mcp-config` | no | #1301, #1307 ("No microVM or gateway run"), #1313 ("No microVM run; chunk 5 does the live check (needs owner approval)"). Tests: `TestGateMuxTwoRoutes`, `TestSandboxedMCPRoute`, `TestRunCredential*`, `TestDispatchMCPOptIn`, `TestSandboxMCPSetting`, `TestSandboxMCPBase` use fixtures |
| A run asking for MCP against a peer with sign-in on | no | same |
| Stop of a run in a real VM from the caller | no | `TestDispatchLive` has no cancel; the cancel and slot tests (`dispatch_test.go:825` and following) use a blocking fixture box |
| #1373 (open): a scratch peer gateway for the fix bench | partly, and not this path | PR body: short Mac and Linux-host test runs, "The sandbox (RFC 0030) arm with a scratch gateway" and "A real `claude` run against the scratch gateway" are listed under Not proven live; the arm uses a host `claude` and a loopback MCP URL, not the VM route |
| #1220 with-ahto arm in the VM | no | #1220 is open; its with-MCP arm waits on #1253 chunk 5 and 6 |
| #1253 | chunks 1 to 4 merged | pin #1295, route #1301, credential #1307, expiry #1314, opt-in #1313; chunk 5 (live check) and 6 (the with-MCP arm of #1220) are not done |

Since 2026-12-01 these changed the live path and have not run live: the peer sign-in over TLS and the recheck, the model pinned per peer, the per-run credential, the MCP route, and (open, #1411) running agent programs as their own user and a `claude` image target.

## 3. Gaps, in the order they block the terminal

1. **The VM works on a commit, not on the terminal's folder.** Input is `repo_url` plus a full `commit`, output is a diff (`--patch`, `--apply`). A terminal that today runs Claude Code in the Mac's working folder must push first, and bring the patch back itself. Needs: a decision on the product shape (the terminal commits and pushes a scratch commit, or ahto adds a way to send a tree). No code change is needed to start; this is the biggest difference from running Claude Code directly.
2. **No stop that does not hold the connection, no `cancelled` state, no attach.** Stop is the end of the call. The run then reads `failed` with the context error (by `dispatchTo`, `dispatch.go:294`, and `follow`, `runs.go:173`), not `cancelled`, and it is untested in a real VM. A terminal that restarts cannot reach the run it left: it stops with the stream, and `ListRunEvents` is a poll with coarser events (`prompt`, `answer`, no `text`). Needs: a `CancelRun` call by run id, a `cancelled` state, and a `WatchRun` that replays from `after_seq` and then follows (the run table already holds the sequence).
3. **The caller hears nothing until the first agent event.** `Run` sends a message per agent event only (`service.go:200`); the peer's `accepted` (run id, peer, model) is read by `dispatchTo` and not forwarded. The first event comes after the fetch, the boot and the setup (measured 2.9 s to the first tool call on 2026-12-01). The terminal has no run id and no "starting the VM" signal in that time, and no phase events (fetch, boot, copy in, agent, collect), though `Phases` exists (`sandboxed.go:94`). Needs: a `state` event with the run id as soon as the peer accepts, and phase events.
4. **Output is whole messages, with no raw terminal stream.** `text`, `tool_call`, `tool_result`, `usage`, `done`, `patch`; no `delta`, no stdout or stderr (stderr only as a tail on failure), no PTY, no input. Enough for a log view with a stop button; not for Claude Code's own screen. Needs: only if the terminal wants the raw stream, which is a design change (Exec has no stdin, `sandbox.go`).
5. **MCP and the https peer do not fit.** A run asking for MCP is refused at a peer whose gateway is TLS or off loopback (`cli/mcpheaders.go:500`). A LAN peer for a remote terminal is exactly that. Needs: a loopback listener or a base URL setting for the MCP route on the peer, or the SSH-forward shape, decided with the terminal's question on where it runs.
6. **The tap does not see peer runs.** See above. Needs: a tee on the peer's model route (RFC 0045 describes one decoder shared with `egress.Handler`; not built there), only if the terminal wants packets and not run events.
7. **Live proofs at head.** No live run since the MCP route, the credential and the TLS recheck. See section 7.

## 4. Contract for the terminal

Marks: exists, or needs building. Status codes are gRPC codes; REST maps them to HTTP problems.

| Item | Contract | Mark |
|---|---|---|
| Start | gRPC `ahto.agent.v1.AgentService/Run`; REST `POST /v1/agents/{name}/runs` with the `RunRequest` JSON, answered as server-sent events (`event: message`, `data: <RunResponse JSON>`, `src/protocol/http.go:279`); WebSocket frame `call` with `rpc` `Run`; MCP tool `agent_run` | exists |
| Required fields | `name` (claude), `prompt`, `on` (peer name from `agents.dispatch.peers` of the caller's gateway), `repo_url`, `commit` (40 hex). Optional: `provider` (firecracker), `model` (must be in the peer's `agents.claude.models`), `system`, `max_turns`, `egress_hosts` (exact names, at most 16), `edit_paths` (at most 64), `mcp` | exists |
| Auth | gRPC metadata or HTTP header `ahto-session` from a sign-in with a device key (identity on), caller an admin of the network or a `runs.dispatch` holder; on a loopback gateway with identity off, the header `ahto-write` with the write token (`src/protocol/principal.go:33`, `:39`). A remote caller of the gateway may only send a run to a peer (`on` set). The caller's gateway signs in at the peer by itself with its node key | exists |
| Run id | `run_id` on every `RunResponse` | exists; only after the first agent event (gap 3) |
| Run id and phase at accept | a first `state` event with run id, peer, model, then phase events | needs building |
| Events | `text`, `tool_call{name,input}`, `tool_result{output,is_error}`, `usage`, `error`, `done{text, exit_code}`, `patch{files, commands, hosts, refused_hosts, base_commit, diff_sha256, diff, truncated}`; heartbeats are not forwarded to the client | exists |
| Output | the answer is the `done` text; changes are the `patch` diff (verify `diff_sha256` and `base_commit`, as `Patch.Check` does, `sandboxed.go:529`) | exists |
| End state | `done` then stream end for a good run; `error` then `done` for a failed one; then `GetRun{id}` for state (`finished`, `failed`, `lost`), exit code, error, tokens, cost | exists |
| Refusals before any event | `NOT_FOUND` unknown peer or agent; `INVALID_ARGUMENT` for `dir`, a missing `repo_url` or `commit`, a short commit, a wildcard egress host; `PERMISSION_DENIED` for a peer with `accept` off, a repository not in the peer's `repos` or not shared at `run` access, an egress host or model the peer did not allow, a caller no longer an admin; `FAILED_PRECONDITION` for no sandbox provider, a lease past, no credential, and `mcp` asked of a peer with `sandbox_mcp` off (message names the setting) or with no loopback http base; `RESOURCE_EXHAUSTED` over `max_runs`; `ALREADY_EXISTS` for the same caller run id; `UNAVAILABLE` for a peer that cannot be dialled or signed in to (the message names the peer) | exists |
| Stop | cancel the call: gRPC cancel, close the SSE response, WebSocket `cancel` frame with the call id. The run ends `failed` with the context error | exists, untested in a real VM |
| Stop by run id, `cancelled` state | `CancelRun{id}` and state `cancelled` | needs building |
| Watch after the fact | `GetRun`, `ListRunEvents{id, after_seq, limit}` (poll) | exists |
| Attach to a live run, replay and follow | `WatchRun{id, after_seq}` | needs building |
| Raw output, input, PTY | none | needs design (gap 4) |

## 5. Questions for the terminal side

1. What can the terminal speak to a gateway: gRPC, Connect, REST with server-sent events, WebSocket frames, or only MCP? (MCP `agent_run` is not a stream.)
2. Does it need a PTY and keystrokes into the agent, or are line events (tool calls, answers, a final patch) enough? Today there is no PTY and no input after the prompt.
3. Where does it run: on the Mac next to the gateway, or on another machine? A remote terminal needs the gateway to take remote clients with sign-in on.
4. How does it authenticate: a device key and `ahto-session`, the Mac gateway's node key (through `ahto agent run` or a loopback gateway), or the write token?
5. Is a committed repository URL and commit the right unit of work, or must the agent see the terminal's uncommitted folder? That decides gap 1.
6. Must a run survive the terminal closing, and must a new terminal attach to it? If yes, gaps 2 and 3 move up.
7. Should a stop end as `cancelled`, and should it keep the partial patch?
8. Does it want ahto's MCP in the VM (`mcp`)? Then the peer's gateway must be on a plain http loopback address, which a LAN https peer is not.
9. Does it want token-level text or only whole messages? Claude emits whole messages in the VM today.
10. What model access does the peer have: the peer's subscription token, an API key, or a local model on the peer? The peer decides the model list; the terminal can only pick from it.

## 6. Can #1253 close?

Not yet. Chunks 1 to 4 are merged: pin (#1295), route (#1301), credential (#1307), expiry (#1314), opt-in (#1313), and the 2026-12-09 decision that the opt-in is AND. What is left, from the RFC's own plan and the PR bodies:

- Chunk 5: a live check of one run with `--mcp` in a real VM: a call to a read tool on the run's repository succeeds and one on another repository is refused, then the VM and the gateway are stopped. #1313 says it needs owner approval.
- Chunk 6: the with-MCP arm of the agent benchmark (#1220), which belongs on #1220.
- Open point from the 2026-12-09 review: the log keeps no label on the run's person, so a run credential whose key folder is deleted by hand lapses only by its ttl. Decided (2026-12-09): the ttl is the backstop; a log-format change is not planned.

Close #1253 when chunk 5 passes, and keep chunk 6 on #1220.

## 7. The smallest real proof (described, not run)

One run on a real peer, in a real VM, with a real model, with `--mcp`, through `scripts/scratch-run.sh` with caps, and only on the supervisor's word (the stop on host runs of 2026-12-10 holds until the coordinator lifts it).

Needs on the Linux host: x86_64 with `/dev/kvm`, cgroup v2, `mkfs.ext4`, root through `sudo` for the sandbox host only (docs/agents.md, Host requirements); Firecracker and jailer 1.17.0 or newer from one release; the kernel and rootfs from `mise run sandbox:image` with `AHTO_SANDBOX_NPM=scripts/sandbox-npm` (the rootfs holds `claude`); prebuilt `ahto` binaries for the host and the Mac, built elsewhere, because a fresh Go build cache did not fit 2 GB on that host (#1373 PR body); a model: the peer's subscription token in its environment, an API key, or a local model on the peer's loopback; a small public repository with its commit, held by the peer's lake so the MCP calls have something to read.

Steps:

1. Supervisor says go and names the cap. Check `scripts/scratch-run.sh` prints `mem=systemd-scope` or `mem=cgroup-v2`; if not, stop and report.
2. On the host, inside one `scratch-run.sh --dir ~/scratch/<task> --disk 1.8G --mem 4G --time 15m -- <script>`: start `ahto sandbox host` (root, short idle exit, image copies staged inside the folder), then a peer gateway as a user with its own data folder and a loopback port: `agents.dispatch.accept`, `repos`, the `claude` settings, `sandbox_mcp: true`, `firecracker.host_socket`, a `run` share for the repository. Sign-in on, so the per-run credential is exercised. The caller reaches this loopback port through a forwarded port, so the peer keeps the plain http loopback address that `--mcp` needs.
3. On the Mac, own data folder, free port, query memory 2GB and search 512MiB (the Mac limits rule): found a network, admit both nodes, share the repository at `run` access, add the peer under `agents.dispatch.peers`.
4. The peer's gateway syncs the repository so its lake holds the commit.
5. From the Mac, start with the shape the terminal will use: `ahto agent run claude --on <peer> --provider firecracker --mcp --commit <hash> <url> "<task that needs a history lookup and a one-line change>" --patch out.patch`. Watch the events and `ahto agent runs <id>`.
6. Check: events stream; the agent called an `ahto` tool and got an answer for the run's repository (visible in the peer's MCP call log); a second run asks for another repository and is refused; the patch applies; `GetRun` says `finished`; the run credential's person is revoked (`ListRuns`, membership log); the credential string is in no event and no peer log.
7. Run it again and end the call from the Mac in the middle: check the VM and cgroup are gone, and what state the row shows (this is the evidence for gap 2).
8. In the same script's end: stop the peer gateway and the sandbox host, wait for them, delete the folder, and quote the `scratch-run.sh` summary line (status, cap, peak disk, peak memory, duration, folder deleted). Report the run to the coordinator, not in public text. `chmod -R u+w` then remove if a module cache exists, then `ls` to show it is gone.

Open for the supervisor: the root sandbox host and the Firecracker processes run outside the user cgroup scope that `scratch-run.sh` makes, so its memory cap may not cover the guests (512 MiB each by default, `provider.go`). Decide before the run whether the host starts inside the scope or gets its own cap.

## Duplicates and stale text found

- `src/agent/dispatch.go:73` says a run gets MCP "for MCP (the caller's mcp flag, or agents.claude.sandbox_mcp here)". The code and the 2026-12-09 decision are AND (`dispatch.go:433-436`). The PR body of #1313 says `run.Mcp || sandbox_mcp` too. The proto comment and docs/agents.md are right.
- Two studies are numbered 0057 (`0057-cli-source-gaps-...` and `0057-the-security-section-...`). Study 0065 is taken by open #1411, so this one is 0066.
- `RunEvent` kinds and the tap's packets both say what an agent did (RFC 0045 already names it); a `WatchRun` should read the run table, not make a third log.
- `claudeMCP` and `agentSetup.register` both write an MCP entry for an agent; already recorded in RFC 0030 as not folded, with the reason.

## Follow-ups (to be filed after the terminal side answers section 5)

- `CancelRun` by id with a `cancelled` state, tested on a real VM.
- `WatchRun` (replay then follow) on the run table.
- A `state` event with run id and phases at accept.
- MCP for a peer on a TLS or non-loopback gateway.
- Chunk 5 live check of #1253 and a live real-model run at head over the https path.
- A tap tee on the peer's model route, if packets are wanted for peer runs.
- Fix the stale comment at `src/agent/dispatch.go:73`.

## Update 2026-12-11: cancel lost a race with the run's own end

Asked: `TestCancelLocalRun` (added with #1501, part C) turned the check of an unrelated pull request red with `cancel_test.go:88: NotFound: no run ...`.

Found (main `92570350`): `CancelRun` (`src/agent/cancel.go`) read the run's row, saw it not final, then looked the run up in the registry of live runs. A run that ends writes its final row and then removes itself from the registry, so a cancel that read the row just before the end and looked it up just after found no live run and answered NOT_FOUND for the caller's own run. That is a bug in the cancel path, not only in the test. Rates under parallel load before the fix: the original test failed 2 in 300 runs; a new test that forces the window failed 12 in 20.

Decided and built: when the registry has no live run, `CancelRun` reads the row again and answers a final row the same way the first read does. Only a row that is still not final (a run another gateway holds, which the table marks lost when its lease runs out) stays NOT_FOUND. Test `TestCancelRacingTheRunsEndAnswersTheRow`. After the fix: 0 in 300 runs of the original test, 0 in 50 `-race` runs, 0 in 20 runs of the new test.

Not proven: a cancel on a live gateway under real load; no live data was read. RFC 0030 carries a dated pointer to this section.

## Sources

Code read at origin/main d8271963, 2026-12-10, as cited. Documents: RFC 0030 (live sections 2026-11-30 to 2026-12-04, MCP update 2026-12-08 to 2026-12-09), RFC 0028 (live test results), RFC 0045, docs/agents.md, docs/development.md (scratch-run.sh). GitHub: PRs #1295, #1301, #1307, #1313, #1314, #1373 (open), #1411 (open); issues #1253, #1220, read 2026-12-10.
