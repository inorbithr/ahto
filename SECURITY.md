# Security policy

## Reporting a vulnerability

Please do not open a public issue for a vulnerability in ahto. Report it privately through
the repository's security advisories ("Report a vulnerability" on the Security tab).

Say what you found, how to reproduce it and what it affects. You will get an answer, and a
fix or a plan, before anything is made public.

## What ahto keeps out of the repository and the lake

- Secrets and tokens. A remote URL is never stored or logged with its password or token,
  and a token reaches `git` only through the environment of that one process.
- Passwords of the local databases. `.env.example` names the variables that `compose.yaml`
  and the adapter tests read; the values stay in your `.env`, which is not in git.

How ahto keeps itself safe while it runs (a cleaned `git` environment, a gateway that
listens on 127.0.0.1 only, public mode) is in [docs/security.md](docs/security.md#how-ahto-keeps-itself-safe).
