# Debugger

The debugger takes traces, logs and crash reports from your own programs and ties each one to the commit and file it came from.

It takes telemetry, keeps it, maps it to your code, and lets you set short-lived
[probes](#probes) in a running Go program.

## Sending telemetry from another host or pod

The loopback receiver takes this machine only. A container, a pod or another host sends to the remote intake, which is off until you set `debug.ingest.listen` and a token:

```sh
AHTO_DEBUG_INGEST_LISTEN=0.0.0.0:4318 AHTO_DEBUG_INGEST_TOKEN_FILE=/run/secrets/ahto-ingest ahto serve ...
OTEL_EXPORTER_OTLP_ENDPOINT=https://ahto.internal:4318 OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer $TOKEN" ./your-program
```

It takes `POST /v1/traces`, `/v1/logs` and `/v1/sites` only, each with `Authorization: Bearer <token>`; a missing or wrong token is 401. It reads nothing back, opens no other rpc, and works with `protocol.allow_remote`, where the debug service stays closed (reading needs a loopback gateway). The token is plain HTTP on the wire: put TLS in front. The Helm chart exposes it with `debugIngest.enabled`; the Docker image only with the variables above. Not in public mode.

A workload can send its own short-lived token instead of the shared one, when the gateway has sign-in (an identity network). Admit the workload's node key with `AdmitWorkload` (no role is needed), then on that node run `ahto debug-token` (`--ttl`, 10 minutes by default, 1 hour at most) and set `OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer $(ahto debug-token)"`; the token is signed with the node key and the intake checks it against the membership log, so a revoke or an expiry ends that sender alone. Refresh the header before it expires (restart the exporter or reread a file). The shared token keeps working beside it. Design: [the debugger RFC](../atlas/rfc/0021-debugger-backend-otlp-ingest-crashes-and-code-mapping.md), "Per-sender intake credential".

A sender token has no clock-skew leeway: it is refused once its expiry has passed on the gateway's clock, so a sender whose clock runs fast fails closed (mint with a shorter `--ttl` only if its clock is slow; fix the clock otherwise).

The intake counts what it does. `ahto node stats` shows `ingest <route>` rows (`/v1/traces`, `/v1/logs`, `/v1/sites`, and `other` for any other path) with `accepted` (split into `accepted_shared` and `accepted_sender` by the credential that opened the request), `unauthorized` (401) and `failed` counts since the gateway started, and the signed document carries them as the `ingest` object. When the 401s of one minute pass `debug.ingest.alert_401_per_minute` (30 by default) the gateway logs one warning, `debug ingest: 401 rate above the limit`, and node stats report `alerting: true` until that minute ends. A wrong or leaked token and a scan both show up there. `mise run ingest-gate:probe` is the other monitor: it checks the gate refuses and accepts what it should on the built binary.

## What is built

`ahto serve` listens for OpenTelemetry over OTLP/HTTP on `127.0.0.1:4318`, the port exporters
use by default, so a program that already exports traces needs no change:

```sh
OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318 ./your-program
```

ahto keeps what it receives in its own DuckDB file, beside the lake and not in it, for 7 days.
It maps a build to a commit of the lake using the revision Go stamps in the binary (or the
`service.version` the program reports: a tag, a branch or a commit), and a stack frame to the
file and line in that commit.

| Call | What it returns |
|---|---|
| `GET /v1/debug/targets` | the services that sent something |
| `GET /v1/debug/traces`, `/traces/{trace_id}` | find traces, read one |
| `GET /v1/debug/logs` | logs |
| `POST /v1/debug/crashes` | send a crash report |
| `GET /v1/debug/crashes`, `/crashes/{id}` | list crash reports, read one with its code mapped |
| `GET /v1/debug/node/stats?window_seconds=N` | one signed snapshot of what this node uses (below) |

## Try it without a program

With `ahto serve` running, send one span by hand and read it back:

```sh
curl -s -X POST http://127.0.0.1:4318/v1/traces -H 'Content-Type: application/json' -d '{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"demo"}}]},"scopeSpans":[{"spans":[{"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b174","name":"GET /hello","kind":2,"startTimeUnixNano":"1700000000000000000","endTimeUnixNano":"1700000000050000000"}]}]}]}'
curl -s http://127.0.0.1:8080/v1/debug/traces
```

```text
{}
{"traces":[{"trace_id":"5b8efff798038103d269b633813fc60c","service":"demo","root":"GET /hello","start":"2023-11-14T22:13:20Z","duration_us":"50000","spans":1,"error":false,"error_message":"","version":""}],"next_page_token":""}
```

## Agent traffic

`ahto serve` also runs the agent tap on `127.0.0.1:4319`: a pass-through for an agent's
model calls that records each one, so you can see what your local agents send and get back.
An agent goes through it when its base URL points at the tap:

| Route | Goes to |
|---|---|
| `/tap/anthropic/` | Claude's base URL (`https://api.anthropic.com` by default) |
| `/tap/openai/` | Codex's base URL (`https://api.openai.com` by default) |
| `/tap/codex/` | `https://chatgpt.com/backend-api`, Codex signed in with ChatGPT |
| `/tap/xai/` | Grok's base URL (`https://api.x.ai/v1` by default) |
| `/tap/local/<agent>/` | an agent whose base URL is on this machine, such as `ollama` |

For example `ANTHROPIC_BASE_URL=http://127.0.0.1:4319/tap/anthropic claude`. The agent's own
key passes through; the tap keeps the headers with every secret masked, the model, the
tools the agent offered, the status, the sizes, the time to the first token and the tokens. It keeps no prompt or output text unless
`--tap-bodies` is on. The last 4096 calls are kept in memory only. Only a loopback caller
reads them, and with sign-in on only an admin, as with the [agent runs](agents.md#runs).

| Call | What it returns |
|---|---|
| `GET /v1/debug/agent/traffic` | the calls, newest first, with P50, P95 and P99, the routes and the address the tap listens on |
| `GET /v1/debug/agent/traffic/watch` | each call as it ends; `from_seq` continues a list without a gap |
| `GET /v1/debug/agent/efficiency` | per tool, MCP server and skill tool: how often it was offered, called and left unused, with its results, errors, latency and retries |

### Watch it from the command line

`ahto agent tap` lists the last 50 calls (`--limit`, up to 4096), oldest first, with a
line of P50, P95 and P99 latency, time to the first token, tokens and tool calls under
them. `--agent`, `--session`, `--name` and `--kind` (`model_request`, `model_response`,
`tool_call`, `tool_result`, `mcp_call`, `skill_load`, `hook`, `mcp_connect`) narrow it. `--follow` prints
the list, then each call as it ends, until you stop it. `-o jsonl` and `-o csv` print one
call per line for a script.

A `tool_result` comes from the next request the agent sends, the one that hands the result
back to the model: it is named by the call it answers and keeps the result's size and whether
it failed, never its content. A `skill_load` carries the skill's name.

A `tool_call`, `mcp_call`, `skill_load` and `tool_result` carry `call_id`, the provider's id
for that tool call (`toolu_...` from Anthropic, `call_...` from OpenAI). A call and its result
share it, and so do a hook's result and the wire's result for the same run, so a client can
show them as one row. In a turn's trace the same id is the `gen_ai.tool.call.id` attribute of
the tool's span event. A call whose provider sends no id has none.

A turn also takes the tool results that carry no turn number (how long the tool ran, the size of
what it returned and whether it failed) when their `call_id` is one of the calls the turn's reply
asked for and their session is the turn's or none. Those are the results pushed over OTLP
(Codex's tool events today) and a hook result posted before its session had a turn; a hook
result posted later already belongs to the session's last turn. They come after the reply, so
they sit after it in the turn.
The turn's span names the provider in `gen_ai.provider.name` (`anthropic`, `openai` for the
`openai` and `codex` routes, `x_ai`; none for a model on this machine) and carries
`gen_ai.usage.cache_write.input_tokens` when the reply wrote to the prompt cache.

### Backfill from the agents' own session files

`ahto agent tap --backfill` adds sessions that ran without the tap, so `--efficiency` covers
them. It reads, once and on request (it never watches files), the newest 20 sessions
(`--sessions N`) of Claude Code in this directory's project (`CLAUDE_CONFIG_DIR` or
`~/.claude`, `projects/<project>/*.jsonl`) and of Codex (`CODEX_HOME` or `~/.codex`,
`sessions/**/rollout-*.jsonl`), or one with `--session ID`; `--agent claude|codex` narrows it.
The CLI reads the files and posts packets to the gateway's tap over loopback; the gateway never
reads a file in your home directory. A session the tap already holds is skipped.

It keeps the model, the tokens (in, out, cache read and write), each tool, MCP and skill call
with its `call_id`, name and a hash of its arguments, and each result with its size in bytes
and whether it failed. It never keeps or sends a prompt, a reply, a tool's input or output or
an error's text. The packets have provider `transcript`. It prints how many sessions, packets
and skipped lines (too long, or not JSON) it handled. Claude Code does not document its
transcript records and may change them; Codex's come from its source. Codex has no Skill tool,
so a Codex backfill has no skill loads.

`ahto agent tap --efficiency` says how well the agents use the tools they are offered, over the
calls the tap keeps (`--agent`, `--session` and `--route` narrow it). A row per tool, MCP server and skill
tool says how often requests offered it, how often replies called it, how often it was offered
and not called, its definition's size in bytes and the tokens around its calls. It also says:

- `RESULTS` and `ERRORS`: the results matched to its calls by `call_id`. A result the wire, a
  hook and OTLP all report counts once, and fails when any of them says it failed.
- `P50`, `P95` and P99 (in `-o json`): nearest-rank percentiles of the results' latency, from
  the hook or OTLP report that timed the tool.
- `RETRIES`: calls of the same tool with the same arguments in the same session, within 3
  turns of the one before, the same turn included (two identical calls side by side do the
  work twice). The tap keeps a 64-bit hash of each call's arguments for this,
  never the arguments.
- `LOADED`: on the `Skill` row only, the skill loads the agent reported itself over
  OpenTelemetry. They are kept apart from `CALLED`: a load the model asked for with the Skill
  tool shows on the wire as a call and in the agent's report as a load, and a skill a slash
  command loads shows only as a load. Neither is counted twice, and the summary's tool calls
  leave reported loads out.

A result whose `call_id` matches no call the tap still keeps is counted under the table, not
dropped.

Under the table come a line per model, then a line per route, `route <name>: <summary>`, then
the summary of all. A route is the tap path the traffic used, the packet's provider:
`anthropic`, `openai`, `codex`, `xai` or `local/<agent>`, the most replies first. What an agent
reported itself over OpenTelemetry (`otlp`), Claude Code's hooks and a transcript backfill
are sources, not routes: they make no route line. `--route <name>` counts only that route's
packets (it leaves the sources out too), and works with `--efficiency` only. `-o json` carries
the same lines as `routes`.

`hook` and `mcp_connect` come from Claude Code's own OpenTelemetry log events, which it
sends to the OTLP receiver on `--otlp-listen`: a `hook` is one hook run, named by the hook
(or its event), with how long it took and `error`, `cancelled` or `blocked` when it did not
pass; an `mcp_connect` is an MCP server connecting, named by its status (`connected`,
`failed`), with the plugin or server name when Claude says it and the error code when it
failed. A `claude_code.tool_result` event becomes a `tool_result` packet with provider
`otlp` and agent `claude`: the tool (an MCP tool is already named `mcp__<server>__<tool>`,
so its server is taken from the name), the run's `tool_use_id` as `call_id`, how long it
ran, the size of what it returned and whether it failed. What the tool was given and the
failure's text are never read. A `claude_code.skill_activated` event becomes a `skill_load`
packet with provider `otlp`, counted under `LOADED`. Its `skill.name` is kept only when it is
a real name: Claude Code reports a user's or a plugin's skill as `custom_skill` unless tool
details are on, and ahto never turns them on, so such a load carries no name. Only these four
events become packets. Claude's other events
stay in the logs (`debug_list_logs`) of the local store, with the attributes Claude puts on
every event, the signed-in account included, for the store's retention. Events that arrive
on the remote intake are never turned into calls.

Claude Code's HTTP hooks give a second `tool_result` for each tool it runs, posted to
`/tap/hooks/claude` after the run (`PostToolUse`) or its failure (`PostToolUseFailure`): the
tool, its MCP server (plugin servers included), how long it ran, the size of what it returned
and whether it failed. What the tool was given, what it returned and the failure's text are
never kept. These results have provider `hooks`, so they can be told from the ones read off
the agent's next request, carry the run's `tool_use_id` as `call_id`, and belong to the session's last turn. The tap answers an empty 204,
which Claude reads as success; a post with an `Origin` header (a browser page) is refused, and
a body over 1 MiB is refused. When `ahto serve` is not running, Claude reports the hook as a
non-blocking error and carries on.

Codex gives the same from its own OpenTelemetry trace export. Each `codex.tool_result` event a
`codex` service sends to the OTLP receiver on loopback, with the tap on, becomes a `tool_result`
packet with provider `otlp` and agent `codex`: the tool (an MCP tool named
`mcp__<server>__<tool>` whether Codex gives the namespace bare or prefixed, a namespace of only
`mcp__` leaving the tool's own name, a tool in another namespace `<namespace>__<tool>`), its MCP
server (none for a tool in `functions` or in no namespace), the `call_id`, how long it ran, the
size of what it returned and whether it failed. What the tool was given, what it returned, the
error text and the signed-in identity are never read, and the event is taken off its span, so
the trace store does not keep it either. Codex logs its `codex.skill_invocation` event only to
its log export, which `ahto agent tap` also points at the receiver. With the tap on, that record
becomes a `skill_load` packet with provider `otlp` and agent `codex`, in the session
`conversation.id`, named by `skill.name` when that is a real skill name; it counts as `loaded`
on the `Skill` row, as Claude's does. Nothing else of the record is read (`user.id`,
`user.account_id`, `auth_mode` and the model never reach a packet). Every other Codex log
record from the loopback, a `codex.tool_result` included (the trace export already counts it),
is dropped and not stored, so Codex's identity fields stay out of the log store. Events on the
remote intake, and from other services, stay as they are.

`ahto agent tap -- <agent> [args...]` runs the agent with its base URL on the tap, passes its
input and output through, prints its calls on stderr while it runs and the summary when it
exits, and exits with the agent's code. The agent gets `ANTHROPIC_BASE_URL` on the tap, which
Claude reads; `codex` also gets `openai_base_url` on `/tap/codex/` when it is signed in with ChatGPT and on `/tap/openai/`
with an API key, and `grok` (Grok Build) gets `GROK_XAI_API_BASE_URL` on `/tap/xai`.
`codex` also gets `-c otel.trace_exporter` pointed at the OTLP receiver's `/v1/traces` and
`-c otel.exporter` at its `/v1/logs`, so its tool results and skill loads show up, unless you
pass your own `otel` override or your `config.toml` already sets either exporter; ahto sets
none of Codex's content options.
`claude` also gets its OpenTelemetry log export pointed at the OTLP receiver
(`CLAUDE_CODE_ENABLE_TELEMETRY=1`, `OTEL_LOGS_EXPORTER=otlp`, the logs endpoint, a one-second
export interval, and `OTEL_METRICS_EXPORTER=none` unless you set one), so its hook runs and MCP
connections show up; ahto sets none of Claude's content options (prompts, tool details, API
bodies). When you already export Claude's logs somewhere (`OTEL_LOGS_EXPORTER` or an OTLP
endpoint set), or the receiver is off, nothing is added. Without
the tap on (`--tap-listen off`), it says so and runs nothing.

