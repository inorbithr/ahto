# Checks and the build cache

`ahto check` runs your repository's checks and skips the ones whose inputs have not changed since they last passed.

Two things live on this page: the check runner, which CI uses, and a build cache for Go that
stores its files in ahto's content-addressed store. Both are built and work on one machine.

## Run checks

A check is a command and the git paths it reads. List them in `ci/checks.json` at the
repository's root:

```json
{"checks": [{"name": "hello", "run": "echo hello from check", "inputs": ["src"]}]}
```

```sh
ahto check plan         # which checks would run
ahto check run          # run the ones with no stored pass
ahto check run          # again: nothing changed, so nothing runs
```

```text
hello          runs
1 of 1 checks would run; caches needed: none
```

```text
hello | hello from check
hello | pass in 19ms
ahto check: 0 cached, 1 passed, 0 failed in 207ms
```

```text
hello | cached: passed at 2026-11-30T13:41:12Z in a571ca3f4226 (0.0s)
ahto check: 1 cached, 0 passed, 0 failed in 34ms
```

Change a file under `src`, commit it, and `ahto check run` runs the check again.

How a check is kept:

- Its key is a hash of the check itself, the platform and the contents of the tracked files its
  `inputs` match, so the key changes exactly when an input does.
- Only a pass is stored, in `.cache/ahto-check` in the repository root (`-cache DIR` moves it). A
  failure is never stored.
- A check whose inputs hold changes that are not committed runs and is not stored, so a stored
  pass always describes committed files.
- `ahto check key NAME` prints a check's key and whether it is stored.

| Field of a check | Meaning |
|---|---|
| `name`, `run` | what it is called, and the shell command (`sh -c`, in the repository root) |
| `inputs` | git pathspecs it reads; `@name` stands for a group from the file's `groups` |
| `salt` | `daily` (a new pass each UTC day, for checks against data that changes on its own) or `commit` (a new pass for each commit, for checks that read history) |
| `after` | checks that start first when both run, because they share a cache |
| `needs` | the caches the check uses; `plan` reports them for CI |
| `no_image` | the check runs without the CI image; `plan` writes `docs_only=true` when every missed check has it |

A checks file may also hold a top-level `env` list of variable names, such as
`"env": ["DEPLOY_TOKEN"]`. A check runs with a cleaned environment: the path, home, locale, temp,
proxy, certificate, Go and mise variables, and nothing whose name reads as a token, secret,
password, key or login (see [Security](security.md)). The names in `env` are passed on from
your own environment as well, so the file states what its checks need. Give names only; a
value (`A=1`) or a pattern is refused. A variable whose value is a URL with a user name or
password in it (`http://user:pass@proxy/`) is never passed, listed or not. The `env` list is not
part of a check's key.

Flags go before the names: `-f FILE` for another checks file, `-cache DIR`, `-j N` for how many
run at once. In CI (the `CI` variable set) the default is the number of CPUs. Elsewhere it is a
quarter of them (at least one), each check gets `GOMAXPROCS` of its share of the CPUs unless
your environment sets one, and on macOS the checks run at a lower priority, so a run leaves the
machine usable. Pass `-j` for more. In CI, `ahto check plan` with `GITHUB_OUTPUT` set writes
the misses and the caches they need there, so a job can skip setting up what nothing uses.
`ahto check mtime` sets each tracked file's time to its last commit, so Go's test cache
keeps its results on a fresh clone (not exercised for this page).

This repository's own checks are in `ci/checks.json` and are what `mise run check` and the CI
workflow run.

## Run the tests a change reaches

```sh
ahto check affected -n      # print the test commands, run nothing
ahto check affected         # run them
```

`ahto check affected` reads the change against the merge base with `--base` (default
`origin/HEAD`, else `main`, else `master`): committed, staged and unstaged edits, and untracked
files. It asks `relevant_tests` (see [querying](querying.md)) at that merge base which tests
reach the change, and runs them with the same cleaned environment as a check: one `go test`
per package, in the module that holds it, with `-run` naming the tests, and one `pytest` with
the test ids. A package with a whole-package answer runs whole, and so does a changed test
file, since the lake read the merge base and does not know its new tests. A test file the
change deleted is reported and skipped. `-j N` sets how many commands run at once (same default
and sharing as `ahto check run`); `-n` prints them. `relevant_tests` also gives `cargo test` and `npx` commands for Rust and JS or TS tests. The command names its crate (`--manifest-path`) or package (`cd <package> &&`); `check affected` runs each in that folder: one `cargo test` per crate and test target, with the test names after `--`, and one `npx --no-install` job per package and runner with its test files (it never downloads a package). `relevant_tests` also gives `gradle`, `mvn`, `dotnet test` and `ctest` commands for Java or Kotlin, C# and C or C++ tests; `check affected` does not run those: it lists each as a note with its command.

### Exit codes, and what a CI does with them

It is a success only when it knows the change is tested.

| Exit | Meaning | What a CI does |
|---|---|---|
| 0 | the change is docs only, or every changed file is covered by a test that ran and passed | nothing more |
| 1 | a test failed, or the command could not work (no lake, the merge base not in it) | fail |
| 3 | not sure: it prints `not sure: <reason>; run the whole suite`, after it has run the tests it could | run the whole suite |

```sh
ahto check affected; code=$?
if [ "$code" -eq 3 ]; then go test ./...   # your whole suite
else exit "$code"
fi
```

