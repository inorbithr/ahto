---
kind: rfc
number: 23
title: Workspace in as a Git bundle, out as a checked patch
status: accepted
date: 2026-11-30
public: false
summary: "A run's files reach the peer that runs the agent as a Git bundle of one commit, never as the working folder, so untracked files, .env files and other local secrets stay on the user's machine. The run's changes come back as a binary-safe Git patch against that commit. The user's machine applies it only when HEAD is still that commit and the tracked files are clean, builds the result in a throwaway index first, refuses any path outside the repository, into .git, a submodule, a symbolic link that leads out, or a change to .gitattributes, .gitmodules or .lfsconfig, and stages the result without committing it. Package src/workspace; local and in process, no network."
---

## Design

### In: a bundle of one commit

`Bundle` writes a Git bundle of one commit and its whole history. It reads objects only:
the working tree, the index, untracked and ignored files never go into it, whatever state
they are in. A `.env` file that was never committed cannot leave the machine this way.

`git bundle create` needs a ref; it refuses a bare commit id. `Bundle` does not add a ref to
the user's repository. It makes a throwaway bare repository whose `objects/info/alternates`
points at the user's objects, sets `refs/heads/workspace` there and bundles that ref. git
writes the bundle through a lock file, so a reader never sees half of it.

`Unpack` takes the bundle into an empty folder on the peer:

1. It reads the bundle's header itself: v2 or v3, only the `@object-format` capability, no
   prerequisites and exactly one ref.
2. It runs `git init` with the bundle's object format and `git bundle verify`.
3. It streams the pack that follows the header into `git index-pack --stdin --strict`, which
   checks every object. `git bundle verify` alone does not: it reads the header and passes a
   truncated bundle.
4. It sets `refs/ahto/base` (`BaseRef`) on the commit, so the base stays in the folder's
   repository whatever the run does to HEAD and branches, and checks the commit out
   detached.

`git fetch` from the bundle is not used: the git runner's protocol allow list leaves out
`file` for local work, and index-pack needs no transport at all.

When `Unpack` fails, the folder is left empty. A folder that holds anything is refused
before anything is written.

### Out: a patch against the base

`Patch` returns everything the run changed in its folder against the base commit:

- It stages the folder in a throwaway index (`GIT_INDEX_FILE`), never the folder's own.
- The throwaway index starts at the base (`read-tree base`), then `add -A`. Starting at the
  base keeps a file the base tracks although `.gitignore` names it: it is not seen as
  deleted.
- `git diff --cached --binary --full-index` against the base, with fixed options: three
  lines of context, renames found, `a/` and `b/` prefixes, paths from the top, no colour, no
  external diff, no text conversion. The folder's config cannot change the patch.
- git writes the patch to a file, so a patch over the cap is seen by its size before it is
  read. The cap is 64 MiB by default (`DefaultMaxPatch`); `New` takes another.

The patch holds edits, new files (tracked or not), deletions, renames, binary contents, mode
changes, symbolic links, and commits made in the folder since the base. Files `.gitignore`
ignores are not in it. An empty patch means nothing changed.

### Apply: staged in the working tree, not a new branch

`Apply` puts the patch on the user's repository. It changes the working tree and the index,
and does not commit. The user reviews the result with `git diff --cached`, commits it, or
drops it with `git reset --hard`.

A new branch was the other choice. It was not taken because:

- A branch needs a commit, and a commit needs an author, a message and a date that ahto would
  make up for the user.
- A staged result is the smallest change: nothing is added to the history or the ref list.
- The user is on the base commit already, which `Apply` requires, so the result appears where
  the run started.

`Apply` refuses, and changes nothing, when:

- the patch is over the cap (`ErrPatchTooLarge`);
- HEAD is not the base (`ErrHeadMoved`);
- a tracked file has changes, staged or not (`ErrDirty`); untracked files are allowed;
- the patch does not apply to the base (`ErrDoesNotApply`);
- the result is unsafe (`ErrUnsafe`, below);
- the result would overwrite an untracked file (`ErrDoesNotApply`).

It works in four steps, so nothing is ever half applied:

1. `git apply --cached` to a throwaway index at the base. The working tree and the real
   index are not touched. A patch that does not apply stops here.
2. `git write-tree` of that index gives the result tree.
3. The result tree is checked against the base tree, path by path (below).
4. `git read-tree -m -u base result` checks the result out over the base. It checks every
   file before it writes one and refuses to overwrite an untracked file, so it either
   writes everything or nothing.

### The patch is untrusted