`ahto setup --tap` writes the same into the agents' user config, so every run is tapped while
`ahto serve` runs: `env.ANTHROPIC_BASE_URL` in `~/.claude/settings.json` and the top-level
`openai_base_url` in `~/.codex/config.toml`, keeping everything else in them. In
`~/.claude/settings.json` it also adds one `http` hook posting to `/tap/hooks/claude` under
`PostToolUse` and `PostToolUseFailure` (matcher `*`, a 2-second timeout), beside any hooks of
your own; a new tap address replaces it, and `--tap=false` takes out only these hooks. The
hooks are added even when the base URL is a gateway of your own, since they record tool runs
wherever model traffic goes. A `hooks` value Claude would not read (not an object, or an event
that is not a list) is refused before anything is written. A base URL of
your own (a proxy, a gateway) is left as it is: only a plain `http` address on this machine
under `/tap/` counts as the tap's. `ahto setup --tap=false` takes out only the tap's.
Claude's `settings.json` is rewritten through JSON: every value stays, numbers exactly, but
its keys come back sorted and indented by two spaces, and `--tap=false` does not bring the
old layout back. Both files are written readable by you only (mode 0600). Grok Build reads its API address from its environment only, so run it as
`ahto agent tap -- grok`.

## Node stats

`ahto node stats` asks the running `ahto serve` on this machine for one snapshot of the CPU,
memory and disk it uses, measured over a window (10 seconds by default, `--window 1s` to
`--window 60s`). It checks the signature before it prints anything. With sign-in on it signs
in as this node's owner first, like `ahto ui`; with sign-in off it asks over loopback.