It answers 3 when a changed file that is not docs has no test known to reach it (one that was
removed or has no parsed language counts too), when `relevant_tests` named a test it cannot run
(a gradle, mvn, dotnet or ctest line, a test with no command, a test file that is gone), or when
the change is too big or has a path it cannot send. A file is covered when a test it runs calls
or uses something in it, or is that test file; the other tests of a changed directory run too but
cover nothing, and neither does a Go benchmark, which `go test` does not run. It also answers 3
when a job passes without running a test: `go test` printed `[no test files]` or
`[no tests to run]` for a package, or `cargo test` printed `running 0 tests` for every target.
`--dry-run` says the same and exits the same, except for what only a run can know: a failed test,
or a command that runs no test.

Exit 0 is not a proof. Coverage is per file, not per function, and the lake reads calls and
references only: a test that reaches the code through a fixture, a framework or a value's method
may be left out while another test covers the file. Run the whole suite before a release.

Limits:

- The lake must hold the merge base; run `ahto crawl` if it does not. A lake with several
  repositories needs `--repo`.
- A diff with more ranges than `impact` reads is sent as its changed paths instead. A change
  of more files than that, or one that reaches as many tests as a built-in answers at most,
  is refused with exit 3: run the whole suite.
- Nothing is cached: `ahto check run` is the command that skips what already passed.

## Changes from outside

`gate-files` holds a pull request whose head is in another repository, or with a commit whose author is not a code owner of
`/.github/`, Dependabot's too, whatever files it changes. Like a changed gate file it waits for a code owner's comment
`gate: yes <the full head commit>`; a new commit needs a new one (RFC 0075).

### The card: `ahto check outside <number>`

It reads one pull request of ahto's repository as data through GitHub's API, keeps it in memory, and prints a card: the full
head commit, the commit of `main` the rules come from, one level and, for each sign, its rule, path and line. Nothing of the
change is run, built, checked out or written to disk. Run it signed in to GitHub: without a login it
cannot see whether runs of the change wait for approval, and the card is never `clear`.

```sh
git fetch origin main      # the checkout must hold main's commit as GitHub names it now
ahto check outside 123
```

| Level | Exit | Meaning |
|---|---|---|
| `clear` | 0 | no rule found a sign. It is not a proof that the change is harmless, and it says nothing about lines that were removed or moved |
| `look closer` | 3 | a sign, or the command could not tell (the card says why) |
| `stop` | 4 | a sign that asks for a person before anything runs, or a change past a limit of size |

The rules are `src/outside/rules`, built into a WASM function that is given no grant. The command reads the rules and the
list of check files from `main`'s own commit and builds them with Go into a temporary folder, with a build environment of
its own, so the checkout's files, `GOFLAGS`, `GOWORK` and `go env` do not change the card. It needs Go and a checkout of
ahto; without either, or when the build fails, the answer is "cannot tell", never `clear`. It is not in the released
checks and no CI job runs it. `--local-rules` builds the rules from the checkout instead, for work on the rules; the card
says so on its first line.

The card never prints the change's own words: no title, branch, account name or file text. A path is printed only when
`main` has it; any other file is shown as its folder on `main`, its number, its length and a known ending.

It judges what a change touches and what its new lines name. It does not judge what the changed code does: that stays with
the person who reads it.

A change of more than 200 files, a text of more than 1 MiB, or more than 8 MiB of old and new text together is a `stop` by
itself, with the sign `text-over-limit`: the author chose the size, and what is past a limit is not read. The card cannot
tell (`look closer`, or higher by its signs) when the reason is not the author's: GitHub does not give the list, a tree or a
text whole, the list does not match the commit, a head or target branch moves while it reads, the checkout lacks the commit,
or the rules module fails or runs out of time. What it could not read does not lower the level: the paths and modes of every
file GitHub lists (at most 3,000) are still judged, and so are the texts that fit.

## Pull request text

`.github/workflows/pr-body.yml` runs `scripts/pr-text.sh` on the text of every pull request
that is not a draft and not a bot's. It is not a cached check: a pull request's text is not a
git input, so it stays out of `ci/checks.json` and runs on every edit. A pull
request that changes the script or the workflow is held by `gate-files`. It goes red when:

- a `## Proof`, `## Not proven live` or `## Follow-ups` heading is missing;
- a point under Follow-ups is neither "None" nor ends with where the work is kept and who has
  it: a task id or an issue, and `ahto-<lane>`, `@login` or "the owner";
- a mermaid block is never closed, starts with an unknown word, or a sequence diagram has a
  semicolon or a `<tag>` in a message, a note or a label;
- the text has a `Diagram:` line and does not show an SVG the pull request adds or changes in
  `atlas/artifacts/diagrams/`. The run prints the line to paste.

```sh
gh pr view 123 --json body --jq .body >/tmp/text.md
BODY="$(cat /tmp/text.md)" scripts/pr-text.sh
```

It does not look up the task, so it cannot tell whether the task exists or is assigned.

### Filing follow-ups (designed, not built)

Not built. RFC 0046, "Update 2026-12-17", designs `ahto check follow-ups --file`, which would
make a task and an issue for a point that has none and write the link back into the text
(#1758, #1759). It needs `tasks.issues.repos` and `tasks.issues.follow_ups: true`.

## A Go build cache

`ahto cas gocacheprog` serves Go's build cache from the store, so a second build of the same code
fetches its results instead of compiling them:

```sh
export GOCACHEPROG="ahto cas gocacheprog --dir $HOME/.cache/ahto-cas"
go build ./...
```

Measured on a tiny module on one machine: the first build had 0 hits and 57 misses; a second
build with `go build -a` (which ignores Go's own cache) had 28 hits and 1 miss. `--stats FILE`
writes these counters as JSON when it ends. `--max-bytes` (default 20 GiB, a starting value that
was not measured) removes the least recently used blobs above it. Logs go to stderr, since stdout
carries Go's protocol.

The store is on one machine. Fetching a blob from a peer is not built and the design
([RFC 0013](../atlas/rfc/0013-one-content-addressed-store-and-peer-fetch.md)) is still proposed.