The patch comes from the peer that ran an agent, so `Apply` treats it as hostile. Two layers
refuse a bad path:

- `git apply` itself refuses a path with a `..` part, a `.git` part in any case, and a name
  that does not match its `diff --git` line.
- `Apply` then checks the tree that came out, so it does not depend on what one git version
  takes. For every path the patch changed, added or deleted, it refuses:
  - an empty path, a leading `/`, a backslash or a NUL;
  - an empty, `.` or `..` part;
  - a `.git` part in any spelling a file system takes for it: any case, trailing dots or
    spaces, a stream after a colon, and the short name `git~1`;
  - a `.gitattributes`, `.gitmodules` or `.lfsconfig` part, at any depth, added, changed,
    deleted or renamed, in the same spellings and the Windows short names (see "Fix:
    settings files");
  - a mode other than a file (100644), an executable (100755) or a symbolic link (120000).
    A submodule (160000) is refused.

A symbolic link is followed, not read as text. `path.Clean` is not enough: with `d/s -> ../e`,
the link `x -> d/s/../..` cleans to `.`, but followed it climbs out of the repository.
`Apply` resolves every link of the result tree through the tree's other links, up to 40
hops, and refuses a link that:

- is absolute, empty, or holds a backslash, a colon or a NUL;
- climbs above the top of the repository;
- passes through a `.git` part;
- loops.

It resolves twice: with names as they are, and with names folded to lower case, because a
file system that ignores case follows a link whatever case its target spells.

A link the base already had that leads out is the user's own and is let be, unless the patch
changes it or makes it lead out where it did not before.

A path through a symbolic link in the user's working tree that git does not track (an
untracked `out -> /somewhere`) is caught by `read-tree -u`: it sees an untracked file in the
way and refuses.

## Chunk 1 (2026-11-30)

### Asked (2026-11-30)

A small Go package that moves a run's workspace between the user's machine and the peer that
runs the agent. In: a Git bundle of one commit, never the working folder. Out: a binary-safe
patch against that commit, applied on the user's machine only after the base is checked.
Local and in process: no network, no VM, no run table. The API: `Bundle`, `Unpack` (verify,
refuse a non-empty folder, check out detached), `Patch` (throwaway `GIT_INDEX_FILE`, `add
-A`, `diff --binary --full-index`, a size cap) and `Apply` (refuse a moved HEAD or a patch that
does not apply cleanly, never leave a half-applied tree, choose working tree or new branch).
Treat the patch as untrusted: refuse `..`, absolute, `.git/` and symbolic links that lead out,
and prove it with tests. Run git only through `src/git`.

### Found (code read 2026-11-30)

- **No workspace code yet.** Nothing in `src` bundled, unpacked, diffed a working tree or
  applied a patch.
- **The git runner.** `git.Runner` runs every git command with ahto's environment
  (`childenv.Build`), safety config (no hooks, no fsmonitor, explicit bare repositories,
  `transfer.fsckObjects`) and a protocol allow list. It had no way to add one variable for
  one call, which a throwaway index needs (`GIT_INDEX_FILE`).
- **Protocols.** For local work the allow list leaves out `file`, so `git fetch` from a bundle
  path fails with "transport 'file' not allowed".
