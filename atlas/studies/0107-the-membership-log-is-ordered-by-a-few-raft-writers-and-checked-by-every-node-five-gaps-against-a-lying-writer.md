---
kind: study
number: 107
title: The membership log is ordered by a few Raft writers and checked by every node; five gaps against a lying writer
status: proposed
date: 2026-12-14
public: true
summary: "Raft tolerates a writer that crashes, not one that lies. Read on origin/main 6eec19da: entries are signed by admin keys and every node checks them, so a writer cannot forge one, but it can drop or hold entries, show different voters different logs (one liar can fork a group of three or more), choose the order of entries that raced, and nothing compares what voters were shown. The writer already signs a head (the lease answer); it is never compared across nodes. Five fixes, each with its hot path and cost: provable censorship with a writer-set change path, gossip of the lease heads that fails closed on a fork, one act-after window that settles expire, cancel and used, a tombstone plus a signed journal head for local destructive actions, and the same window plus a notice for k compromised holders. None adds a log kind to RFC 0050 step 2. No code until the owner approves."
---

# What was asked

The membership log is checked by every node and ordered by a few Raft writers. Raft survives a crashed writer; it does not survive a lying one. Five gaps were named:

- **G1** censorship and delay: a writer drops or holds approval entries;
- **G2** equivocation: a writer shows different logs to different nodes;
- **G3** reordering: the order of expire, cancel and used entries matters, and the order of approvals does not;
- **G4** a hacked gateway does a local destructive action (for example `RemoveRepository` on its own disk) without an approval;
- **G5** k holders are compromised.

For each: the threat, what exists, the fix (weighing the proposal that came with the question), the hot path it touches and what it costs, and what stays unsolved. And for each, whether it changes the log entry kinds RFC 0050 step 2 is adding. This is design only. **No code until the owner approves.**

# What exists (read 2026-12-14, origin/main 6eec19da)

## Who orders, who signs, who checks

| Piece | Finding | Where |
|---|---|---|
| The writers | The voters of one Raft group, named by the epoch certificate (`Cert.Keys`), at most a handful. The leader is the sequencer. Only voters hold the v2 log: a node outside the voters has no lease and no group (status `NOT_VOTER`). So "every node" today means every voter. | `src/p2p/authority/group.go:52`, `src/p2p/authority/transport.go:51` (`voter`), `cli/identity.go:60-95`, `src/identity/service.go:548` |
| Who signs an entry | An admin key: the CA or a key it delegated, never a writer as such and never a person's credential key. `apply` refuses any other signer. The node key of the gateway that was asked is the delegated admin of a network founded there. | `src/p2p/snapshot.go:696`, `cli/identity.go:105-110` (`svc.Writer, svc.Key = g, nk`) |
| Who checks | Every voter's FSM calls `AppendCommitted`, which verifies the signature, the chain (`prev`), the time rules and `apply`. A refused entry is not stored. | `src/p2p/authority/fsm.go:27`, `src/p2p/snapshot.go:1358`, `:1421` (`take`) |
| Who signs a head | **The writer.** A lease answer is `ahto-lse`, epoch, seq, head hash, the asker's nonce, the network, signed with the leader's node key (Ed25519). It is sent only to a voter that asked, every L/2 (5 s), after a `Barrier`. The CA signs a head only inside a `KindCheckpoint` entry, every `checkpoint_every` entries, and that entry is part of the chain. | `src/p2p/authority/lease.go:325` (`answer`), `:343` (`verifyAnswer`), `src/p2p/authority/group.go:134` |
| What a voter does with a head | `take` refuses a lease if the signed head is not its own head at that seq. This is a check between one voter and the leader. It is never shown to another voter. | `src/p2p/authority/lease.go:247-278` |
| Gossip of heads | **None.** The v1 log has `exchange` (heads and entries trade between peers, `ErrFork`, `ErrDiverged`), but the v2 log reaches voters only through Raft. No message carries a signed head from one voter to another. | `src/p2p/sync.go:54`, `src/p2p/members.go:47-60`, `src/p2p/snapshot.go:1380` |
| Submitting an entry | The gateway that is asked signs the draft and calls `Group.Add`, which commits through Raft on the leader. A draft is positional (its `seq` and `prev` are signed), so it is valid only at one index; a second entry that took the index returns `ErrFork` or `ErrGap` and the service signs again, three tries. A gateway that is not the leader has no forward path in the code. | `src/p2p/authority/group.go:324`, `src/identity/invites.go:74-95` |
| The writer set | Fixed by the epoch certificate: `Cert.Renewal` copies `c.Keys` into the next epoch, and a guardian co-signs only the renewal of the certificate the asking node has installed (`ErrRenewal` otherwise). There is **no built path to remove or add a writer** after founding; the RFC says a group change needs a new certificate, and none is issued. | `src/p2p/epoch.go:144-151`, `src/p2p/authority/cosign.go:83-90`, `src/p2p/authority/group.go:243` (`follow`) |
| The guardian quorum | Request, sign, cancel and expire for three kinds; `maxOpen` = 8 unexpired requests in all; no requester in the request, so **no per-requester cap**. The 4-per-requester and 16-in-all caps are in RFC 0050, not in code. | `src/p2p/quorum.go:61`, `:327-366` |
| A delay and a veto | **Not in code.** `grep` for a delay or a veto in `quorum.go`, `snapshot.go` and `identity/guardians.go` finds none. RFC 0050 states the 48 h guardian delay and the holder veto as a design that reuses "the delay and veto rule of a set change"; that rule does not exist yet. | `atlas/rfc/0050-co-signed-destructive-actions.md:172`, `:450` |
| Log time | Monotone per log, and from reader 8 bounded above by `WallSkew` (5 min) on admission. No lower bound. An expiry is judged at the log time of the entry that tests it. | `src/p2p/snapshot.go:680-700`, `:1407`, `src/p2p/epoch.go:37`; RFC 0050 step 1 |
| Models | `LogV2.tla` with `forkclass`, `MembershipLog.tla` with `fork`, `GuardianQuorum.tla`. None has a writer that shows two voters two heads. | `atlas/specs/` |

