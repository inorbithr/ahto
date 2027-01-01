# Private repositories

ahto crawls a private repository with the login you already use for Git. It never prompts,
never prints a token and keeps one only when you ask it to.

## ssh

An ssh remote (`git@github.com:org/repo.git`) uses your ssh keys and agent, as `git` does.
`lake.git.ssh_command` sets the ssh command when the default is not right.

## https

An https remote that asks for a login gets one from the first of these that has it:

1. the URL itself (`https://user:token@host/org/repo`; better kept out of shell history);
2. `lake.git.credentials` in the config, for a host and an optional path;
3. the `GH_TOKEN` and `GITHUB_TOKEN` variables (github.com, `GITHUB_SERVER_URL`, `*.ghe.com`),
   `GH_ENTERPRISE_TOKEN` and `GITHUB_ENTERPRISE_TOKEN` (`GH_HOST`), `GITLAB_TOKEN`
   (gitlab.com or `GITLAB_HOST`) and `CI_JOB_TOKEN` (the GitLab CI server);
4. your git credential helpers (macOS keychain, Git Credential Manager, libsecret, `store`,
   `gh auth setup-git`), asked with `git credential fill` and prompts off;
5. `gh auth token` and `glab config get token` for that host.

Sources 3 to 5 are read from your machine; `lake.git.local_logins: false` turns them off,
for a server that should use only its config. A login the remote refuses moves on to the
next source. ahto never prompts and never writes to a helper on its own.

## ahto login

```sh
ahto login github.com                          # what each source holds (never the token)
ahto login https://git.example.com/org/repo    # also check the remote takes it
ahto login --with-token git.example.com < token.txt   # keep a token in your credential helper
```

## Logins in the config

For a server or CI, name the token in the config. The password is a secret: `env`, `file`
or `command` (the first line it prints, for a vault or a password manager):

```yaml
lake:
  git:
    credentials:
      - host: git.example.com
        path: /platform          # optional: only repositories under this path
        password: {env: GIT_TOKEN}
      - host: bitbucket.org
        username: x-token-auth   # the default user name is x-access-token
        password: {command: [op, read, "op://ci/bitbucket/token"]}
```

GitHub, GitHub Enterprise, GitLab (and self-managed), Gitea, Forgejo and Azure DevOps take a
token as the password with any user name; Bitbucket wants `x-token-auth` or your account name.
A token needs read access to the repository's contents; an organisation with SAML SSO also
wants the token authorized for it.

## How a token is kept safe

- A login reaches `git` through an inline credential helper that answers only for that
  remote's host, so a redirect to another host never gets the token.
- The token is passed in the environment of that one `git` process, never on its command
  line, and is never logged or printed, also not by `ahto login`.
- A remote URL is never written to a log or the lake with its password or token in it.
- ahto keeps a token only when you run `ahto login --with-token`, and then in your own
  credential helper.

## Keeping them on this node

A repository you crawl is not shared with anyone until a `share` entry says so, but one wide glob
(or a bundle publish, or a broad grant) could let it out. `never_share` is a list of repository
globs (`host/path`, as in `share`) that nothing may let out of this node:

```yaml
never_share:
  - github.com/acme/closed-app
  - git.example.com/private/*
```

- As a variable: `AHTO_NEVER_SHARE='github.com/acme/closed-app, git.example.com/private/*'`. It
  replaces the list of the settings files, so name every repository in it.
- No `share` glob, scoped grant, remote admin, `agents.dispatch.repos` entry or bundle publish
  reaches a listed repository. A remote call that names one gets `PERMISSION_DENIED`. A call that
  lists or searches across repositories (`ListRepositories`, `WatchSnapshots`, `Search`, task and
  activity lists) is still served, with the listed repositories taken out of the answer. A node
  that restarts or reloads with a bad entry keeps the list it had. A share or dispatch entry that
  names a listed repository outright stops the node starting; a wildcard entry is allowed and
  leaves the listed repositories out.
- **A local folder** is listed as `file:` and its path, such as `file:/repos/closed-app`. The
  entry and the repository match with or without a trailing `/.git` or `.git` on either side.
  After a `*` a `.git` is part of the pattern.
- **Your own phone is not judged by this list.** A discussion in Ahto Term about a listed repository
  can quote its code. A paired phone shows it when Term names that phone and `p2p.phone.views` is on,
  which it is by default. Questions, agents and shared terminals on the phone are not judged either.
- At start the node logs each entry that matches no repository in its lake, so a misspelled one is
  seen. The line stays in this node's log and refuses nothing.
- To add a folder give its path (`ahto crawl /repos/closed-app`), not `file:/repos/closed-app`:
  that form reads as an ssh address and is refused.
- **Refused, not filtered.** Free SQL (`RunQuery`, `StreamQuery`) cannot be narrowed to some
  repositories, and a read with an empty repository that returns counts or authors (such as
  `ListAuthors`) has no rows to filter. A remote caller is refused these while the lake holds a
  listed repository (removed ones count until a gc takes their rows out), and served them as before when it holds none.
  Totals that a call summed over every repository, such as `total_size` of `ListRepositories`, are
  not recomputed.
- **What a running service said** (traces, logs, crashes, probes) is judged by the
  commit its build named. While the list has an entry, a remote caller is given a record only when
  every repository that holds that commit is in the lake and off the list. A build that sends only a
  tag or a branch is not shown, as any repository can have one of that name. To share a service, let it
  send the commit as `vcs.revision` (or as its `service.version`).
- **A removed repository stays on the list.** `ahto repo rm` and `ahto storage gc` take the rows of
  a repository out of the lake. Tasks, artifacts and pictures that name it stay, and they are judged
  as before: gc keeps the id, the identity key and the name in `forgotten.json` in the lake's folder.
  Installing a bundle keeps that file as it is on your machine.
- `never_share` needs sign-in on a gateway others reach: with `public` or `protocol.allow_remote`
  and no authority member the node refuses to start, because it could not tell a caller from you.
- You, on this machine, read them as before.
- Put the entry in before you crawl the repository; data already published is not recalled.
  See [RFC 0062](../atlas/rfc/0062-a-never-share-list-keeps-private-repositories-off-every-way-out.md).
