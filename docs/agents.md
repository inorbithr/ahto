# Agents

The agents service lets the gateway run a coding agent such as Claude or Codex on your machine, and streams what it does back.

It is off by default. You reach it with `ahto agent`, the gateway's REST API, its MCP tools and
the web UI. A run can also go to another peer of your network and run there in a Firecracker
microVM. This page says how to turn it on, which agents exist, how to send a run to a peer and
where it stops.

## Turn it on

Set `agents.enabled` in the config (or `AHTO_AGENTS_ENABLED=true`) and restart `ahto serve`:

```yaml
agents:
  enabled: true
  default: claude          # the agent a call uses when it names none
```

The agent's own program must be installed and signed in on this machine; ahto starts it and does
not sign it in. `claude` and `codex` are on and use your subscription sign-in by default; the
others are off until you set them.

| Agent | Default | How ahto reaches it |
|---|---|---|
| `claude` | on, `read_only` | the `claude` program, with your sign-in |
| `codex` | on, `read_only` | the `codex` program, with your sign-in |
| `grok` | off | an HTTP API (`base_url`, `model` `grok-4`), needs `api_key` |
| `mistral` | off | an HTTP API (model `devstral-medium-latest`), needs `api_key` |
| `ollama` | off | a model on this machine (`http://127.0.0.1:11434/v1`, model `qwen3-coder:30b`, or `qwen3:1.7b` on a small machine), needs no key |
| `deepseek` | on, ready once a key is set | the DeepSeek API through its Anthropic-compatible endpoint (`https://api.deepseek.com/anthropic`, model `deepseek-flash`), run by the `claude` program; needs `api_key` or `AHTO_AGENTS_DEEPSEEK_API_KEY` |

### Agents in a container

The image `ahto` has no agent program. The image target `claude-release` (or `claude-source`) is
the same image plus the vendor's `claude` program, pinned to one version and checked by SHA-256
when the image is built, about 300 MB larger. It sets `AHTO_AGENTS_RUN_AS=agent`: `agents.run_as`
names the user the agents' programs run as, so a run cannot read what the gateway's user owns
(its node key, write token and sessions, all mode 0600 in 0700 folders). The gateway starts the
program as that user, needs CAP_SETUID, CAP_SETGID and CAP_CHOWN for it (the image gives them to
the `ahto` file), and refuses the run when it cannot; it never falls back to its own user. The
program's home is `/data/agent`, on the data volume, owned by `agent` and mode 0700, made by the
image as root: the sign-in (`~/.claude/.credentials.json`) lives there and survives a container
swap that keeps the volume. The gateway never creates, chmods or chowns it and refuses a run when
it is a symbolic link, a file, not `agent`'s or open to others. A volume made by another image has
none; make it once: `docker run --rm --user root --entrypoint install -v <volume>:/data <claude
image> -d -o agent -g agent -m 0700 /data/agent`. Start the container with the default
capabilities (not `--cap-drop ALL`, which must keep SETUID, SETGID and CHOWN, and not
`--security-opt no-new-privileges`, which switches the file capabilities off).

A data volume made before `run_as` was on keeps its old mode, 0755. When you turn `run_as` on for
such a volume, run `chmod 0711 /data` once (for example `docker run --rm --user root --entrypoint
chmod -v <volume>:/data <claude image> 0711 /data`): the `agent` user can then pass through
`/data` to its home, `/data/agent`, but cannot list or read the rest.

Never mount the docker socket into this image: the socket is root on the host for anyone who reaches it, the `agent` user included.

**Known limit: the loopback.** The agent's program shares the container's network with the
gateway, which needs no sign-in on loopback, so the program can call the gateway's API there,
writes included (the gateway's own page even hands out the write token). Use this image only for
repositories you trust until that is closed; the options (a unix-socket peer check, or a second
container for the program) are compared in `atlas/studies/0065`. Opt-in image, never the default.

Sign in once, inside the running container, as the `agent` user (the CLI prints a link and asks
for the code the browser shows, so no browser is needed in the container):

```sh
docker exec -it -u agent <container> claude auth login
docker exec -u agent <container> claude auth status --text
```

Then `GET /v1/agents` shows `claude` ready. A subscription sign-in ends after a while;
`claude auth status --text` shows when. Sign in again the same way.

Every agent takes the same keys, and a key that does nothing for an agent is refused at start:
`enabled`, `auth` (`subscription`, `api_key` or `none`), `model`, `models`, `ask_model`, `binary`, `base_url`,
`api_key`, `protocol`, `sandbox`, `timeout` (10 minutes when unset) and `sandbox_mcp` (`claude` only, see below).
`agents.run_as` (`AHTO_AGENTS_RUN_AS`) is one key for all agents, not one per agent: the user their programs run as, a name or a uid, never root or the gateway's own user (Unix only; empty runs them as the gateway's user).

**Pinned models.** `model` is the default and `models` the allowed ids; the default must be in
the list. `claude` ships `claude-haiku-5-5`, `claude-sonnet-5-5` and `claude-opus-5-5`, with
`ask_model` `claude-haiku-5-5` for `ask` (read-only questions) and `model` `claude-sonnet-5-5` for `run`.
Opus only on request, never a floating alias. A model outside the list is refused with
`INVALID_ARGUMENT`; on a dispatched run the peer checks its own list and answers
`PERMISSION_DENIED` naming the model. An empty model uses the default for the kind. The `claude`
program always gets `--model`; a claude with no model is an error. `codex` is pinned too: `gpt-6.1-sol` by default, with `gpt-6.1-terra` allowed (the ids the codex CLI lists for its sign-in), and `-m` is always passed. A dispatched run records the model the peer resolved on the caller's row as well. Each run records its model,
tokens, cost and turns. `sandbox` is
`read_only` or `workspace_write`: the second lets the agent change files. `agents.mcp.servers`
lists MCP servers, each a `command` (spoken to over stdio) with an `env` map, or a `url`
(streamable HTTP) with a `headers` map. A server is on unless it sets `enabled: false`. `TestMCPServer` (admin only, refused on a public gateway) connects to one server as the settings give it now, a change saved and waiting for a restart included (Settings has a Test button on each MCP server card), runs `initialize` and `tools/list`, and answers the tool count, the first eight tool names or the error, within 10 seconds, with every header and env value masked; a redirect to another host is refused. A
`command`, an agent's `binary` and the firecracker `jailer`, `firecracker`, `mkfs`, `kernel`, `rootfs` and `base_dir` are not writable by remote callers: set them in the config file when the gateway takes them. An MCP server's process group is killed with the run.

