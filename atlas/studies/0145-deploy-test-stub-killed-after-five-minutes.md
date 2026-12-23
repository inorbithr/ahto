---
kind: study
number: 145
title: The deploy test's stub gateway was killed after five minutes
status: built
date: 2026-12-22
public: true
summary: "identity-only.yml failed once in CI because its stub gateway did not answer. The stub was not slow to start: Ansible ends a background command at its async limit, 300 s, and that run was still going. Both tests now start the stub through one file with a limit of an hour."
---

# What was asked

Diagram: art-ba2769b91682dbaa7f2c (artifacts/diagrams/deploy-test-how-long-the-stub-gateway-lives.json)

Issue #1848: the deploy check `tests/identity-only.yml` failed on main on 2026-12-18 and passed on the next runs. One case expected a refusal about shares and got "the gateway did not answer /healthz". The issue guessed that the stub gateway was not listening yet.

# What was found

- The stub was listening. `stub-gateway.py` binds and listens before it writes its port file, and the test waits for that file. In the failed run an earlier check of the stub, in the same case, was answered.
- The test started the stub with `async: 300`, `poll: 0`. Ansible runs such a command under a wrapper that kills it when `async` seconds have passed.
- The times fit (check-full run 50317768499, 2026-12-18): the stub started at 14:48:28, so its limit was about 14:53:28. The first refused `/healthz` call was at 14:53:31.
- A good run is close to the same limit: 237 s of the 300 (run 50872762880, 2026-12-21). `tests/identity-admin-invite.yml` had the same three tasks and the same limit, and needs about 18 s.

# What was decided

One file starts the stub for both tests, with a limit of 3600 s. No limit at all is not possible with `poll: 0`, and a limit is useful: a test that fails before its stop task leaves the stub running until then. The tests still stop the stub themselves at the end.

Repeating a refused `/healthz` call was not chosen: a stub that is gone does not come back, and the role's own check should stay as strict as it is.

# What was built

- `deploy/ansible/tests/stub-gateway-start.yml` (new): start the stub, wait for its port file, read the port into `gateway_port`.
- `tests/identity-only.yml` and `tests/identity-admin-invite.yml` include it; their own copies are gone.

# Evidence

Both runs on 2026-12-22, on macOS, from the same commit, with a 310 second `pause` added in a throwaway copy just before case 10:

- The old start (`async: 300`): the first restart after the pause fails with `Request failed: <urlopen error [Errno 61] Connection refused>` on `/healthz`, then `wrong refusal for ['github.com/missing/*']: sign-in was not turned on (... ahto did not answer /healthz ...)`. This is the message of the red CI run. Recap: `ok=473 failed=1`, exit 2.
- The new start (`stub-gateway-start.yml`): the same pause, every case passes. Recap: `ok=601 failed=0`, exit 0.

Without the pause, `identity-admin-invite.yml` passes with the new start (`ok=20 failed=0`). `ansible-lint` and `yamllint` report nothing.

