# Security

ahto keeps the public vulnerability feeds in the lake next to your code, so it can say which
advisories touch a repository at a commit. It also says which of them are exploited in the wild and
what else in the code puts it at risk, and this page says how ahto keeps itself safe.

## The advisory feeds

A new install has no feeds. Until the first sync, a posture answer says `feeds: never_synced` and a
repository with no finding has no status (unknown), not all clear. Run the sync below once.
`ahto serve` runs the first sync of the default feeds itself, in the background, when no feed has
ever synced: it never blocks startup or health, logs one line when it starts, and runs once per
start. Turn it off with `lake.security.first_sync: false` or `AHTO_LAKE_SECURITY_FIRST_SYNC=false`
(an air-gapped host); then serve logs one line, naming `ahto security sync`, as it does for a stale
sync. Public mode and `--stdio` never sync. In a container the first start does the sync; to run it
by hand use `docker exec ahto ahto security sync`. The local `ahto security posture` says the same:
with no feed in the lake a repository with no finding is `unknown` and the reason names `ahto security sync`.

An old sync is treated the same way. When the latest check is older than `lake.security.feed_max_age`
(default `168h`, 7 days; `0` turns the check off), a posture answer says `feeds: stale` with the time of
that check, and a repository with no finding is unknown, not all clear. A repository with findings still
has a status, since those findings are real. `ahto security sync` clears it. `ahto security posture` applies
the same rule as the gateway.

```sh
ahto security sync                 # the default feeds
ahto security sync all             # every feed ahto knows
ahto security sync osv:RubyGems    # one feed; an OSV feed may be named by its ecosystem
ahto security sync --offline       # rebuild the tables from the copies of the last sync
ahto security sources              # the feeds of the last sync and how each went
```

