---
kind: study
number: 124
title: mcp-headers ignored identity.owner_key_file when the gateway runs in a container
status: done
date: 2026-12-18
public: true
summary: "On a Mac whose gateway runs in a container, the host has an owner key file and no network key. ahto mcp-headers on the host stopped with 'asks for a sign-in, and this machine has no network key', because only the node key and the in-container helper could sign an agent in. The host now admits an agent key of its own once, with the owner key file as the admin that invites it, and signs in with that key; the owner key never signs an agent in."
---

## What was asked

The SRE reported on 2026-12-18 that host `ahto mcp-headers --listen 127.0.0.1:8088` (v0.2.6) exited 1 although `identity.owner_key_file` named a live owner key (PRD 0017, RFC 0014, ADR 0062, ADR 0087). The container's node key had been revoked in the membership log.

## What was found

- `mcpHeaders` (cli/mcpheaders.go) signs an agent in through `memberSessionOf`, which returns no session when `nodeKey(cfg)` fails (no network on this machine), then `headersWith` finds identity on and returns `errNoSignIn`. `identity.owner_key_file` is read only by `ownerKey` (cli/ownerkey.go), which also needs the node key for the gateway's peer id, so it never helps here.
- The fix the message gave (`--helper-prefix "docker exec <container>"`) runs the helper where the node key is the revoked one, so it could not be followed after the revoke.
- Already present and reused: the kept remote session (`<host>.key`, `<host>.session`, `<host>.key.peer`, `remoteHeaders`, `signInRemote`, study 0113 and issue 1820), `identity.JoinHTTP`, `SignInHTTP`, `AudienceHTTP`, `lockAgentKey`, `AgentGrants.Role()` and the invite of `admitKey`.

## What was decided and built

Claude agents must not run with the owner's rights, so the owner key is not used as the agent's sign-in (the shortcut of pointing `ownerKey` at the file would have done that). Instead, `ahto setup --identity on` on a machine with no network key and a loopback gateway signs in once with the owner key (`--owner-key`, over HTTP; superseded below: the gateway is pinned by `--gateway-peer` and `--gateway-network`), invites a key for the role of `--agent-role` (member by default), joins with a new key kept 0600 in the config folder with its peer pin and session, and stops using the owner key. `mcp-headers` and `mcp-proxy` (both go through `mcpHeaders`) with a role and no network key use that key's kept session, signing in again when the gateway ended it. Other roles keep their own file (`<host>.<role>.key`). Not admin, revoked owner key, a key the gateway removed, and no owner key file each get a plain reason; the removed key is never re-admitted. `--agent-role owner` is not admitted: with no network key it still fails with the message, which now names both ways.

## What stays unproven

