---
kind: prd
number: 18
title: Agents keep and share what they learned
status: proposed
date: 2026-12-23
public: false
summary: "An agent that learned something keeps it as a lesson of its role, private by default, and gets it back at the moment it applies, not at the start of every session. A lesson can be shared one at a time, by tag or all at once: with a project, a person or a network. One store, the role record that exists; no second one. Owner-approved 2026-12-22; the design is RFC 0068. Docs only."
---

# Agents keep and share what they learned

Implemented by RFC 0068. Builds on PRD 0015 (tasks and runs) and PRD 0014 (history).

Diagram: art-9902a0a5de8bd2f98fc5 (artifacts/diagrams/lessons-in-the-role-record.json)

## Asked

The owner:

- 2026-12-18: several agents work on one codebase; do that "so we don't need another folder to have
  multiple agents working on the same codebase".
- 2026-12-18: "some sort of a programmable memory that is by default private but pieces or all can be
  shared with everyone on the network", and it should help with "lost in the middle".
- 2026-12-22, four answers to one ask (ask-797aabab41):
  1. Build it: PRD and RFC first, then the small first step.
  2. One clone for all ahto roles, each with its own worktree: try it with the SRE tab first.
  3. The other product's memory hooks are off in ahto sessions, and only there.
  4. A check may stop an agent only when the owner approved that check. All others warn.
- 2026-12-23, for the history of all agents: they should "learn from it and be smarter".

## Problem

Found 2026-12-18 to 2026-12-23:

- **A lesson stays where it was learned.** The agent program keeps its notes for each folder. A role
  that moved to a new folder on 2026-12-19 started with 0 notes and left 33 behind. The roles of
  ahto and Ahto Term have about 160 notes in 8 folders, and no role sees another's.
- **Everything is loaded at the start.** Notes, rules and skills arrive before the work and end up in
  the middle of a long session. A rule that is needed at one command is read hours before it.
- **Two places can contradict each other**, and nothing says which one counts.
- **Nobody knows whether a lesson helped.** It is written and never counted.
- **The same idea was designed twice in one week:** as memory here, and as lessons in the history
  work (RFC 0053, amendment 2026-12-23, table `history_lessons`). RFC 0068 makes them one.

## Users

- An agent that holds a role, in any agent program, and the worker or subagent it starts.
- The owner, who wants to say a thing once.
- Later, a team on one network that shares some lessons and keeps the rest.

## What it must do

1. **One home.** A lesson is an entry of the role record. The next holder of the role has it, in any
   folder and any program.
2. **Private by default.** Only its role gets it until somebody shares it.
3. **Shared on purpose:** one lesson, a tag, or everything; with a project, another role, a person or
   a network. Sharing can be ended. What another machine already received cannot be taken back, and
   the product says so before sharing.
4. **It says when it applies:** a file, a command, a tool, or the start of the work. A lesson with no
   "when" is refused.
5. **It arrives late and small:** just before the matching step, at most three at a time, each once in
   a session, and again after the program shortened its conversation.
6. **It has a proof:** the owner's own sentence with the message it stands in, or something that failed and
   then passed. Without the owner's sentence it is a proposal until the owner says yes.
7. **It is counted:** how often its moment came, and how often the same correction came again.
8. **It can be forgotten,** the words too, not only hidden.
9. **It works while the gateway is down.**

## What it is not

- Not a history. What happened is in the history store (RFC 0053). A lesson is one sentence with a
  pointer to it.
- Not a place for state. Decisions, open items and constraints stay the entries they are.
- Not a second rule engine. A lesson that is always true becomes a check in the engines that exist.
- No search by similar meaning. A lesson is given when its "when" fits, never because texts look alike.

## How we know it is solved

| Question | Target |
|---|---|
| A role moves to another folder or agent program | it has all its lessons at the first start |
| A lesson for a command | it stands right before that command, not only at the start |
| Added to one step of an agent | at most 3 lessons, about 120 tokens together |
| Another role asks for a role's private lessons | it gets a count, no words. On one Mac this prevents accidents; it is no wall (RFC 0068, "Limits") |
| The gateway is stopped | lessons are still given and written |
| A forgotten lesson | its words are in no file of ahto or Ahto Term on that machine |
| Did it help | after 4 weeks: for each lesson, given how often, corrected again how often |

The last row is a count and not a promise. Whether lessons lower the number of repeated mistakes is
not proven.

## Order

1. The small first step: lessons of one role, private, given at the right moment.
2. Forgetting, and then moving the existing notes over.
3. The one-clone trial with the SRE role. It comes after step 1 because the agent program keeps its
   notes by repository: in one clone the notes of all roles would mix.
4. Sharing with a project and other roles. Then with a network, once shared trees sync (RFC 0056).
