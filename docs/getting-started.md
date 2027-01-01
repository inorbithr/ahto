# Getting started

This is the one path from nothing to a first answer: install ahto, add a repository, open the web app, connect a coding agent and ask a first question. Each step is a section below; do them in order.

```mermaid
sequenceDiagram
    participant Y as You
    participant A as ahto
    participant L as Lake
    participant C as Coding agent
    Y->>A: install it
    Y->>A: ahto crawl URL
    A->>L: publish, parse
    Y->>A: ahto serve
    Y->>A: ahto setup
    A->>C: register MCP
    Y->>A: ahto query sql
    A->>L: read the lake
    L-->>A: rows
    A-->>Y: the answer
```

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
([Upgrading](#upgrading) has the commands); use `ahto upgrade` only for the one-line install.

To register ahto with your coding agents in the same step as the install, add `-s -- --setup`
after `sh` (see [connect a coding agent](#connect-a-coding-agent)).

To build it from source instead, use a checkout:

<!-- private:start -->
```sh
git clone https://github.com/inorbithr/ahto && cd ahto
```
<!-- private:end -->

```sh
mise install    # the pinned tools, then builds dist/ahto in the clone (https://mise.jdx.dev)
mise run install:global   # puts that build on PATH as ~/.local/bin/ahto, on purpose
ahto doctor     # checks Git, the lake directory and DuckDB
```

Building needs [mise](https://mise.jdx.dev), Git 2.42.0 or newer on your `PATH` and a C
compiler: ahto uses cgo for DuckDB and the tree-sitter grammars. `ahto doctor` says what is
missing or too old.

The build writes one binary, `dist/ahto`, with DuckDB and the parsers inside, and copies
it to `~/.local/bin/ahto` so `ahto` runs from any directory. Set `AHTO_BIN_DIR` to install
it somewhere else (it only picks the directory; it never switches installing on); it never uses sudo, and it says so when the directory is not on your
`PATH`. `mise run install:global` builds and installs it again after a change; `mise run
build` only writes `dist/ahto`.

## Upgrading

Upgrade ahto the way you installed it. `ahto version` prints the installed version, and
`ahto upgrade --check` prints it next to the newest release and says who owns the binary (the
`PATH` column shows which `ahto` answered, which matters when two installs are on the `PATH`).
Release notes for every version are on the
project's GitHub releases page and in [`docs/releases/`](releases/README.md); read the
"Upgrade" and "Known limits" lines first. The Homebrew formula, the apt repository and the
container image are published by steps of the release workflow after the release itself, so a
package manager reaches you only once those steps have finished.
Pre-release tags (`v0.2.2-rc.1`) do not reach apt: `stable` only ever serves a final release.

| Installed with | See installed and newest | Upgrade | Go back or pin |
|---|---|---|---|
| One-line install | `ahto version`, `ahto upgrade --check` | `ahto upgrade` (or run the install line again) | `ahto upgrade --version v0.2.0` (also an older one) |
| Homebrew | `brew list --versions ahto`, `brew outdated ahto` after `brew update` | `brew update && brew upgrade ahto` | `brew pin ahto` holds the version; see below |
| apt | `apt-cache policy ahto` after `sudo apt update` | `sudo apt update && sudo apt install --only-upgrade ahto` | `sudo apt-mark hold ahto`; see below |
| Docker | `version` of the image you run (below) | pull, then recreate the container (below) | run a tagged image, such as `:0.2.0` |
| From source | `ahto version` | `git pull && mise run build` | `git checkout <tag>`, then `mise run build` |

**One-line install.** `ahto upgrade` downloads the newest release for your system and checks the
release's signed statement (`RELEASE.txt`, signed with the publisher key that is built into your
ahto), then `SHA256SUMS`, the archive and the binary inside it, runs it once and moves it over the
old binary; it never uses sudo. Releases up to v0.2.4 carry no statement, so `ahto upgrade` does
not install them (it says so); the one-line install script does. `ahto upgrade --check` only looks.
It keeps the old binary as `ahto.previous`: `ahto upgrade --rollback` puts it back after checking
the statement it was installed under. A release older than your ahto is refused;
`--version v0.2.0 --allow-downgrade` installs it on purpose. `ahto upgrade --verify-only --from
<folder>` checks a copy of the release files and installs nothing. With `-o json` an upgrade and a
rollback answer `binary_sha256`, the sum of the program now in place as the signed statement has it:
a script compares the file with it before it starts it. The one-line install script
takes `--version` too, and does not check the signature (the first install is TLS and GitHub; run
`gh attestation verify` or `ahto upgrade --verify-only` to check it by hand).

**Homebrew** (tap `inorbithr/tap`). Update Homebrew's list of formulae first, or `brew upgrade`
does not know the new release exists:

```sh
brew update
brew outdated ahto        # prints "ahto (0.2.0) < 0.2.1" when one is waiting
brew upgrade ahto
```

`brew upgrade --dry-run ahto` shows what would change and changes nothing; Homebrew also updates
itself before most commands, so it may do that part on its own. `brew pin ahto` stops `brew
upgrade` from touching ahto until `brew unpin ahto`. The tap carries only the newest formula
(`ahto.rb`), no versioned `ahto@0.2.0`, so Homebrew cannot install an older release by itself: to
go back, install that release with the one-line install script (`--version v0.2.0`) or `ahto
upgrade --version v0.2.0 --force`, after `brew uninstall ahto`. A binary Homebrew installed is
left alone by `ahto upgrade`: it prints "a package manager owns ...; update it with `brew upgrade
ahto`" and changes nothing, and `ahto upgrade --check` says the same in its note. Only `--force`
replaces it, and then Homebrew no longer matches the file.

**apt** (Debian and Ubuntu). The repository is added as in [Install](#install). Then:

```sh
sudo apt update
apt-cache policy ahto                    # installed and candidate version
sudo apt install --only-upgrade ahto     # ahto and nothing else
sudo apt upgrade                         # everything, ahto included
```

`apt install --only-upgrade ahto` says "ahto is already the newest version" when nothing is
waiting. `sudo apt-mark hold ahto` keeps `apt upgrade` away from ahto until `sudo apt-mark unhold
ahto`. `apt install ahto=<version>` installs a specific version only while the repository still
lists it (`apt-cache madison ahto` shows what it lists; on 2026-12-09 it listed only 0.2.1), so
for the way back one version use the install script with `--version`. The package puts
`/usr/bin/ahto` and the licence texts under `/usr/share/doc/ahto/` on the machine and no service
unit. `ahto upgrade` on it prints "a package manager
owns /usr/bin/ahto; update it with `sudo apt upgrade ahto`" and changes nothing.

<!-- private:start -->
**Docker.** An image is never upgraded from inside: `ahto upgrade` in a container replaces the file
in that one container, and the next recreate throws it away. Pull the new image and recreate the
container on the same volume, the lake lives there and needs no migration while the lake schema
number in the release notes is unchanged:

```sh
docker pull ghcr.io/inorbithr/ahto:latest
docker stop ahto && docker rm ahto
docker run --detach --name ahto -p 127.0.0.1:8080:8080 -v ahto-data:/data ghcr.io/inorbithr/ahto:latest
```

Every release has an image tag without the `v`, so `ghcr.io/inorbithr/ahto:0.2.0` pins one and
is the way back (a pre-release has no `:latest`). Use the same flags as the first `docker run`
(`--memory`, a restart policy, settings); `docker compose -f deploy/docker/compose.yaml up
--detach` after a `docker compose pull` does the same for a compose file.
<!-- private:end -->

**From source.** In your checkout run `git pull && mise run build`, which writes `dist/ahto` and
copies it to `~/.local/bin/ahto` again (see [Install](#install)). `ahto upgrade` refuses a build
from source unless `--force` is given. To go back, `git checkout v0.2.0` and build again.

**After an upgrade, restart what is running.** A running gateway keeps using the old file until it
restarts: `ahto serve --stop`, then `ahto serve -b` (or the command you started it with); a
container is recreated as above; a service unit you wrote is restarted with your init system
(the apt package ships none). A coding agent connected to the gateway needs it back up
and reconnects (reload its MCP connection if it does not by itself); `ahto setup` again brings the installed skill up to date. Release notes say whether the lake schema changed;
0.2.1 kept version 1, so a lake from 0.2.0 opens as it is.

Commands in this section that were not tried on 2026-12-09: `brew pin`, `brew uninstall`, the
`brew upgrade` that really installs, `docker compose pull`, `git checkout <tag>` with `mise run
build`, and an apt upgrade from an older version (the repository then listed only 0.2.1).

## Add a repository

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

### Choosing what to crawl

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

## Open the web app

```sh
ahto serve                        # then open http://127.0.0.1:8080
```

`ahto serve` runs the [gateway](gateway.md) on one port, on 127.0.0.1 only, with no sign-in (unless the
node is an authority member; see [when sign-in applies](identity.md#when-it-applies)). It answers the web
app (code browser, 3D city, SQL workbench, security pages and these docs), MCP for coding agents, and
REST, gRPC and more for programs. The web app is built into the released binary. `ahto serve -b` runs
it in the background; `--stop`, `--status`, `--no-ui` and the other flags are in [commands](commands.md#start-here).
The first time, `serve` also fetches the default advisory feeds in the background; how to turn that
off is in [security](security.md#the-advisory-feeds).

## Connect a coding agent

```sh
ahto setup --dry-run    # say what it would do
ahto setup              # register the gateway as "ahto" with every agent found, and install the skill
```

This adds `http://127.0.0.1:8080/mcp` to Claude Code, Codex, Grok Build, Gemini CLI, Antigravity, Cursor and VS Code
and copies the skill where each agent reads it. Start `ahto serve` before the agent's session. Which
agent is found how, what each tool does and how to register by hand are on the
[MCP page](mcp.md); the agent then answers questions about the repository you crawled.

## A first question

```sh
ahto query sql "select author_name, count(*) as commits
                from commits group by 1 order by 2 desc limit 10"
ahto files                        # the files on the default branch
ahto history README.md            # the commits that changed a file, newest first
```

[Querying](querying.md) has the tables, the macros and the output formats. A public demo with Linux, Go,
Rust, PHP and Node runs at <https://demo.ahto.dev>.

<!-- private:start -->
## Docker

The image runs `ahto serve` with the web app, and the lake lives on one volume, `/data`. Crawling
works inside it (the image has Git). `tini` is PID 1 in the image (`ENTRYPOINT ["/sbin/tini", "--", "ahto"]`), so it
reaps the git processes a crawl leaves behind and passes `docker stop`'s SIGTERM to ahto: no `docker run --init`
is needed. Use `--entrypoint ahto` only to bypass it. Publish the port on 127.0.0.1 only: inside the container the
gateway listens on all addresses (`protocol.allow_remote`), and it has no sign-in.

```sh
docker run --detach --name ahto -p 127.0.0.1:8080:8080 -v ahto-data:/data ghcr.io/inorbithr/ahto:latest
docker exec ahto ahto crawl https://github.com/golang/example   # then open http://127.0.0.1:8080
docker exec ahto ahto security sync                             # optional: serve already does the first sync
docker run --rm ghcr.io/inorbithr/ahto:latest version
```

To connect other devices, a phone or a second computer, add `-p 4100:4100 -p 4100:4100/udp` to the first
command. That opens the peer-to-peer port to every machine that can reach this computer, on a computer with a
public address to the internet, and only a device that you let in gets past it. On Linux, Docker opens a
published port past `ufw` and similar firewalls. To open it on one address only, write
`-p <its address>:4100:4100 -p <its address>:4100:4100/udp`. The container knows only its own address, so name the computer's in
[`p2p.announce`](networking.md), or an invite made there leads nowhere: `/ip4/<its address>/udp/4100/quic-v1`
and `/ip4/<its address>/tcp/4100`. Keep 8080 on 127.0.0.1.

A new volume has no advisory feeds: until `ahto security sync` has run, a posture answer says
`feeds: never_synced` and a repository with no finding is unknown, not all clear (see
[security](security.md#the-advisory-feeds)). `ahto serve` now runs that first sync itself in the
background, so the container fetches the feeds on its first start (it needs outbound network; set
`AHTO_LAKE_SECURITY_FIRST_SYNC=false` to keep it off and run `docker exec ahto ahto security sync`
yourself).

Give the container a memory limit with `--memory`, for example `docker run --memory 4g ...`. Without
one, ahto sizes its caches and DuckDB from the whole machine's memory (the defaults take most of a
6 GiB VM), the kernel kills it, and a restart policy starts it again: a loop that `docker ps` shows
only as "Up 6 seconds". With `--memory` ahto reads the cgroup limit and sizes itself from it:
`lake.limits.query_memory` is 50% of it and the Go heap limit is set from it. To set them yourself
use `AHTO_LAKE_LIMITS_QUERY_MEMORY` (DuckDB), `AHTO_LAKE_LIMITS_SEARCH_MEMORY` (the code search
indexes) and `GOMEMLIMIT` (the Go heap, about 90% of `--memory` less `query_memory`), for example
`-e AHTO_LAKE_LIMITS_QUERY_MEMORY=1GB -e AHTO_LAKE_LIMITS_SEARCH_MEMORY=256MiB -e GOMEMLIMIT=2GiB`.

A restart loop shows. `serve` keeps a small record beside the lake (`serve-starts.json`, replaced
atomically, at most 16 start times, emptied by a clean stop). A start that follows 3 starts in 10
minutes with no clean stop logs one `ERR startup: restarted N times in 10 minutes without a clean
stop; last run lived S s` line, and says whether the container's cgroup counted an out-of-memory
kill (`memory.events`), the last run sat at its limit, the kernel killed programs for memory on the
whole machine since then (`oom_kill` in `/proc/vmstat`), the machine itself was started again, or
there is no container limit at all.
`/healthz?verbose`, `GetInfo` and `ahto serve --status` carry `restarts_recent` and
`last_unclean_stop`.

`docker compose -f deploy/docker/compose.yaml up --detach` does the same, with `mem_limit` 4g
(`AHTO_MEMORY` changes it). The image is a static
musl binary on Alpine, built from `deploy/docker/Dockerfile` with the release's build script, for
linux/amd64 and linux/arm64 (the published image is planned for the next release; until then
`mise run docker:build` builds `ahto:dev` from a checkout). It runs as user 10001, and `/healthz`
is its health check.

A second image, `deploy/docker/Dockerfile.query-service` (`mise run docker:build-query-service`),
runs `ahto query-service` on the same lake: SQL over Arrow Flight SQL with a token. See
[querying](querying.md#the-query-service).
<!-- private:end -->