Not run against a real container gateway. The tests use an in-process gateway with a second "container" node, with the host side holding only an owner key file. Whether a gateway in a container treats a member that reaches it through a published port as a local agent (the node's own agent list, study 0115) is not covered: that list lives with the node's files.

## Follow-up findings, 2026-12-18

- The first version signed for whatever audience the loopback listener reported (`AudienceHTTP` on the same listener). Anything holding that port could pass the sign-in challenge and the proof on to another gateway of the network and get an owner session there. Now the peer id and the network fingerprint come from outside (`--gateway-peer`, `--gateway-network`, or `identity.gateway_peer` and `identity.gateway_network`) and `SignInHTTP` checks the challenge against them before the owner key signs; the agent key's pin is the given peer id. Test: a listener that passes the challenge and the sign-in through to a second in-process gateway, keeps its session cookie and answers the invite with 403; setup refuses, the second gateway holds no session, and without the pin the same relay yields an owner session at the second gateway (the control, which trusts the reported audience).
- The owner key is no persistent setting for this: it is given with `--owner-key` once and not written to the settings; the docs advise keeping it off the agent user's disk.
- A failure after a successful join (first sign-in, session save) deleted the key of a credential that stays admitted at the gateway; the key is now kept and setup says to run it again. A refused join still removes it.
- The owner session is signed out right after the invite and the test checks that a call with it is refused.
- Still unproven: against a real container gateway; whether the Mac's helper pin steps (`ahto p2p id` and `ahto p2p network` through `docker exec`) are what the owner has at hand.
- 2026-12-18, the network pin could not be set. `ahto p2p network` printed the membership log's fingerprint (`Log.Fingerprint`, the hash of the first entry of the older log), but the sign-in challenge names the identity log's (`LogV2.Fingerprint`, `HeadAt(1)`), so a `--gateway-network` taken from the `fingerprint:` line never matched and setup refused (`ErrOtherNetwork`). Fix: `p2p network` prints a `sign-in fingerprint:` line read from the founding log (`signInFingerprint`, test `TestP2PNetworkPrintsTheSignInFingerprint`: the two lines differ, the sign-in one equals the challenge's). The peer id alone now pins the gateway (the audience check); the network pin is optional and checked as before, and without it setup prints the fingerprint it signed into. A node that did not found the network has no genesis file: it prints a hint, because the identity log of a member lives in its authority group's Raft files, which a command must not open while the node runs. Remaining: a member's own `p2p network` cannot show the sign-in fingerprint; other places compare the older fingerprint with the identity log's (`ahto node stats verify --fingerprint`, the document in `nodestats`), listed as follow-ups in the pull request.

## Follow-up findings, 2026-12-19: setup left a broken Claude Code entry on the revoked key

Seen on v0.2.9: Claude Code's user-scope entry `ahto` at `http://127.0.0.1:8088/mcp?tools=core+task` had an ahto-written `docker exec ahto ahto mcp-headers ...` helper on the revoked node key, and the helper exited 1.

- Bug 1. `refresh` (cli/setup.go) compared the entry's address with `s.url` only, so an entry at the `--tools` address (`s.endpoint()`) was "not this gateway's" and was kept. It is this gateway's entry; the comparison now accepts `s.endpoint()` too (a second run with a current helper still makes no call: test case "claude, already there", now with a current helper in the fake `.claude.json`).
- Bug 2. A helper that did not run was always kept ("did not run, so it was not replaced"), even when ahto wrote it and an agent role is set. It now takes the path of a refused helper: the agent helper handshakes first (`s.handshake`), and only then is the entry replaced in its own scope. Someone else's helper (not ahto's shape: another wrapper than docker/podman exec or a plain `ahto`, or extra flags) that does not run is still kept; without an agent role the old message stays (`ahtoShaped`, because `checkHelper` calls a different prefix "someone else's", which the owner's `docker exec` helper is next to a host helper). Test: `TestSetupReplacesABrokenHelperAtTheToolsAddress` runs the owner's case in one `setup` run and a second run.
- Doctor (cli/signinpaths.go `fix`): for an MCP entry on a revoked key the line named `--agent-role member --helper-prefix 'docker exec ahto'`, which only reads the same revoked key again. It now names `ahto setup --identity on --agent claude --agent-role <the entry's role, tasks for an owner entry> --mcp-url <entry address>`, plus `--gateway-peer` when no agent key for that role is kept on this machine (`TestDoctorFixMovesAnEntryToAnAgentKey`). The container-CLI line keeps `--helper-prefix`.
- Test environment. `TestSetupRepairsAHelperWithTheWrongAddress`, `TestSetupKeepsAnEntryThatHasAHelper` and `TestSetupReplacesARefusedHelper` failed on main when `CLAUDE_CONFIG_DIR` was set: `claudeJSONPath` reads that folder before the fake home the tests write to, so `keptHelper` saw no helper. `fakeSetup` now clears it. Not docker or claude on PATH.
- Unproven: a real container gateway and a real Claude Code entry.
- 2026-12-19, later. Doctor said "agent credential tasks (not made yet)" for a tasks key setup had kept at `<config>/ahto/127.0.0.1_8088.tasks.key`: it looked only in the lake's agent-key folder. `localKeyReport` now takes the entry's address and looks first at `hostAgentKeyFile` (`keptAgentKeyFile`), the path setup and the helper use (`TestDoctorSeesTheKeyFileSetupKept`). `ahtoShaped` is narrowed to what setup writes (`ahto` by name, or `docker|podman exec [-u user] <container> ahto`; `TestAhtoShaped`). The fix line quotes the role and is cleaned, and writes `PEER_ID` for the peer to give (`TestDoctorFixQuotesAndCleansTheRole`); docs/identity.md says which role doctor suggests.

## Deploy readiness wait ran as root, 2026-12-19

- Found: `scripts/deploy.sh` ran `scripts/wait-ready.sh` and `ahto --version` over ssh as root after `systemctl restart ahto`. The wait reads protocol.listen from `ahto --config <file> config`, which loads the full settings. On a public node with sign-in on, `publicAuthority` (`cli/settings.go`, `holdsOwnCA`) requires the CA key at `P2P.CAKeyPath`, which lives in the service user's data dir, not root's. As root the load fails ("a public node's sign-in network must be one this node founded, but this node holds no CA key"), so the deploy stopped after the restart with no readiness wait and no version line, while the gateway itself served fine.
- Fix: the unit's user is read with `systemctl show -p User --value ahto` (root when empty) and both commands run with `runuser -u <user> --`. The wait script is passed to `bash -c` as text, so the user needs no read access to `/opt/ahto/src`.
- Other callers: every ahto command in `deploy/ansible/roles/ahto/tasks` (`identity.yml`, `relay.yml`, `identity_admin_invite.yml`) already runs as the service user (`become_user: ahto_relay_user`, `as_service`); no other script runs `ahto config` as root on a host.
- Proof: a dry run of `scripts/deploy.sh` with stub ssh, systemctl, runuser, curl and a fake ahto that refuses `config` unless run as the unit's user: the wait and the version line ran as the unit's user; with an empty User= they ran as root.
- Unproven: a real host (not run); whether the unit's user can use the working directory `/opt/ahto/src` as its cwd (bash only warns when it cannot).
- Recommendation, no product change here: `ahto config` is a print command and should not run the public-node CA check; the check belongs to the paths that serve (`serve`, setup). Left for a follow-up.

## One challenge fetch, 2026-12-19 (issue #1852)

- Found: `SignInHTTPNetwork` (added with the fingerprint print above) and `ChallengeProofHTTP` each carried their own copy of the challenge request and the network and peer checks; `JoinHTTP` and `AudienceHTTP` carried two more copies of the request alone (`src/identity/client.go`). The other callers of the route (`cli/identity_addkey.go` via `postProto`, `cli/setup.go` via `identity.CallJSON`) fetch the challenge for their own purposes (print the key, read the audience) and are left as they are; they are a follow-up if the owner wants the request in one place across packages.
- Fix: one unexported `fetchChallengeHTTP` (the request) used by all four, and one unexported `challengeProofHTTP` (fetch plus `proveChallenge`) used by `SignInHTTPNetwork` and `ChallengeProofHTTP`. Error texts and the "no fingerprint answered when the challenge is refused" behaviour are unchanged; no new exported API.
- Proof: the existing sign-in and identity tests pass unchanged; `TestSignInHTTPNetworkAndChallengeProofShareTheChallengeFetch` counts the challenge requests (one per call) and checks both send the same method, path and body. No benchmark covers these functions (sign-in is not a hot path); allocations are the same per call (one response message, as before).
- Unproven: against a real gateway.
