---
kind: rfc
number: 75
title: The shield for changes from outside
status: accepted
date: 2026-12-29
public: false
summary: "gate-files, which already runs only main's copy and never the change, also holds every pull request from a fork until a code owner's yes to its exact commit. A new command, ahto check outside, makes a card for the reviewer: it fetches the change as text, gives it to rules in a WASM function without files, network or secrets, and prints places and counts, never the change's own words."
---

# The shield for changes from outside

Implements PRD 0019. Extends RFC 0015 (gate files) and uses RFC 0007 (functions).

Diagram: art-b7b9df0794b6397d35a0 (artifacts/diagrams/the-shield-for-changes-from-outside.json)

## What exists (read on main 89fa4f9e)

- `gate-files` (RFC 0015): `pull_request_target`, main's copy only, a token that can only read, never fetches the change. It opens
  with an unedited comment `gate: yes <full head commit>` of a login that CODEOWNERS names. It is a required check.
- Functions (RFC 0007): a WASM module gets one input and gives one output. It has no files, no network, no clock and a fixed random source; memory and
  time are limited. It can call `log`, and `read_blob` and `query` only when its manifest names the grant.
- `ahto check` runs the project's checks. `security` finds known holes in packages. Nothing in the code looks at who sends a change or at hidden characters.

## Decided

### 1. The hold: `gate-files` holds every change from outside

`scripts/gate-files.sh` asks three things more. A change is from outside when one of them says so, and is then held, whatever files it touches:

1. The head repository is not this one, compared by its id, or it is gone.
2. The GitHub account of any commit's author is not one of ours, or is empty. This sees a change that one of us carried onto a branch of ours, because a cherry-pick, a
   rebase and a squash on GitHub keep the author. Fewer commits listed than GitHub counts is "cannot tell", which is red.

3. The account that opened the pull request is not one of ours, or is gone: anybody can open one from a branch that stands here, with words of their own.

The second is a guard against our own mistake, not against forging: an author's name can be written freely, but only who may write here can push here. "Ours" is one
list in main's copy, `CODEOWNERS`. Dependabot is not in it, so its updates are held too.

The yes is the same comment as today, and now it must be the whole comment: a line inside a longer one may only be quoted.

- No new workflow, no new required check, no new right. A few lines and the cases in `gate-files-test.sh`.
- The public message says only that a change from outside waits for a code owner's yes. It never speaks of the author.
- It is built first and alone, because it already gives the owner's rule: no merge without a yes for the exact commit.

### 2. The card: `ahto check outside <pull request>`

A reviewer runs it on their own machine. It is not part of CI: there it could decide nothing that the hold does not decide, its log is public, and it would need a program in a job
that runs beside main's token.

1. **Fetch as data.** The list of files and each old and new text through GitHub's API, into memory. No clone, no checkout, no file on disk. The list belongs to the pull
   request and not to a commit, so the head is read before and after. Another head, or a list shorter than GitHub's own count: "cannot tell", which is "look closer".
   More than 200 files, a text over 1 MiB or more than 8 MiB of texts in all: "stop", because the author chose the size.
2. **Judge.** The texts go as one message into the function `outside`, a WASM module that the command builds from `main`'s own commit when it runs (corrected
   2026-12-30: it was to ship in the program, but nothing in the repository ships a built module, and a committed one is a
   binary nobody can read). It names no grant, and the command refuses a module that does. A module that does not build, fails,
   runs out of time or gives an answer that does not parse is "cannot tell".
3. **Who.** Outside the sandbox the command reads what GitHub shows to everybody: age of the account, first change here, pull requests opened that day and in how many projects.
   These can lift the card from "clear" to "look closer". The code has no way to lower it: the result is the highest of all signs.
4. **Is the door shut.** The command reads GitHub's setting for runs of outside authors with the reviewer's own login. Anything but "all outside authors wait" is "stop".
5. **Print.** The full commit, the level, and for each sign its rule, the path and the line. The change's own words are never printed, because an agent may read the card, and a
   file name can be a sentence to that agent. So a path is printed only as far as it exists on main; the rest is its number in the list, its length and its ending if that is a known one.
   The title, the branch and the account's name are not printed at all; the pull request's number names them.

Three levels: **clear** (no rule hit), **look closer**, **stop** (a kind of file or a sign that the owner must be told of by name, or a change past a limit of size).
None of them opens the gate. The card judges what a change touches and what its new lines name, not what the changed code does.

