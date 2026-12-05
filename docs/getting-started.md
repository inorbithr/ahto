# Getting started

This page takes you from nothing to a first answer by installing ahto, crawling a repository, asking it a question in SQL and opening the web app.

## Install

One line installs the newest release on Linux and macOS (amd64 and arm64), checked against
the release's `SHA256SUMS`, into `~/.local/bin`, without sudo. The installer needs only `sh`,
`curl` or `wget`, `tar`, and `sha256sum` or `shasum`; crawling needs Git 2.42.0 or newer. The Linux
binary is static, so it runs on Alpine and on old glibc too. On macOS it is signed ad hoc, and a
`curl` download carries no quarantine flag; a download in a browser does (clear it with
`xattr -d com.apple.quarantine ahto`). See `scripts/get.sh --help` for the options:

```sh
curl -fsSL https://ahto.dev/install.sh | sh
```

<!-- private:start -->
`ahto.dev/install.sh` redirects to the newest release's `get.sh`, so this line does the same:

```sh
curl -fsSL https://github.com/inorbithr/ahto/releases/latest/download/get.sh | sh
```
<!-- private:end -->

On Windows, run PowerShell and use the installer from the release, which checks the zip
against `SHA256SUMS` before it unpacks (Windows PowerShell 5.1 or PowerShell 7):

<!-- private:start -->
```powershell
irm https://github.com/inorbithr/ahto/releases/latest/download/get.ps1 | iex
```
<!-- private:end -->

Download `get.ps1` from the newest release and run it with `.\get.ps1`.

It installs `ahto.exe` into `%LOCALAPPDATA%\ahto\bin` and adds that folder to your user PATH;
`scripts/get.ps1 -DryRun` shows the steps first.

Or install it with a package manager (needs no Go). These are available from the first
release that publishes them; until then use the one-line install above.

```sh
brew install inorbithr/tap/ahto          # macOS and Linux, amd64 and arm64
# Debian and Ubuntu, amd64 and arm64
sudo curl -fsSL https://lake.ahto.dev/apt/ahto.gpg -o /usr/share/keyrings/ahto.gpg
echo "deb [signed-by=/usr/share/keyrings/ahto.gpg] https://lake.ahto.dev/apt stable main" | sudo tee /etc/apt/sources.list.d/ahto.list
sudo apt update && sudo apt install ahto
```

Both install the same release archive's binary, and the package manager upgrades it
(`brew upgrade ahto`, `apt upgrade`); use `ahto upgrade` only for the one-line install.

