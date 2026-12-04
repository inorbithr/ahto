# Debugger

The debugger takes traces, logs and crash reports from your own programs and ties each one to the commit and file it came from.

It is the first part of a larger plan: what is built is the receiving end and the lookup. Probes
that reach into a running program are not built.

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

### Watch it from the command line

`ahto agent tap` lists the last 50 calls (`--limit`, up to 4096), oldest first, with a
line of P50, P95 and P99 latency, time to the first token, tokens and tool calls under
them. `--agent`, `--session`, `--name` and `--kind` (`model_request`, `model_response`,
`tool_call`, `tool_result`, `mcp_call`, `skill_load`, `hook`) narrow it. `--follow` prints
the list, then each call as it ends, until you stop it. `-o jsonl` and `-o csv` print one
call per line for a script.

`ahto agent tap -- <agent> [args...]` runs the agent with its base URL on the tap, passes its
input and output through, prints its calls on stderr while it runs and the summary when it
exits, and exits with the agent's code. The agent gets `ANTHROPIC_BASE_URL` on the tap, which
Claude reads; `codex` also gets `openai_base_url` on `/tap/codex/` when it is signed in with ChatGPT and on `/tap/openai/`
with an API key. Without the tap on (`--tap-listen off`), it says so and runs nothing.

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
| `debug.retention_days` | `7` | days kept, 1 to 90, counted from when ahto received the data |

Both listeners are on loopback only and are never started in public mode or with
`protocol.allow_remote`.

## Not built yet

Probes (breakpoints and snapshots in a running program) are planned. The design is
[RFC 0021](../atlas/rfc/0021-debugger-backend-otlp-ingest-crashes-and-code-mapping.md).