## Local destructive actions today

| Action | What it does | Reversible? | Where |
|---|---|---|---|
| `SourceService.RemoveRepository` | Writes a `repositories` row with `removed_run` set and the manifest state Removed (rows stay until a reachability GC), drops the schedule, then **`os.RemoveAll` of the mirror** (the bare clone on disk). | The row, yes. The mirror, no; a repository with a forge is cloned again by sync, one without is lost. There is no restore call. | `src/source/sync.go:87`, `src/syncer/jobs.go:669`, `src/crawl/identity.go:286-326` |
| `FunctionService.Remove` | `os.RemoveAll` of the function's directory, then its runs. | No tombstone. | `src/function/service.go:649-668` |
| `TaskService.RemoveTask` | Appends a `delete` event per task of the subtree; the store is an event log. | Yes in the store (the events stay); no restore call. | `src/task/write.go:396-415` |
| `IdentityService.Revoke`, `RevokeRole` | An entry in the log. | The log is the record; a revoke names one generation. | `src/identity/roles.go:240-267` |
| The gate | `authorize` runs in the gateway process, after the grant check; a process that calls `Server.RemoveRepository` or `syncer.Remove` directly never meets it. | | `src/identity/authorize.go:45-59` |
| The audit journal | Each node writes its own events, one file a day, with `prev` = hash of the line before. **It is not signed**: the code says it shows tampering only by someone who cannot rewrite every later line. | | `src/identity/journal.go:34-44` |

## What is not built yet

RFC 0050 step 2 (the approval kinds `KindAction`, `KindApprove`, `KindApprovalUsed`, `KindHolders`, reader 9) is being built on a branch. On 2026-12-14 no pull request and no `feat/cosign-step2-log` branch existed on the remote (`git ls-remote`, `gh pr list`), so this study reads step 2 from the RFC's text (`atlas/rfc/0050-co-signed-destructive-actions.md`, "Step 2"), and each section below says whether it changes those kinds. The question should be rechecked against the diff once it exists.

## Duplicates found

