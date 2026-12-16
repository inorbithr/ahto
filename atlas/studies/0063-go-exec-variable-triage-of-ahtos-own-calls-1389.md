---
kind: study
number: 63
title: go-exec-variable triage of ahto's own calls (#1389)
status: built
date: 2026-12-09
public: true
summary: "Each go-exec-variable call in ahto's own code, outside the bench/git calls other PRs triage, checked for where the program and arguments come from; one gap fixed (depwatch apply), one pinned with a test (agent flags), the rest not reachable or already validated."
---

Links: issue 1389 part B (the question), study 0036 (the gateway red team this triage grew out of).

## Asked

Ahto's security page for this repository lists 48 `go-exec-variable` findings ("exec.Command with a non-constant argument"). For each call: where the program and each argument come from, and whether a remote caller (gateway API, MCP, p2p peer, a synced repository's content) can influence it. Real problems are fixed; nothing is suppressed to raise the grade.

## Method

The scanner (`secscan.Scan`) run on every non-test `.go` file of origin/main d3f74c91 gave exactly 48 hits. The rule fires when any argument after the context is not a constant, so `fmt.Sprint(pid)` or a flag value counts. Sources: the code at the lines named. The src/bench/history and src/git calls are triaged in study 0036 by other pull requests.

## Result by package

### cli

| Call | Program | Arguments | Remote influence | Verdict |
| --- | --- | --- | --- | --- |
| cli/ui.go:114,116,118 | `open`, `rundll32`, `xdg-open` | one argument: `--url` or the gateway address, then `/#` and the sign-in code the gateway returned | The link starts with the person's own origin, so the code cannot become another argument or change the scheme | Not reachable, no change |
| cli/bench.go:164 | `agents.claude.binary` from the settings | fixed: `auth status --json` | Only by writing that setting; UpdateSettings withholds a `binary` key from a gateway that takes remote callers (`runsProgram`, src/settings) | Not reachable, no change |
| cli/serve_background.go:206 | this executable (`os.Executable`) | the person's own `os.Args`, minus the background flag | none | Not reachable, no change |
| cli/tap.go:300 | the person's command after `ahto tap` | the rest of their command line; the gateway's tap address is added inside one TOML-quoted value and the environment, never as a program or a new argument | none beyond the gateway the person chose | Not reachable, no change |
| cli/setup.go:120,129 | an agent CLI named by `setupAgents` (`claude`, `gemini`, `grok`, `code`) | ahto's own arguments; the person's `--mcp-url`, the local write token and `--helper-prefix` | flags typed by the person; the gateway answers only the identity question | Not reachable, no change |
| cli/setup.go:1190 | first word of the command setup is about to write | the rest of it, from `--helper-prefix` and ahto's own proxy command | flags typed by the person | Not reachable, no change |

### adapters

| Call | Program | Arguments | Remote influence | Verdict |
| --- | --- | --- | --- | --- |
| src/adapters/secret.go:86 | `Secret.Command[0]` of a setting such as `password: {command: [...]}` | the rest of the list, no shell | Only through settings; a key ending in `command` is withheld by UpdateSettings on a gateway with remote callers | Not reachable, no change |

### decide

| Call | Program | Arguments | Remote influence | Verdict |
| --- | --- | --- | --- | --- |
| src/decide/provider_human.go:112 | `decide.human.command` | its argument list; the request goes on stdin | Setting only, withheld the same way | Not reachable, no change |

### agent

