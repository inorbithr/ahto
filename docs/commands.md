# Commands

Every command of the `ahto` CLI on one page, in the groups `ahto --help` shows.
`ahto <command> --help` shows the options of each.

Every command that calls a running gateway (`task`, `agent`, `decide`, `query` with `--remote`, `self-review --write-tasks`, `p2p status`, `p2p guardian`, `p2p members`, `node`, `ui`, `identity add-key`, `identity admit-workload`, `mcp-headers`, `mcp-proxy`) takes `--listen host:port` (also written `--gateway`) for a gateway on another address than `protocol.listen`. Without it they use `protocol.listen`; `AHTO_PROTOCOL_LISTEN` still works. `task`, `query` and `p2p status` go to that gateway at once instead of opening the store or the lake here.

## Start here

| Command | What it does |
|---|---|
| `setup` | register ahto's MCP server and its write token with Claude Code, Codex, Grok Build, Gemini CLI, Antigravity, Cursor and VS Code, and copy the ahto-mcp skill to each; `--agent` picks one; run it again after an upgrade to bring the skill up to date; it then offers the signed crawl bundle: on a terminal it reads the manifest, shows the size and asks `[y/N]` (default no), with no terminal it downloads nothing, `--bundle` downloads without asking, `--bundle-url` and `--bundle-key` (repeat) or `AHTO_BUNDLE_TRUSTED_KEYS` pick the source and trust, and with no trusted key it skips the offer and says how to pass one; the download is the verified, atomic one of `bundle fetch` ([connect a coding agent](getting-started.md#connect-a-coding-agent)) |
| `crawl` | fetch repositories and add them to the lake, then derive the read models and parse the new source files ([getting started](getting-started.md#choosing-what-to-crawl)) |
| `serve` | run the [gateway](gateway.md): MCP, REST, gRPC, JSON-RPC, GraphQL, WebSocket, MQTT and OpenAPI on one port, with the lake as the [source service](gateway.md#the-source-service); `serve --stdio` serves the [MCP tools](mcp.md) over stdin and stdout instead, for a client that starts ahto itself. On a port it also answers the built-in [web app](gateway.md#the-web-app) at `/`, with the API also below `/api`; `--no-ui` leaves it out. `serve -b` (`--background`) starts it detached, waits for `/healthz`, and prints the address and the PID; the log and the pid file are in `$XDG_STATE_HOME/ahto`, a second start on the same port or lake is refused, `serve --status` prints its PID, address and uptime (exit 1 when none), `serve --stop` ends it, a log over 10 MiB is rotated to `.log.1` at the next start ([getting started](getting-started.md#open-the-web-app)). It also takes OpenTelemetry on `127.0.0.1:4318` for the [debugger](debugger.md); `--otlp-listen off` turns that off. It runs the [agent tap](debugger.md#agent-traffic) on `127.0.0.1:4319`; `--tap-listen off` turns it off. On a port it opens at once; `/readyz` says 503 until the head of every repository is loaded (default branch chain and reach) and a call for a repository still loading answers 503 with `Retry-After` ([gateway](gateway.md)). `--warm-wait` (`AHTO_WARM_WAIT`, default `0`) keeps the port closed up to that long instead, for example `2m` |
| `query-service` | serve the SQL of `ahto query` over Arrow Flight SQL, so a Flight SQL client (ADBC, JDBC, the Arrow clients) reads the lake over the network; loopback by default, a token and TLS for any other address ([query service](querying.md#the-query-service)) |

## Ask the lake

| Command | What it does |
|---|---|
| `function list`, `function call` | the built-in and WebAssembly functions over the lake, and running one ([querying](querying.md#functions)) |
| `function new`, `function test` | start a new function in a folder, and compile and call it once without adding it |
| `query sql`, `query file`, `query explain`, `query export` | SQL over the lake, a file of SQL, a query plan, and export to JSON, CSV, Parquet or Arrow ([querying](querying.md)); `query sql` and `query file` take `--gateway` or `--remote` to run on a [running gateway](querying.md#query-a-running-gateway) |
| `query tables`, `query schema` | the tables with their files, rows and bytes, and their columns with what each means |
| `files`, `history` | the files at a ref, and the commits that changed a path |
| `cat <path>` | print a file at a commit (`--at`), whole or by `--start-line`, `--end-line` or `--match`; the code of `source_get_file` |
| `show [commit]` | print a commit with its message and files (`source_get_commit`), then its diff against the first parent (the [`commit_diff` function](querying.md#functions)); `--path` cuts the diff to a path, `--no-diff` leaves it out, `--max-bytes` caps it (default 1 MiB, at most 3 MiB) |
| `search <words...>` | find files, symbols, commits, people and code lines holding every word, as `source_search`; `--kind` picks the kinds, so `search --kind commit fix` lists fix commits. For the commits whose diff added or removed an exact text, `function call introduced_by text=...`, or `match=regex` for a regular expression |
| `inspect` | one commit, tree, blob or tag; `--ast <ref>:<path>` the syntax tree of a source file |
| `security sync`, `security sources` | download the OSV, CISA KEV and EPSS feeds into the lake, and how the last sync went ([security](security.md)) |
| `security search`, `security show` | search the advisories, and one advisory with the lake commits it names |
| `security posture`, `security deps`, `security findings` | a repository's safety status (the API's `grade` field), its pinned packages, and what puts it at risk at a commit |
| `security scan <path...>` | check files on this machine for secrets, and with `--public` for what a public page must not show; each finding is `HIT` or `ok?` with the reason it was dismissed ([security](security.md#checking-files-before-they-are-published)) |
| `deps sync`, `deps outdated` | read the versions the registries list for the packages, actions and mise tools a repository uses, and the updates ahto would propose past their cooldown ([security](security.md#keeping-dependencies-current)) |
| `deps apply --dry-run` | apply those updates one commit each in a scratch export of the repository's head, run the checks whose inputs changed, and split a failing batch in halves to find the update that breaks it; nothing is pushed ([security](security.md#keeping-dependencies-current)) |

## Look after the lake

| Command | What it does |
|---|---|
| `repo list`, `repo show`, `repo rm` | the repositories in the lake; `repo list` shows each one's name (`repositories.display_name`, the `name` of `source_list_repositories`), its id (`repo_id` in every table) and its identity key (`repositories.identity_key`, what `crawl` prints); `--repo` takes any of the three ([names](querying.md#repository-names)) |
| `login` | show, check or keep the login for an https remote ([private repositories](private-repositories.md)) |
| `parse` | parse the source files a crawl has not parsed yet; `--rebuild` parses them all again ([parsing](parsing.md)) |
| `storage status`, `storage compact`, `storage gc`, `storage derive`, `storage verify` | the lake on disk and its read models ([the lake](lake.md)) |

## Gateway

| Command | What it does |
|---|---|
| `mcp-tools` | print the MCP tools the gateway would offer |
| `write-token` | print the token a client sends in the `Ahto-Write` header to write to a loopback gateway without sign-in ([MCP](mcp.md)) |
| `mcp-headers` | print the headers an MCP client needs as JSON: with identity on, a session signed in with this node's key, or with `--member` the member-only agent credential, or with `--grants` one holding the preset or list of grants named (kept and reused); else the write token. Claude Code's `headersHelper` runs it ([gateway](mcp.md#when-the-gateway-has-sign-in-on)) |
| `mcp-proxy` | an MCP server on stdio that forwards to the gateway's `/mcp` with those headers, for agents that cannot run a command for headers (Codex, Cursor, VS Code, Gemini CLI, Grok Build). It signs in again and redials through a gateway restart (`--headers-helper`, `--client`, `--status-file`, see [mcp.md](mcp.md)). `ahto setup` writes it |
| `debug-token` | print a short-lived token, signed with this node's key, for the debug [remote intake](debugger.md#sending-telemetry-from-another-host-or-pod) (`--ttl`, at most 1h) |
| `identity add-key` | add a device key made in another app as a credential of this node's owner, in two steps (`--begin`, then `--finish` with the key, its signature and the code the app shows) ([identity](identity.md#add-a-device-key-to-the-owner)) |
| `identity first-key` | turn sign-in on with your own key as the owner's, while the gateway runs: `--begin`, `--finish`, and `--discard` for a start that did not finish ([identity](identity.md#turn-sign-in-on-with-your-own-key)) |
| `identity admit-workload` | admit a node by peer id to a v2 network with one or several transport roles (`--role` repeated), or change the roles of one that is admitted (`--replace`) ([identity](identity.md#give-a-node-several-roles)) |
| `identity status` | show, for each sign-in path of this machine (the command line, a container's ahto, each Claude Code MCP entry and relay), the key in use (fingerprint only), whether it works or is refused, why and the fix; `-o json` for a script; exits non-zero when a path is refused; the lines `doctor` prints ([identity](identity.md#is-my-sign-in-working)) |
| `ui` | print a one-time code that signs the web UI in as this node's owner, when the node is an authority member ([identity](identity.md)) |
| `node stats`, `node stats verify` | print one signed snapshot of the CPU, memory and disk the running node uses, and check a saved one ([debugger](debugger.md#node-stats)) |
| `migrate` | schema migrations of the configured databases ([adapters](adapters.md#migrations)) |

## Agents and peers

| Command | What it does |
|---|---|
| `agent run` | run a coding agent on a task, in a folder here or with `--on` on a peer in a microVM, and print its steps and patch; off by default, and a run on a peer needs Linux and Firecracker ([agents](agents.md#use-it)) |
| `agent runs` | the run table of the gateway, or one run and its events ([agents](agents.md#runs)) |
| `agent tap` | the calls your local agents made through the [agent tap](debugger.md#agent-traffic), with P50, P95 and P99; `--follow` prints each call as it ends, and `agent tap -- claude ...` runs an agent through the tap and prints its calls on stderr ([debugger](debugger.md#watch-it-from-the-command-line)) |
| `task list`, `task tree`, `task get`, `task rollup` | the node's [task tree](gateway.md#the-task-service): the roots or a task's children (`--folder .` for the project bound to this folder; `task add` and `task update` bind one with `--folder`), a subtree with roll-ups, one task with its path and links, and a roll-up |
| `task add`, `task update`, `task move`, `task state`, `task link` | add a task, change the fields given as flags, move it under a parent or among its siblings, set its state (with `--evidence`, `--pr`, `--reason` or `--force-reason`), and add or `--remove` a link; `--issue owner/repo#123` (or the issue's address) links a GitHub issue to a task on `add` and `update`, `--issue create` files a new issue on the task's repository (only when asked; `tasks.issues.repos` must list it) and links it, `--issue none` removes the link |
| `task sync` | one pass of the [issue sync](gateway.md#the-task-service): moves each linked task as its GitHub issue and pull request moved, and mirrors a dropped or done task back |
| `task ready`, `task plan`, `task chain`, `task late` | the tasks to start next, the open tasks fitted into days at `--hours-per-day` from `--start`, the longest chain of dependencies by hours, and what is late |
| `task export`, `task import` | the task log in the `ahto.task.v1` format to a file or stdout, and adding the ops another node's export has that this one lacks. The private lessons of roles are left out, and the command says how many: a backup passes `--include-private` (admin grant) |
| `decide` | ask typed questions (`--choice`, `--score`, `--bool`) about a state and print each answer with its confidence; an unsure answer abstains and a provider that is not calibrated says so; `--outcome <decision id> name=value` records what happened ([configuration](configuration.md#decisions)) |
| `p2p init`, `p2p id`, `p2p ca`, `p2p admit`, `p2p revoke`, `p2p network`, `p2p publish`, `p2p psk` | the peer-to-peer node: its key and peer ID, the network's CA, and who is a member ([networking](networking.md)) |
| `p2p status` | each network's peer ID, shares and connected peers, from the running gateway ([organizations](p2p.md#status-on-the-command-line)) |
| `p2p ca rekey` | replace the network's CA key by guardian quorum: `--new-key`, then `--prove` and `--redelegate`; a guardian opens and signs with `--guardian-key` and no admin session; members the old CA admitted stay until revoked ([identity](identity.md#replace-the-ca-key)) |
| `p2p guardian list`, `set`, `rehearse`, `sign`, `cancel` | the guardians that sign a network's recovery ([identity](identity.md#recovery)) |

## Look after ahto

| Command | What it does |
|---|---|
| `doctor` | check Git, the lake, DuckDB and the Firecracker sandbox, and list every sign-in path (the command line, a container's ahto with `--helper-prefix`, each Claude Code MCP entry and relay that points at ahto) with its key's fingerprint, live or revoked on the log ([mcp](mcp.md#when-the-gateway-has-sign-in-on)) (KVM, CPU flag, cgroup v2, the files and ids a sandbox host uses; a warning unless `agents.dispatch` is set, and "not available" off Linux); with the `AHTO_PUBLISH_R2_API_TOKEN`, `_R2_ACCOUNT_ID` and `_S3_BUCKET` settings set, also that the publish bucket aborts incomplete multipart uploads ([development](development.md#expire-incomplete-multipart-uploads)) |
| `self-review` | rank where a repository should improve next (hotspots, duplicates, weak tests, risk); `--write-tasks` files the top N as tasks and closes the ones whose signal cleared; `--nightly` is the scheduled form, a no-op until `self_review.nightly` is true |
| `version` | the versions of ahto, Go, Git, DuckDB and the lake schema, then the channel, how it was installed, the build, the signer, the API level and the capabilities ([below](#ahto-version)) |
| `config` | print the settings in effect ([configuration](configuration.md)) |
| `upgrade` (`update`) | replace this binary with the newest release archive. Before anything on disk changes it checks the release's signed statement (`RELEASE.txt` and `RELEASE.txt.sig`, RFC 0054: key, revoked list, tag, channel, issued-at, the hash of `SHA256SUMS`), then the archive, then the unpacked binary (twice: before it runs and just before the move), and a release with no signed statement (v0.2.4 and older) is not installed. The old binary is kept as `ahto.previous` with the statement it came under; `--rollback` checks that statement and puts it back. A release older than this ahto is refused unless `--allow-downgrade` is given. `--verify-only` checks the release files (with `--from <dir>`, every archive in it) and installs nothing; `--verify-with <ahto>` has another ahto you trust run that check first (a second opinion on one fetch: the install fetches again and checks its own files against the signed statement). `--rollback` stands alone: with `--verify-only`, `--check`, `--version`, `--from` or `--verify-with` it is refused. `--check` only looks, `--version v0.1.2` picks one, and is the only way to get a release candidate (`--version v0.2.0-rc.1`); a binary Homebrew (a `Cellar/ahto/<version>/` path) or apt (listed in `/var/lib/dpkg/info/ahto.list`) installed is left alone and the command prints `brew upgrade ahto` or `sudo apt upgrade ahto`, unless `--force` is given; per install method: [upgrading](getting-started.md#upgrading) |

## Tools

| Command | What it does |
|---|---|
| `check run`, `check plan`, `check key`, `check mtime` | run a repository's checks and skip the ones whose inputs did not change since they last passed ([checks](checks.md)) |
| `check affected` | run only the tests the change since the merge base with `--base` (default `origin/HEAD`, else `main`, else `master`) can reach: committed, staged, unstaged and untracked files; asks `relevant_tests` at the merge base, then runs one `go test -run` per package and one `pytest`, with the check environment. A changed test file runs whole. Rust, JS or TS, Java or Kotlin, C# and C or C++ hits are listed as notes with their command, not run. `-n` prints the commands and runs nothing; `-j` sets how many run at once; `--repo` picks the repository when the lake holds several; exit 0 only for a change of docs or one whose tests are known and passed, 1 for a failed test or an error, 3 (`not sure: <reason>; run the whole suite`) when it cannot tell, also with `-n`; a CI runs everything on 3. The lake must hold the merge base ([checks](checks.md)) |
| `check outside <number>` | read a pull request of ahto's repository as data and print a card: the head commit, `clear`, `look closer` or `stop`, and each sign as rule, path and line, never the change's own words; the rules are built with Go from `main`'s commit and run as a function with no grant; exit 0, 3 or 4 ([checks](checks.md#the-card-ahto-check-outside-number)) |
| `cas gocacheprog` | a content-addressed store, served to `go build` as its `GOCACHEPROG` build cache ([checks](checks.md#a-go-build-cache)) |
| `bundle fetch` | download a signed crawl bundle into a new lake directory: reads `latest.json`, checks its signature against a trusted key, downloads every file in parallel with a size and sha256 check, runs the lake's own verify, then puts the directory in place (a swap in one step on Linux and macOS). A bad download leaves the old directory untouched, and two fetches into one directory take turns through a lock file beside it (a real lock on Linux, macOS, other unix systems and Windows; elsewhere the fetch stops and says locking is not supported). Redirects must stay https (or loopback http). `--url` (default `https://lake.ahto.dev`), `--prefix` (default `ahto`), `--dir`, `--key` (repeat) or `AHTO_BUNDLE_TRUSTED_KEYS`, `--jobs`. The build may carry the publisher key (set at release with `AHTO_BUNDLE_KEY`, `-ldflags -X`); while it does not, one must be given, and the error names `--key` and `AHTO_BUNDLE_TRUSTED_KEYS` |
| `bundle publish`, `bundle key` | upload the lake as content-addressed objects to S3-compatible storage (R2), then the signed manifest last; files over 64 MiB go up as a multipart upload in parts of 64 MiB (more for a file that would need over 10,000 parts), each signed with its own sha256 and sent with Content-MD5 (R2 refuses `x-amz-checksum-sha256`); a run that stopped resumes by part, skipping the parts the bucket already has; `--dry-run` prints the plan and sends nothing. Settings are `AHTO_PUBLISH_S3_ENDPOINT`, `_BUCKET`, `_REGION` (default `auto`), `AHTO_PUBLISH_KEY_FILE`, `AHTO_PUBLISH_R2_API_TOKEN`, `AHTO_PUBLISH_R2_ACCOUNT_ID` and `AHTO_PUBLISH_R2_PARENT_KEY_ID`: publish signs S3 requests with the R2 token's own key pair (access key id `_R2_PARENT_KEY_ID`, secret the SHA-256 hex of `_R2_API_TOKEN`, computed at run time and never printed), so it reaches what the token may do on the bucket; `_R2_ACCOUNT_ID` is read only by `doctor`. All are read from the environment only |
| `bundle probe` | the live check of the multipart upload (issue #551): against the real bucket, with the same R2 settings as publish (no key file), it prints whether `ListParts` returns each part's md5 as its ETag (a "no" only slows resume and does not fail the run), whether `CompleteMultipartUpload` honours `If-None-Match: *` and what a failed Complete answers; exits non-zero on any answer that is not yes. `mise run r2:probe` runs it |
| `bench run`, `bench history` | the History bench: ask a coding agent questions about a repository's history with files and git, with ahto, or with both, and grade each answer against what git computes; [the baseline](bench-baseline.md) lists each arm's prompt, tools, limits and rates |
| `sandbox host`, `sandbox stop` | the root sandbox host that runs a gateway's Firecracker sandboxes on Linux, and stopping it ([agents](agents.md#run-on-another-peer)) |
| `sandbox command --worktree <dir> -- <program>` | the start line of a program sandboxed in a folder, starting nothing; it fails while no sandbox provider is built ([agents](agents.md#the-policy-and-the-start-line)) |

## Global flags

| Flag | What it does |
|---|---|
| `--lake <dir>` | the lake to use (`AHTO_LAKE_DIR`) |
| `--config <file or dir>` | a YAML config, or a directory of them; repeat to layer (`AHTO_CONFIG`) |
| `--env <name>` | `development`, `test`, `staging` or `production` (`AHTO_ENV`) |
| `--profile <dir>` | write Go profiles (cpu, heap, mutex and more) to this directory; `report` prints a table of spans, `trace` adds an execution trace (large, and slow for cgo-heavy commands such as parse) |
| `--log-level`, `--log-format` | how much to log, and as console text or JSON; the development default level is `debug`, and the "config loaded" debug line appears only when you pass `--log-level` or set `AHTO_LOG_LEVEL` (or a file sets another level than the default) |
| `--progress` | `auto` (live spinner and bar on a terminal; plain lines when stderr is a pipe, `NO_COLOR` is set or `TERM=dumb`), `plain`, or `json` (one `{"event":"progress","v":1,...}` line per event, and a `phase_end` per phase, on stderr) |
| `--idempotency-key <key>` | the `Idempotency-Key` every write to a gateway carries (`AHTO_IDEMPOTENCY_KEY`; 1 to 255 printable ASCII, refused before any call otherwise). Without it each write call makes its own random key, so a retry of that call is applied once. Set it from a script to send a command again after a restart and have it applied once; a command that makes several writes derives each write's key from yours and the write's position (the first sends it as given). See [idempotency keys](gateway.md#idempotency-keys) |
| `--pprof-listen <addr>` | serve Go's pprof on this loopback address while the command runs |

## ahto version

`ahto version -o json` is an array of `{"name", "version"}` entries. The first seven (`ahto`, `go`, `git`,
`duckdb`, `lake schema`, `platform`, `cgo`) are unchanged; RFC 0054 appends these after them, so a reader that
looks entries up by name, or reads a prefix, is not affected. None needs a network call, a config file or a
command: they are stamped by `scripts/build.sh`, read from the version string, or read from the binary's own path
(once per process, so a polled `GetInfo` does not touch the disk). The text output (`ahto version`, no `-o json`)
has the same rows, but its first column is one character wider (`installed-by` is the longest name), so only the
JSON is byte for byte what it was; read the JSON.

| name | value |
| --- | --- |
| `channel` | read from the version string (`upgrade.IsRelease`): `stable` for `vX.Y.Z`, `edge` for `vX.Y.Z-edge.N`, `source` for everything else (a `git describe` string, `-dirty`, `-rc.N`, `dev`). It is information: update logic reads the version itself, and takes a signed `-rc.N` for the release it is (`upgrade.IsTag`) |
| `installed-by` | `homebrew` or `apt` (the path, as `ahto upgrade` decides it); else `source` (not a release, in a container or not); else `container` (a release, with `/.dockerenv`, `/run/.containerenv` or `KUBERNETES_SERVICE_HOST` present); else `script` (`~/.local/bin/ahto`, or `ahto.exe` on Windows, where `scripts/get.sh` puts it); else `manual` |
| `build` | `<commit, 12 characters> <ci or local>`; `unknown local` when nothing stamped a commit; `<commit>-dirty` when a tracked file was changed at build time |
| `signer` | the Developer ID Team ID the binary is signed with; `none` (no build is signed with one yet) |
| `api-level` | one integer, `1` today; raised when behavior Term or another client can see changes, never for a new field or capability |
| `capabilities` | what this binary registers, sorted: `version-fields` in every build, `upgrade` where the `upgrade` command is (the full build, not the light one); `GetInfo` adds what the running settings switch on (see [gateway](gateway.md)); later changes append their own. A name never changes meaning once published |

`GetInfo` carries the same values (`channel`, `installed_by`, `build_origin`, `signer`, `api_level`,
`capabilities`; `commit` now also holds the stamped commit of a release build), so a running gateway answers
the same question over its API. Both read `src/buildinfo`.

**The range a client reads.** A client such as Ahto Term names the lowest and the highest `api-level` it was
written for. Below the lowest it refuses the binary and says to update ahto. Above the highest it still runs and
uses only the capabilities it knows: it ignores a name it does not know, and enables nothing a missing name would
need. Within one level fields are only added, never removed or renamed. A gateway older than the fields answers
`api_level` 0 and no capabilities, which is below any range.

On the client side: `-o json` joins `capabilities` with commas, one string, while `GetInfo` carries a repeated
string; split the first on `,`. If the version call itself fails (a binary so old it has no `-o json`, or none
at all), treat the binary as `api-level` 0: below the range, so refuse it and say to update ahto. A binary that
lists no `capabilities` entry is the same case.