```sh
ahto node stats                      # a table; a field the OS cannot measure says "not measured"
ahto node stats --json > stats.json  # the signed document
ahto node stats verify stats.json --fingerprint <your network's fingerprint>
```

`verify` checks the schema, the domain and the signature, then prints the network's
fingerprint, the peer ID derived from the key, and when the snapshot was measured. Use `-` to
read standard input. `--fingerprint` refuses a document from another network.

A signature proves the body is unchanged since that key signed it. It does not prove whose key
it is, or that the figures are honest.

Who can ask: with sign-in on, an admin only (a member gets 403, no session 401); with sign-in
off, loopback only. A node with no network key, or a gateway with no p2p server, answers 503.

### The document

```json
{
  "schema": "ahto.node.stats/v1",
  "body": "{\"measured_at\":\"...\",\"window_seconds\":10,...}",
  "fingerprint": "<the network's fingerprint, hex>",
  "key": "<the signer's log key, hex: a type byte, then the public key>",
  "signature": "<base64>"
}
```

`signature` is over SHA-256 of `ahto/node-stats/v1` and a newline, followed by the bytes of
`body` exactly as they are. Parse `body` only after the signature checks. It holds:

| Field | What it is |
|---|---|
| `measured_at`, `window_seconds` | when the window ended (RFC 3339, UTC) and how long it was |
| `build` | `version`, `commit`, `go_version`, `os`, `arch`, `started_at` |
| `cpu` | `logical` CPUs; `process_seconds` since the start; `process_cores` over the window; `load_1m` |
| `memory` | `go_bytes`, `heap_live_bytes`; `peak_rss_bytes`, `machine_bytes`, `machine_available_bytes` where the OS gives them |
| `disk` | `stores` (bytes for `lake`, `tasks`, `runs`, `debug`), `timed_out` (stores whose walk passed 2 s), `filesystem_bytes`, `filesystem_free_bytes` for the lake's filesystem |