1. **Three tombstone styles for one idea**: the lake's `removed_run` row (plus an immediate `os.RemoveAll` of the mirror), the task store's `delete` event, and no tombstone at all for functions. One shared "remove, keep, purge later" helper should serve all three (G4).
2. **Two signed statements of a head**: the lease answer (`lease.go:325`) and the CA's `KindCheckpoint` (hash of state, the head is `prev`). They say the same thing (epoch, seq, head) under different keys and are checked in different places. The fork check of G2 should read both through the lease's `HeadAt` comparison, not add a third form.
3. **Two fork detectors**: the v1 `exchange`/`classify` and the v2 `LogV2.append` classify (`snapshot.go:1380`) both decide fork and diverged with the same `classify` rule; G2 reuses that one rule and does not write another.
4. **Two audit trails**: the node journal (`journal.go`, hash chain, unsigned) and the network audit rows read from the log (`audit.go:107`). G4 signs and publishes the journal's head instead of making a third trail.
5. **Duplicate quorum signature checks** already listed in RFC 0050 step 2 (`signQuorum`, `signRekey`, `RekeyCA`), folded there; nothing new here.
6. **A guardian-quorum cap that is not per requester**: `maxOpen` (`quorum.go:61`) and the RFC's per-requester cap are one rule written twice; step 2 should write it once, as a function of the requester.

# What a lying writer can and cannot do

- **Cannot forge an entry.** Every entry is signed by an admin key and checked by every voter (`snapshot.go:696`, `:1421`). It cannot move an author's entry to another place: the signed `seq` and `prev` fix it.
- **Can drop or hold an entry** that was sent to it (G1).
- **Can show two voters two logs.** Raft commits on a majority. With n = 2f + 1 voters, two majorities share at least one voter; if that voter is the liar, both branches are "committed". One liar forks a group of three or more (n = 3: the leader with voter A commits X, the leader with voter B commits Y). Each voter's own checks pass, and the lease check (`applied`) compares the signed head with that voter's own head only, so a leader that signs, per voter, the head that voter holds is never contradicted (G2). Honest code signs one head, so an honest bug shows as a refused lease; a deliberate liar needs altered code, which is the threat.
- **Can choose the order of entries that raced.** Two authors that signed at the same index: the leader picks one, the other gets `ErrFork` and re-signs. Entry time is author-chosen and monotone, so a later entry placed first makes an earlier-stamped one refused (`snapshot.go:683`), and the author re-signs with a later time (G3).

# Gap by gap

## G1. Censorship and delay

**Threat.** A leader that stays leader drops or holds approval entries, so a legitimate action never completes or an approval lapses before it lands.

**The proposal weighed.** Holders submit to any writer; pending entries are gossiped; a node that sees a valid entry not included within N seconds alerts every holder and can trigger a leader change.

**What the code shows against it.**
- A pending entry cannot be gossiped as is. Its `seq` and `prev` are signed, so it is valid at one index and is dead after another entry takes the index. What can be gossiped and compared is the **draft**: the entry's kind, fields and author, without position. A voter checks that the draft would apply (the same `apply` over its snapshot, a dry run) and then watches for an entry with the same draft hash.
- "Any writer" is not built: a gateway that is not the leader cannot commit, and Raft (`hashicorp/raft`) has no forwarding.
- **"Trigger a leader change" has no mechanism for a live liar.** Raft starts an election only when heartbeats stop; a follower cannot depose a leader that keeps sending them, and only the leader may call `LeadershipTransfer`. The only built way out is to remove the writer from the epoch certificate, and no path builds a certificate with a different key list (`Cert.Renewal` copies `c.Keys`; a guardian signs only that exact body, `cosign.go:83`).