| Feed | What it holds | Synced by default |
|---|---|---|
| `osv:Go`, `osv:crates.io`, `osv:PyPI`, `osv:Maven`, `osv:npm`, `osv:Linux` | [OSV](https://osv.dev) advisories for those ecosystems | yes |
| `kev` | CISA's [Known Exploited Vulnerabilities](https://www.cisa.gov/known-exploited-vulnerabilities-catalog) catalog | yes |
| `epss` | FIRST's [EPSS](https://www.first.org/epss/) score: how likely a CVE is to be exploited in the next 30 days | yes |
| `osv:GIT`, `osv:RubyGems`, `osv:Packagist`, `osv:NuGet`, `osv:Hex`, `osv:Pub`, `osv:Debian`, `osv:Alpine` | OSV advisories for those | with `all` or by name |

A sync downloads the feeds and replaces the advisory tables in one lake run, so a query
never sees half a sync. It keeps a copy of each download, and `--offline` reads only those.
The lake is locked only while the copies are read into it, not during the download.

## Asking about a repository

```sh
ahto security posture                       # status, findings by severity, packages and manifests
ahto security deps --vulnerable             # the pinned packages that have a finding
ahto security findings --severity high      # what puts it at risk, riskiest first
ahto security findings --kev --fixable      # exploited in the wild, with a known fix
ahto security search --ecosystem Go --kev   # search the advisories themselves
ahto security show CVE-2024-1086            # one advisory, with the lake commits it names
```

The status of `posture` is the worst of five checks: findings, risky code, maintenance, ownership and
advisory data. Any check at risk or to watch makes it "Needs attention", and the line names the check
that does (for example `Ownership: One person`). Ownership is a watch when one person made half of the
commits of those who changed the repository in the last 12 months (bus factor 1). When every check that ran is
good it says "Looks safe"; with no check run, or with feeds never synced, "Not checked yet". While a
lock file of the product cannot be read, the findings check is not good and says how many were not read. The web app's badge
and the CLI both show the one answer the gateway computes (`status`, `status_check` and `checks` of
`GET /v1/security/posture`); `-o json` prints the same fields.

Manifests and lock files have limits. One that is over a limit is listed with the reason and is not
counted; the others are read as before.

| Limit | Value |
|---|---|
| Size of a lock file | 8 MB; 4 MB for `pnpm-lock.yaml` |
| Size of a project file, a `go.mod`, a file of pins or a policy file | 1 MB; 8 MB for `package.json` and `composer.json` |
| All of them in one commit | 64 MB and 1,000,000 packages |
| Keys of one table in TOML or YAML | about 22,000, fewer when they are longer than 64 bytes |
| Values and separators in one file | 750,000 in YAML, 1,500,000 in TOML |
| Values read through references (`*name`) in a YAML file | 50,000 |
| Commits read for callers at one time | a few; the others wait up to 30 seconds, then the answer says to try again |

`posture`, `deps` and `findings` take `--repo` (optional when the lake holds one repository)
and `--at` (`HEAD`, a ref, or a commit or tag id). `deps` reads the manifests and lockfiles
at that commit. `findings` has five kinds, chosen with `--kind`:

| Kind | What it is |
|---|---|
| `vulnerable_dependency` | a pinned package version an advisory covers |
| `vulnerable_commit` | a commit an advisory names as bringing in or fixing a flaw |
| `secret` | a value in the code that looks like a key or a token; shown as a fingerprint, never as the value |
| `dangerous_call` | a call such as a shell or `eval` with a variable, TLS checks turned off or a broken hash (rules after gosec, bandit, flawfinder and eslint-plugin-security) |
| `sensitive_file` | a file such as a private key or a credentials file |

The `ecosystem` filter of dependencies takes Go, npm, crates.io, PyPI, Packagist or RubyGems (any case); another value is a 400 `invalid_argument` that lists them. The one of findings takes any value the findings hold, such as `Linux` or `GIT` for commit findings, and an unknown one lists nothing.

A finding in a file that is not what the project ships is set aside: a secret or sensitive file
in a test (a `tests/` or `testdata/` folder, a `_test.go` or `.spec.` file name), in an `examples/` or
`samples/` folder, in Go's `_asm` and `_gen` folders or a `_`-prefixed folder at the root, or in vendored
code (a folder such as `pkg/example/`, `app/spec/` or `src/_pytest/` is shipped code and stays counted), and a dependency finding whose every manifest
is one of those (the `_asm` and `_gen` modules of a Go repository). Those are not listed, not
counted and not part of the status; `posture` and the list say how many (`aside`), and `findings --aside`
(`aside=true` on the API, "In tests and examples" in the web app) lists them. One rule decides:
`filerole.NonProduct`, and a key or certificate file (`.pem`, `.key`, `.crt`, `.p12`, `id_rsa`) is set aside too when it is under a `testdata/` or `fixtures/` folder or a test file in the same folder names it and no other file in that folder does; a key that shipped code in its folder also names stays counted. Dangerous calls and audit rules in tests are counted, not listed.

A dangerous call its author set aside (`suppressed_in_code`, a reasoned linter comment, or `reviewed`, an `ahto-scan: reviewed` note) is not counted or graded either, and `findings --aside` lists it with its reason (`aside_reason`). One of severity `high` or `critical` is also in the default list, marked with its `aside` kind and `aside_reason`, because an author can lower their own count with comments; a medium or low one is only in the aside list. The posture counts and the grade do not change (ADR 0072, #1405).

`posture` answers the set-aside count once, for every reason: `aside` is the total and `aside_by_reason` (a list of value and count, the values `Finding.aside` has: `tests`, `examples`, `tooling`, `vendored`, `suppressed_in_code`, `reviewed`, `unmaintained`, `unsound`, `notice`, `accepted_by_project`) splits it. Each count equals what `findings --aside` (`aside=true`) lists with that `aside` value on the same commit (#1425); the CLI's `posture` prints the same split. `aside_reason` (field 14 of the list request) narrows `aside=true` to one of those values: it applies only with `aside`, an unknown value gives an empty list, and a gateway older than it ignores it and lists every set-aside finding.

`findings`, `by_severity` and `fixable` of `posture` count the dangerous calls, which the grade does not. Three additive fields count what the grade counts (#1470): `graded_findings` (field 26), `graded_by_severity` (27, every severity key present, like `by_severity`) and `graded_fixable` (28). They are the `total`, `severities` and `fixable` that `findings` returns over the graded kinds (`vulnerable_dependency`, `vulnerable_commit`, `secret`, `sensitive_file`, that is every kind but `dangerous_call`) on the same commit, the numbers the Security page shows. A repository with no dangerous call has `graded_findings` equal to `findings`. A gateway older than these fields leaves them unset; a client then falls back to `findings` minus the `dangerous_call` entry of `by_kind`.

`--stream` prints each finding as it is found. Every command takes `-o json`, `jsonl` or
`csv`.

A flaw is often in two feeds (a GO- and a GHSA- record of one CVE). The records are folded into
one finding, and it counts when any record's range holds the pinned version. The finding's
`records` list every record that names the package with its range and `matched`, so a reader sees
which record matched and where the ranges disagree (for example `introduced 0, last_affected
0.20.0` against `introduced 0`).

## Development-only packages

Where the project's own lock file marks a package as for development only, its findings have a
count of their own, always shown: "49 findings counted: 3 critical, ...; 12 more in development
tools (3 critical, 9 high)". The grade, the status and the worst finding go by the shipped ones.

| File | Mark |
|---|---|
| `package-lock.json`, `npm-shrinkwrap.json` | `dev`; `devOptional` counts as shipped |
| `pnpm-lock.yaml` versions 5 and 6 | `dev: true`; version 9 has none |
| `composer.lock` | `packages-dev` |
| `Pipfile.lock` | `develop` |
| `poetry.lock` | no group but `dev`; category `dev` where there are no groups |

`yarn.lock`, `uv.lock`, `Cargo.lock`, `go.mod`, `Gemfile.lock` and requirements files have no
mark that ahto reads: all their packages count as shipped. A path or a file name is never a mark.

The project file beside the lock file decides over a mark: a package that `package.json`,
`pyproject.toml`, `Pipfile` or `composer.json` names as shipped, or pnpm's own list of
dependencies, is shipped. So is a package whose mark cannot be read. What a shipped package needs
in turn is taken from the lock file's marks, which the package manager writes.

- A package (ecosystem, name, version) used both ways, in one lock file or several, is shipped.
- A known-exploited finding (KEV) and a malicious package (`MAL-` id) count in full.
- The findings stay in the default list, marked `development`. The total, the severities, `kev`,
  `fixable` and the facets do not hold them; `development` and `development_by_severity` do.
  A package's `development_findings` is its part of `findings`.

## Rust: notices and the project's own ignore list

Two kinds of dependency finding are set aside as well: listed with `findings --aside`, counted
in `posture` and in the reason of the check, not graded.

**Informational advisories.** RustSec marks some records `unmaintained`, `unsound` or `notice`.
Such a finding has that word as its `aside` value. A record of another database for the same
flaw (a GHSA alias) rated low or not rated follows the notice. The finding stays counted when
such a record is rated moderate or higher, when only that record matches the version, or when
the advisory is on the KEV list.

**Accepted by the project** (`aside` is `accepted_by_project`). The list your own tools use,
read at the commit asked about. The reason names the file, the line and the comment or `reason`
written there.

| Source | Applies to |
|---|---|
| `.cargo/audit.toml`, `[advisories] ignore` | the `Cargo.lock` beside the `.cargo` folder |
| `deny.toml`, `[advisories] ignore` | the `Cargo.lock` in the same folder |
| a script like agave's `ci/do-audit.sh`, line for line | the lock files each arm of its `case` names |

Prefer `.cargo/audit.toml`: `cargo audit` reads it too. A script is not run or interpreted. One
form is known, with lists of `--ignore` and a loop over the lock files, and only names of
variables, ids, arms and comments may differ from it. Any other script or CI file that passes
`--ignore` to `cargo audit` applies nothing, and `posture` warns with the file and its ids. Such
files are looked for under `ci`, `scripts`, `.github`, `.ci`, `.circleci` and `.buildkite`, as
`*.sh` at the root, and in the root `Makefile`, `justfile` and `.gitlab-ci.yml`.

- A package in several lock files is set aside only when all of them are covered.
- A known fix does not bring the finding back (an `accepted` record of
  `.ahto/security.vex.yaml` does lapse). An advisory on the KEV list is never set aside.
- A `deny.toml` entry with `allow`, or with a date `expiry` that is past or not a date, is not
  applied.
- The status reason and the posture check say how many of each severity were accepted, also
  when nothing else is left to count: "6 accepted by the project's own list (4 medium, 2 not
  rated), listed, not counted".
- An accepted finding rated `high` or `critical` is also in the default list, on the API, in the
  stream, the CLI and the web app, marked `accepted_by_project` with the reason, because a
  project can lower its own count by adding a line to its list. It is in no count: not the
  total, the severities, `kev`, `fixable` or the other counts beside the list, and not the status
  (the same rule as for dangerous calls, ADR 0072). A medium, low or unrated one is only in
  `findings --aside`.
- A broken file or one over 1 MiB or 10,000 entries is a warning; the analysis goes on.
- `~/.cargo/audit.toml` is not part of the repository and is not read.

After an upgrade, `ahto serve` reads the kept feed copies once more to fill in which records are
informational. Elsewhere the next `ahto security sync`, scheduled or not, does it, also when no
feed has changed.

## Recording why a finding does not apply

A repository can commit `.ahto/security.vex.yaml` with justified records. A finding that has a
valid record is left out of the status, the same way a `dangerous_call` is, but it stays listed,
with its status, justification and evidence, and the posture counts it ("1 not affected (with
evidence), listed, not counted").

```yaml
records:
  - advisory: GHSA-mqr9-hjr8-2m9w        # matched against a finding's id, CVE, aliases and folded ids
    package: github.com/libp2p/go-libp2p-kad-dht   # optional: only this package
    status: not_affected                 # or accepted
    justification: vulnerable_code_not_in_execute_path
    evidence: where the code does not reach the flaw, with file and lines
    author: ahto maintainers
    date: 2026-12-03
```

- `not_affected` needs one of the CISA VEX justifications: `component_not_present`,
  `vulnerable_code_not_present`, `vulnerable_code_not_in_execute_path`,
  `vulnerable_code_cannot_be_controlled_by_adversary`, `inline_mitigations_already_exist`.
  `accepted` takes free text (a risk taken on purpose).
- Every record needs `advisory`, `status`, `justification`, `evidence`, `author` and a
  `YYYY-MM-DD` `date`. Unknown keys are refused.
- The file is read at the commit asked about (`--at`). An invalid file is refused whole: every
  fault is named as `file:line`, nothing from it applies, and the posture says so.
- A record that matches no finding at that commit is a warning (`file:line: id matches no
  finding at this commit`), not an error.
- A record changes the status only. A package's worst severity and the posture's `max_severity` still count a finding the status leaves out, as the finding is listed.
- If both a `.yaml` and a `.yml` file exist, both are refused, naming each; keep one.
- A file over 1 MiB or with more than 10,000 records is refused.
- When a fix appears, an `accepted` record lapses: the finding counts again and marked
  `lapsed`. A `not_affected` record stays, because a fix does not change that the code is not
  reachable; the fix remains visible as `fixed` and in the fixable count.

`posture` (and the `GetPosture` RPC and `security_get_posture` MCP tool) carry a `vex` summary
(source, counts, error, warnings); each finding carries a `vex` field (status, justification,
evidence, author, date, source, lapsed).

## Checking files before they are published

`ahto security scan` runs the same secret rules over files on this machine, with no lake,
and shows what it dismissed as well as what it found, so a false positive is visible and
does not fail the run:

```
$ ahto security scan --public dist/
HIT anthropic-key: dist/assets/index-x.js:1 sk-ant…
ok? anthropic-key: dist/assets/index-x.js:2 sk-ant… (dismissed: placeholder "…")
ok? ipv4: dist/assets/index-x.js:3 192.x.x.x (dismissed: a documentation address)
ok? email: dist/assets/index-x.js:4 ***@g***.com (dismissed: already masked)
HIT email: dist/assets/index-x.js:5 ***@***.io
```

A secret shows only its first six characters. A match is dismissed when it is a placeholder
(`…`, `xxxx`, `<your-key>`, `YOUR_`, `example`), repeated characters, below the rule's
entropy, a prefix such as `sk-ant-` with no key after it, or an AWS key id with no secret
key near it. A prefix followed by 20 or more random characters is a `HIT` even when it does
not have the exact shape of a key.

`--public` adds home directories, IPv4 addresses, email addresses and the docs'
private-block markers, which must never reach a page. It dismisses `/Users/you` and the like, documentation, loopback and
other special-purpose addresses (the ranges the egress gate refuses, except private,
shared and link-local ones), example domains, GitHub noreply addresses, `git@` remotes and
addresses already masked. Addresses and home directories are masked in the output. In text,
the same dismissal repeated in a file is one line that ends "and N more in this file"; each
`HIT` keeps its own line, and `-o csv` or `-o json` lists every finding.

`--patterns <file>` (or `AHTO_PUBLIC_SAFETY_PATTERNS`) adds strings that must never appear,
one `label<TAB>regular expression` line each; a match prints its label only. Keep that file
out of the repository. The command exits 1 when there is a `HIT`.
`scripts/public-safety.sh` (`mise run public-safety`) fetches the public demo and ahto.dev,
read-only, and runs it over them. It reads the patterns from `AHTO_PUBLIC_SAFETY_PATTERNS` or
`~/.config/ahto/public-safety.patterns`, uses `AHTO` or the `ahto` on the path, and exits 2
when it cannot check. It takes the sites to check as arguments or in `AHTO_PUBLIC_SAFETY_SITES`
(URLs or bare host names), so the same check runs against the old and the new names (RFC 0055).
Only https is accepted (http on loopback for tests); an option-shaped value, `file://`, userinfo or a
blank list is refused (exit 2), and a sitemap URL that is not plain https is skipped.

## The advisory tables

| Table | One row per |
|---|---|
| `advisories` | advisory: id and aliases, summary, severity, CVSS score, packages, CWEs, dates |
| `advisory_events` | event of an affected range: introduced, fixed, last affected or limit, as a version or a commit |
| `advisory_versions` | version an advisory lists as affected |
| `advisory_refs` | link of an advisory: the fix, the report, the article |
| `kev` | CVE in the KEV catalog: vendor, product, date added, due date, ransomware use |
| `epss` | CVE with its chance of being exploited in the next 30 days, and its percentile |
| `advisory_sources` | feed of the last sync: when, how many records, and ok, unchanged or failed |

The functions `known_exploited_fixes` and `security_fix_commits` join them with the history:
the commits that fix a KEV CVE, and the commits that fix a flaw
(`ahto function call security_fix_commits`). A commit counts when an advisory names it as its fix,
or when its message names a CVE or GHSA id; the `found_by` column says which. The security service of the gateway serves the
same answers to the web app and to agents. The design is in
[the security service design document](../atlas/rfc/0009-security-service-and-function-catalogue.md).

## Keeping dependencies current

`ahto deps` keeps a repository's direct dependencies current without Dependabot
(`atlas/rfc/0027`). It covers Go modules, npm packages, GitHub Actions and the tools in
`mise.toml`.

- `ahto deps sync [repo...]` reads what the registries list for the packages the lake already
  knows: the Go module proxy, the npm registry, `git ls-remote --tags` for actions and
  `mise ls-remote` for tools.
- `ahto deps outdated [repo]` lists the update it would propose for each one: the newest
  version past its cooldown. The cooldown comes from `.ahto/deps.yaml`, else
  `.github/dependabot.yml`, else 7 days. A version that fixes an advisory affecting the one in
  use skips it.
- `ahto deps apply --dry-run [repo]` builds the train: the updates past their cooldown, one
  commit each, in a scratch export of the repository's head. A major is held as its own item.
  Each update is applied with the ecosystem's own tool:
  - `go get` and `go mod tidy`
  - `pnpm update --lockfile-only --ignore-scripts`
  - the version in `mise.toml`, then `mise lock`
  - the `uses:` pins of the workflows, moved to the new tag's commit with its comment
  Then it runs the checks of `ci/checks.json` whose inputs changed. When the batch fails, it
  is split in halves until the update that breaks it is found. The rest stay in the train.
  `--each` first tries every update alone, `--keep` keeps the export and `--diff` prints the
  train's diff. Nothing is pushed and no pull request is opened yet.

The export borrows the mirror's objects through Git alternates. It takes none of the mirror's
config and copies no objects. The tools and the checks run with `CI=true`, so the repository's
install hooks stay off, and with an environment from which every variable that looks like a
token, secret, password or key is removed. `ahto check` runs its checks, and the git
commands that read the work tree, with that same environment, plus the variable names the
checks file's `env` list gives (see [Checks](checks.md)). Git runs there without the global or system
config, so no credential helper is asked.
In every cleaned environment ahto starts, a variable whose value is a URL with a login in it
(a proxy `http://user:pass@host/`, a `GOPROXY` list with one) is dropped, whatever its name.
Git's own environment now follows the same allow list as the others. Files under your home folder stay readable to the
tools, as they are to any build you run.

## How ahto keeps itself safe

- ahto runs `git` with a cleaned environment: no hooks, and no global or system Git config.
  Mirrors are bare, so nothing is checked out and nothing in a repository runs.
- A remote URL is never written to a log or the lake with its password or token in it, and
  a token reaches `git` only through the environment of that one process
  ([private repositories](private-repositories.md#how-a-token-is-kept-safe)).
- Email addresses are hidden from the gateway's query answers.
- The gateway listens only on 127.0.0.1 unless you set `protocol.allow_remote`. Do not set
  it on a network you do not trust; for a gateway other people reach, set `public: true` as
  well ([configuration](configuration.md#public-mode)). Passkeys then work only from the
  web origins listed in `protocol.origins`, besides loopback ones: a passkey is for the host
  its origin names, and that host is one you choose, never one a request names.
- With `protocol.allow_remote` on and sign-in off, every write needs `protocol.write_token` in
  the `Ahto-Write` header, whatever the listen address and wherever the caller is, a proxy on
  the same machine included. `ahto serve` mints it when none is set, and `ahto write-token`
  prints it ([gateway](gateway.md#writes-on-a-gateway-open-to-the-network)). A caller counts as
  on this machine only from a loopback socket that also sends the token; a `Host` or forwarding
  header can take that away, never give it.
- The gateway has no authentication unless the node is in its network's authority group
  (`p2p.networks[].authority.member`). Then every call, loopback too, needs a session, a
  remote call also needs the group's lease, and `ahto ui` prints a one-time code, good once
  for five minutes from this machine, that signs the first browser in. A gateway with
  `protocol.allow_remote` mints no code.

To report a vulnerability in ahto itself, see `SECURITY.md` at the root of the source.
