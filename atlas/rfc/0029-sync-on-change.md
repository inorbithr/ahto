---
kind: rfc
number: 29
title: Sync on change, the GitHub webhook and the folder watcher
status: accepted
date: 2026-11-30
public: true
summary: "A repository in the lake syncs soon after it changes, not only at its next scheduled sync. A remote repository on GitHub tells the gateway through a signed webhook (POST /hooks/v1/github, on when lake.webhook.secret_file is set); a folder on the same machine is watched by the syncer, which fingerprints its refs every two seconds and queues a sync once a change holds still. Both queue the same sync job the schedule and a call queue, with the triggers webhook and change. A repository whose sync interval is 0 is never synced by the watcher. The schedule stays as the backstop."
---

## What was asked

On 2026-11-30 the owner asked, about an hourly re-crawl of the project's own repository
for the demo: "is there a way to build on change to automatically handle things instead
of crawling like this? ... on_change something really?" After the plan (a webhook route in
the gateway, the release script after a sync that brings new data, a webhook on the
repository) they said "lets fix this", and then "but i want it to work on the localhost
too btw on my mac...".

So the change has to reach three places: the public demo, which holds GitHub
repositories; `ahto serve` on a laptop, which holds GitHub repositories too; and the same
laptop's own folders, which have no server to tell anyone.

## What was found

Read in the code on 2026-11-30 (main at 10f0c88):

- The syncer (`src/syncer`) runs one job at a time from a queue. A job comes from a call
  (`trigger: manual`) or from the schedule (`trigger: schedule`), which wakes every
  `sync_interval` per repository (one hour by default). Nothing else queued a sync, so a
  push waited up to an hour.
- `Syncer.Changed()` already broadcasts every job change to whoever waits on it (the jobs
  stream uses it), and `sched.interval(repo)` says 0 for a repository whose sync is off.
- The gateway serves a route through `protocol.NewSurface(name, path, handler)`; the
  source service already added its surfaces in `Surfaces()`.
- A repository's identity key is the normalized clone URL (`git.NormalizeURL`), and a
  local folder's is `file:` plus its absolute path. GitHub's push, create and release
  events carry `clone_url`, `html_url` and `ssh_url`, which normalize to the same key.
- GitHub signs a delivery with `X-Hub-Signature-256: sha256=<HMAC-SHA256 of the body>`
  under the webhook's secret, and redelivers on a non-2xx answer. A laptop behind NAT can
  still receive them with `gh webhook forward` (the `cli/gh-webhook` extension), which
  relays a repository's deliveries to a local URL.
- On the demo the release script ran every five minutes from a systemd timer, whether or
  not anything had changed.

## What was decided, and why

1. **One path for every trigger.** The webhook and the watcher queue the same sync job
   the schedule queues (`Syncer.follow`): if a sync for that repository is already
   queued, they reuse it, so a burst of pushes gives one sync. The job records why it ran
   (`trigger` is `webhook` or `change`), which the jobs list and the API already show.
2. **The webhook is off unless a secret is set.** `lake.webhook.secret_file` names a file
   that holds the secret; the route exists only then. A file that is set and missing or
   empty stops the server from starting, because a route that refuses every delivery
   fails silently. The secret never sits in the config itself. Every delivery is checked
   with a constant-time compare; a missing or wrong signature is 401, so GitHub shows it
   as failed.
3. **The webhook always syncs a repository it holds.** It does not check the schedule:
   whoever set the webhook up asked for it. A repository the lake does not hold, or any
   event other than push, create and release (ping among them), is answered 200
   `ignored`, so GitHub does not retry it.
4. **The watcher fingerprints refs, not the work tree.** Every two seconds it hashes the
   name, size and time of each loose branch and tag, `packed-refs` and the reftable files
   of each folder. A commit, a new branch or tag, a fetch into a branch or a `gc` moves
   it; editing a file does not, because a sync reads commits, not the work tree. HEAD is
   left out: switching branches changes no commit the lake can see.
5. **Debounce by one look.** A sync is queued when the fingerprint changed and then held
   still for one more look, so a rebase or a fetch that moves many refs gives one sync.
   The first look at a folder only records it: a change made while the gateway was down
   is the schedule's to catch.
6. **Off means off.** The watcher leaves alone a repository whose sync interval is 0.
7. **The watcher reloads its folder list after any job.** It waits on `Changed()`, so a
   folder added through the gateway is watched from the next look; every 30 seconds it
   also reads the lake again, for folders another process added.
8. **The release script follows the lake.** On the demo a systemd path unit starts the
   release script when the lake's manifest changes, and the timer drops to hourly as a
   backstop. This is server configuration, kept in the site repository.

