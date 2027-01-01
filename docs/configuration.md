# Configuration

ahto needs no config file; this page says where settings come from, how the web app saves them, what public mode changes and what each key does.

## Where settings come from

Settings come from five places; a later one wins:

1. the defaults of the environment (`development`, `test`, `staging`, `production`; `--env`);
2. YAML files (`--config`, repeatable; a directory is read as `base.yaml`,
   `<environment>.yaml`, `local.yaml`). A path that does not exist, or a directory with none of
   these files, stops the start with an error that names it;
3. the saved settings file (`AHTO_SETTINGS_FILE`, else `~/.config/ahto/settings.yaml`), which
   the settings page writes;
4. `AHTO_*` variables (`log.level` is `AHTO_LOG_LEVEL`). A list is YAML text or plain values with
   commas (`AHTO_NEVER_SHARE='github.com/acme/closed-app, git.example.com/private/*'`), a map is
   YAML text (`{key: value}`); a list replaces the one from the files;
5. flags.

`ahto config` prints the result as YAML.

## Saving settings from the web app

`GET /v1/settings` lists every setting with its value, default and source. `POST
/v1/settings` with `{"values": {"log.level": "debug"}}` saves to the saved file. All the
values are checked first, and one bad value saves nothing. `log.level`, `log.format`,
`p2p.enabled` and the phone link's switches ([when](p2p.md)), the agents' switches, sign-in, models, sandboxes and default apply at once; every other key
applies after a restart. `POST /v1/settings/restart` (admin; refused on a public gateway, on Windows and when the program file is gone) restarts `ahto serve`: it answers, drains the calls in flight, closes the lake, then starts the same program again in the same process, so systemd, Docker and launchd keep tracking it; `GET /v1/settings` says `can_restart`. Over MCP an admin connection on a default or `tools=all` view can call `settings_restart_gateway`; it is not in the core tool set and is refused on a pinned (`?pin=1`) view, so a sandboxed run cannot call it. The restart re-execs the binary at the same path, so an upgraded binary is picked up; it is not a sandbox. A key that a variable or a flag sets is locked, and so are `env`,
`public` and `protocol.allow_remote`. Maps are locked, except `agents.custom` and
`agents.mcp.servers`, which are saved one entry at a time (`agents.custom.kimi.model`), and
an entry is taken out by unsetting its key. Secrets are locked too, except the agents' keys
and MCP headers on a gateway no remote client can reach: those can be saved, never read
back, and show as a fingerprint. Settings that run a program (every `command` and `binary`, and the firecracker `jailer`, `firecracker`, `mkfs`, `kernel`, `rootfs` and `base_dir`, such as
`decide.human.command`, `agents.mcp.servers.<name>.command`, `agents.claude.binary` and `lake.git.binary`) are not writable by remote
callers either: they follow the same rule, so they are saved only on a gateway no remote
client can reach and are otherwise set in the config file or their variable. A public gateway refuses every save ([the design](../atlas/rfc/0011-settings-saved-from-the-ui.md)).

## Public mode

`public: true` (`AHTO_PUBLIC=true`) is for a gateway other people reach. A query DuckDB
refuses then says only its kind (`the query does not parse (parser error)`), not DuckDB's
message and where it points, and the settings cannot be saved. It is off by default, so on
your own machine an error says what is wrong and at which character. `GET /v1/base/info`
reports it as `public`. Email addresses are hidden from query answers in both modes.

## The lake

[The lake](lake.md) explains `dir` and `locations`; [private repositories](private-repositories.md)
explains `git.credentials`.

