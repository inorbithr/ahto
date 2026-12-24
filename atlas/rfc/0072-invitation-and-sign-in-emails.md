---
kind: rfc
number: 72
title: Invitation and sign-in emails through a generic SMTP setting
status: accepted
date: 2026-12-23
public: true
summary: "A gateway can send email through any SMTP submission server, off by default, with TLS required. First step: mail an invitation that an admin creates, to one address the admin types. A short-lived sign-in code by email is a later step. Google Workspace is our case, through its SMTP relay service. Nothing is built."
---

# Invitation and sign-in emails through a generic SMTP setting

PRD 0017. Extends RFC 0059 (which names "an email code later") and keeps the rule of RFC 0014 (2026-12-08): no bare
sign-in link by email.

Diagram: art-933c19ee542ee05468ce (artifacts/diagrams/gateway-mail-sender-parts.json)
Diagram: art-f45ce9599a08f35ffc3a (artifacts/diagrams/sign-in-by-emailed-code.json)

## Asked

Send invitation and sign-in emails from a no-reply address on the operator's own domain, through Google's sending
service. No SMS. A mailing list is not part of this. Anybody who runs a gateway can use the setting; without it the
gateway behaves as before.

## What exists (ahto main at 371e6707, read 2026-12-23)

No code sends mail. Searched the tree for `smtp`, `net/mail`, `sendmail`, `mailer`, `magic link`, `sms`, `starttls`,
`mailhog`, `mailpit` and `email`, and `go.mod` and `.env.example` for a mail entry. The email hits are git authors,
secret scanning, provider profiles and the invitee field below.

| Existing | Where | Used for |
| --- | --- | --- |
| Invitation: 32 random bytes, hash kept, used once, 7 days (30 at most), admin only | `CreateInvite`, `PeekInvite`, `AcceptInvite` in `src/identity/invites.go` | what gets mailed |
| Link `<origin>/invite#<token>`; the admin copies it by hand | `inviteLink`, same file | today the only way it reaches a person |
| Optional 6-digit code, 5 tries, only a salted hash kept, told over another channel | `require_code`; `newCode`, `matches` in `src/identity/invitemeta.go` | second factor; the sign-in code |
| `invitee_email`, shown to admins only, dropped 7 days after the invitation ends | `invitemeta.go`, `pruneInvites` | the recipient |
| Request limits per step and client address, in memory | `throttled` (`service.go`), `inviteThrottled` (`invites.go`), `protocol.NewLimiter` | not enough for sending, see Limits |
| Single-use challenge bound to network and origin, signed by a passkey | `challenge`, `spend` (`service.go`), `assert` (`webauthn.go`) | the proof for `send_email` |
| List and revoke an invitation, API only | `GET /v1/identity/invites`; `POST /v1/identity/revoke` with `invite_id` | undoing a send |
| A secret from a file, an environment variable or a command | `adapters.Secret` (`src/adapters/secret.go`); `client_secret_file` in `src/identity/settings.go` | the SMTP password |
| Settings hidden in the UI, and keys locked against it | `src/settings/settings.go`, `Locked` in `cli/settings.go` | protecting `mail.*` |
| Sign-in by passkey, device key, Google or GitHub | `src/identity` | unchanged; no password anywhere |

## Which emails

| Email | When | Recommendation |
| --- | --- | --- |
| Invitation | an admin ticks "send by email" while creating it | **first step** |
| Sign-in code (no link) | a person who accepted a mailed invitation asks for it | later, after an owner decision; off by default |
| New device notice | a key is added to a person | later; needs the same stored address |
| Anything else (news, digests, alerts) | never here | not part of this |

**First step: the invitation only.** `CreateInvite` gets `send_email` (field 10). It has to happen at creation,
because the token is not kept: there is no later "resend", only a new invitation and a revoke of the old one. No
request without a signed-in admin can send anything. This is the identity invitation (`/v1/identity/invites`), not the
P2P network's (`/v1/p2p/networks/{network}/invites`, with its own `RevokeInvite`).

**Who may cause it.** "Admin only" is not enough: a program that holds an admin's session or key is an admin too.

- `send_email` needs a passkey signature (user presence and verification) over a challenge made from this request:
  recipient, grants, `ttl`, access time, code yes or no. It binds them as today's nonce binds network and origin, and
  is spent once, as a sign-in's is. So one proof is one mail, and a session taken over cannot reuse it.
- A device-key proof does not count, because a program makes one by itself.
- A new passkey does not count either. `AddCredential` takes any proof of the last five minutes, a device key's too,
  so a program with an admin's device key could add its own software passkey, or invite a new admin and join as
  them. A passkey proves a send only once it has been in the log for 24 hours, the founder's too.
