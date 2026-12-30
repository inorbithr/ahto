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
   request and not to a commit, so the head is read before and after. Another head, more than 200 files, a text over 1 MiB, or a list shorter than GitHub's own count:
   "cannot tell", which is "look closer".
2. **Judge.** The texts go as one message into the function `outside`, a WASM module that ships in the program. It names no grant, and the command refuses a module
   that does. A module that fails, runs out of time or gives an answer that does not parse is "cannot tell".
3. **Who.** Outside the sandbox the command reads what GitHub shows to everybody: age of the account, first change here, pull requests opened that day and in how many projects.
   These can lift the card from "clear" to "look closer". The code has no way to lower it: the result is the highest of all signs.
4. **Is the door shut.** The command reads GitHub's setting for runs of outside authors with the reviewer's own login. Anything but "all outside authors wait" is "stop".
5. **Print.** The full commit, the level, and for each sign its rule, the path and the line. The change's own words are never printed, because an agent may read the card, and a
   file name can be a sentence to that agent. So a path is printed only as far as it exists on main; the rest is its number in the list, its length and its ending if that is a known one.
   The title, the branch and the account's name are not printed at all; the pull request's number names them.

Three levels: **clear** (no rule hit), **look closer**, **stop** (a kind of file or a sign that the owner must be told of by name). None of them opens the gate.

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
because GitHub lists no more. Not shown yet: a real pull request from a fork that is held and then opened.

## Read by the red team (2026-12-29)

Yes to the direction, with six musts, all taken in above: authors of commits and not only the fork, Dependabot named, no merge into another branch, the reader is never the
one who acts, no words of the change in the card, the head read twice. The table of rules may be public, because "clear" opens nothing.
