# The lake

The lake is a directory on your disk with plain Parquet files, the bare Git mirrors they were read from and a manifest of which files make up each table. Nothing is uploaded.

## Where it is

By default the lake is `~/.local/share/ahto/lake`. Use another with `--lake <dir>` or
`AHTO_LAKE_DIR`, or set `lake.dir` in the config.

A crawl writes each repository into one lake: the location that names the repository,
else the location with the longest organization that holds it, else `lake.dir`. `--lake`
given on the command line sends the whole crawl to that lake instead. Each location is a
whole lake of its own; read it with `--lake <dir>`.

```yaml
lake:
  dir: ~/.local/share/ahto/lake
  locations:               # other lakes for some repositories; the rest go to dir
    - dir: /Volumes/Disk0/ahto/lake
      repos: [github.com/torvalds/linux]   # these repositories
      orgs: [github.com/rust-lang]         # and every repository under these
```

## Starting from a downloaded lake

A signed bundle gives you a crawled lake without crawling it:

```sh
ahto bundle fetch --key ed25519:<publisher key> --prefix ahto
```

The lake lands in `<data dir>/bundles/<prefix>`. The command checks the signature and every
file's sha256, runs the lake's verify, and only then puts the directory in place, so a
failed or interrupted download changes nothing. If the directory already exists it is
swapped for the new one in a single step on Linux and macOS (elsewhere the old one is moved
aside for a moment and put back if that fails). Two fetches into the same directory take
turns: a lock file beside it (`.fetch-<name>.lock`, safe to leave) is held from the first
request to the install. Redirects are held to the same rule as the URL: https, or http to
this machine only. Add the directory under `lake.locations`
for the repositories it holds. Each mirror's `HEAD` is the tip of the default branch the last crawl read (detached), so a
tool that runs `git rev-parse HEAD` or `git log` in a mirror gets the default branch; a crawl
of an unchanged repository sets it in a mirror made before. A bundle carries no git mirror, so the next crawl fetches the
full history again but reads and writes only the commits that are new.

## Looking after it

```sh
ahto storage status          # size of the tables, the mirrors and the index
ahto repo list               # the repositories in the lake
ahto repo show <repository>  # its remotes, refs and last crawls
ahto repo rm <repository>    # remove it (its shared objects stay until a later gc)
ahto storage gc              # delete what removed repositories left behind
ahto storage compact [table] # merge small files; with no table, those with more than --min-files files
ahto storage derive          # bring the read models (tree_files, path_changes) up to date
ahto storage verify          # check every file, row count and id index of the lake
```

Every crawl and sync compacts on its own the tables that have more than 64 files of under
1 MB each on average, such as crawl_runs, which gets a file on every sync. Run
`ahto storage compact` for the big tables. A table too big to sort within the query
memory is rewritten in ranges of its first sort column, one range at a time, so it ends
as a few files more than one range per file would; the rows and their order are the same.

The gateway keeps small files per repository in the lake's `warm/` folder: the commit graph
of its last snapshot (`graph-<hash>.bin`) and, for a repository with Rust, the derived Rust
rows of its head tree (`rust-<hash>.bin`), so a restart reads them back instead of rebuilding
them from the tables. Each file names the format, the lake schema, the repository and the
snapshot it was made for, and ends in a checksum. They are caches: delete one, or let a new
snapshot or a new ahto replace it, and the next start builds it again. After the warm-up the
gateway removes the files of repositories the lake no longer holds (removed with `repo rm`);
only regular files named `graph-` or `rust-` plus 16 hex digits and `.bin` are ever removed,
and a link or any other name is left alone. The start logs one `source: head load step` line
per repository and step, with the time each took.

## Reading it with other tools

The tables are plain Parquet files under `data/`, so DuckDB, Python or any other Parquet
reader can read them too. `ahto query tables` lists them with their files, rows and bytes.

## One writer at a time

Only one crawl, parse or sync writes to a lake at a time: a second one exits with code 75,
or first waits as long as `--lock-timeout` (`lake.lock_timeout`) says. Readers never wait. A
write that is stopped halfway leaves the lake as it was, since the manifest names the new
files only once they are all on disk.

## Keeping it in sync

`ahto serve` syncs each repository it serves every `lake.sync_interval` (5 minutes by
default; 0 turns it off). A crawl of a repository with nothing new reports `unchanged` and
writes nothing.

Two things sync a repository sooner, as soon as something lands in it:

- **A folder on your machine** is watched. `ahto serve` looks at the branches and tags of
  every folder in the lake every 2 seconds, and a new commit, branch or tag queues a sync
  once the refs hold still for one more look. Editing files or switching branches does
  not. A folder whose sync is off (interval 0) is not watched. Nothing to set up.
- **A remote repository** tells the server through a webhook. Put a secret in a file,
  point `lake.webhook.secret_file` at it and restart `ahto serve`. The server then answers
  `POST /hooks/v1/github`. In the repository's GitHub settings, add a webhook with that
  URL, content type `application/json`, the same secret, and the events Pushes, Branch or
  tag creation and Releases. A push for a repository the lake holds queues its sync and
  answers `202`. Any other event, or a repository the lake does not hold, answers `200`
  with the reason. A delivery without a valid `X-Hub-Signature-256` answers `401`.

On your own machine GitHub cannot reach `127.0.0.1`. The GitHub CLI can forward the
events for you, and one script does every step:

```sh
scripts/webhook-forward.sh OWNER/REPO   # or no argument, for the repository of this folder
```

It makes `~/.config/ahto/webhook.secret` once (owner-only), points
`lake.webhook.secret_file` at it (through the running gateway, or in the settings file
when none runs), says when `ahto serve` needs a restart to read it, installs the
`cli/gh-webhook` extension when it is missing, and then runs:

```sh
gh webhook forward --repo=OWNER/REPO --events=push,create,release \
  --url=http://127.0.0.1:8080/hooks/v1/github --secret="$(cat ~/.config/ahto/webhook.secret)"
```

`AHTO_URL` names another gateway, and `AHTO_WEBHOOK_SECRET_FILE` another secret file. The
forward runs until Ctrl-C, and needs admin rights on the repository. The jobs list shows
what started each sync: `manual`, `schedule`, `change` (a folder) or `webhook`.