**Fix.**
1. **Submit to all voters, not one.** The submitter's gateway sends the signed draft to every voter (typically 3 or 5 frames, only on a write, which is rare) and takes the first commit. A follower that gets a draft **forwards it to the leader it knows** (one new stream on the existing `authority` protocol, voters only). This makes "any writer" true and costs one hop.
2. **A signed receipt.** The leader answers a draft with a receipt: `ahto-rcp`, epoch, draft hash, the index it takes, signed with its node key (one Ed25519 signature, about 20 microseconds, on a write only). A receipt for an index that is later held by another entry, or never filled, is **a signed proof of censorship** that any voter or holder can check with the cert's key. No receipt within the submit timeout (5 s, the existing `commitWait`) moves the submitter to the next voter.
3. **Voters watch the draft.** Every voter that received the draft starts a timer of N = 2 lease terms (20 s). If the draft still applies and no entry with its hash is in the log at the end, the voter writes an alert (audit event on this node, a status line, a phone item through the phone link of RFC 0052) to every holder. This is off the log.
4. **Leader change, in two steps.** (a) *Fast and local:* an honest voter **mutes** the leader's `AppendEntries` heartbeats and `RequestVote` for a back-off (10 minutes) using the gate the layer already has (`Layer.Gate`, `transport.go:34`), so an election runs without it. A voter mutes only on its own evidence (a draft it holds, which applies, not committed in N), so honest voters converge without a message and one voter cannot depose a leader alone: muting by a minority partitions the minority. (b) *Durable:* the writer set must be changeable. A guardian quorum request of a new kind that names the new key list; once k guardians sign it, the next certificate is built from that list (the guardian's `renew` accepts a body that differs only by a completed request). This is the one place a log kind is added, and it is not part of step 2.

**Hot path and cost.**
- Hot path touched: the write path (`Group.Add`, `Service.write`) and the lease round. **The per-call path is untouched**: `authorize` reads an atomic snapshot (17 to 21 ns, 0 allocs, `BenchmarkAuthorizeV2`, study 0023).
- Per write: n submit frames plus n receipt checks, each frame under 300 bytes; one signature by the leader. No new lock on the apply path; the voter's timer is one `time.AfterFunc` per pending draft, at most a cap of 16 per voter, dropped when the entry lands.
- Mute: one atomic pointer read in the gate that each handler already calls (`voter`), no allocation.

**What stays unsolved.** A leader that is the only voter that received the draft (the holder could reach no other) cannot be proven wrong. If a majority of voters are the liar's accomplices, mute and alert achieve nothing, and the guardians' path is the cure (slow, human). Repeated censorship by rotating leaders needs the writer-set change, which is a later chunk. A leader that commits a draft but reorders it after later ones is G3.

**Step 2 kinds.** No change. Drafts, receipts, mute and alert are off the log. The writer-set request (4b) is a quorum kind that comes after step 2 and needs its own reader.

## G2. Equivocation, a forked log

**Threat.** A leader shows voter A branch X and voter B branch Y. Each voter's checks pass.

**What exists.** The leader signs a head per lease answer, with its node key (the writer signs, not the CA). Voters never compare. The CA signs a head only every `checkpoint_every` entries, inside the chain.

**The proposal weighed.** Signed log heads gossiped between all nodes; two signed heads at one index stop marked actions and alert. The heads **are already signed** (by the writer, in the lease answer), so no new signature is needed. The proposal is right and needs no new signed object.

**Fix.**
1. A new stream `/ahto/<id>/heads/1.0.0` on voters only. Every lease round, a voter sends **the last lease answer it took** (as received, about 150 bytes) to the other voters (n is 3 to 5, so all pairs; above 7 voters, three random peers). The receiver replies with its own last answer.
2. **Cheap gate first.** The receiver checks `(epoch, seq)` against its log with `HeadAt(seq)`. A match needs nothing else (it learns nothing). Only on a **mismatch** does it verify the signature (`verifyAnswer`, about 50 microseconds, once). For the tip `HeadAt` is a field read; for an older seq it hashes one entry.
3. **Proof of equivocation** is two answers, both valid under the same leader key, with the same epoch and seq and different heads (or one answer against the entry chain this node holds). It is self-contained and verifiable by anyone with the certificate, so it can be shown to a holder, a guardian or an auditor.
4. **On proof, fail closed.** The node drops its lease (store nil in `Lease.grant`, so the per-call check `Leased` costs no extra read), refuses a new one, **ignores `serve_last_verified`**, executes no marked action, raises the alert, and keeps the proof on disk. The flag clears only when an admin or the guardians act (removal of the writer, G1 step 4b). This reuses the lease as the one "may this node serve" switch.
5. Finding where the branches part reuses `exchangeBack` and `classify`, as the v1 log does.