`claude` and `codex` in `api_key` mode also take `base_url`, to reach the API through another
host. The key still never enters the program: ahto's key proxy sets it on the way out. The URL
is https, or plain http to a loopback address (a model on the same machine, such as Ollama).
For a model that does not bill like Claude, the run's cost stays empty: the CLI's own price
assumes Claude tokens, so ahto drops it unless the base URL is the Anthropic API.

A `usage` event says what the run used so far. `final` is true on the end-of-run total and false on a
running total, so a client keeps the latest and never adds them up. A `claude` run sends a running total
per assistant message (the CLI's per-message usage, each message counted once; its output tokens are a
lower bound until the end) and the final one when the CLI's result line arrives; a cancelled or lost run has
only running totals, and its row keeps the last. `cost_known` is false when `cost_usd` is 0 because the
CLI gave no price or the route is not Anthropic's: 0 with `cost_known` false is unknown, not free. ahto has
no price table. A run on a peer carries the peer's usage events unchanged.

The stored run keeps the same flag: `Run.cost_known` (and the `cost_known` column of the `runs`,
`run_changes` and `run_summary` tables) is set from the final usage, so a list or a run row tells a price
of $0 from an unknown one. A run stored before the flag existed reads known when its `cost_usd` is above 0
and unknown otherwise.

