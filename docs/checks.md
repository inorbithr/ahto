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

## Pull request follow-ups (designed, not built)

Not built yet. The design is RFC 0046, "Update 2026-12-17", and the work is tracked in #1757,
#1758 and #1759. This section says what `ahto check` will do, so that the page and the code
agree when it lands.

A pull request body has a `## Follow-ups` section. A study of 150 pull requests merged
2026-12-03 to 2026-12-17 found 232 bullets there and only 22 that link an issue or a pull
request; the other 210 lived only as text. The check will close that gap in two steps.

```sh
ahto check follow-ups --pr 123            # lint: print each item and whether it is linked
ahto check follow-ups --pr 123 --file     # file the unlinked items (needs the setting below)
```

- **Lint.** Each item is linked (`#n`, `owner/repo#n` or a GitHub issue or pull request URL), or
  the section reads "None". CI runs it on the body (`.github/workflows/pr-body.yml`) and fails on
  an unlinked item, for pull requests opened after the gate merges (an earlier `created_at` is
  skipped) and after the v0.2.5 tag. The gate is always on in this repository; only filing is
  behind a setting (the choice is in RFC 0046, F2b). It is not a cached check: a pull request body is not a git input, so it
  stays out of `ci/checks.json` and runs every time.
- **File.** For each unlinked item, ahto makes a follow-up task under the pull request's task
  (it makes that task once if there is none), files the issue through the task's forge link
  (RFC 0046, `--issue create`), and writes the issue link back into the item in the body. A
  second run changes nothing. It runs on demand, when the pull request leaves draft and before
  the merge ask, never on a push, and it refuses a draft.
- **Switched on.** Filing needs the repository in `tasks.issues.repos` and
  `tasks.issues.follow_ups: true` (default false). Without both, the command only lints.
- **Host steps.** An item that starts with `[host]` gets the label `host-step` on its task and
  issue; an item that holds an address or a home path is not filed until its text is neutral.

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