- The admin role waits as long. `GrantRole` takes a device-key session, so such a program could make a member it
  controls an admin whose passkey is weeks old. Both the passkey and the person's `network.admin` must have been in
  the log for 24 hours.
- The passkey must belong to the person of the session. `assert` answers whichever live person signed, so the caller
  compares the two and refuses when they differ.
- The snapshot keeps no time for a credential or a grant, so the age is read from the log entry that gives the
  role or the passkey now: one taken away and given again counts from the second giving, with a test for that order.
  An age that is not known refuses. The entry's time is the word of the node that signed it; the log only refuses one
  before the entry ahead of it or in the future, so a node with a delegated signing key is outside this rule.
- The refusal names the reason and the way out: "this passkey is new; it can send invitations from <time>. Until then
  copy the link and send it yourself", and the same for a new admin role.
- The journal and the admin's list show every new admin passkey, and every send with person and credential.
- ahto checks no attestation by default, so a software passkey that has waited 24 hours passes. The real lock is
  attestation roots in the network's passkey policy, where they are set.

No approval step exists for invitations, so none is reused.

**The code.** The mail holds the whole key, so every mailed invitation also needs the 6-digit code, told over
another channel and never mailed. An admin may leave it off only when the grants are read-only (`readOnly`, decided
on the grant bits, not on a role name). A mailed invitation lasts 72 hours at most (unset is 72 hours); a longer
`ttl` is refused, not shortened. A coded invitation raises the log's minimum reader version once, as today.

**Sign-in code, later.** The log carries no email address. When a mailed invitation is accepted, the node would keep
a keyed hash of the address beside the person, in a local file, never in the log. The person types the address, gets
a code, and types it in the same browser to add a passkey or device key. It goes through the same sign-in rules as
other sign-ins. Never for admins or network admins. A mailbox then becomes a way into the account, which is why this
needs its own switch (`mail.sign_in_code`).

It is not approved by this RFC and needs its own security review. Two threats are open: a stranger can use up a
person's limit and so lock them out; and a person can be talked into reading the code to whoever started the sign-in.

## The sender

```yaml
mail:
  from: no-reply@example.com
  link_origin: https://ahto.example.com   # https, one of the gateway's origins
  smtp:
    host: smtp-relay.gmail.com            # empty (the default) = mail is off
    tls: starttls                         # default, port 587; or implicit, port 465
    user: mailer@example.com              # optional, together with password
    password: {file: /etc/ahto/smtp-password}   # or {env: ...} or {command: [...]}
```

A new small package `src/mail`, standard library only.

- **TLS.** `starttls` or `implicit` (TLS from the first byte); there is no plain mode. Our code checks the TLS state
  before it signs in, because Go's `smtp.PlainAuth` sends the password without TLS to `localhost`, `127.0.0.1` and
  `::1`. No STARTTLS offered means no send. TLS 1.2 at least, `ServerName` is the configured host.
- **Secret.** An `adapters.Secret`, held masked; an unreadable or empty value is an error that names the key, never
  the text. A password file joins the sandbox's protected files. The variable named by `env` is removed from every
  child environment, also when a repository's checks file or an agent's list names it.
- **Locked.** All `mail.*` keys, the three secret forms included, are refused by the settings UI and API: whoever
  changes the host receives the password, and `command` runs a program.
- **Link.** Built from `mail.link_origin` only, never from the request's `Origin`. It is checked at start (`https`,
  one of the gateway's origins); without it `send_email` is refused. The HELO name is the domain of `from`.
- **Address.** Accepted only when `net/mail` parses it back to exactly the input: no name, no quotes, no address
  literal, ASCII only at first.

## Google: relay service or smtp.gmail.com