**Hot path and cost.**
- Hot path: the lease round only (every 5 s), not `authorize`. Messages: 2 frames per pair per round, 12 frames per round at n = 3 to 5 in total (about 2 KB per 5 s for the whole group). Happy path per received answer: one `HeadAt`, zero signature checks, zero allocations if the frame buffer is reused (it is a fixed `answerHdr + network + 64` size).
- On a fork: one verify, one write of the proof.

**What stays unsolved.** Prevention: this detects, within one round, a fork that two honest voters can compare. A fork whose branch members never talk (a partition lasting longer than the lease) is found when they meet; marked actions on each side stop at lease loss. If the liar and its accomplices are a majority of voters, honest voters are a minority and can only alert. A non-voter node has no log to compare; when the v2 log reaches non-voters, they receive heads on the same stream.

**Step 2 kinds.** No change. The heads stream is not a log entry; the proof is a file and an event.

## G3. Reordering of expire, cancel and used

**Threat.** A writer chooses the order of entries that raced. Approvals are a count, so their order is harmless. The rest is not.

**The rules.** Entry time is author-chosen, monotone, and bounded above (reader 8); expiry and "open" are judged at the log time of the entry that tests them. A request id is the hash of its own entry, so an id is never reused.

| Pair | Either order gives | Rule to write |
|---|---|---|
| approve and approve | the same count; who completes is irrelevant, the executor acts | none; counts distinct live persons (RFC 0050) |
| approve and cancel | cancelled either way (an approve after a cancel is refused, one before is void) | **a cancel is final**: a cancelled id never reopens; an approval of a closed request is refused |
| approve and expire | an approve stamped after the expiry is refused; one before counts. A writer that holds the approve until a later entry exists makes it refused (time must not go back), and the author re-signs with a later time, which is refused if past the expiry | **fails closed**: a delay can only lose an approval, never extend one; the lag residual of step 1 stays |
| used and used | the second is refused (single use) | none |
| **used and cancel** | **the order decides**: used first, the action runs; cancel first, it does not | **the act-after window (below)** |
| **used and holder-set change, or revoke of an approver's credential** | the same: the order decides | the same window |
| request and expire of a *different* request | frees a slot or not | none; caps are checked at the entry's own time |