A field the OS cannot measure is left out, never zero. The body names no network, peer ID,
path or host. The design is
[RFC 0037](../atlas/rfc/0037-signed-node-stats-snapshot.md).

## Settings

| Setting | Default | What it does |
|---|---|---|
| `--otlp-listen` (`AHTO_OTLP_LISTEN`) | `127.0.0.1:4318` | where `ahto serve` takes OTLP; `off` turns it off |
| `--tap-listen` (`AHTO_TAP_LISTEN`) | `127.0.0.1:4319` | where `ahto serve` runs the agent tap; `off` turns it off |
| `--tap-bodies` (`AHTO_TAP_BODIES`) | off | the tap keeps request bodies and unstreamed reply bodies, masked and cut to 4 KiB |
| `debug.path` | `debug/debug.duckdb` in ahto's data folder | the store; one process opens it, `ahto serve` |
| `debug.ingest.listen` (`AHTO_DEBUG_INGEST_LISTEN`) | off | `host:port` of the [remote intake](#sending-telemetry-from-another-host-or-pod); needs a token below |
| `debug.ingest.alert_401_per_minute` | 30 | 401s in one minute above which the intake logs a warning and node stats report `alerting` |
| `debug.ingest.token_file`, `debug.ingest.token_env` | none | exactly one: a file holding the shared token, or the name of an environment variable that holds it. The token never goes in the config |
| `debug.retention_days` | `7` | days kept, 1 to 90, counted from when ahto received the data |

The `--otlp-listen` receiver and the `--tap-listen` tap are on loopback only and are never
started in public mode or with `protocol.allow_remote`. The [remote intake](#sending-telemetry-from-another-host-or-pod) is the
other listener: it is off by default, always needs a token of at least 16 bytes, takes writes
only, and does start with `protocol.allow_remote`. It is never started in public mode.

Reading the debugger from another machine needs sign-in. With `protocol.allow_remote` and
identity off the debug service is closed and every read is refused. With identity on, the
debug service opens: reads follow the gateway's roles (an admin reads everything, a member
the read-only calls, nobody else anything), and approving a probe needs a signed-in person.
In public mode the debugger stays closed. On a loopback gateway with no authority log (`authority.member` unset) nothing changes: no sign-in. When the node holds the log, a caller on loopback needs a session too ([when it applies](identity.md#when-it-applies)).

## Sending from your program

- Metrics are not kept: `POST /v1/metrics` answers 404. Most OpenTelemetry SDKs export
  metrics by default and then log an error every interval, so set `OTEL_METRICS_EXPORTER=none`.
- The OpenTelemetry SDKs batch spans: their default delay for traces is 5 seconds (an SDK
  setting, `OTEL_BSP_SCHEDULE_DELAY`, not an ahto one), which is most of the time between
  emit and seeing it.
- A crash is captured when a span event or log record carries `exception.stacktrace` that
  holds a Go stack, or when you `POST /v1/debug/crashes`. A process that dies cannot send its
  own panic: something outside it (a supervisor, a sidecar) must send the text.

## Probes

A probe captures what a running Go program holds at one line, without pausing it. Build,
run and set one:

1. Build with the wrapper: `AHTO_PROBE_PACKAGES=example.com/shop/internal go build -toolexec probebuild ./...`.
   `AHTO_PROBE_PACKAGES` is a comma list of import-path prefixes to put probe sites in (for
   example `example.com/shop/internal,example.com/shop/cmd`); empty means the whole main
   module.
2. Call `probe.Start(ctx, probe.Config{Service: ..., Version: ...})` from
   the SDK's `sdk/go/probe` package in `main`. It polls the loopback receiver for
   probes of this build.
3. Send the build's site table, so a probe on a line with no site is refused:
   `probebuild publish -receiver 127.0.0.1:4318 -service shop -version v1.2.0`. It names the
   commit too (HEAD of the module directory, or `-revision`), which decides who may read the table
   while repositories are [kept private](private-repositories.md).
4. Create a probe with `POST /v1/debug/probes` (service, version, file, line and kind:
   snapshot, logpoint or record).
5. A signed-in person approves it in the browser, Debugger, Probes tab. An agent can ask for
   a probe but never approve one.

A probe waits 30 minutes for approval, then is live for 30 minutes and takes 5 hits (a
record probe takes 64 steps). A build may have 2 probes pending or live. Values with names
like password, secret or token are redacted. The design is
[RFC 0021](../atlas/rfc/0021-debugger-backend-otlp-ingest-crashes-and-code-mapping.md) and
[PRD 0005](../atlas/prd/0005-debugger-telemetry-crashes-and-probes-without-execution.md).
