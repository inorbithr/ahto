---
kind: adr
number: 91
title: A merge go is a kept, device-signed answer naming the exact head, and an outside process re-checks it
status: accepted
date: 2026-12-18
public: true
summary: "An owner's answer unlocks a merge only as a record (signed answer bytes, signature, key id) that `ahto ask verify` re-checks offline against the paired device keys: option exactly Merge or Merge #<pr> under the code merge, repo, PR number and full head sha equal to the ones asked, inside its window. A click that is not signed by a device key unlocks nothing."
---

## Context

An agent or a script can say the owner answered "Merge". Today phone answers are signed (RFC 0052, ECDSA P-256
over SHA-256 of the domain `ahto-phone-answer-v1` and the canonical JSON) and the terminal app checks them
once, then keeps nothing. A click on the Mac is not signed. A merge go that cannot be checked afterwards, by
a process that did not take part, is a claim and not a proof (owner decision 2026-12-18).

## Decision

1. A go to merge is a kept answer: the signed bytes exactly as signed, the signature and the id of the
   signing key. The signed object names the ask id, the chosen option text and, for a merge, the repository,
   the pull request number and the full head commit id, under the dedicated code `merge`, in a closed key
   set. Only the code `merge` unlocks a merge; an ordinary approve under the shared domain never does. The
   option is exactly `Merge` or `Merge #<pr>`. The device shows a merge go with its own fixed label, `repo#pr`
   and the short head, taken from the fields it signs, never the asker's label or title. A go for one head is
   no go for another, and the guard reads the current head itself and merges with
   `gh pr merge --match-head-commit <head>`.
2. The check is one function, `p2p.VerifyAskRecord`, behind `ahto ask verify`. It reuses the signature
   check and the strict walk of the phone answer (`verifyPhoneSigned`, `signedFields`); it is not a second
   verifier. It runs with no gateway and no network, over a file of the paired device keys.
3. The keys are the device keys the person paired (the phone's answer key pinned at the Admit click); the key
   id is the hash a sign-in already commits to (SHA-256 of the key). An unknown key is a refusal. The keys
   file is the trust root: the command opens it once without following a link and refuses a file not owned by the user, one others can write or one in a folder others can write. Where no owner check exists (not unix) it refuses: "no owner check on this platform yet".
   The guard runs `verify`, not the agent, and takes the keys from the node's paired-device store or key ids
   pinned in its own config; a keys file the gated agent can write proves nothing.
4. A Mac answer needs its own device key (a Secure Enclave key behind Touch ID), paired and listed like the
   phone's. Until it exists, a Mac click unlocks no merge.
5. A record has a window (at most 10 minutes) and a nonce; the head binding is the replay rule, since the
   same go for the same head is the same merge.

## Alternatives

- Trust the approvals service's word: the one party that could be wrong is the one that says it.
- A new signature format for merges: two verifiers to keep in step; the phone's form already has the fields.
- Check at the merge guard only: the guard is a gate, not a record; the record is what an audit re-runs.

## Consequences

Term must keep the signed bytes and signature of each answer, and sign Mac answers with a device key, before
a merge can rely on this. A used-nonce list is a follow-up; until then a replay can only repeat the same
merge of the same head.
