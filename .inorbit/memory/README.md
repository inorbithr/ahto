# Project memory

What this project's people and agents have learned, kept as one Markdown file per memory in
this folder and committed with the code. It lives on this machine and in git. Nothing here
goes to InOrbit unless you turn sync on or run `iohr memory sync`.

| Do | Command |
| --- | --- |
| Look up what is known before you start | `iohr memory recall "<topic>"` |
| Keep a lesson or a fact | `iohr memory remember "<fact>" --why "<reason>" --ref <path>` |
| See what is kept | `iohr memory list` |
| Drop one | `iohr memory forget <id>` |
| Find rotten or missing memories | `iohr memory check` |
| See what the code changed since | `iohr memory drift` |
| Compare and sync with your InOrbit account (optional) | `iohr memory sync --dry-run` |

A file starts with front matter: `id`, `kind` (fact, preference, episode), `scope`, `created`,
`updated`, `why`, `pinned` and `refs` (the paths and `cmd:` commands the memory is about); the
text follows. Telling `remember` the same text again confirms it: `updated` moves to now.
`remote_id`, `remote_version` and `remote_sha` appear after a sync and stay on this machine.

Scopes: `project` (this folder, the default), `user` (your own notes on this machine, in every
project) and `account` (the InOrbit memory service only, needs sync on). Set the default with
`scope` under `[memory]` in the iohr config; `--scope` overrides it per command. When synced,
this project's entries carry the source `project:ahto`.

Keep memories short and true, and give each a reason. Never put secrets, personal data or
anything owner-only in memory: `remember` refuses what looks like a secret, and this folder is
committed.