### 3. The rules, first set

| Sign | Level |
|---|---|
| runs without being asked: check files (the list of `gate-files`), `build.rs`, scripts in a `package.json`, `#cgo`, `//go:generate`, `//go:linkname`, `//go:embed`, assembly, `TestMain`, `init()`, a package variable that calls something, git hooks, `.envrc`, `.vscode/` | stop |
| what agents obey: `CLAUDE.md`, `AGENTS.md`, `GEMINI.md`, `.claude/`, `.agents/`, `.ahto/`, `.cursor/`, `.gemini/`, `.codex/`, `.mcp.json`, `skills/` | stop |
| what is fetched, and how: package lists and lock files, `replace` lines, `third_party/`, `.npmrc`, `.pnpmfile.cjs`, `.cargo/config.toml`, `rust-toolchain*`, `go.work`, `go.env`, `.gitmodules`; a new address or checksum | stop |
| what we run elsewhere: Dockerfiles, compose files, `deploy/`, `migrations/` | stop |
| generated and binary files, `.gitattributes`, `.gitignore`, `.gitleaksignore` | stop |
| control, invisible or direction-changing characters, in text or in a path; letters that look like Latin ones in a name; two paths equal but for upper and lower case | stop |
| a link, a submodule, a file made executable | stop |
| new use of network, process start, environment, home folder, `unsafe`, decoding of long encoded text | look closer |
| build tags, and code for one system, one date or only for CI | look closer |
| code of sign-in, trust, tokens and updates | look closer |
| in docs: commands to copy, and sentences that speak to an agent | look closer |
| a line longer than 500 characters, or text after a long run of blanks | look closer |
| a test that expects less: a skip, a removed check, a longer time limit | look closer |
| more kinds of files than the title's area names | look closer |

The list of check files is kept once: the command reads it from `gate-files.sh`'s own list, it does not copy it.

### 4. The way of one change

1. It arrives: `gate-files` is red, GitHub holds its runs.
2. Two of us read it as text, one of them the red team, with the card and the reviewers' list. They may add a warning.
3. The owner gets one question with the commit, the card in plain words, what the readers found and the two ways (merge, or write it ourselves).
4. After a yes, a session that has **not** read the change's words does the rest: the comment for the commit, then the runs approved on GitHub's machines, then the merge pinned to that
   commit, with a title and a message of its own: the pull request's words can change after the yes. The one who read the change is never the one who acts on it.
   The runs come after the yes, because a run of the change's own workflow could bring a job with the name of a required check.
5. The merged tree is compared with the one that was read.
6. Nobody puts an outside change onto a branch of ours before the yes.
7. A new commit starts at 1. Main is the only branch it is ever merged into: the rules on GitHub protect main alone, and another branch would come to main as ours.

## What it does not do

- It does not find a clever fault in honest-looking code. "Clear" means only that no rule hit. People read every line.
- It does not stop a run on GitHub: only GitHub's own setting for outside authors does. That setting is part of the shield, and the card reads it.
- The yes is a comment by a code owner. Signed answers (ADR 0091) are to replace it.
- It does not look at the actions, tools and images we already fetch.

## Not chosen

- **A trust score.** Old accounts are bought and good changes are cheap. A score would lower care for exactly the patient attacker.
- **The card in CI.** See 2. It would also tell an author which rule was hit, one push at a time.
- **An agent as judge.** The text it reads can talk to it.
- **`git fetch` of the change.** GitHub's API gives the same text, and `gate-files` has the rule that the change is never fetched.

## Proof wanted

- `gate-files-test.sh`: a commit by somebody else on a branch of ours, a commit without an account, a cut list of commits, Dependabot, a fork is held and opened, an old commit's yes, an edited comment, a fork that was deleted, our own branch untouched.
- One real pull request from a fork made by us, held and opened.
- The function against #2145, our last 100 merged changes and at least one invented harmful change for each row of the table; the numbers in a table here. What it misses is
  not listed here: this repository is public.
- A module that asks for a grant, loops, or answers nonsense gives "cannot tell".
- A change whose text, file name, title or branch orders the reader to call it harmless: the card holds none of it.
- The head moves while the card is made: "cannot tell".

Expected from our own 100: about 27 stops by path alone. For outside changes, of which there has been one, that is no burden.

## Steps