- **`git bundle create`** refuses a commit id or `rev^{commit}` ("Refusing to create empty
  bundle"); it needs a ref.
- **`git bundle verify`** checks the header only. A bundle with its last 30 bytes cut off
  passes it.
- **Atomic writes.** `src/internal/atomicfile` writes files atomically. The package does not
  need it: git writes the bundle through its own lock file, and every other file is in a
  private temporary folder.
- **Duplicates**, reported and not folded in this change:
  - Bounded output buffers: `tail` in `src/agent/process.go`, `logBuffer` in
    `src/function/host.go`, `limitedBuffer` in `src/git/runner.go`.
  - Atomic writes: `Store.writeFile` in `src/cas/cas.go` renames a temporary file without
    `atomicfile`; `src/p2p/members.go` already goes through `atomicfile.Write`.
  - git outside the runner: `src/check/check.go` and `src/check/run.go` run `git` with
    `exec.CommandContext` and the parent's environment, not through `git.Runner`.
    `src/git/gittest` builds its own fixed environment, for test fixtures only.

### Decided

1. **A bundle in, a patch out.** A bundle carries committed objects only, so local secrets
   cannot leak by accident; a patch carries only what changed and is checked before it lands.
2. **One runner, one new method.** `git.Runner.RunEnv` is `Run` with extra `NAME=value`
   pairs for one call. The workspace package never builds an environment of its own.
3. **Unpack parses the header and runs index-pack**, so it needs no transport and every
   object is checked.
4. **Apply stages, does not commit.** See "Apply: staged in the working tree, not a new
   branch".
5. **Check the result tree, not the patch text.** Parsing a patch is git's job; checking the
   tree it produced covers every way a patch can name a path.
6. **Follow symbolic links through the tree**, in exact and folded case.
7. **No atomicfile.** git's lock file covers the bundle; the other files are private and
   thrown away.

### Built (2026-11-30)

- `src/workspace`:
  - `doc.go`: the package.
  - `workspace.go`: `Workspace`, `New`, `DefaultMaxPatch`, the errors, and opening a
    repository by its top folder.
  - `bundle.go`: `Bundle`, `Unpack`, `BaseRef`, the header reader.
  - `patch.go`: `Patch`, `Apply`.
  - `check.go`: the path, mode and symbolic link checks.
- `src/git/runner.go`: `Runner.RunEnv`.

The API:

| Call | What it does |
|---|---|
| `New(r *git.Runner, maxPatch int64) *Workspace` | A workspace that runs git with `r` and caps a patch at `maxPatch` bytes (64 MiB when not positive). |
| `(*Workspace).Bundle(ctx, repoDir, rev, out string) (git.OID, error)` | Writes a bundle of the commit `rev` to the absolute path `out`; returns the commit. |
| `(*Workspace).Unpack(ctx, bundle, dir string) (git.OID, error)` | Checks the bundle and checks its commit out, detached, in the empty or absent folder `dir`; sets `BaseRef`. |
| `(*Workspace).Patch(ctx, dir string, base git.OID) ([]byte, error)` | Everything that changed in `dir` against `base`; empty when nothing did. |
| `(*Workspace).Apply(ctx, repoDir string, base git.OID, patch []byte) error` | Checks and stages the patch in `repoDir`, or refuses and changes nothing. |

Every folder is an absolute path to the top of a working tree.

### Tests (2026-11-30)

`src/workspace/workspace_test.go`, with real temporary repositories and the system git
(2.56.1 when written):

| Test | What it proves |
|---|---|
| `TestRoundTrip` (sha1 and sha256) | Bundle, unpack, then edit, add, delete, rename, binary rewrite, chmod +x, a new symbolic link, a commit in the run's folder and ignored build output; Patch and Apply give the user's repository the same files as the run's folder, staged, with HEAD unmoved. Ignored files are not in the patch. An untouched folder gives an empty patch. |
| `TestBundleLeavesTheFolderBehind` | An untracked `.env`, a dirty tracked file, a staged file and an untracked file are not in the unpacked folder or in any of its objects, and Bundle does not change the repository. |
| `TestPatchCap` | Patch and Apply refuse a patch over the cap; the repository is unchanged. |
| `TestUnpackRefuses` | A truncated, flipped, headerless or empty bundle, a bundle with two refs and one with prerequisites are refused with `ErrBadBundle` and leave the folder empty; a non-empty folder is refused with `ErrNotEmpty` and left as it was. |
| `TestApplyRefuses` | A moved HEAD, a dirty tracked file, a patch that conflicts with the base, an untracked file or symbolic link in the way, `../`, an absolute path, `.git/hooks` and `.GIT/hooks`, a submodule, and symbolic links up, absolute, into `.git`, out through another link and an existing link retargeted out: each refused with its error, the repository's HEAD, index, status and files unchanged, nothing written outside. |
| `TestCheckPath`, `TestResolve` | The path and link rules on their own, including the spellings git refuses first (`.git.`, `git~1`, backslashes, drive letters, folded case, loops). |
| `src/git/runner_test.go` `TestRunEnvAddsForOneCall` | `RunEnv` passes its variable to that call only. |

### Limits

- The patch is built and checked in memory up to the cap; a run that changes more than 64 MiB
  needs a larger cap or another way back.
- `Apply` needs HEAD on the base and clean tracked files. A user who moved on must go back to
  the base (or a worktree of it) to apply.
- A symbolic link target with a colon is refused, even where the file system would take it
  as a plain name.
- A path whose case differs only from an untracked file on a file system that ignores case is
  left to `read-tree`.
- Submodules are refused, not carried.
- Git LFS pointers travel as pointers; the LFS objects do not.
- File modes other than the executable bit, owners and timestamps are not carried, as in git.
- The package is local. Moving the bundle and the patch between machines, and the run itself,
  are not in this chunk.
- The tests need symbolic links and POSIX modes and skip on Windows; the package builds there.

## Fix: settings files (2026-11-30)

### Asked (2026-11-30)

`Apply` let a patch add or change `.gitattributes`. A `.gitattributes` file can route any
file to a filter or diff driver the user configured (an LFS smudge, a decryption filter, any
`filter.<name>.smudge` command), and `read-tree -m -u` runs that driver on the patch's
content when it checks the result out. `.gitmodules` and `.lfsconfig` change how git and Git
LFS behave in the same way. Refuse, with `ErrUnsafe` and the path in the error, any patch that
adds, changes, deletes or renames `.gitattributes` at any depth, `.gitmodules`, `.lfsconfig`
or anything under `.git/`, in the one path check `Apply` already has. Say what keeps
`.git/info/attributes` out of reach, and decide whether the checkout should run with filters
off.

### Found (code, local git 2.56.1 and git docs read 2026-11-30)

- **The hole is real.** With `filter.x.smudge` in the repository's `.git/config` set to a
  command that writes a marker file, a patch that adds `* filter=x` as `.gitattributes`, as
  `sub/deep/.gitattributes`, as a change to an existing one, or by renaming a file to
  `.gitattributes`, made `Apply` return nil and the marker appear. Deletes and renames away
  went through too. `TestApplyRefusesGitSettings` failed in all 15 cases before the fix.
- **Why checkout runs it.** "During checkout process, `.gitattributes` in the index is used
  and then the file in the working tree is used as a fall-back" (gitattributes(5), git-scm.com,
  page for 2.56.0, read 2026-11-30). `read-tree -m -u` loads the result into the index first,
  so the patch's own `.gitattributes` decides which driver each written file goes through.