`protocol` says how an API agent is spoken to: `anthropic` (it runs through the `claude`
program, with its tools) or `openai` (an OpenAI-style chat endpoint, with ahto's tool loop).
`deepseek` and custom agents prefer `anthropic`; `grok`, `mistral` and `ollama` use `openai`.

### Custom agents

`agents.custom` adds your own API agents, one entry each. The name is 1 to 60 letters, digits
and dashes, and may not be a built-in agent's name:

```yaml
agents:
  custom:
    kimi:
      enabled: true
      protocol: anthropic            # or openai
      base_url: https://api.example.com/anthropic
      model: example-model
      api_key: "..."                 # or AHTO_AGENTS_KIMI_API_KEY
```

A custom agent's `auth` is `api_key` (the default) or `none`, for a local server with no key.

### In the app

Settings, Agents and connections (`#/settings?pane=agents`) changes all of this: the agents
switch, each agent's sign-in, protocol, key, base URL, sandbox and model, the default agent,
custom agents and MCP servers. Switches, models and the default apply at once; the rest
applies after `ahto serve` starts again. Keys and MCP headers can be saved, never read back:
the page shows a fingerprint. Test asks a custom agent for one word through the ordinary ask,
so the test is a run like any other. A gateway that remote clients or the public can reach
shows the page read only; change its config file there.

## Use it

From a terminal, with `ahto serve` running on this machine:

```sh
ahto agent run claude ~/src/app "explain the build"   # the agent works in that folder
ahto agent runs                                        # the run table, newest first
ahto agent runs 01JD...                                # one run and its events
```

`ahto agent run` prints the agent's tool calls as they happen and its answer at the end.
`--model` (a full id from the agent's `models`) and `--max-turns` pass through. `--gateway host:port` calls another gateway than the
one at `protocol.listen`. On this machine the command signs in with the node's key, so it works
with identity on. A coding agent's MCP connection signs in through `ahto mcp-headers`
([gateway](mcp.md#when-the-gateway-has-sign-in-on)).

| Call | What it does |
|---|---|
| `GET /v1/agents` | the agents, whether each is enabled, and whether it is ready |
| `POST /v1/agents/{name}/ask` | one question, one answer |
| `POST /v1/agents/{name}/runs` | a run that streams its steps as they happen |
| `GET /v1/agents/runs` | the runs, newest first; filter by `agent`, `states` (a state name, or `live` for every state that is not final) and `peer` (the runs a dispatch peer's sandbox ran), page with `page_size` and `page_token` |
| `GET /v1/agents/runs/{id}` | one run: its state, peer, times, exit code and error |
| `GET /v1/agents/runs/{id}/events` | a run's events in order; page with `after_seq` and `limit` |
| `GET /v1/agents/runs/{id}/watch` | a run's events as a stream, from `after_seq` (or the `Last-Event-ID` header) to the run's end; see [Watching a run](#watching-a-run) |
| `POST /v1/agents/runs/{id}/cancel` | stop a run and keep what it had; see [Cancelling a run](#cancelling-a-run) |

The stream of `POST /v1/agents/{name}/runs` is server-sent events, one `event: message` per step with the message as JSON. Its first message is a `state` event, sent as soon as the run has an id and before the agent (or the peer) has done anything, so a client has the run id at once:

```
event: message
data: {"event":{"kind":"state","time":"...","state":{"state":"running","phase":"starting","model":"m1"}},"run_id":"01JD..."}
```

`state.state` is the run's state (`running` here, `assigned` for a run on a peer; empty when the server keeps no run table, with an empty `run_id`). `phase` is `starting`, then `accepted` on a run on a peer: its second `state` event comes when the peer takes the run, with `peer`, the `model` the peer resolved and `peer_run_id`, the run's id in the peer's own table. Branch on `kind`, not on `phase`, which is for showing. A local run sends its first `state` event once the agent has started, so a local run that is refused (agent off, not ready, bad model) keeps its plain HTTP error status and shows no `running` line. A run on a peer sends it before the peer is dialled, so a failed dial, a failed sign-in at the peer or a peer that declines answer `200`, the `state` line, then `event: error`: after the first `state` event, read the stream, not the status. `agent_ask` and `POST /v1/agents/{name}/ask` leave state events out of `events`. The MCP tool `agent_run` is not a stream: it returns the collected messages, so its first item is the `state` event.

`ready` means the agent can run now: its program is installed and signed in, or its API answers.
An agent that talks to a chat API (`grok`, `mistral`, `ollama`) calls the MCP servers named under
`agents.mcp.servers`; `claude` and `codex` use their own tools. The model must make structured tool calls: `qwen2.5-coder` writes the call as text, so MCP never runs. `ollama` is not ready when `/api/show` lists capabilities without `tools`; a model can list `tools` and still not use it, so run `TestLiveOllama` for a model you choose.

The MCP tools are `agent_list_agents`, `agent_ask`, `agent_run`, `agent_list_runs`,
`agent_get_run`, `agent_list_run_events`, `agent_watch_run` (the stream, collected into one answer like every stream on MCP), `agent_cancel_run`, `agent_test_mcp_server` (admin) and `agent_dispatch` (the call one peer makes on another,
below).

## Runs

`ahto serve` records every run and ask in its run table ([configuration](configuration.md#runs)); a network admin reads it with SQL ([querying](querying.md#agent-runs)).
Each reply carries the run's `run_id`. A run moves `queued`, `assigned` (to this node),
`running`, then `finished`, `failed` or `cancelled` with the exit code of a CLI agent and the error. Its
events are the state changes, the prompt, each tool call and tool result the agent reports,
the tokens it used, and the answer.

The node renews the lease of a run while it lives. A run whose lease lapses is marked `lost`.
When such a run still ends (the machine slept past the lease, or the clock jumped), it stays
`lost`, and a `late_finish` event records how it ended. At start, `ahto serve` marks `lost`
every run left assigned or running, whatever node id it was assigned to: `ahto serve` is the
only process that writes the table, so a restart or a crash ended them. A run the table could
not assign ends `failed`. When the table cannot open (another process holds the file),
runs and asks answer `UNAVAILABLE` with the reason. Other commands that build the gateway keep
no run table: their runs are not recorded, and the three run calls answer `UNAVAILABLE`.

### A run that outlives its call

Ending a `Run` call stops the run. Set `keep_running` on the request and the run goes on
without the call: the table keeps its events, its answer and its diff, and the caller reads
them with `GetRun` and `ListRunEvents`. The agent's `timeout` (10 minutes by default) still
bounds the run. `keep_running` needs the run table (`FAILED_PRECONDITION`, reason
`keep_running_needs_run_table`).

A person may have `agents.max_detached_per_person` kept runs live (default 2) and the
gateway `agents.max_detached` (default 8); 0 turns it off. One more is refused with
`RESOURCE_EXHAUSTED` and the reason `too_many_detached_runs`. The `ErrorInfo` metadata has
`cap` (`person` or `gateway`), `limit` and `count`, and for the gateway cap also
`person_limit` and `person_count`. `ListRuns` answers `detached` with the caller's count, the
gateway's count and both limits. A run without `keep_running` is not counted.

### A run tied to a task

With `agents.task_runs` on (off by default), `Run`, `Ask` and `Dispatch` take a `task_id` and a
`parent_run_id`, and the run record keeps them with two plain labels, `harness` and `host`,
that ahto shows and never reads. `task_id` must be a task of this server's task store
(`NOT_FOUND`, reason `task_not_found`); `parent_run_id` must be a run of this server on the
same task (`parent_run_not_found`, `parent_run_other_task`), and a child that names no task
takes its parent's. `ListRuns` with `task_id` is the task's run summary, and with
`parent_run_id` the children of one run; each run's `parent_run_id` places it in the tree.
With the setting off the fields are ignored and the run is tied to no task. A task's
`assignee_kind` reads `agent` for an assignee such as `agent:reviewer` and `person` for any
other. RFC 0056 step 1.

### Watching a run

`WatchRun` (`GET /v1/agents/runs/{id}/watch?after_seq=N`, gRPC `WatchRun`) streams a run from the
run table: every event after `after_seq` (0 reads from the first), then each new one as it is
recorded, and the stream ends clean once the run is final and its last event, the `state` event
to `finished`, `failed` or `lost`, is sent. Use it to look at a run again after the call that
started it left, or to watch a run that another call started. It needs the same rights as
`GetRun`: you read the runs you started, an admin (or a gateway with identity off) reads all, and
an unknown run, another person's run and a pruned run all answer `NOT_FOUND` with the reason
`run_not_found`. A negative `after_seq` is `INVALID_ARGUMENT` (`after_seq_negative`); a server
with no run table answers `UNAVAILABLE` (`no_run_table`). A run that has ended replays its rows
and ends; an `after_seq` at or past the last row gives an empty stream, not an error.

Each message is a `WatchRunResponse` (`event`, `run_id`, `seq`), the event's position in the table. Over REST each
server-sent event has an `id:` line with it, so a client that reconnects sends `Last-Event-ID`
and a standard event-stream client resumes by itself; `after_seq` in the query wins when both
are given. `Run` sets `seq` on the events the table keeps (a `delta`, and the first `state`
event, are not kept: `seq` is 0), so a client that was reading `Run` can resume with the last
`seq` it saw. A client that passes the last `seq` it processed gets every later row with no gap
and no repeat; one that passes an older `seq` gets repeats and drops them by `seq`.

What a watcher sees are the table's rows, not the first connection's live events. Rows are cut
to 8 KiB: a reattach may see cut text where the first connection saw the whole. A cut row has
`truncated` and `full_bytes` on its event, the length before the cut. `GetRun` returns the whole
final answer and the diff. A tool call row carries the text the table kept (name and input),
not the structured `tool` field, and a `patch` row its summary; the diff is in `GetRun`.

A stream that has no first row within 2 seconds gets its headers and an `: open` comment line then, so
a proxy with a header timeout does not cut a reattach to a quiet run; a call that fails sooner (an unknown run)
still gets a plain error status. One person holds at most `protocol.limits.streams` (default 8) open
long-lived streams at once; the next is refused with `RESOURCE_EXHAUSTED` (HTTP 429) and the reason
`too_many_streams`, because each watch reads the run table every second. Only streams that stay open count
(see Rate limits in docs/gateway.md); a stream that ends by itself does not.

Known limit: a row that the table failed to write (the write errors and is only logged) is lost to every
watcher. Its seq is never taken, so the stream shows no jump and no gap event; the later rows follow with the
next seq. `GetRun` still has the final answer and the diff.

While the run lives, a REST stream with nothing to say writes a comment line `: heartbeat`
every 15 seconds, so a proxy does not close it (every server stream does this). The server
reads the caller's rights again every 15 seconds: a person whose standing was taken back stops
receiving rows. The stream is plain HTTP/1.1 server-sent events, chunked and flushed per event,
and it is never compressed, whatever `Accept-Encoding` says; a test pins this.

Plainly, so nobody is surprised:

- The cap is shared. Four people at the default of 2 per person fill the gateway cap of 8,
  and the fifth is refused with `cap: gateway`, by design.
- With identity off there is no person, so everyone shares one per-person bucket: the first
  two kept runs of anyone fill it.
- Closing the gateway stops every kept run. Its agent process or sandbox is cancelled, the
  run's row is written final (`failed`), and the gateway waits up to 30 seconds for that
  before it closes the run table. A run still going after that is marked `lost` when its lease
  runs out. A kept run asked for while the gateway closes is refused (`UNAVAILABLE`, reason
  `shutting_down`).
- A kept run ends at its own time limit, the agent's `timeout` plus the steps around the run
  (unpacking the tree and collecting the diff, as the run credential's lifetime counts them),
  even if its backend never closes its channel: the row ends `failed`, the backend is
  cancelled and the place is given back.

What the table keeps, per run, for `runs.keep` (`kept_until` on every run says until when):

- The final answer is stored for every run, kept or not (up to 256 KiB), and the diff of a
  run on a peer is stored in the caller's table whether or not `keep_running` is set. Both
  stay until `runs.keep` prunes the run.
- Event rows are cut at 8 KiB. A cut row has `truncated` and `full_bytes`, its length before
  the cut. The table also keeps the agent's `text`, `usage` and `error` events.
- `GetRun` returns the whole final answer (`answer`), up to `runs.max_answer_kib` (default
  256). A longer one is cut (on a character boundary) and has `answer_truncated` and `answer_bytes`.
  `answer_bytes` and an event's `full_bytes` are the size before redaction. 0 keeps none.
- `GetRun` returns the patch diff (`patch_diff`), kept in the caller's table, for a run on a
  peer. A diff over `runs.max_diff_mib` (default 16) is not kept; its hash and size are in the
  patch event. When all kept diffs pass `runs.diff_budget_mib` (default 512), the oldest
  are dropped first and `patch_diff_dropped` is set; their rows stay. 0 for either keeps no
  diff. The peer's own table keeps no diff.
- The stored diff is the repository's own content, as the run changed it. Before it is kept
  the run's own tokens (the model key, the gateway route token and the session) are masked
  in it; it is not scanned for other secrets, so a secret that is in the repository, or that
  the agent wrote into a file, stays in it. Keep the table's access as tight as the repository's.

### Cancelling a run

`CancelRun` (`POST /v1/agents/runs/{id}/cancel`, gRPC `CancelRun`, MCP tool `agent_cancel_run`) stops a run
and ends it `cancelled`, a final state that keeps what the run had: its events, its usage and the answer so
far, and for a run on a peer the patch of what the agent had written. It answers at once with the run and
`stopping`: `running` with `stopping: true` means the stop is under way, `cancelled` with `stopping: false`
means done. Watch the run (`WatchRun`, or the stream of `Run`) for the end: the last row is the `state` row to
`cancelled`, and the `Run` stream has a `cancelled` event before `done`. The call needs the rights of `GetRun`: you
cancel the runs you started, an admin (or a gateway with identity off) any run, and another person's run, an
unknown run and a run this gateway does not run and that is not final answer `NOT_FOUND` (`run_not_found`).
It is a write, so it takes an `Idempotency-Key`. It is not a stream and has no long-lived option.

- A run here (`dir`, or `keep_running`) is stopped by ending its context: the agent stops, the row ends
  `cancelled`. A run in its own folder has no patch.
- A run on a peer is stopped through the peer. The caller's gateway calls `CancelDispatch` there, as the same
  person; the peer kills the agent's command in the sandbox (not the run), collects what it had written exactly
  as for a finished run (`git add -A`, the diff against the base, the file list), sends it as a `patch` event
  with `partial: true` (a file may be half written), then `cancelled` and `done`, and destroys the sandbox after
  the copy-out. The caller keeps the patch and its diff on the row (`GetRun`), like any run's. If the collect
  fails, the run still ends `cancelled`, with no patch, and the `cancelled` event says why.
- A stop that arrives before the agent started (while the tree is made, the sandbox boots or the files are
  copied in) ends the setup at once: the run ends `cancelled` with no patch, as there is nothing to collect.
- The collect after a stop has its own bound of 30 seconds for the whole step (the diff, the file list and the
  copies out), not the 5 minutes of a finished run: a guest that stalls it cannot hold the run in `running`.
  Past the bound the run ends `cancelled` with no patch, and the `cancelled` event says the patch was not kept.
- A peer that does not answer `CancelDispatch` within 15 seconds is cut off: the call to it is closed, which stops
  the run there and destroys the sandbox as when a caller leaves, and the row ends `cancelled` with an event
  "the partial patch was not kept: the peer did not answer".
- Asking again is safe. A run already `cancelled`, `finished`, `failed` or `lost` comes back unchanged with
  `stopping: false`; a second request while the stop is under way answers `stopping: true` and asks the peer
  nothing twice. If the run ends by itself first (the peer answers `dispatch_not_found`), the cancel is taken
  back and the run keeps its own end, unless the caller's gateway had already recorded the run as cancelled; a
  cancel that arrives after the run's end was recorded as not cancelled changes nothing. A `cancel` row in the run's events records who asked.
- A caller that ends its `Run` call without `CancelRun` and without `keep_running` still stops the run, and it
  ends `failed`, as before.

The `cancelled` state needs the run table's migration `run_cancelled`, which rebuilds the table without its
state CHECK; every row and column is kept. Rolling it back (Down) turns every `cancelled` run into `failed`
and puts the CHECK back; nothing else in a row changes.

`CancelDispatch` (`POST /v1/agents/dispatch/{run_id}/cancel`) is the peer's side, for a signed-in admin of the
network. It finds the run by the caller's person and run id, so another person's run is `NOT_FOUND`
(`dispatch_not_found`).

## Run on another peer

A laptop can hand a run to a Linux peer of the same network, which runs the agent in a
Firecracker microVM and sends the events and a patch back:

```sh
ahto agent run claude --on box --provider firecracker ~/src/app "fix the flaky test" --patch fix.patch
```

- `<repo>` is a folder or a repository URL. For a folder, ahto sends its `origin` URL and its
  `HEAD` commit, never its path or its files: push the commit first. Uncommitted changes stay on
  the laptop, and the command says so. For a URL, give `--commit` with the full hash.
- The peer takes the run only when the repository is in its `agents.dispatch.repos` and shared
  with the caller's network at `run` access in `p2p.networks[].share` ([p2p](p2p.md)). Otherwise
  it answers `PERMISSION_DENIED` naming the repository and the network.
- The peer fetches that commit by URL, unpacks it at `/work` in a fresh microVM and runs the
  agent there. The microVM reaches the model API (`api.anthropic.com`) and nothing else; each
  `--egress-host` adds one more host by name, and only a host the peer lists in its
  `egress_hosts`. Wildcards and IP addresses are refused. The fetch follows no redirect and
  stops once it passes 128 MiB on the peer's disk. The agent reads no `.claude` settings and no
  `.mcp.json` of the repository, so the repository's hooks and MCP servers do not run.
- The peer's API key or subscription token never enters the microVM. The agent gets a token
  that is good for this run only, and the peer adds the real credential to its model API calls
  on the way out.
- The run ends with a `patch` event: the changed files, the commands the agent ran, the hosts
  it reached or was refused, and the SHA-256 of the diff. Each list keeps its first 1000
  entries (commands 200), and the event says when one was cut. `--patch file` writes the diff;
  `--apply` stages it in the folder (`git diff --cached` shows it) when `HEAD` has not moved.
  Both write nothing unless the diff matches its SHA-256 and starts from the commit that was
  sent. Text from the peer is printed without control or bidi characters.
- Both run tables record the run. On the laptop it is assigned to the peer's name. On the peer
  a `dispatched` event names the person and the laptop's run id. When the peer stops answering,
  the laptop stops renewing the lease and the run ends `lost`.

Only `claude` runs on a peer for now, and only with the `firecracker` provider.

**ahto's MCP in the sandbox (off by default).** A dispatched run has no ahto tools unless it
asks and the peer allows. Both are needed: the run asks with `ahto agent run --on <peer> --mcp ...`
and the peer allows with `agents.claude.sandbox_mcp: true`. A run that asks of a peer with the
setting off is refused with `FAILED_PRECONDITION` naming `agents.claude.sandbox_mcp`; a peer that
allows gives MCP only to runs that ask. The run then gets one more
route at the gate, `/ahto/mcp`, with its own per-run token; the guest's `claude` has one MCP
server, `ahto`, at that route (`--strict-mcp-config`), read-only on the run's one repository
(`?pin=1`, see [mcp.md](mcp.md)). With sign-in on, the peer makes a credential for the run that
reads only that repository and revokes it when the run ends; the guest never sees it. With
sign-in off the pin is the only protection. The peer needs its gateway on a plain http loopback
address; otherwise a run that asks is refused with `FAILED_PRECONDITION`. Without both the flag and
the setting nothing changes: no route, no credential, no MCP config in the guest.

To serve dispatched runs from a model on the peer itself, point `claude` at it. Ollama speaks
the Anthropic Messages API at `/v1/messages`:

```yaml
agents:
  claude:
    enabled: true
    auth: api_key
    api_key: ollama          # any value; Ollama ignores it
    base_url: http://127.0.0.1:11434
    model: qwen2.5-coder:1.5b
    models: [qwen2.5-coder:1.5b]
```

The microVM gets no network for this: the model is reached through the peer's route, which runs
on the peer and sends the request to the loopback address. The microVM cannot open a tunnel to
that address (the gate refuses addresses that are not public), and the run's `patch` event
names the host the route really sent to (`127.0.0.1`), not `api.anthropic.com`. With any other
`base_url` the gate lists that host, not `api.anthropic.com`.

### Try it against a local model on one machine

To test a dispatched run end to end with a model on the sandbox host, use a second gateway as
the peer and your own gateway as the caller:

1. Start the model server on the sandbox host, bound to `127.0.0.1` (Ollama listens on
   `127.0.0.1:11434`). A model that only the CPU serves is slow, see the timeout below.
2. Start a throwaway gateway on that host with its own data directory and a free port, so it
   never touches your real data: `XDG_DATA_HOME=$(mktemp -d) ahto serve --listen 127.0.0.1:7901 --otlp-listen off --tap-listen off`.
   Give it the `claude` settings above (`base_url` of the model server), `agents.dispatch.accept: true`, the repository in `agents.dispatch.repos`, and the `firecracker` provider.
3. On the caller, add that gateway as a peer with a loopback `url` and its `peer_id`, then run
   `ahto agent run claude --on box --provider firecracker <repo> "<task>"`.
4. Check the `patch` event: its `hosts` lists `127.0.0.1`, and `refused_hosts` is empty.
5. Stop the throwaway gateway and delete its data directory.

A run that passes `agents.claude.timeout` (10 minutes by default) ends with
`agent: timed out after 10m0s: the run hit agents.claude.timeout; raise it for a slow model`.
A local model on a CPU can need longer than that for a small change (about 10 tokens a second
for a 35B mixture-of-experts model took 815 s in one trial), so set `agents.claude.timeout` to
`30m` or more for it.

On the laptop, name the peer:

```yaml
agents:
  dispatch:
    peers:
      box:
        url: https://box.example.net:7900
        peer_id: 12D3KooW...           # `ahto p2p id` on the peer prints it
        ca_file: /path/to/ca.pem
```

The request names the peer, never an address. A peer name is letters, digits and dashes. `url`
is `https`, or plain `http` to a loopback host; `ca_file` is the CA of the peer's certificate
(the system roots when unset). The laptop's gateway signs in at the peer with its node key, and
only to a challenge that names the peer's network fingerprint and its `peer_id`. The signature
names that peer, so no other gateway can sign in with it.

### What this machine offers

`ahto sandbox probe` (`-o json` for the machine-readable form) says what the machine offers for an
OS-level agent sandbox, and a running gateway answers the same report as `GetSandbox`
(`GET /v1/base/sandbox`, MCP tool `base_get_sandbox`; the same read permission as `GetInfo`). On
Linux it reports the kernel, the Landlock ABI, seccomp filter mode, unprivileged user namespaces,
cgroup v2 delegation and whether it runs in a container; on macOS whether `sandbox-exec` runs a
minimal profile; on every OS whether the Firecracker provider could run. Each item is `ok` or
`missing`, with the reason. It is read once at start-up. It reports facts only: no run uses an OS
sandbox yet, so `GetInfo` names no `agent-sandbox` capability (RFC 0061). A public gateway answers
a caller who is not a signed-in person an empty response, and a signed-in person the names and
statuses without the kernel, values and reasons. The probe's child processes run with an empty
environment.

### The policy and the start line

The settings `agents.os_sandbox` say what a sandboxed program may do: `mode` (`off`, the default,
`auto` or `require`), `provider`, `read` and `write` (further folders), `egress_hosts`,
`toolchain_hosts` (`[default]` is the built-in package and source hosts) and `net` (`gate` or
`none`). `ahto sandbox command --worktree <dir> --output json -- <program> [args...]` answers the
start line of a program sandboxed in that folder (`argv`, `env`, `provider`, `fs`, `net`, `proc`,
`policy_version`, `hosts`) and starts nothing. The caller starts `argv`, a list, with `env` as the
whole environment. The provider is Seatbelt, on macOS; no other system has one yet, and `GetInfo`
names the `agent-sandbox` capability only with `mode` `auto` or `require` and a provider that runs
(RFC 0061).

`--policy <file.json>` adds to the default policy; every entry is checked and an unknown one is
refused:

```json
{
  "read": ["/Users/me/.volta"],
  "write": [],
  "hosts": ["registry.example.org"],
  "gate_port": 3128,
  "local_ports": [5173],
  "sockets": []
}
```

- `read` and `write` are further folders. A program installed under the home folder, such as a
  node from a version manager, needs its folder in `read`.
- `gate_port` is the port of the caller's own proxy on this machine. It sets `HTTPS_PROXY`,
  `HTTP_PROXY` and `NO_PROXY`. `local_ports` are loopback ports the program may listen on and
  connect to. `sockets` are unix sockets it may connect to, by absolute path.
- `hosts` are what that proxy is to let through. The sandbox cannot name a host, so the answer
  lists them in `hosts` for the proxy to enforce, and `hosts` without `gate_port` is refused.
- Everything else on the network is refused, DNS too.

In a linked git worktree the repository's common git folder is writable too, so a commit works,
while its hooks, `info` and config stay read only, also the ones that do not exist yet (an isolated
run in a linked worktree may write the config). So `git remote add`, `git push -u` and
`git branch -u` fail inside, and `git gc` cannot write `info/refs`.

Every writable folder that is a repository is held this way, as are `config.worktree` and
`commondir` in each of its git folders, there or not, and a name that is a link together with what
it leads to. No policy reaches what ahto's settings or `AHTO_*_FILE` variables name, or the whole
of `/tmp` or `$TMPDIR`.

Inside the sandbox a program reads the system, the tools and what the policy names, writes the
folder, the policy's `write` folders and a `TMPDIR` of its own, and signals and inspects only its
own processes. It cannot start a program outside the sandbox, use the clipboard or read a stored
login: a login is added outside, on the model route. `ps` does not run inside. The names, sizes
and times of any file can still be asked. Node's `fetch` follows the proxy variables only with
`NODE_USE_ENV_PROXY=1`. A listener on a named port may bind every interface, and a connection to a
named port on this machine's own network address is not refused.

On failure the command answers no `argv`, exits non-zero and, with `--output json`, prints
`{"reason": ..., "error": ...}`. `reason` is `no_provider`, `broken` (the self-test failed),
`bad_policy`, `program_not_found` or `nested` (already inside a sandbox; sandboxes do not nest).
Before its first answer the provider shows that it confines: a write that must fail, a write that
must work and a connection that must fail. A pass is kept in the data folder for that macOS build
and ahto version.

### Host requirements

Check these on the peer before you build anything. `ahto doctor` checks the first three
(KVM, the CPU flag, cgroup v2) and `ahto sandbox host` refuses to start without them.

- Linux on x86_64 with hardware virtualization: `grep -cwE 'vmx|svm' /proc/cpuinfo` is not
  zero and `/dev/kvm` exists (`kvm_intel` or `kvm_amd` is loaded). On Ubuntu, `kvm-ok` from
  `cpu-checker` says so.
- In a virtual machine, nested virtualization must be on at the hypervisor, and many cloud
  instance types do not offer it. Bare metal always works. The quick test is that `/dev/kvm`
  exists inside the VM.
- In a container or Kubernetes pod, `/dev/kvm` must be passed in (a device plugin, or a
  privileged pod), and the sandbox host still needs root. Without the device the provider
  cannot boot a microVM.
- cgroup v2 (the jailer runs with `--cgroup-version 2`) and `mkfs.ext4`.
- Firecracker and jailer 1.17.0 or newer, from one release. `sandbox:image` downloads 1.18.0
  and pins it by SHA-256.
- The guest has no network device, only vsock. No tap device, bridge or `/dev/net/tun` is
  needed, so skip the tap networking steps of generic Firecracker guides.
- To build the image (`mise run sandbox:image`): Linux, no root, and `curl`, `sha256sum`,
  `unsquashfs`, `fakeroot`, `dpkg-deb`, `xz`, `tar`, `mkfs.ext4`, plus Go for the guest agent
  (or `AHTO_GUEST`). Run it as `AHTO_SANDBOX_NPM=scripts/sandbox-npm mise run sandbox:image`
  to put Claude Code in the rootfs, which a dispatched `claude` run needs.

The script writes to `dist/sandbox`, but the host wants root-owned files (or the `--*-sha256`
flags), and a root-owned `ahto` on root's `PATH`: `sudo` resets `PATH`, so an `ahto` in
`~/.local/bin` (the default install) is not found, and `ahto sandbox host` refuses to run
from a file its user can change. Install all of it once:

```sh
sudo install -m 0755 -o root -g root "$(command -v ahto)" /usr/local/bin/ahto
sudo install -m 0755 -o root -g root dist/sandbox/{firecracker,jailer} /usr/local/bin/
sudo install -D -m 0644 -o root -g root dist/sandbox/{vmlinux,rootfs.ext4} -t /var/lib/ahto/
```

### Cap all guests together

The host caps each guest (memory.max is its RAM plus 128 MiB, a cpu.max and pids.max 64) and
the whole group. The host is started by hand and reads flags, not the gateway's settings, so
two flags of `ahto sandbox host` set memory.max and pids.max of the parent cgroup when it
starts. There is no gateway setting for them:

| Flag | Default | What it caps |
| --- | --- | --- |
| `--parent-memory-mib` | 2048 | memory of all guests together |
| `--parent-pids` | 256 | processes of all guests together |

Before it makes a sandbox, the host adds the new guest's memory.max to those of the running
guests and refuses the sandbox when the sum passes `--parent-memory-mib`. It does the same
with pids: each guest counts its pids.max of 64 (Firecracker's own threads), so the default
256 admits four guests, and the memory cap, not the pids cap, binds first at the default. The
caller gets a refusal (ResourceExhausted, ErrorInfo reason `sandbox_host_full`) that names the
flag, not an out-of-memory kill.

The default of 2048 MiB admits three default guests (512 MiB of memory plus 128 MiB, 640 MiB
each), where up to 64 were allowed before the cap. The largest guest (8192 MiB) never fits by
default: raise `--parent-memory-mib` to run one. The host refuses to start when the cap is
under one default guest (640 MiB) or `--parent-pids` is under 64, with a message naming the
flag. It also refuses a `--parent-cgroup` that already exists with processes of its own, or
with a folder below it that has no jail of this host under the same name, so a typo cannot
cap, sweep or remove another runtime's group. An existing group with no group below it is
accepted.

A third flag bounds the host's own folder: `--max-disk-mib` (default 8192, at least 1024) is
the most the base folder may hold, the staged kernel and image and every guest's work disk.
Before it makes a sandbox it measures the blocks the folder holds (each hard-linked file once,
a sparse disk as written) and refuses the sandbox, with the reason `sandbox_disk_full`, when
that plus the new sandbox's whole work disk passes the flag. The refusal is a ResourceExhausted
like `sandbox_host_full` and a caller that tests `errors.Is(err, sandbox.ErrHostFull)` sees both.

The host stops within 30 seconds of SIGTERM, SIGINT, `ahto sandbox stop` or its idle timeout:
it destroys every guest in parallel and removes its folders. If that is not done in time it kills
every process of the parent cgroup, logs the error and exits non-zero. A host that was killed
with SIGKILL leaves jails, guest cgroups (with groups below them), vsock sockets, the staged
copies and its socket; the next `ahto sandbox host` start removes them (it kills what is left in
each guest cgroup, then removes the cgroup tree and the jail), and replaces a stale socket.

`ahto sandbox exec --mem-mib N -- COMMAND` is a client of the host's socket for one guest: it
creates it, runs the command, prints its stdout and stderr, destroys the guest and exits with
the command's code. It is in the full build only: the light build (`ahto_light`) is a client of
`ahto query-service` and carries no sandbox command.

The controllers must be enabled in the parent's parent (the host reports a clear error if
memory.max cannot be written). A change takes effect at the host's next start.

### Start the host

On the peer (Linux), start the sandbox host once with sudo, from that root-owned `ahto`. It
is the only process that runs as root, because the jailer needs root, and it serves only the
user named by `--user`:

```sh
sudo /usr/local/bin/ahto sandbox host --user "$USER" \
  --jailer /usr/local/bin/jailer --jailer-sha256 <sha256> \
  --firecracker /usr/local/bin/firecracker --firecracker-sha256 <sha256> \
  --kernel /var/lib/ahto/vmlinux --rootfs /var/lib/ahto/rootfs.ext4
```

With a `--*-sha256` flag the host runs a copy it checked against that hash; without one the
file and every folder above it must belong to root and be writable by no one else. The host
makes the socket's folder and its own folder (`--dir`) and removes them when it stops; it
refuses a folder that was there already unless a host it replaces made it. It serves a user,
not a process: any process of that user can create sandboxes or stop the host, so the host is
as safe as that user's account. Then run `ahto serve` as yourself, with the host's socket in
its settings:

```yaml
protocol:
  allow_remote: true
agents:
  enabled: true
  claude: {auth: api_key, api_key: ...}
  dispatch:
    accept: true                         # off by default
    repos: ["github.com/acme/*"]         # host/path globs it may fetch; empty allows none
    egress_hosts: ["proxy.golang.org"]   # hosts a run may add; empty allows the model API only
    max_runs: 2                          # dispatched runs at once; 0 means 2
    firecracker:
      host_socket: /run/ahto-sandbox/host.sock   # the sandbox host's default socket
```

Start the host before `ahto serve`: a gateway that finds no host at its start takes no
dispatched run until it is restarted. To stop the host, as yourself and without sudo:

```sh
ahto sandbox stop
```

It destroys every sandbox it runs, removes its cgroup, jails, checked copies and folders, and
only then answers, so when the command returns nothing of the host is left.
`--exit-when-idle 30m` stops it by itself after half an hour without a sandbox or a
connection; SIGTERM and SIGINT stop it the same way. Only `--user` may connect: the host
answers no other uid, and the gateway talks only to a host that runs as root. The rootfs
needs claude in it (the `sandbox:image` task).

The peer answers a laptop whose node is a live admin credential in the membership log, and only
while it holds the authority lease. It refuses a run when `accept` is off, the repo is not in
`repos`, no sandbox provider is configured on it (FAILED_PRECONDITION; `accept` off is
PERMISSION_DENIED), the provider or agent is one it does not have, the lease the laptop gave has passed,
`dir` is set, the URL is a local path, `file:` or plain `http`, the commit is not a full hash,
an egress host is not in `egress_hosts`, `max_runs` runs are running, or the same laptop run
is running there already. While a run goes on the peer checks the laptop again at each
heartbeat, and stops the run once its session ends, its credential is revoked or it is no
longer admin.
The credential stays on the peer (with `auth: subscription`, set `CLAUDE_CODE_OAUTH_TOKEN`
from `claude setup-token` in the peer's environment instead): the agent holds only the run's
token, which is good for nothing once the run ends, and the peer adds the real credential to
the model API calls on the way out. Every event and the diff are still scrubbed of the
credential.

The design is [RFC 0030](../atlas/rfc/0030-agent-dispatch-to-a-peer-sandbox.md).

## Where it stops

- The gateway refuses every agent call in public mode. With `protocol.allow_remote` set it
  answers a signed-in person only, so identity must be on: an admin of the network, or a person
  holding the `runs.dispatch` grant ([identity](identity.md)). A caller on another machine may
  only send a run to a peer (`--on`); an agent outside a sandbox starts for a
  caller on this machine only.
- A run on a peer runs `claude` in Firecracker only, on Linux. The jailer needs root, so the
  peer runs `ahto sandbox host` as root and `ahto serve` as its user.
- The proxy that keeps the agent's credentials out of its hands ([design](../atlas/rfc/0022-egress-credential-proxy.md)) is in use when
  `claude` or `codex` run with `auth: api_key`. Two building blocks have code and tests but
  no command or API yet: a workspace an agent works in and hands back as a patch ([design](../atlas/rfc/0023-workspace-bundle-in-patch-out.md)).
  Do not rely on it.
- A run on a peer may declare its edit paths (`--edit-path`, repeatable; `edit_paths` in the
  API): path prefixes or files relative to the repo root. `pkg/a` admits `pkg/a/x.go` and
  not `pkg/ab/x.go`; a rename counts both its old and new path. A declared path that is
  absolute or has `..`, or more than 64 of them, is refused at start. When the patch arrives, the paths outside the
  declaration are recorded in the run's events (`refused_paths`), and `--apply` refuses
  such a patch before it writes anything. No declared paths means no limit. A run without
  `--on` has no patch, so `--edit-path` is refused there.

The design is [RFC 0016](../atlas/rfc/0016-agents-one-base-package-for-claude-codex-grok-mistral-ollama.md).

Not to be confused with [agents in this repository](mcp.md#agents-in-this-repository): that is
how an outside agent, such as Claude Code, reaches ahto. This page is the reverse: ahto running
an agent.