`ahto upgrade` later replaces the binary with the newest release. To register ahto with your
coding agents in the same step, add `-s -- --setup` after `sh` (see
[connect a coding agent](#connect-a-coding-agent)).

To build it from source instead, use a checkout:

<!-- private:start -->
```sh
git clone https://github.com/inorbithr/ahto && cd ahto
```
<!-- private:end -->

```sh
mise install    # the pinned tools, then builds ahto into ~/.local/bin (https://mise.jdx.dev)
ahto doctor     # checks Git, the lake directory and DuckDB
```

Building needs [mise](https://mise.jdx.dev), Git 2.42.0 or newer on your `PATH` and a C
compiler: ahto uses cgo for DuckDB and the tree-sitter grammars. `ahto doctor` says what is
missing or too old.

The build writes one binary, `dist/ahto`, with DuckDB and the parsers inside, and copies
it to `~/.local/bin/ahto` so `ahto` runs from any directory. Set `AHTO_BIN_DIR` to install
it somewhere else; it never uses sudo, and it says so when the directory is not on your
`PATH`. `mise run install:global` builds and installs it again after a change; `mise run
build` only writes `dist/ahto`.

## First crawl

```sh
ahto crawl https://github.com/golang/example
```

```text
REPOSITORY                 STATUS     REFS  COMMITS  TREES  BLOBS  TAGS  SNAPSHOT      RUN
github.com/golang/example  published  1     76       225    220    0     480ac9e41e15  01a22cb2-f2a6-7747-a1c5-2cbc7b04caaa
```

`RUN` is the id of this crawl.

That took about 2 seconds. Run the same command again and the status is `unchanged`, with 0
new objects. A crawl that is stopped halfway leaves the lake as it was before the crawl.

After it publishes, a crawl also derives the read models and parses the new source files
([parsing](parsing.md)), so the symbols and the call graph are there when it ends.

Want a head start on a big repository? `ahto bundle fetch` downloads a signed, already
crawled lake instead (see [the lake](lake.md#starting-from-a-downloaded-lake)).
`ahto setup` offers the same download: on a terminal it reads the signed manifest, shows the
size, and asks `[y/N]` (the default is no). Without a terminal it downloads nothing; pass
`--bundle` to download without asking.

## Choosing what to crawl

By default ahto crawls the default branch. Flags choose more:

```sh
ahto crawl --all-branches <url>              # every branch
ahto crawl --branch 'release-*' <url>        # branches matching a glob
ahto crawl --tag 'go1.23.*' <url>            # tags matching a glob
ahto crawl --depth 1 <url>                   # only the newest commit; a later full crawl fills in the rest
ahto crawl --dry-run <url>                   # list the refs it would crawl, fetch nothing
ahto crawl --no-parse <url>                  # leave the parse stage out of this crawl
ahto crawl ~/src/my-project                  # a local repository
```

`ahto crawl --help` lists every flag. Several URLs in one command are crawled one after
another. For a repository that needs a login, see [private repositories](private-repositories.md).

## A first question

```sh
ahto query sql "select author_name, count(*) as commits
                from commits group by 1 order by 2 desc limit 10"
ahto files                        # the files on the default branch
ahto history README.md            # the commits that changed a file, newest first
```

[Querying](querying.md) has the tables, the macros and the output formats.

## The gateway and the web app

```sh
ahto serve                        # then open http://127.0.0.1:8080
ahto serve --no-ui                # the gateway alone
ahto serve -b                     # the same server in the background; prints the address and the PID
ahto serve --status               # PID, address and uptime of it
ahto serve --stop                 # stop it
mise run dev:all                  # for work on ui/app: the gateway, then the web app on http://127.0.0.1:8081
```

When no advisory feed has ever synced, or the last sync is older than `lake.security.feed_max_age`,
When no advisory feed has ever synced, `serve` runs the first sync of the default feeds in the
background (the same sync as `ahto security sync`), logs one line when it starts, and never delays
startup. Set `lake.security.first_sync: false` (or `AHTO_LAKE_SECURITY_FIRST_SYNC=false`) to turn that
off, for example on an air-gapped host; then, and when the last sync is older than
`lake.security.feed_max_age`, `serve` logs one line that names `ahto security sync`. Public mode and
`--stdio` never sync.

`serve` runs the gateway on one port, on 127.0.0.1 only, with no sign-in (unless
the node is an authority member; see [when sign-in applies](identity.md#when-it-applies)): MCP for
coding agents, and REST, gRPC, JSON-RPC, GraphQL and more for programs.
[The gateway](gateway.md) explains each surface. To give a coding agent the lake as MCP
tools, see the next section.

The web app (code browser, 3D city, SQL workbench, security pages and these docs) is built
into the released binary, so `ahto serve` answers it at `http://127.0.0.1:8080`, with every
API also below `/api` for it ([the web app](gateway.md#the-web-app)). The gateway's own paths
(`/mcp`, `/healthz`, `/openapi.json`, the `/v1` routes) stay at the root. `--no-ui` leaves the
web app out. A binary built in the checkout embeds the web app when `ui/app/dist` holds a
build (`mise run ui:setup` once, then `mise run ui:build`, then `mise install`). To work on
the web app itself, `mise run dev:all` starts the gateway and the web app's dev server, and
stops both on Ctrl-C.

`ahto serve -b` (`--background`) starts the same server detached from the terminal, waits until it
answers `/healthz`, prints the address and the PID, and returns. Its log and pid file are in
`$XDG_STATE_HOME/ahto` (else `~/.local/state/ahto`), as `serve-<port>.log` and `serve-<port>.pid`.
A second `-b` on the same port, or on the same lake folder, is refused with the PID of the one
running. `ahto serve --stop` (with the same `--listen`, if you set one) ends it and waits for it to
exit. `ahto serve --status` prints the PID, address and uptime of the one on that port, or says there
is none and exits non-zero. All three need a fixed port; `--listen host:0` is refused. If the server fails to start, `-b`
prints the end of the log and exits non-zero. A start moves a log over 10 MiB to
`serve-<port>.log.1` (one old file is kept) and begins a new one.

<!-- private:start -->
## Docker

The image runs `ahto serve` with the web app, and the lake lives on one volume, `/data`. Crawling
works inside it (the image has Git). Publish the port on 127.0.0.1 only: inside the container the
gateway listens on all addresses (`protocol.allow_remote`), and it has no sign-in.

```sh
docker run --detach --name ahto -p 127.0.0.1:8080:8080 -v ahto-data:/data ghcr.io/inorbithr/ahto:latest
docker exec ahto ahto crawl https://github.com/golang/example   # then open http://127.0.0.1:8080
docker exec ahto ahto security sync                             # optional: serve already does the first sync
docker run --rm ghcr.io/inorbithr/ahto:latest version
```

A new volume has no advisory feeds: until `ahto security sync` has run, a posture answer says
`feeds: never_synced` and a repository with no finding is unknown, not grade A (see
[security](security.md#the-advisory-feeds)). `ahto serve` now runs that first sync itself in the background, so the container fetches the
feeds on its first start (it needs outbound network; set `AHTO_LAKE_SECURITY_FIRST_SYNC=false` to
keep it off and run `docker exec ahto ahto security sync` yourself).

`docker compose -f deploy/docker/compose.yaml up --detach` does the same. The image is a static
musl binary on Alpine, built from `deploy/docker/Dockerfile` with the release's build script, for
linux/amd64 and linux/arm64 (the published image is planned for the next release; until then
`mise run docker:build` builds `ahto:dev` from a checkout). It runs as user 10001, and `/healthz`
is its health check.

A second image, `deploy/docker/Dockerfile.query-service` (`mise run docker:build-query-service`),
runs `ahto query-service` on the same lake: SQL over Arrow Flight SQL with a token. See
[querying](querying.md#the-query-service).
<!-- private:end -->

## Connect a coding agent

```sh
ahto setup --dry-run    # say what it would do
ahto setup              # register the gateway as "ahto" with every agent found, and install the skill
```

This adds `http://127.0.0.1:8080/mcp` to Claude Code, Codex, Gemini CLI, Cursor and VS Code
with the `Ahto-Write` header (the [write token](gateway.md#mcp) that built-in functions such as
`function_call` need) and copies the skill where each agent reads it. Start `ahto serve` before
the agent's session, so the server is up when it connects. If `ahto setup` does not fit, [register
by hand](gateway.md#register-by-hand); that section also says where the token is kept and how to
replace it. An agent opened in this repository finds the server already
(see [Agents in this repository](gateway.md#agents-in-this-repository)).

A public demo with Linux, Go, Rust, PHP and Node runs at <https://demo.ahto.dev>.
