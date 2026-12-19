---
kind: prd
number: 17
title: Roles and permissions in ahto
status: draft
date: 2026-12-14
public: true
summary: "A person who runs a network can say who may do what on which project, can ask ahto why a call was refused and who else may do it, and can give an agent the right to change one project's tasks without giving it the whole gateway. Roles are named sets of the grants that exist, a project is a root task, a department is a group of people that holds grants."
---

# PRD 0017: Roles and permissions in ahto

No existing PRD covers this in ahto (searched `atlas/prd` for role, grant, permission and identity on
2026-12-14; PRD 0013 is the phone link, PRD 0016 monitors). The terminal app asked for the product side
in its own PRD 0009; this is the part ahto serves. Design: RFC 0058, on RFC 0047.

## Asked (2026-12-13)

Full role-based access with resource scopes for the terminal app and ahto: who can do what, where, until
when, given by whom. The terminal app also asked for departments and for projects as resources. The
design review of 2026-12-14: a project already exists (a root task), and groups are RFC 0047's
departments; add neither a second project type nor a second group model.

## Who and what for

- A team lead gives an agent write access to one project's tasks and nothing else.
- An admin asks "may this person move that task" or "who can change this project" and gets an answer.
- A person refused a call is told what is missing, and learns nothing about what they cannot see.
- A screen (web UI, terminal app, CLI, MCP client) never keeps its own copy of the rules.

## How we tell it is solved

1. A grant on a root task lets its holder write that tree's tasks and no others, including by moving
   tasks between roots, and an admin can see it in one answer.
2. `CheckAccess` and the real call never disagree, tested over every rpc.
3. A task outside a caller's roots looks the same as a task that does not exist.
4. No existing network changes behaviour until an admin writes a root scope or a group.
5. The check per rpc stays within 2% of main with zero added allocations for a caller with no scope.

## Also asked (2026-12-16): sign in with a provider, and remove a person in one second

A person signs in with Google or GitHub, the account is tied to their device key, the network says
who may join (domains, a GitHub organisation or team, admit by hand, re-sign-in every N days), and an
admin removes a person, their devices, grants and sessions in one click and about one second (an admin or
key holder is first suspended at that speed and removed after co-signing), with a
receipt of which peers confirmed and which did not. Design: RFC 0059, on the same grants and the same removal entry
(`KindRevokePerson`). Solved when a removal's slowest connected peer confirms within one second in the
test rig and the receipt of a live run says the same.

## Not in this PRD

Deny rules, access requests with approvers, model spend limits, and the terminal app's own resources.

## Also asked (2026-12-16): a key for an outside tester on the public demo

Owner decision: a demo tester key is "read all, 10x limits, invite link, 30 days", built on invites, with no
new token type. An outside tester gets a personal credential to query the public demo gateway over REST and
MCP at higher rate limits than an anonymous visitor, and an admin can revoke it. Searched for an existing
read-only role and a per-person limit on 2026-12-17: the `member` role is the grant `read` (reads, no write,
no repository, no agent), so no role is added; limits were per address only (`src/protocol/limit.go`, RFC 0032).

What the tester does, step by step (the commands are in `docs/identity.md`, "Give a tester a key", and run end
to end by `scripts/tester-live.sh`):

1. An admin makes an invite for the role `member` with `ttl` 30 days and `access_ttl` 30 days, and sends the token.
2. The tester redeems it with a device key (or a passkey in the page), signs in and takes the session secret.
3. REST: the secret in the `ahto-session` header. MCP: the same header on the `/mcp` connection.
4. After 30 days the roles end (a timed grant): the keys stay but hold nothing. The admin can revoke the
   person or credential earlier; the next call is refused at once.

Decisions (ADR 0090): a tester is any signed-in person whose network-wide roles are `read`, with at most
`network.read`; admin, a write grant and a scoped grant are not testers. The tier is off unless a gateway sets
`protocol.limits.tester` (the demo does); set, a tester's requests and calls are counted per person (all their
keys together), never per address, at the value set (ten times a visitor's 20 and 200 for a field left out);
`protocol.limits.global` still caps all callers. A tester cannot write, add a repository, start an agent, make an
invite or grant a role, sees only themselves in the person calls, and reads only what the node shares. An
invite works once. The query time (10 seconds) and the four queries at once are the host's memory bound, shared
by everyone, and stay as they are. Solved when a tester reads at the higher rate on every surface that carries
the session (REST, gRPC, JSON-RPC, MCP; WebSocket calls too, asked again per call; MQTT calls stay at the client
rate), cannot write, and falls back to a visitor's limit or is refused once revoked or ended. Not built here:
a command-line sign-in to a remote gateway, and a per-person share of the query places. The demo needs identity
on, which is a separate step.

## Update 2026-12-18: sharing a tester's access

A tester is invited with a link, `/invite#TOKEN`, that works once for 72 hours and gives 90 days of read-only access by default (maximums: 30 days to use it, a year of access). The page says who invited them, what they get and how to join; an optional 6-digit code is a second factor. An admin makes, lists and revokes these over the API (the terminal app's Share sheet); a revoke closes the person's sessions and connections and says how many. See ADR 0092 and RFC 0059 section 15.