| Call | Program | Arguments | Remote influence | Verdict |
| --- | --- | --- | --- | --- |
| src/agent/mcp.go:80 | `agents.mcp.servers.<name>.command` | the rest of the list | Setting only, withheld the same way | Not reachable, no change |
| src/agent/process.go:82 | the agent CLI found by `exec.LookPath(agents.<name>.binary)` | flags built by `claudeAgent.args` and `codexAgent.args`. A remote run request sets `model`, `system`, `max_turns` and `dir`. The model must be one of the agent's allowed models (`ResolveModel`, in service.go and dispatch.go). `system` is the one value after `--append-system-prompt`; the prompt goes on stdin | Reachable for `system`, but only as the value of one flag | No change; test `TestClaudeArgsHostileSystem` pins that hostile flag-like text stays one value and adds no flag |
| src/agent/process.go:165 | the same resolved binary | fixed: `--version` | none | Not reachable; `ahto-scan: reviewed` comment added on the line above (#1389 follow-up, scanner re-run shows it reviewed) |

### check

| Call | Program | Arguments | Remote influence | Verdict |
| --- | --- | --- | --- | --- |
| src/check/run.go:89 | `sh -c` | the `run` string of a check in the repository's own `ci/checks.json` | The command is the repository's CI by design. Only the `ahto check` and `ahto deps apply` commands start it (callers: cli/check.go, cli/check_affected.go, cli/deps.go, entrypoint/check); no gateway API or MCP tool does | Not reachable from a gateway; the person runs a repository's checks as they would run its tests |
| src/check/jobs.go:79 | first word of a job the caller planned from the repository's tests | the rest, no shell | same callers | Same as above |
| src/check/check.go:250, run.go:233 | `git` | fixed subcommands; `--base` of `ahto check`, paths after `--` | Flags typed by the person | Not reachable, no change |

### depwatch

| Call | Program | Arguments | Remote influence | Verdict |
| --- | --- | --- | --- | --- |
| src/depwatch/tools.go:45 | `go`, `pnpm`, `mise` or `git`, fixed by `applyOne` | `u.Name` and `u.To`, which come from the repository's manifests (go.mod, package.json, mise.toml) and the registries, joined as `name@version` or passed to `mise lock` | `ahto deps apply` on a repository from someone else: a name such as `-modfile=...` reached `go get` as an option. Gateway and MCP only plan updates (src/source/deps.go), they never apply | Fixed: `optionLike` refuses a name or version that starts with `-` or holds a space or control character, as an unapplied update; the read side's two guards use the same helper. Test `TestApplyRefusesOptionLikeNames` |

### function

| Call | Program | Arguments | Remote influence | Verdict |
| --- | --- | --- | --- | --- |
| src/function/functiontest/functiontest.go:36 | `go build` | the package a test names | test helper, used by `_test.go` files only | Not reachable, no change |

### sandbox

| Call | Program | Arguments | Remote influence | Verdict |
| --- | --- | --- | --- | --- |
| src/sandbox/firecracker/jail_linux.go:140 | `mkfs` after `trustedPath` (root-owned, no symlink, not writable by others) | fixed flags and the work-disk path under the jail directory | The sandbox id is `sandbox.ValidID` (letters, digits and dashes, no leading dash) in `resolve` and in the host's `create`; sizes are integers within `MaxMemMiB`, `MaxVCPU`, `MaxWorkMiB` | Already validated, no change |
| src/sandbox/firecracker/jail_linux.go:186 | the jailer after `trustedPath` | fixed flags; the validated id, integers, the configured paths | same validation | Already validated, no change |
| src/sandbox/firecracker/preflight.go:144 | the configured firecracker or jailer binary after the trust check | fixed: `--version` | none | Not reachable, no change |

### source

| Call | Program | Arguments | Remote influence | Verdict |
| --- | --- | --- | --- | --- |
| src/source/isolate_unix.go:25, isolate_other.go:18 | `os.Executable()` | the constant `WorkerArg` | none | Not reachable; `ahto-scan: reviewed` comments added on the lines above both (workerCommand callers: `isolate.go:702` passes `os.Executable()` and `workerEnv()`) |

### upgrade

| Call | Program | Arguments | Remote influence | Verdict |
| --- | --- | --- | --- | --- |
| src/upgrade/upgrade.go:378 | the downloaded release binary, run once for `--version` | fixed | It is the release the person asked `ahto upgrade` for, and it runs only after its SHA256 matched SHA256SUMS from the same release. The gateway only asks for the latest tag (src/base/update.go) and runs nothing | Not reachable from a gateway; `ahto-scan: reviewed` comment added on the line above |

### debug (src/debug/rewrite, 4 calls)

Read at d3f74c91. `src/debug/rewrite/toolexec` is the code of `entrypoint/probebuild`, a command a developer runs in their own checkout as `go build -toolexec`; the gateway links only the `rewrite` package's site types (`src/debug/otlp.go`, `sites.go`), not this one. No API starts any of these four calls.

| Call | The variable comes from | A remote caller can influence it? | Result |
| --- | --- | --- | --- |
| `toolexec/parent.go:92` `ps -o comm= -p PID` | the parent process id (an int) | no | none |
| `toolexec/parent.go:102` `lsof -a -d cwd -Fn -p PID` | the parent process id (an int) | no | none |
| `toolexec/sdk.go:185` `go list ARGS` | fixed flags and the SDK import path; from `publish.go:44` also the package patterns of the probebuild command line | no: the developer's own command line | none |
| `toolexec/toolexec.go:93` `exec.Command(tool, args...)` | the compiler or linker command `go build` asked the wrapper to run | no: it is go's own command line, which is the point of `-toolexec` | none |

## Result

26 calls in the packages above plus 4 in debug checked: 1 fixed (the depwatch apply path, with `TestApplyRefusesOptionLikeNames`), 1 pinned with a test (`TestClaudeArgsHostileSystem`, the agent flags), the rest not reachable or already validated. The scanner still lists all 48, because it cannot see the validation. Nothing was suppressed.