**Fix: one act-after window.** A used entry (`KindApprovalUsed`) does not let the executor act at once. It names the log time it was written; **the executor acts only when its wall clock and its newest taken head are both at or past `U.time + D`**, where D is a constant per class (class D and class W below), and **an entry that voids the request (a cancel by any holder, the requester or an admin; a change of the holder set; a revoke of a counted approver's credential) is valid while `log time < U.time + D`, and then voids the use**. So a cancel that lands within D wins whatever its order against the used entry, and the writer's choice among racing entries no longer decides the outcome. The executor also requires a lease taken within L before it acts, so its view is no older than 10 s.

```mermaid
sequenceDiagram
    participant H as Holder
    participant L as Log (ordered by the writer)
    participant E as Executor
    E->>L: used entry (time T)
    Note over L,E: window D: a cancel, a holder-set change or a revoke voids it
    H->>L: cancel (time T + d, d < D)
    L-->>E: head with the cancel
    E->>E: at T + D, checks the head: voided, does not act
```

**Values (proposals).** D = 60 s for class D (remove, revoke), and a longer window for class W (policy, grants, invites, guard keys) of the order of 15 minutes, which is also G5's veto window. The floor is 30 s (a lease round plus the heads round plus slack, so every voter holds a cancel). The classes come from the method table, not from a field, so the window needs no new field in the request.

**Hot path and cost.** The apply path of approval kinds (cold: writes only) and the executor's act path. One comparison against a constant per used entry; the executor waits D once per destructive action. No change to `authorize`. For class D, D is a deliberate delay on a rare action; it is the cost of the veto.

**What stays unsolved.** A leader that withholds the cancel for the whole window (G1) still wins; G1's receipt and mute make that visible, not impossible. A restore of the whole log to an older head is the limit RFC 0050 already states.

**Step 2 kinds.** No new kind and no new field. It does change **two apply rules inside step 2's own kinds** (used and cancel). It is cheapest to put them into step 2 now; if step 2 merges first, they arrive as an additional rule under the next reader, and a used entry written before it is read as window 0. No network holds such an entry (the gate is dark), so there is no old data to migrate.

## G4. A hacked gateway does a local action without an approval

**Threat.** The process on one gateway, or the box, is compromised, and its attacker deletes a repository or a function without a request.

**What exists.** `authorize` is in the same process as the services it guards. A caller of `syncer.Remove` or `function.Server.Remove` directly skips it. The mirror and the function directory are deleted at once (`os.RemoveAll`); the lake row and the task events are kept. The journal that would show the action is local, hash-chained and unsigned.

**Prevention is impossible on the compromised box** (the attacker can edit the gate). The aim is **detectable by others and recoverable**.

**The proposal weighed.** Every node audits that each executed marked action has a matching used entry; local destructive actions become a tombstone with a delay.

**What the code changes about it.** The audit cannot see an action that the box does not report, so it is only as honest as the box. It catches the **partial** compromise (a bug, a stolen session, a hacked process whose reporting is not rewritten) and does not catch a full compromise of the box; that is stated, not hidden. The tombstone part is better than proposed because the lake already holds most of it.

**Fix.**
1. **One tombstone helper.** "Remove" moves the data aside instead of deleting: the lake mirror and the function directory are renamed into a `trash/<id>-<time>` folder on the same file system (one `rename`, O(1)), the lake row keeps `removed_run` (already built), the task events stay. This replaces `os.RemoveAll` at `crawl/identity.go:322` and `function/service.go:656` (the three tombstone styles become one rule). A restore call per kind puts the data back (for a repository, clear `removed_run`; a restore does not exist today).
2. **Purge only with a matching used entry.** The purge runs when a used entry names this target and its window D has passed. **A tombstone with no matching used entry is never purged by the node.** It stays, raises an alert after the window, and is purged only by an admin's explicit action (itself marked). So a skipped gate leaves a reversible tombstone, not a loss.
3. **Sign and gossip the journal's head.** Every heads round (G2), the node adds `(journal seq, journal head hash, count of marked actions it did)`, signed with its node key. Another voter compares the count with the number of used entries that name this executor: **more actions than used entries raises "acts without approval"** with the node named. The journal slice is fetched only on an alert (the existing audit read), so the happy path moves 40 more bytes per round.
4. **Recoverable off the box.** What a tombstone cannot give against a root attacker is a copy elsewhere. A repository with a forge is re-cloned by sync; a repository without one has no other copy, so the RFC records this as a stated limit and offers a backup rule (an admin choice, not built here).

**Hot path and cost.** The rpc dispatch of class D rpcs (rare): one `rename` instead of a recursive delete (cheaper than today, then later one purge); one journal write that the gateway already makes; disk held for the tombstone window (the size of the removed mirror; the bounded cost). No allocation on `authorize`. The heads round gains 40 bytes and one comparison.

**What stays unsolved.** A root attacker rewrites the journal, the counts and the trash together: invisible. Only the off-box copy and the alert on a node that stops reporting (a missing heads message after two rounds) help. Prevention needs the gate outside the process (a separate signer, a hardware key), which is out of scope.

**Step 2 kinds.** No change. The journal head rides the heads stream; the matching is against the used entries step 2 already adds.

## G5. k holders compromised

**Threat.** k holders (or k stolen approval keys) approve an action together. This is inherent to a k-of-n scheme.

**What exists.** Approvals are k distinct persons' signatures, the requester never counts, and the log shows who approved (RFC 0050). `maxOpen` = 8 in code, 4 per requester and 16 in all in the RFC (not built). No delay and no veto in code (above).

**Fix (mitigate, do not claim to prevent).**
1. **The class W window.** The longest D of G3 for class W, so the other n - k holders have time to see and cancel. A cancel by any holder or admin within D voids the use.
2. **A notice to every holder on every approval that lands**, and again when a used entry lands: an audit event on each node and a phone item (RFC 0052 phone link), sent by the voter that applied the entry (apply already runs on every voter; the notice is a call out of it, not in it, so apply stays deterministic). A holder who is offline sees it at the next sign-in, and the window must be longer than a working night for class W; this is why 15 minutes is a floor and the owner may want hours for policy and admin grants.
3. **Per-requester caps**, written once in step 2's cap function: 4 open per requester person, 16 in all, one open request per target and method (a flood of identical requests is refused).
4. **Rate on approvals per holder** (an approval is a log entry, so a stolen key that signs hundreds is visible): the node alerts when a holder signs more than 3 approvals in 10 minutes. Off the log.

**Hot path and cost.** The write and apply path of approval kinds: the notice is one enqueue after apply, not a wait. Cost per approval: n audit events and at most n phone items. No per-call cost.

**What stays unsolved.** k holders who are really compromised and not cancelled in time. The veto depends on an uncompromised holder seeing the notice within the window. The guardians can replace the holder set after their delay, which is also what a cancelled-and-repeated attack needs. This is the cost of any k-of-n scheme; the window, the notice and the caps make it slower and visible.

**Step 2 kinds.** No change. The caps are one rule in step 2's `openQuorum` (a requester argument), not a kind.

# Summary

| Gap | Fix | Hot path | Cost | Step 2 kinds |
|---|---|---|---|---|
| G1 | submit to all voters, follower forwards, leader receipt, voters watch the draft, mute the leader, later a writer-set request | write path, lease round | n frames and one signature per write; a timer per pending draft; per-call untouched | none changed; the writer-set request is a later kind |
| G2 | gossip the lease answers on a heads stream, compare by `HeadAt`, verify only on mismatch, drop the lease on proof | lease round | 2 frames per pair per 5 s (about 2 KB per round for the group); zero allocations and no signature check on the happy path | none |
| G3 | the act-after window: a cancel, holder-set change or revoke within D voids a used entry; the rest is order-free or fails closed | apply of approval kinds, executor act | one comparison; the executor waits D once | none; two apply rules inside step 2's kinds, best in step 2 |
| G4 | one tombstone helper, purge only with a matching used entry, signed journal head with an action count on the heads stream | dispatch of class D, heads round | one rename in place of a recursive delete; disk held for the window; 40 bytes per round | none |
| G5 | class W window, notice to every holder, per-requester caps, rate alert | apply of approval kinds | n audit events and phone items per approval | none |

# Order of work (proposed, after approval)

1. G2 first: it adds no kind, no rule in step 2, and fixes the largest hole (heads that no one compares). A model first: extend `LogV2.tla` with a leader that signs two heads, and check that two voters that exchange answers detect it.
2. G3 into step 2's apply rules, if step 2 is still open; else as the step after it.
3. G4's tombstone helper (lake, function), then the journal head.
4. G1's receipt, forward and mute; the writer-set request last (it is a new quorum kind and a certificate change, so it waits for step 2).
5. G5's notice and rate alert with the phone link.

# Not proven

Nothing here is built or measured. The costs are counts from the code (frame sizes, signatures, reads), not benchmarks; a build needs the existing benches (`BenchmarkAuthorizeV2`, `BenchmarkAppendV2_100k`, the lease tests) before and after. The claim that one liar forks a Raft group of three is from the commit rule, not a run; the model run in step 1 of the order above is what proves it. The step 2 diff did not exist on 2026-12-14.

# Questions for the owner

1. The windows: D = 60 s for class D and 15 minutes for class W, as a floor of 30 s. Longer for class W?
2. Does a tombstone with no matching used entry stay until an admin purges it, with no automatic purge at all (proposed)?
3. Is the leader mute (G1 step 4a) acceptable as a local, evidence-based action of an honest voter, or must a removal always go through the guardians?
4. G2: fail closed on proof for every marked action and for `serve_last_verified` too (proposed), or only for marked actions?

# G2 model run (2026-12-14)

The first step of the order of work: a TLA+ model of G2, run before any code. File `atlas/specs/LeaderFork.tla`, checked with `mise run spec:check LeaderFork` (TLC 2.19, one worker, a Mac; 6 cfgs, about 15 s together). Read the header of the module for the abstractions (perfect signatures, one liar that is the leader, no colluding voters, a synchronous exchange round standing for the 5 s lease round).

## Model

A group of n voters (n = 3 and n = 5), one of them the leader. The leader signs answers `(epoch, index, head)`; a head covers its prefix, so a voter's log is a branch and a tip. A lying leader shows each voter only the branch that voter holds (the worst case for the fix). With the fix on, the honest voters swap their last answer once per round; two answers at one index with different heads, or one answer whose index a voter's log reaches and whose head is not the head of that log, are a proof; a voter with a proof, or shown one by a peer, drops its lease, stops accepting marked actions and mutes the leader.

## Results

| Cfg | Voters | Expect | Result | States generated / distinct | Time |
|---|---|---|---|---|---|
| `LeaderFork` | 3, 2 indexes, 4 rounds | invariants hold | ok | 486,993 / 43,296 | 3 s |
| `LeaderFork.five` | 5, 1 index, 3 rounds | invariants hold | ok | 533,583 / 16,332 | 6 s |
| `LeaderFork.honest` | 3, honest leader, 2 epochs | invariants hold | ok | 2,006 / 458 | 1 s |
| `LeaderFork.off` | 3, exchange off | `NoSplitAccepting` violated | violated, 8 steps | 1,065 / 304 | 1 s |
| `LeaderFork.norelay` | 5, 2 indexes, proof not shown to peers | `NoSplitAcceptingAny` violated | violated | 142,610 / 21,233 | 4 s |
| `LeaderFork.uncommitted` | 3, honest leader signs an uncommitted head | `NoFalseProof` violated | violated | 553 / 244 | 1 s |

The invariants (kept cfgs):

1. Without the exchange a fork goes undetected (`LeaderFork.off`): the leader signs x and y at one index, shows x to one voter and y to the other; each is committed with the leader (a majority of 3), both accept marked actions for ever and no check ever compares them. This confirms the claim "one liar forks a Raft group of three" that the Study had only from the commit rule. For n = 5 a liar forks only with two honest voters on each branch (a branch needs a majority with the leader).
2. With the exchange on, `NoSplitAccepting` (and the stronger `NoSplitAcceptingAny`, without the commit condition): from two rounds after the fork, no two honest voters accept marked actions on different heads at one index. Holds for n = 3 and n = 5 under the synchronous-round assumption.
3. `NoFalseProof`, `NoFalseDead`, `NoFalseMute`, and with an honest leader `HonestLeaderNeverMuted`: a proof, a lease drop or a mute exists only if the leader really signed two heads that cannot both be applied. An honest leader over two epochs is never muted.

## What the model changes in the G2 design

1. **The proof must be shown to the peers, and it must be checkable without the receiver's own log.** `LeaderFork.norelay` finds that two voters at different log lengths do not detect the fork alike: the voter with the longer log compares the other's answer with its own entry chain and fails closed; the voter with the shorter log cannot compare an answer beyond its tip and never learns. Then a voter the leader feeds later accepts beside it. The fix: the voter that found the proof sends it on the heads stream (the answers plus the entries between the two indexes, small and verifiable by anyone with the certificate), and every voter that verifies it fails closed. Study step 4 said "fail closed on proof" for the finder only; it now says "and show the proof to the peers". Step 3 ("a mismatch is checked only against this node's `HeadAt`") also needs the second form: an answer at an index beyond the receiver's tip is not a mismatch, it is skipped.
2. **A lease answer must name only an applied (committed) head.** `LeaderFork.uncommitted`: if an honest leader ever signs a head that Raft later replaces (a new epoch writes another head at that index), the comparison reads it as equivocation and honest voters fail closed and mute an honest leader. The code today signs the applied head (`lease.go`, "applied"); the build must keep a test that the answer never names an uncommitted tip. Adding the epoch to the proof does not help, because the replaced head belongs to an older epoch that the voter's chain also holds; only the applied rule does.
3. **The guarantee is "within one exchange interval after the fork, plus the round it falls in".** The model counts two rounds; in the code that is two lease rounds (10 s at the default), not one. The claim assumes the exchange completes before the next round; an asynchronous or partitioned exchange widens it, as "What stays unsolved" already says.
4. **Detection is by honest voters only.** The model has no colluding voter; with the liar's helpers a majority the honest voters can only alert (unchanged).

## Not proven by the model

Raft's own overwrite of a voter's uncommitted entries, lease expiry and renewal, message loss and delay, signature cost, and two or more leaders at once are not modelled. Five voters were checked with one index, three voters with two; a larger group and more indexes are not covered by the run. The model checks the design, not `src/p2p`: no test ties it to the code, which does not yet send heads.