- **Which drivers ahto's git sees.** `git.Runner` sets `GIT_CONFIG_NOSYSTEM=1`,
  `GIT_CONFIG_SYSTEM=/dev/null` and `GIT_CONFIG_GLOBAL=/dev/null` (`src/git/env.go`), so a
  driver in the user's `~/.gitconfig` (where `git lfs install` writes LFS) is not defined in
  `Apply`. A driver in the repository's own `.git/config` is: `git lfs install --local`,
  git-crypt and hand-made filters put theirs there. The hole needed nothing more.
- **Where attributes come from.** `$GIT_DIR/info/attributes` (highest), the `.gitattributes`
  files of the tree, then the per-user file (`core.attributesFile`, by default
  `$XDG_CONFIG_HOME/git/attributes` or `$HOME/.config/git/attributes`) and the system file
  `$(prefix)/etc/gitattributes` (gitattributes(5) and git-config(1), as above). The runner
  keeps `HOME`, so the per-user default path is still read; `core.attributesFile` itself is
  not, as the global config is dropped. `git var GIT_ATTR_SYSTEM` and `GIT_ATTR_GLOBAL`
  (git-var(1)) print the two paths; with `GIT_ATTR_NOSYSTEM=1` the first prints nothing.
- **`GIT_ATTR_NOSYSTEM`** is not in git(1) or gitattributes(5) on git-scm.com for 2.56.0
  (read 2026-11-30) nor in the 2.56.1 man pages, but the 2.56.1 binary reads it and it drops
  the system file only. `--attr-source=<tree-ish>` and `GIT_ATTR_SOURCE` read attributes from a
  tree instead of the working tree (git(1)); `attr.tree` does the same from config
  (git-config(1)). No variable or option turns off filter drivers as a whole: a driver is
  configured by name (`filter.<driver>.smudge`, `.clean`, `.process`), and "a missing filter
  driver definition in the config ... makes the filter a no-op passthru" unless
  `filter.<driver>.required` is set (gitattributes(5)).
- **`.git/` was already refused**, twice. `git apply` refuses a path with a `.git` part
  ("error: invalid path '.git/info/attributes'"), which `Apply` returns as `ErrDoesNotApply`
  before a tree exists; `checkPath` refuses a `.git` part with `ErrUnsafe` if one ever reaches
  the tree. `.git/info/attributes` cannot be written by a patch: it is not a tree path git
  takes, and `read-tree -u` only writes tree paths. A new case in `TestApplyRefuses` sends a
  patch for `.git/info/attributes` and proves the repository unchanged.