Rejected: polling GitHub's API (rate limits, and still a delay), fsnotify on the refs
(another dependency, platform gaps on network folders, and a two-second poll of a few
small directories costs nothing measurable), and a webhook per repository with its own
secret (one secret per server is enough for a prototype; the route already maps the
event to the repository).

```mermaid
sequenceDiagram
    participant G as GitHub
    participant H as gateway /hooks/v1/github
    participant W as folder watcher
    participant S as syncer queue
    participant L as lake
    G->>H: push, create or release, signed
    H->>H: check the signature, map the URL to a repository
    H->>S: follow(repo, webhook)
    W->>W: refs fingerprint moved, then held
    W->>S: follow(repo, change)
    S-->>H: the job id, answered as 202 queued
    S->>L: one sync, reused while queued
```

## What was built

- `src/syncer/watch.go`: the watcher (`watchFolders`, `look`, `refsPrint`, `commonDir`),
  started by `Start` when `Options.Watch` is above 0 (default two seconds).
- `src/syncer/jobs.go`: the triggers `webhook` and `change`, `follow` (reuse a queued sync
  or queue one) and `Pushed(ctx, trigger, keys...)`, which finds the repository by any of
  its identity keys and answers `ErrNotFound` when the lake does not hold it.
- `src/source/hook.go`: the route `POST /hooks/v1/github` (surface `github_hook`), its
  signature check and its answers: 202 `queued` with the job id, 200 `ignored` with the
  reason, 400 for a body that names no repository, 401 for a bad signature, 405 for
  another method, 413 for a body over the gateway's limit.
- `src/lake/settings.go`: `lake.webhook.secret_file`.
- The proto comment on `SyncJob.trigger` lists the two new values, regenerated into the Go,
  Rust and TypeScript SDKs and the UI's copy.
- `docs/configuration.md` and `docs/lake.md`: the setting, the GitHub setup, the laptop
  recipe with `gh webhook forward`, and the trigger values.
- `scripts/webhook-forward.sh` (asked 2026-11-30: "create script for this"): the laptop
  recipe in one command. It makes the secret file once (mode 0600), sets
  `lake.webhook.secret_file` through `POST /v1/settings` when a gateway runs, or writes it
  to the saved settings file when none does (and stops with the lines to add when that file
  already has another `lake:` section, rather than editing YAML by hand). It then checks
  the route (401 on, 404 means restart), installs `cli/gh-webhook` when missing and runs
  `gh webhook forward`. The secret reaches `gh` only as its flag, which is the only way the
  extension takes it.

## Proof

Run on 2026-11-30 on a clean export of the branch:

- `go test -count=1 ./src/syncer/ ./src/source/ ./src/lake/ ./entrypoint/...`: pass.
- `go test -race -count=2 -run 'TestWatchFolders|TestJobs|TestHook'`: pass.
- `TestHook`: without a secret the route is 404; GET is 405; unsigned, wrong secret and a
  signature that is not hex are 401; ping and a repository the lake does not hold are 200
  `ignored`; a release that names no repository is 400; a push for a crawled folder is 202
  and its job ends `done` with trigger `webhook`; an empty or missing secret file stops
  `New` with an error that names `lake.webhook.secret_file`.
- `TestWatchFolders`: after an add, no other job is queued; after a commit, a sync with
  trigger `change` is queued and ends `done`.
- `TestRefsPrint`: a work-tree edit leaves the fingerprint; a commit and a tag move it; a
  linked worktree and a bare repository resolve to the directory that holds their refs.
- `go vet` and `gofmt`: clean.

- On the demo, 2026-11-30: a push of a branch to inorbithr/ahto at 19:37:56Z was delivered
  with 202. The gateway queued a sync with trigger `webhook`, which published at 19:38:05Z.
  The lake's manifest changed, and the site's release job (a systemd path unit on that file)
  ran at 19:38:06Z. A second delivery for the same push, the `create` event, ended
  `unchanged`.

- `scripts/webhook-forward.sh`, 2026-11-30, on a Mac against a scratch gateway (own config
  and data folders, a free port) with a stub `gh`: with no gateway and no settings file it
  wrote the secret (0600, 64 hex characters) and the setting, and called
  `gh webhook forward` with the right repository, events and URL; a gateway started on that
  file answered 401 to an unsigned delivery; a run against a gateway without the setting
  saved it through the API and said to restart, and after the restart an unsigned delivery
  was 401 and a signed ping 200; a second run kept the same secret; a settings file with
  another `lake:` section stopped the script with exit 1 and the lines to add.

## Not built

- A secret per repository, and GitHub App installation events (the app could add a
  repository on install).
- Webhooks from other forges (GitLab, Gitea, Bitbucket). The route is GitHub's format only.
- Watching a folder on a network file system where modification times do not move; the
  schedule still syncs it.
