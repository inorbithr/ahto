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