- **Windows spellings.** git refuses `.gitmodules` and `.gitattributes` in any case, with
  trailing dots or spaces, with a stream after a colon, as the short name of their first six
  letters with `~1` to `~4`, and as the hashed short names that start `gi7eba` and `gi7d29`
  (`is_ntfs_dotgitmodules`, `is_ntfs_dotgitattributes` in git's `path.c`). git defines no
  hashed name for `.lfsconfig`. Writing to a short name that an existing tracked file
  already has is also caught by `read-tree -u`, which sees an untracked file in the way.
- **Duplicates**, reported and not folded in this change: the tree mode strings (`"120000"`
  and others) are constants in `src/workspace/check.go` and `src/crawl/changes.go` and a map
  in `src/git/lstree.go`. The ones Chunk 1 lists (git run outside `git.Runner` in
  `src/check`, atomic writes in `src/cas/cas.go` and `src/p2p/members.go`) are still there.

### Decided

1. **Refuse by name in `checkPath`.** The check already visits every part of every path the
   patch added, changed or deleted (a rename is a delete and an add), so the three names join
   `.git` there. No second walk over the tree.
2. **Any depth for all three.** git reads `.gitattributes` at any depth; it reads
   `.gitmodules` and Git LFS reads `.lfsconfig` at the top only, but git's own fsck checks
   `.gitmodules` at any depth, and refusing a nested one costs a run nothing it needs. A
   part, not only the last one, is checked, so a folder named `.gitattributes` is refused too.
3. **The same spellings git refuses**, with one helper for the Windows name (`ntfsName`),
   which `isDotGit` now uses too and so also refuses `.git:x`.
4. **Filters stay on at checkout.** After the fix every attribute in effect when `Apply`
   checks out is one the user or the machine set: the base's `.gitattributes` (the patch
   cannot change it), `.git/info/attributes`, the per-user and the system file. That is what
   `git checkout` or `git pull` would run on the same paths. Turning filters off is not
   possible in general (they are per driver) and would be wrong: an LFS, encryption or line
   ending filter the user relies on would be skipped, and the working tree would hold bytes
   their own checkout never writes. `GIT_ATTR_NOSYSTEM=1` and `core.attributesFile=/dev/null`
   are not set: they drop files only the user or the administrator can write, not anything a
   patch reaches. `--attr-source=<base>` is not set either: once the patch cannot change a
   `.gitattributes`, the base and the result read the same attributes, and the option would
   also hide an untracked `.gitattributes` the user keeps in the working tree.

### Built (2026-11-30)

- `src/workspace/check.go`: `checkPath` refuses a `.gitattributes`, `.gitmodules` or
  `.lfsconfig` part with `ErrUnsafe` and the path (`workspace: the patch is unsafe: path
  "sub/.gitattributes" is .gitattributes, which sets how git or Git LFS treat the working
  tree`). New helpers
  `ntfsName`, `settingsFile` and `isHashedShort`, and the list `settingsFiles`. `isDotGit`
  goes through `ntfsName`.
- No API change. `Apply` refuses more patches with the error it already had.

### Tests (2026-11-30)

| Test | What it proves |
|---|---|
| `TestApplyRefusesGitSettings` | The repository configures `filter.x.smudge` to write a marker file. A real `Patch` that adds `* filter=x` as `.gitattributes` or `sub/deep/.gitattributes`, changes `.gitattributes` or `sub/.gitattributes`, deletes `.gitattributes`, renames a file to `.gitattributes` or `.gitattributes` away, adds `.gitmodules` or `sub/.gitmodules`, changes or deletes `.gitmodules`, adds, changes, deletes or renames away `.lfsconfig`: each is refused with `ErrUnsafe` naming the path, the marker never appears, and HEAD, index, status and files are unchanged. Before the fix all 15 failed, and the marker appeared in the five that route files to `x`. |
| `TestApplyRefuses` `.git/info/attributes` | A patch for `.git/info/attributes` is refused (`ErrDoesNotApply`, by `git apply`) and changes nothing. |
| `TestCheckPath` | The three names at the top and nested, in other case, with trailing dots and spaces, with a stream, as `GITATT~1`, `gitmod~2`, `lfscon~1`, `gi7d29~1`, `GI7D~123` and `gi7eba~9`, and `.git:x`, are refused; `.gitattributes-old`, `x.gitattributes`, `gitatt~5`, `gi7d29~0`, `gitattributes`, `.lfsconfig.d/x` and `.gitmodules~` are taken. |

`go test -race ./src/workspace/` passes with the system git (2.56.1).

### Limits

- A patch can no longer carry a change to `.gitattributes`, `.gitmodules` or `.lfsconfig`,
  even a harmless one. The user makes such a change by hand.
- The hashed Windows short name of `.lfsconfig` is not known to git and is not listed; a
  write through it to an existing tracked `.lfsconfig` is left to `read-tree -u`, as above.