```yaml
lake:
  dir: ~/.local/share/ahto/lake
  locations: []            # other lakes for some repositories; the rest go to dir
  lock_timeout: 0s         # wait this long for another writer; 0 fails at once
  sync_interval: 5m        # the server syncs a repository with no interval of its own this often; 0 is off
  security:
    feed_max_age: 168h     # a posture with no finding is unknown when the latest advisory sync is older; 0 turns it off
    first_sync: true       # serve syncs the default advisory feeds in the background when none has ever synced; false for an air-gapped host
  webhook:
    secret_file: ""        # turns on POST /hooks/v1/github; every delivery must be signed with this secret
  git:
    binary: git
    timeout: 1h            # per git command
    max_fetches: 2         # git fetch children at once in the process; each of a big repository holds 1 to 2 GB
    fsck: true             # check every fetched object
    allow_http: false      # plain http:// remotes
    allow_local: true      # local paths and file:// remotes
    ssh_command: ""        # the ssh command for ssh remotes; empty is git's own
    local_logins: true     # tokens from your environment, credential helpers, gh and glab
    credentials: []        # logins for https remotes
  limits:
    blob_scan_bytes: 16777216    # larger blobs are recorded, not scanned (scanned=false)
    max_refs: 100000             # a remote that advertises more fails the crawl
    max_path_bytes: 4096         # a longer path is flagged
    max_tree_entries: 1000000    # a larger tree fails the crawl
    query_memory: 50%            # DuckDB's memory limit, as bytes or a share of RAM; empty is DuckDB's own
    stage_memory: ""             # DuckDB's memory limit for a stage's engine (parse, derive, compaction); empty is half of query_memory
    spill_max: ""                # the most disk one engine may spill (max_temp_directory_size); empty is the lesser of 32GB and a quarter of the free disk, "0" is DuckDB's own
    query_spill: 2GB             # the most disk one SQL query of a client may spill; it only lowers spill_max; "0" is no cap of its own
    query_threads: 0             # DuckDB threads per engine; 0 derives it: one per CPU, fewer when the engine's memory holds fewer (256 MiB each)
    query_time: 10s              # public mode: the longest a client's SQL query runs
    query_running: 4             # public mode: client SQL queries that run at once
    query_wait: 2s               # public mode: how long one more waits for a place before 429
    answer_memory: 256MiB        # the most memory the in-memory answer caches take together, as bytes or a share of RAM such as 5%; 0MiB sets no byte bound
    search_memory: 1GiB          # the text of each repository's head kept in memory, so a code search needs no git grep; a size or a share of RAM; 0MiB turns it off
    slow_call: 250ms             # a source call slower than this logs one "slow source call" line; negative is off
  parquet:
    compression: zstd            # none, snappy, gzip, zstd or lz4
    row_group_rows: 122880       # the most rows in one row group; tables read by key use smaller ones (symbols and calls 32768, read models 16384)
    max_file_rows: 10000000      # a run starts a new file of a table after this many rows
  content:
    scope: baseline        # which files fill blob_contents: those in the baseline commit's tree, all or none
    max_bytes: 1048576     # larger files are left out
  parse:
    enabled: true          # parse the new source files after each crawl; --no-parse skips it once
    syntax_nodes: true     # store every syntax node in syntax_nodes; about 3.1 GB for golang/go
    max_bytes: 4194304     # larger source files are skipped; at most 1 GiB
    workers: 0             # parse workers; 0 is one per CPU, fewer when the memory limits hold fewer (256 MiB each)
    skip_generated: true   # skip generated source files
    min_free_bytes: 1073741824  # a parse slice stops with an error when its estimated output plus this does not fit in the data disk's free space; 0 keeps no reserve, negative turns the check off
  derive:
    tag_trees: false       # also write tree_files for tags the crawl did not select, when their commit is in the lake
```

`query_memory` is 50% and not DuckDB's 80% because a crawl and the gateway each open an
engine, and at 80% a large derive could run the machine out of memory.

What does not fit in `query_memory` spills to disk, into a `spill-<pid>-*` folder under the
lake's `tmp/` (removed when the engine closes, and by the next start if the process was
killed), not the system temporary folder, which can be a tmpfs where spill counts as memory;
ahto warns once when the spill folder is on a tmpfs.