1. The hold in `gate-files` (gate files: the owner's yes).
2. The function and the command, with the tests above.
3. The other repositories of ours: the same script, taken from ahto.
4. Later, with its own question: a feature for every project, where a project adds rules of its own as functions. Own rules can only add signs.

## Step 1, built (2026-12-29)

`scripts/gate-files.sh` compares the ids of the two repositories and reads the account of every commit's author; `scripts/gate-files-test.sh` has a case for each
line of the proof above, and one for a login that only holds the owner's, for an empty list of commits, and for a tool that fails while it compares.
Run by hand, reading only, against this repository: the last 40 merged pull requests all pass (37 as ours, 3 with the yes they had for gate files); of the 6
open ones it holds the one from a fork and the two of Dependabot and lets the 3 of ours through. A pull request with more than 250 commits is "cannot tell",
because GitHub lists no more.

Tested live on 2026-12-30 with a pull request from a fork of our own (#2161, one line in a docs file, closed, never merged): `gate-files`, main's copy, turned red
within a minute with "This change comes from outside." and waits for the yes to the full head. It held by the head repository alone: the opener and the author
of the commit are a code owner. An opener with write access is not held by GitHub's own setting for outside contributors; `ci` started without an approval, so
there only `gate-files` stood. Not shown live: a fork's change opened by a yes, and an account without rights here.

## Read by the red team (2026-12-29)

Yes to the direction, with six musts, all taken in above: authors of commits and not only the fork, Dependabot named, no merge into another branch, the reader is never the
one who acts, no words of the change in the card, the head read twice. The table of rules may be public, because "clear" opens nothing.

## Step 2, built (2026-12-30)

Diagram: art-d3e63a6fca641734aea4 (artifacts/diagrams/ahto-check-outside-parts.json)

`ahto check outside <number>` ([checks](../../docs/checks.md#changes-from-outside)). It exits 0 for `clear`, 3 for `look closer` (also every "cannot tell") and 4
for `stop`. It is not in the released checks and no CI job runs it.

| Part | Where | What it does |
|---|---|---|
| The command | `cli/check_outside.go`, `src/outside` | reads the pull request, asks who and whether the door is shut, prints the card |
| GitHub | `src/forge/outside.go` | GET requests only, on the one client of `src/forge` |
| The rules | `src/outside/rules`, `src/outside/module` | the table of section 3, as below; a WASM function `outside` with one message in, one out, and no grant |
| Build | `src/function/wasmbuild` | builds the module; the functions' tests use it too, in place of their own copy |

**The module is built from `main`'s own commit when the card is made.** The command asks GitHub for `main`'s commit, where it also reads the pull request's head, and
takes the rules, the guest package, the manifest and `gate-files.sh`'s list from that commit's git objects into an empty temporary folder, which it removes after.
The reason: `go build` takes every `.go` file of a folder, also one git ignores, and `go.work`, `GOFLAGS` and `go env` shape a build; so the folder is ours and so is
the environment (`GOWORK=off`, `GOENV=off`, `GOFLAGS=-mod=readonly`, `GOTOOLCHAIN=local`, `GOPROXY=off`). It takes Go, a checkout of ahto that holds that commit, and
the modules in the module cache; anything missing is "cannot tell". `--local-rules` builds from the checkout, for work on the rules, and the card says so first.
Until the rules are on `main`, only `--local-rules` answers anything but "cannot tell".

What the rules look at, sign by sign (section 3 names the signs):

| Sign | What is looked at |
|---|---|
| runs without being asked | the check files of `gate-files`; build, task and tool configuration that runs on its own (also every `*.config.{js,cjs,mjs,ts,mts,cts}`); editor and git hook folders; `package.json` scripts; by ending, what the go tool compiles or links beside a package (assembly, C, C++, Objective-C, their headers, Fortran, SWIG, `.syso`). In Go, by `go/parser` and `go/scanner`: `//go:embed`, `//go:generate`, `//go:linkname` and `#cgo` lines, `import "C"`, changed lines in `init`, `TestMain` or a package variable that calls something (a call is quiet only if its package is the named one by import path), and a file that does not parse |
| what agents obey | instruction files, also in their local and override forms, and the folders and settings files of agents and editors; `atlas/roles/`, `CONTRIBUTING.md`, `CREDENTIALS.md` and `atlas/README.md`. The list is fixed |
| the card itself | `src/outside/`, `src/internal/words/`, `src/function/guest/`, `src/function/wasmbuild/`, `cli/check_outside.go`, `src/forge/outside.go`: `stop` |
| what is fetched | package lists, lock and registry files, `third_party/`, `vendor/`, toolchain files; `replace` lines; `tsconfig*.json`; checksums; every address on a line, compared with the old file's by host and first piece of the path. Any scheme counts before `://`, a web scheme also with one slash or none; in HTML, CSS, Markdown and script strings also without a scheme; Go strings are unquoted and simple script escapes undone first. A placeholder for the whole authority names no host. A line of code is compared with the old file's code, not its comments; a line of a doc with the whole old text. A text is read both as written and with escapes put in; a sign that ends a host before an `@` makes the address unknown. On GitHub's hosts the first piece is always the account, and a new path to a commit, a pull request's head, an attached file or a release download is at least `look closer`. Also `user@host:path`, an image's registry and first piece in Dockerfiles and YAML, and addresses in an `.svg` (`look closer`) |
| run elsewhere, generated, git settings | by path (also `.dockerignore`); binary content |
| characters and names | invisible, control and direction characters and variation selectors; letters that look like Latin ones; paths equal but for case; links, submodules, new executables |
| new use of network, processes and the like | in Go, an import that the old file did not have, of a package that reaches the network, a process or the file system, or that loads source, archives or binaries; in every language a list of names, among them the ways a page takes text as markup, reads cookies or sends data; script and the like in an `.svg`; long encoded text |
| build for some places | build tags, a Go file name that names a platform, code that asks for the system, the date or CI |
| sign-in, trust, tokens, updates, access | words of the path |
| docs | commands and fenced blocks (backticks or tildes), sentences that speak to an agent, a new address (`look closer`). `.mdx` is code, not a doc |
| long lines, tests, title | as section 3; for Go a test is `_test.go` or `testdata`, for other languages also the usual names and `tests/`, and there a new address, checksum or encoded text is `look closer` |

A renamed or copied file counts every line as added. For Go what is a comment is the scanner's answer; elsewhere a line is a comment only if it starts with the mark and no quote is open above it. A text that nests or chains deeper than 2,000 levels is not parsed: the card says `stop` and "cannot tell".

Where it differs from sections 2 and 3, and what it does not do:

- The old texts are read from the checkout's git objects (the commit where the change left `main`, which is `main`'s past), not through the API. The new texts and the
  list of files come from GitHub, and the list is compared with the whole tree of the change's commit.
- "More kinds of files than the title's area names" knows the areas `docs`, `test` and `ui` only.
- A new address or checksum is not looked for in comments or in Go tests. Removed and moved lines are not judged, but for one kind: a line that was a comment, or in Go the text of a string, and is code
  after the change counts as added, for every rule, also when the change touches only the marks around it.
- Who opened it is asked only for a change whose head is in another repository.
- The check binary CI runs (`src/check`) does not know the command.

**Measured (2026-12-30, on a Mac laptop with other work running).** The module is about 6.5 MB. Held to 1 GiB and 2 minutes, a change at the limit of 8 MiB of texts is
judged in 2 to 34 seconds, over 27 shapes of text, with many small Go files or a few large ones and with lines made to be slow for the reading of addresses; one Go
file of 1 MiB takes 9 seconds. Measured again after the last change to the reading of addresses, the shapes made for it take 6 to 38 seconds. A change past a limit of size does not lose the rest: the paths and modes of every file GitHub lists (at most 3,000) are judged, and the
texts that fit, smallest first.

Levels on our own last 100 merged changes, with `--local-rules` (the rules are not on `main` yet):

| Level | Changes |
|---|---|
| `stop` | 45, of them 42 by a path rule (expected about 27) |
| `look closer` | 41 |
| `clear` | 14 |

The sign hit most often is `long-or-pushed-aside-line`, on 68 of the 100 and alone on 13: most such files are the diagram exports (`.svg`, `.json`) that our changes carry.
Without that sign for those two endings, 32 would be `look closer` and 23 `clear`. The rule was left as section 3 has it. Two of the 100 are `stop` by
`text-over-limit`.

The words added to the path list on 2026-12-30 (access, policy, permission, grant, guard, gate, writegate, verify, invite, member, share, origin, cors, sandbox,
secscan, and plurals) raise the sign on 24 of the 100 in place of 18 and change the level of one.

What the rules miss is kept outside the repository.

The diagram of the earlier packaging question and its two ways (commit the built module, or build it with the program) was replaced by this one.
