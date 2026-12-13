# Security policy

ahto is a code intelligence tool that reads your repositories, so we take its security
seriously. This page says what is in scope, how to report a vulnerability and what to
expect from us.

## Scope

- The `ahto` binary: the command line and the gateway (its HTTP, gRPC and MCP APIs).
- The web app in `ui/app`, which the binary serves.
- The public demo at demo.ahto.sh (and demo.ahto.dev, which keeps answering) and the site at ahto.sh (and ahto.dev).

How ahto keeps itself safe while it runs (tokens kept out of the lake and the logs, a
cleaned `git` environment, a gateway that listens on 127.0.0.1 only, public mode) is in
[docs/security.md](docs/security.md#how-ahto-keeps-itself-safe).

## Reporting a vulnerability

Do not open a public issue, discussion or pull request for a vulnerability.

Report it privately through GitHub: on the **Security** tab of this repository, choose
**Report a vulnerability** ([direct link](https://github.com/inorbithr/ahto/security/advisories/new)).
Only the maintainers see the report.

Please include:

- the output of `ahto version`, or the commit you built from;
- what an attacker can do, and what they need first (a local account, network access to
  the gateway, a crafted repository);
- the smallest reproduction you can give;
- whether you know of it being exploited.

## What to expect

| Step | Target |
|---|---|
| Acknowledge the report | within 2 business days |
| First triage and severity (CVSS) | within 5 business days |
| Fix for a Critical issue | within 7 days of triage |
| Fix for a High issue | within 30 days |
| Fix for a Medium issue | within 90 days |
| Fix for a Low issue | in the next planned release |

We keep you informed until the issue is fixed. We follow coordinated disclosure: we agree a
date with you, 90 days at the latest unless we agree otherwise, and publish a GitHub
Security Advisory with a CVE when the fix is out. We credit you in it unless you ask us not
to.

## Safe harbour

We will not take legal action against research done in good faith under this policy. Test
only against repositories, lakes and tokens that you own, do not read or change other
people's data, and do not disrupt the service for others, the demo included.

## Supported versions

Only the latest release receives security fixes. Until the first release, that is the
`main` branch. [SUPPORT.md](SUPPORT.md) has the full support policy.

## What we do on our side

- Every GitHub Action is pinned to a full commit SHA, and the repository allows only a
  short list of actions.
- [zizmor](https://docs.zizmor.sh) checks the workflows, and
  [OpenSSF Scorecard](https://scorecard.dev) checks the repository's practices
  ([security.yml](.github/workflows/security.yml), [scorecard.yml](.github/workflows/scorecard.yml)).
- `mise run check`, which CI runs on every pull request, includes `govulncheck` for the Go
  dependencies and `gitleaks` for secrets.
- Dependabot keeps the dependencies current, and waits 7 days before it takes a new
  version ([dependabot.yml](.github/dependabot.yml)).
- Changes to `.github/` and to this file need a review from the code owners.