`spill_max` caps that spill for each engine (DuckDB's `max_temp_directory_size`). Empty is the
lesser of 32GB and a quarter of the disk's free space when the engine opens: a quarter because
a gateway engine and a stage engine can spill at once and the lake needs room too. The cap is
one budget for the whole engine (DuckDB sets it per database), so a search index build, a
warm-up and visitors' queries on one engine share it; 4GB was too small for them on large
repositories (#1410). A spill past
the cap fails the step with an Out of Memory error; a compaction then cuts the range in two and
sorts each half alone. `0` leaves DuckDB's own cap, 90% of the free space.

`query_spill` is a lower cap for one SQL query of a client that runs in a process of its own: a
query past it is refused. It never raises `spill_max`, and `query_running` queries at once can
write that many times the limit. The refusal names `query_spill`, and `spill_max` or a quarter of
the free disk where that is less; raising `query_spill` does not help in that second case. A much larger lake, or less memory, may need more than 2GB.

A stage of a run (a parse run's candidates, measure and Supersede, a derive, a compaction,
gc) opens its DuckDB engine next to the one that answers queries, one at a time, with
`stage_memory`, by default half of `query_memory`. The two limits together are held to half
of the memory the process may use: when they are over, both are cut by the same factor (the
default `query_memory: 50%` and its half share are 75%, so they run as 33% and 17%), and one
warning (`lake: query_memory and stage_memory are cut so both fit half of the host's memory`)
says so once per process. A `stage_memory` larger than `query_memory` is allowed; raising it
lowers the gateway engine's share once the two are over half of the host. That
keeps the Go heap's derived limit at a quarter of the memory or more and a quarter free for
what no budget counts (DuckDB past its limit, tree-sitter, stacks). Every engine also gets a
thread count: `query_threads`, else one per CPU or fewer when its memory holds fewer at
256 MiB each (a 3GB engine gets 11 on a big machine, the half share 5). Without a cap DuckDB
uses every core, and a step such as Supersede takes more memory the more threads it has. Each
process logs one `query: engine threads` line per distinct choice, with the threads, the CPUs,
the memory limit and the rule (`chosen_by`).

`answer_memory` bounds the caches that keep answers in memory (built-in function answers,
wasm function results, the source state cache, kept scans, lapses and Arrow answers),
together. They stay inside it whatever they are asked, so a laptop does not grow with use. The
entry counts still apply; `0MiB` turns the byte bound off ([design](../atlas/rfc/0043-fast-answers-on-a-laptop.md)).

The development scripts (`mise run dev`, `mise run dev:all`) set `GOMEMLIMIT=2GiB`, `query_memory` 2GB and `search_memory` 512MiB through the `AHTO_LAKE_LIMITS_*` variables unless you set them, because a dev gateway on a large lake reached 20 GB ([development](development.md#the-web-app)).

`search_memory` bounds the indexes of search: the text files of each repository's
head, read once after a crawl, so `source_search` finds code lines in memory in a few
milliseconds instead of running `git grep` on every call. It also holds the files,
symbols, commits and authors of the head, which answer those kinds without a query. One repository whose text is larger
than it keeps using `git grep`; `0MiB` turns the indexes off ([design](../atlas/adr/0045-code-search-reads-an-in-memory-index-of-the-head-before-git-grep.md)).
Builds run one at a time and make room first: a build evicts the other repositories'
indexes before it reads, so the indexes held and the one being built stay within
`search_memory`. Shares such as `50%` are shares of the memory the process may use, the
cgroup's `memory.max` when it is lower than the machine's. With no `GOMEMLIMIT` the gateway
sets the Go heap's soft limit to 75% of that memory less the DuckDB budgets (`query_memory` plus the stage share, at most half of the memory together) and logs it once
(`startup: Go memory limit set from the host's memory`); a `GOMEMLIMIT` you set wins
([design](../atlas/rfc/0043-fast-answers-on-a-laptop.md)).

A start that follows 3 starts within 10 minutes with no clean stop (a kill by the kernel, a
crash, a supervisor that restarts it) logs one `ERR startup: restarted N times ...` line and
sets `restarts_recent` and `last_unclean_stop` in `GetInfo`, `/healthz?verbose` and `ahto serve
--status`. On Linux the line says whether the own cgroup's `memory.events` counted an
`oom_kill`, or that there is no container limit and names `--memory`, `query_memory`,
`search_memory` and `GOMEMLIMIT`. The record is `serve-starts.json` beside the lake folder, at
most 16 start times and the address it listens on, replaced whole through a temporary file; a
clean stop (a signal) empties it. Every end of `ahto serve` leaves one line: `ahto: stopping on a signal` (the signal's name), then
`ahto: ended after a signal`, `ahto: ended with an error` or `ahto: ended: the command returned` with
`exit_code`, or `ahto: ended by a panic` with the value and the stack (exit code 2). A query worker that
ends with no answer is logged by the gateway with its `exit_code`, `state` and the tail of its stderr. A
process that is killed with SIGKILL (the kernel's out-of-memory kill, `docker kill`) or stopped by a Go
fatal error cannot write a line; the next start logs its likely cause. A command that calls the gateway (`ahto task`, `ahto agent`,
`ahto p2p status`) dials, in order: `--listen`, a `protocol.listen` other than the default
(`AHTO_PROTOCOL_LISTEN`), the address in that record (ignored when its last beat is older than 10 s or its process is gone, so a killed gateway does not shadow another one), then `127.0.0.1:8080`. So `docker exec
<container> ahto task tree` finds a gateway started with `serve --listen 0.0.0.0:9000`. A gateway
that does not answer is reported in one line that names `--listen` and `AHTO_PROTOCOL_LISTEN`.

In [public mode](#public-mode) a client's SQL query (`RunQuery` and the Arrow route) runs
at most `query_time`, whatever timeout it asks for, and answers 504 when it is cut.
At most `query_running` such queries run at once. One more waits up to `query_wait` for a
place, then answers 429 `too many queries are running`. On your own machine neither bound
holds: a query keeps the timeout it asks for, and as many run as you start
([RFC 0032](../atlas/rfc/0032-query-time-rate-limits-and-idempotency-keys.md)).

Whatever the mode, `ahto serve` runs each client SQL query in a process of its own (the
same binary, started as `ahto __query-worker`), under a cap of the operating system: the
query's deadline (it is killed there), a CPU-time limit, and on Linux a limit on its memory.
A query that goes past one ends only its own process, and the client gets a
`RESOURCE_EXHAUSTED` answer that says which cap it hit; the gateway and other queries go on.
`query_memory`, as cut to fit half of the host with `stage_memory`, is the share of memory one such
process gets (divided by `query_running`). macOS does not enforce a memory limit by process, so there the worker watches its own
resident memory every 100 ms and stops past 1.5 times its share plus 1 GiB. Every way a client can run SQL goes through a worker: the
query calls, the Arrow route, stored functions and queries of the run views. At most
`query_running` workers run at once in every mode, and a worker also ends if the gateway
is killed. Built-in tools run in the gateway's own process.

## Tasks

[The task service](gateway.md#the-task-service) keeps the node's task tree in one DuckDB
file. `ahto serve` opens it and holds it while it runs; `ahto task` opens it while no process
holds it, and calls the gateway at `protocol.listen` when one does.

```yaml
tasks:
  path: ~/.local/share/ahto/tasks/tasks.duckdb   # the default is tasks/tasks.duckdb in ahto's data folder
  issues:
    repos: []          # globs over host/owner/repo, as agents.dispatch.repos, such as github.com/acme/*; empty is off
    sync_every: 5m     # how often `ahto serve` syncs linked tasks and issues; 0 turns the timer off
    token: {env: AHTO_GITHUB_TOKEN}   # where the GitHub token is; {file: ...} or {command: [...]} also work
```

A task can link a GitHub issue (`ahto task add --issue owner/repo#123`). The link is stored
whatever `issues.repos` says, but the node reads or writes an issue only on a repository the
globs match, and makes no request at all while the list is empty. A pass moves the task as the
issue moved: an open pull request puts it in review, a merged one marks it done, closed as not
planned drops it, a reopen reopens it. It mirrors three things back: a task a person drops closes
the issue as not planned; a task set done with a pull request that is merged in the issue's
repository closes it as completed ("Done with #N."); and a task set done without a pull request
there leaves it open with the comment "The work on this is finished." While a pull request there
is not merged, nothing is written. With several tasks on one issue, all of this waits until the last
of them has ended. The task's own words, such as its evidence or the reason, never go to the issue.
The first read of a link only records what the issue looks like; it changes nothing ([RFC 0046](../atlas/rfc/0046-task-to-forge-issue-link.md)).

The node holds the GitHub token and makes the calls itself. It looks for the token in this
order: `tasks.issues.token`, a pointer to a secret (an environment variable, a file or a
command, as `lake.git.credentials[].password` is, never the token itself); then the logins on
the machine, found the way a fetch finds them: `lake.git.credentials`, `GH_TOKEN` and
`GITHUB_TOKEN`, the git credential helper, and the `gh` sign-in (`gh auth login`). The last
three only while `lake.git.local_logins` is true. Give it a fine-grained token limited to the
repositories in `repos`, with Issues read and write (and Pull requests read for private
repositories). Without a token the read half still works for public repositories at GitHub's
anonymous limit, and a write answers that there is no token. The token is sent only to the
GitHub API host, a redirect to another host is not followed, and it is never written to a log,
an error, the call log or the task history.

## Pull request states

`GetPulls` and `WatchPulls` answer a client what GitHub says about a repository's pull requests:
open, merged or closed, the checks on the head, each person's latest review and the merge commit.
It is off until the repository is listed, and nothing is ever written to GitHub.

```yaml
source:
  pulls:
    repos: []   # globs over host/owner/repo, as tasks.issues.repos, such as github.com/acme/*; empty is off
```

`AHTO_SOURCE_PULLS_REPOS` sets the same list. A change takes effect after a restart. A
repository the list does not match answers not found, as one that does not exist, and a caller
whose answers are filtered gets one only when the node holds it under that name and may show it
to that caller.

While at least one client watches a repository, the node asks GitHub once a minute, one request
for all its watchers, and waits as long as GitHub says when a rate limit is reached. It asks at
most 200 pull requests by number per repository across all watchers, and 50 for one. The token
is found as for [tasks](#tasks); it needs Pull requests read, and Checks and Commit statuses
read for `checks`, which answers `UNKNOWN` when the token is refused that part
([RFC 0071](../atlas/rfc/0071-a-stream-of-pull-request-states.md)).

## Self-review

`ahto self-review --nightly` is the run a timer or cron line calls. It does nothing until the
someone turns it on, after the spot check of the top five agrees ([design](../atlas/rfc/0040-the-self-review-suite-senses-ranks-and-files-ahto-s-own-back.md)). Then it files the top
tasks like `--write-tasks`.

```yaml
self_review:
  nightly: false   # true, or AHTO_SELF_REVIEW_NIGHTLY=true, turns the nightly run on
  repo: ""         # the repository the nightly run reviews when the lake holds several
```

On the demo server the Ansible role (`scripts/demo-server.sh` runs it) installs `ahto-self-review.service` and its timer but
does not enable the timer. The unit needs a gateway that is not public: a public gateway (the
demo) refuses the task service to every caller, the write token included, so the run could file
nothing there. Point `--gateway` at a private loopback gateway, then turn the timer on with
`systemctl enable --now ahto-self-review.timer`.

## Runs

The run table keeps every agent run `ahto serve` starts, with its events
([agents](agents.md#runs)). Only `ahto serve` opens its file. Only an admin can
read it.

The events hold prompts and tool results, so the table is kept private:

- Secrets in event text and run errors are masked as `[secret]` before they are
  written. The rules are the secret scan's, plus passwords in URLs.
- The file is created 0600 in a folder of its own user's alone. ahto makes a
  missing folder 0700 and refuses one that another user owns or that group or
  others can open (any of the mode bits 077). The folder is what keeps the
  write-ahead log private: DuckDB deletes it at each checkpoint and makes it
  again with the umask's mode.
- `runs.path` must not be inside `lake.dir`, where the query engine reads.
- A run that ended more than `keep` ago is deleted with its events, at start
  and every hour. Queued and live runs stay.

```yaml
runs:
  path: ~/.local/share/ahto/runs/runs.duckdb   # the default is runs/runs.duckdb in ahto's data folder
  lease: 2m                                    # a run is lost when it goes this long unrenewed; at least 3s
  expire_every: 30s                            # how often lapsed leases are marked lost; at least 100ms
  keep: 720h                                   # how long ended runs stay; at least 1h
  max_diff_mib: 16                             # the largest diff of one run the table keeps; 0 keeps none
  diff_budget_mib: 512                         # all kept diffs together; the oldest are dropped first, their rows stay
  max_answer_kib: 256                          # the most of a run's final answer its row keeps; 0 keeps none
```

## Agents and the debugger

```yaml
agents:
  enabled: false          # off until set; see agents.md for each agent's keys
  default: claude
  max_detached_per_person: 2   # runs one person keeps going after their call (keep_running); 0 turns it off
  max_detached: 8              # the same for the whole gateway
  task_runs: false             # a run may name its task (task_id) and parent run (parent_run_id); off ignores both
debug:
  path: ~/.local/share/ahto/debug/debug.duckdb   # the default is debug/debug.duckdb in ahto's data folder
  retention_days: 7                              # 1 to 90
```

[Agents](agents.md) are off by default, refuse a public gateway, and on a gateway that takes
remote clients answer a signed-in admin or a holder of the `runs.dispatch` grant only. `agents.dispatch` sends runs to other peers and
takes them from peers ([agents](agents.md#run-on-another-peer)). The
[debugger](debugger.md) takes OTLP on `127.0.0.1:4318` (`--otlp-listen`, `AHTO_OTLP_LISTEN`) and
keeps what it gets for `retention_days`.

## Decisions

The decide service answers typed questions about a state: pick one of up to 255 options, rate
on 2 to 10 levels, or say yes or no. Each answer has probabilities and a confidence, and one
below `decide.threshold` abstains instead of guessing.

```yaml
decide:
  provider: agent                  # agent (default), local, jev or human, or an order: agent,human
  base_url: http://127.0.0.1:8786  # the local sidecar, used when provider is local; it must be on this machine
  threshold: 0.6                   # abstain under this confidence, 0 to 1, for every provider unless the request sets one
  timeout: 10s
  fallback: ""                     # "agent": ask the agent when the sidecar cannot answer
  jev:                             # EXPERIMENTAL (alpha endpoint); hosted, off until it has a key (AHTO_DECIDE_JEV_API_KEY)
    base_url: https://api.edenai.run
    model: typesafe/jev-latest
  agent:
    name: default                  # asks through the agent's ask_model, see agents.md
  human:
    command: []                    # a program that asks a person; it turns the human provider on
    timeout: 10m                   # a person who has not answered by then abstains
```

`ahto decide --choice kind=bug|feature --bool urgent "the build is red"` calls it. The hosted
provider sends the state to a third party, so it is off without a key and is never a fallback.
The human provider (`--provider human`) puts the questions to a person instead of a model. It
runs `decide.human.command`, writes the request to its stdin as JSON (`state` and `questions`,
each with `type`, `instructions` and `options`) and reads the person's reply from its stdout:
`{"answers": {"<question>": {"choice": "bug"} | {"score": 1} | {"value": true} | {"abstain": true}}}`.
The command is whatever shows the question and collects the answer, for example a script that
sends a notification and waits. It runs with a short environment (`PATH`, `HOME`, `LANG`, `TMPDIR`, the
XDG folders and the proxy settings), not the gateway's own variables, and a timeout kills it and every
process it started. `decide.human.command` is not writable by remote callers. The reply is checked like any provider's (an option that was
not asked is an error) and has confidence 1; a question left out, declined or unanswered when
`decide.human.timeout` ends abstains, even with a request threshold of 0. A cancelled call is an
error. Its answers carry `calibrated: false`. The service refuses a public gateway and, on a gateway that takes remote clients, answers a
signed-in admin only. Every call is a row of the `decisions` view ([querying](querying.md#agent-runs))
holding a keyed hash (HMAC-SHA256 under a key file beside the runs database) of the state, never the state; `runs.keep` prunes them with the runs. A decision
informs a choice. The agent's probabilities are the model's own words, so its answers carry `calibrated: false`; its confidence is derived from its probabilities (`max(p, 1-p)` for a bool), and like every provider it abstains under `decide.threshold` unless the request sets its own. `ahto decide --outcome` (or `decide_record_outcome`, `POST /v1/decide/{decision_id}/outcome`) records what happened so calibration can be measured. The jev provider is experimental: it pins the alpha shape, fails closed on a change and logs unknown field names. A decision does not replace a rule: egress, permissions and sandbox admission stay
deterministic ([RFC 0039](../atlas/rfc/0039-typed-decisions.md)). Changing `decide` needs a restart.

## Mail

`mail` names the one SMTP server ahto may hand mail to
(RFC 0072, [ADR 0097](../atlas/adr/0097-mail-over-smtp-off-by-default.md)). It is off unless
`mail.smtp.host` is set, and in this version nothing in the gateway sends a mail yet: only
the sender and its settings exist.

```yaml
mail:
  from: no-reply@example.org
  link_origin: https://ahto.example.org   # https, one of protocol.origins
  smtp:
    host: smtp.example.org                # empty (the default): mail is off
    tls: starttls                         # port 587 (default), or implicit, port 465
    user: mailer@example.org              # optional, together with password
    password: {file: /etc/ahto/smtp-password}   # or {env: NAME} or {command: [...]}
```

- The connection is always TLS 1.2 or later and the certificate must be for `host`. There
  is no plain mode and no fallback: a server that offers no STARTTLS gets no password and
  no mail. A private certificate authority goes into the system's trust store (on Linux,
  `SSL_CERT_FILE` also works).
- `password` says where the password is, never what it is, like the other secrets. It is
  read for every send, so a new one needs no restart. The variable named by `env` is
  taken away from every program the gateway starts, until a restart; give it a name of its own. `file` is the
  better choice: another program of the same user can often read ahto's own environment.
  A password file is protected from sandboxed programs.
- No web page and no API saves any `mail.*` key: set them in the config file or with
  `AHTO_MAIL_...` variables ([`.env.example`](../.env.example)).
- A send ends as `sent`, `not sent` (cannot connect, tls, sign-in refused, rejected) or
  `not known`: the answer to the message was lost, so it may or may not arrive, and it is
  not sent again. One send takes at most 10 seconds; it is tried a second time only when
  the first try failed before the message left. Errors carry the server's reply code, not
  its text.

## The gateway, adapters and peers

- `protocol`: the gateway's address, TLS, backends, allowed rpcs, streams, surfaces and MCP
  tools, in [the gateway](gateway.md#configuration).
- `adapters`: the PostgreSQL, ClickHouse, DuckDB and Parquet connections, in
  [adapters](adapters.md).
- `p2p`: the peer-to-peer node, off by default (`enabled: false`). It listens on port 4100
  over QUIC and TCP, and its networks and members are set with `ahto p2p`. Every key is in
  [networking](networking.md#settings), and the sign-in keys in [identity](identity.md). The
  design is in
  [the peer-to-peer design document](../atlas/rfc/0008-p2p-networks-per-organization.md).
  `dht` (default on) runs each network's private DHT, so a member that knows only the
  bootstrap nodes finds and connects to the other live members; `dht: false` starts none,
  and the node then reaches only the peers whose addresses it is given. A network's `authority`
  (`member`, `voters`, `dir`) makes the node a voter of the network's authority group and
  turns sign-in on for its gateway
  ([RFC 0014](../atlas/rfc/0014-enterprise-identity-and-membership-log-v2.md)). Its
  `audit` (`dir`, `retention`) copies the network's audit events and the node's to one
  `<YYYY-MM-DD>.jsonl` a UTC day in `dir` (in `p2p.dir` unless absolute) for a SIEM
  shipper, and removes those files and the node's journal files once their day is older
  than `retention` (default `8760h`, at least `24h`), never the newest. The membership log
  is never trimmed.