Read 2026-12-23: [SMTP relay](https://knowledge.workspace.google.com/admin/gmail/advanced/route-outgoing-smtp-relay-messages-through-google),
[sending from apps](https://knowledge.workspace.google.com/admin/gmail/send-email-from-a-printer-scanner-or-app),
[sending limits](https://knowledge.workspace.google.com/admin/gmail/gmail-sending-limits-in-google-workspace),
[app passwords](https://support.google.com/accounts/answer/185833?hl=en),
[less secure apps](https://knowledge.workspace.google.com/admin/sync/transition-from-less-secure-apps-to-oauth),
[copies in Sent](https://support.google.com/mail/answer/78892).

| | `smtp-relay.gmail.com` | `smtp.gmail.com` |
| --- | --- | --- |
| Admin turns on | the SMTP relay service rule | 2-Step Verification for the account |
| Sign-in | allowed IP addresses, or account and password over TLS, or both | account and app password |
| Sender | registered users, or any address in the domains (no user needed) | the account or a verified "send as" alias |
| Limit per day | 10,000 messages per registered user; more per organisation | 2,000 per user |
| Copy in the mailbox | none expected | Gmail files sent mail in Sent, so every link would be stored there |
| Google's ranking | recommended | second option |

**Recommendation: the relay service.** Rule: "Only addresses in my domains", "Only accept mail from the specified IP
addresses" (the gateway's), "Require SMTP Authentication", "Require TLS encryption". The sign-in uses an app password
of an account that holds nothing else, since that password also opens its mailbox. It gives a plain no-reply sender,
no stored copy of the links, and two locks where the second option has one. Both services offer 587 and 465.

## Security

| Threat | Rule | Test |
| --- | --- | --- |
| A stranger makes the gateway send mail | invitations: admin only. Sign-in code: only to a stored, bound address | anonymous and member calls leave the receiver empty |
| A program with an admin's session or key sends | a passkey signature over this request; journal holds person and credential | device-key proof, changed request and second use are refused |
| Such a program makes itself a passkey | a passkey proves a send after 24 hours in the log; new admin passkeys are shown | a device-key session adds a passkey and sends at once: refused; the same through a new admin made by invitation; a member with an old passkey is made admin and sends at once: refused; a passkey of another person than the session's: refused |
| Probing which addresses are known | invitations look up nothing. The code request gives the same answer and sends after answering | same body and status for known and unknown |
| Flooding a person, a domain or our reputation | the limits below | each limit with a fixed clock, local and public node, across a restart |
| Guessing or reusing a sign-in code | 6 digits, 10 minutes, 5 tries, one use, a new code ends the old | expired, sixth try, second use |
| A link taken from a mailbox | 72 hours at most, works once; code needed unless the grants are read-only | longer ttl refused; write grants without code refused |
| A mail scanner opening the link | the token is in the fragment, looking does not spend it, accepting needs a key | peek twice, then accept |
| Header injection, a second recipient | the address rule above; control characters refused; no request text in any header | CR, LF, `Name <a@example.com>`, quoted, `[192.0.2.1]`, two addresses, long input |
| A fake message written through a name | the mail holds no name and no free text from the request | hostile `display_name` and `invitee_name` appear in neither the plain nor the HTML part |
| A poisoned link | origin from the setting only | forged `Origin` header; `http` or foreign `link_origin` |
| Codes, links or addresses in records | journal and log hold `a***@example.com` and an outcome class; no code, link, token or server reply text | send and fail, then search log, journal, debug store and crash records |
| The password read in settings or on the way | TLS checked before sign-in, secret masked, keys locked, variable not passed on | receiver on 127.0.0.1 without STARTTLS gets no password; each key refused by UI and API; child environment |
| A third party learns address and link | said where the setting is described (below) | step 2 holds the sentence |

**No names, and why.** The sender's name cannot come from the log: the log keeps no person's name except the founding
person's id, and `AcceptInvite` keeps none on purpose. So the mail names nobody. If a name is ever added, it comes
from the node's own record, never from the request, and is left out when it holds `/`, `:`, `@` or a dot between
letters or digits, because mail programs turn such text into links, in plain text too.

**Third party.** `docs/identity.md` will say: "With mail on, the sending service and the receiver's mail provider see
the address and the invitation link." This is the first time ahto gives a person's address to a third party, so the
admin is told where the setting is described.

### Limits

The existing limiters do not fit: `throttled` does nothing on a node that is not public, the client address is empty
for local callers, and counts are lost on restart. Sending gets its own counts, on every node, in a node-local file.
Every attempt counts, failed ones too. If the file cannot be read or written, nothing is sent: counts never start
again at zero (tested with an unreadable, a damaged and a read-only file). Recipients are compared in lower case without a `+tag` (the mail still goes to
the typed address) and stored as a keyed hash. Proposed:

| Counted per | Per hour | Per day |
| --- | --- | --- |
| admin | 10 | 50 |
| recipient | 3 | 10 |
| recipient domain | 20 | 100 |
| gateway | 30 | 200 |

A public node mails a signed-in admin's invitations within the same limits. The sign-in code stays off on a public
node until its review; it would add a limit per client address.

## What an email holds

Plain text and a simple HTML part with the same words. No images, no remote content, no tracking, no rewritten links.

> Subject: You are invited to a network on ahto
>
> An admin invited you to a network on ahto at ahto.example.com.
> Open this link to join. It works once, until 26 December 2026, 14:00 UTC:
> https://ahto.example.com/invite#...
> The sender will give you a 6-digit code separately.
> If you did not expect this, ignore this email.

The code line is absent only for a read-only invitation without a code. The later sign-in email:

> Subject: Your sign-in code
>
> Your code is 000000. Type it on the page where you asked for it. It works once, for 10 minutes.
> If you did not ask, ignore this email. Nobody will ask you for this code.

## When sending fails

The order is: the log takes the invitation, then the send. The send has its own 10 seconds and is not cancelled when
the client leaves. There are three results:

| Result | When | Then |
| --- | --- | --- |
| `sent` | the server accepted the message | nothing to do |
| `not sent`, with a class (limit, cannot connect, TLS, sign-in refused, rejected) | it failed before the message could have been accepted | the answer still returns link and code; pass them on by hand |
| `not known` | the answer was lost after `DATA` began | it may arrive; wait for the person, or revoke and invite again |

One retry, only before `DATA`, on a connection error or a 4xx reply. There is no queue: it would have to store the
link. The answer carries the invitation's id and says how to revoke it.

A client that gives up during the 10 seconds has an invitation that exists and whose token and code it never saw. The
admin finds it with `GET /v1/identity/invites` (recipient, creator, state, and the send result, which the node keeps
beside the address), revokes it with `POST /v1/identity/revoke` and its `invite_id`, and creates a new one. No CLI
command or UI page lists or revokes these today; step 3 adds that to the UI.

For a sign-in code the person sees the same answer either way and can ask again within the limits.

## Steps, one PR each

| Step | Holds | Tests, all against a receiver inside the test, no real mail |
| --- | --- | --- |
| 1 | `src/mail`, the settings, `.env.example`, locked and protected keys | both TLS modes, no plain, sign-in, refusal, timeout, lost answer, address cases; off by default |
| 2 | `send_email`, the request-bound passkey proof and passkey age, templates, limits, journal, `docs/identity.md` | the table above; a gateway without the setting is unchanged and `send_email` is refused |
| 3 | UI: checkbox (hidden when mail is off), with a note to announce the mail and give the code another way, since the mail names nobody; invitation list with revoke. No CLI flag: it signs in with a device key | running app against the local receiver |
| 4 | one real test mail, only after the owner allows it | SPF, DKIM and DMARC pass in the received headers |
| later | sign-in code, then the new device notice | the code rows of the table |

## What the operator does in Google

No agent creates, reads or copies the password.

1. Make an account only for sending: no Workspace admin role, owner of no file, group or calendar. Decide the
   no-reply address; consider a subdomain of its own (such as `mail.example.com`), so that its reputation and DNS
   records stay apart from people's mail.
2. Turn on 2-Step Verification for it and [create an app password](https://support.google.com/accounts/answer/185833?hl=en).
3. Put the password in the file named in the settings, readable by the gateway's user only.
4. In the Admin console: Apps, Google Workspace, Gmail, Routing, SMTP relay service, with the rule above. It can take up to 24 hours.
5. [Set up DKIM](https://knowledge.workspace.google.com/admin/security/set-up-dkim?hl=en); at least 48 hours after SPF and DKIM work, [add DMARC](https://knowledge.workspace.google.com/admin/security/set-up-dmarc) starting with `p=none`.

## Hot paths

None. Parsing, indexing, queries and MCP are not touched; a send happens only on a person's action.

## Duplicates found

No second mail sender. The send limits are new, because the existing limiters do not fit: one helper for both emails.
The proof reuses `challenge`, `spend` and `assert`, codes reuse `newCode` and `matches`, and undo reuses `ListInvites` and `Revoke`.

## Not proven

- Nothing was sent or tried. The daily limits in the Google table are Google's; the ahto limits are proposals.
- Google's pages say less secure password sign-in ended on 1 May 2025 and name app passwords as the exception on one
  page, not on the relay page. Step 4 shows whether the app password works for the relay.
- App passwords can be unavailable (security keys only, Advanced Protection, organisation policy) and are revoked
  when the account password changes. Then: the IP rule alone, or OAuth, which this RFC does not design.

## Decided by the owner (2026-12-24)

1. Build it, switched off until the operator sets it up.
2. Relay rule: the server's IP address and a password, both.
3. Every mailed invitation needs the 6-digit code. An admin may leave it off only for a read-only tester.
4. A sign-in code by email is decided later, after the invitation email has been used. It is not part of this RFC's steps.

## Status log

- 2026-12-23: written. Nothing built, nothing sent.
- 2026-12-23: reviewed by two reviewers; gaps worked in (who may send, no names, limits, TLS, address, results).
  The code on mailed invitations is recommended by review: on by default. The proof is bound to the request.
- 2026-12-24: the admin role waits 24 hours as the passkey does, the passkey must be the session person's, an unknown age
  refuses, and the refusal says how to go on.
- 2026-12-24: the owner decided the four open points as recommended. Step 1 starts. No mail is sent before the owner
  makes the address and its password and says so.
