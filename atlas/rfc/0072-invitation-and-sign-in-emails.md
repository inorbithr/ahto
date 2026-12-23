---
kind: rfc
number: 72
title: Invitation and sign-in emails through a generic SMTP setting
status: proposed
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
| Request limits per step and client address | `throttled` (`service.go`), `inviteThrottled` (`invites.go`), `protocol.NewLimiter` | send limits |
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
request without a signed-in admin can send anything.

**Sign-in code, later.** The log carries no email address. When a mailed invitation is accepted, the node would keep
a keyed hash of the address beside the person, in a local file, never in the log. The person types the address, gets
a code, and types it in the same browser to add a passkey or device key. It goes through the same sign-in rules as
other sign-ins. Never for admins or network admins. A mailbox then becomes a way into the account, which is why this
needs its own switch (`mail.sign_in_code`).

## The sender

```yaml
mail:
  from: no-reply@example.com
  link_origin: https://ahto.example.com   # one of the gateway's origins
  smtp:
    host: smtp-relay.gmail.com            # empty (the default) = mail is off
    port: 587
    user: mailer@example.com              # optional, together with password
    password: {file: /etc/ahto/smtp-password}
```

A new small package `src/mail`, standard library only. STARTTLS is required and the certificate is checked; there is
no setting that turns this off. The password is an `adapters.Secret`, held as a masked value; an unreadable or empty
file is an error that names the key, never the text. All `mail.*` keys are locked against the settings UI and API,
because whoever changes the host receives the password, and the password file joins the sandbox's protected files. A
mailed link is built from `mail.link_origin` only, never from the request's `Origin` header. The HELO name is the
domain of `from`.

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
no stored copy of the links, and two locks where the second option has one.

## Security

| Threat | Rule | Test |
| --- | --- | --- |
| A stranger makes the gateway send mail | invitations: admin only. Sign-in code: only to a stored, bound address | anonymous and member calls leave the receiver empty |
| Probing which addresses are known | invitations look up nothing. The code request gives the same answer and sends after answering | same body and status for known and unknown |
| Flooding one person, or the whole domain's reputation | 3 per address per hour and 10 per day; 10 per client IP per hour; 30 per gateway per hour and 200 per day | each limit with a fixed clock |
| Guessing or reusing a code | 6 digits, 10 minutes, 5 tries, one use, a new code ends the old | expired, sixth try, second use |
| A link taken from a mailbox | mailed invitations last 72 hours at most, work once; a role above member also needs the code, which is never mailed | longer ttl clamped; high role without code refused |
| A mail scanner opening the link | the token is in the fragment, looking does not spend it, accepting needs a key | peek twice, then accept |
| Header injection | one address parsed with `net/mail`; control characters refused; no user text in headers except encoded names | CR, LF, two addresses, long input |
| Names used to write a fake message | names are quoted data in fixed text, escaped in HTML, never linked | a name holding markup and a URL |
| A poisoned link | origin from the setting only | forged `Origin` header |
| Codes or addresses in logs | journal and log hold `a***@example.com` and an outcome class; no code, link, token or server reply text | send and fail, then search log and journal |
| Reading the password or the mail on the way | TLS required, secret masked, keys locked | a receiver without STARTTLS gets no password |

A public node may mail invitations of a signed-in admin, within the same limits. The sign-in code stays off on a
public node until it has its own review.

## What an email holds

Plain text and a simple HTML part with the same words. No images, no remote content, no tracking, no rewritten links.

> Subject: You are invited to a network on ahto
>
> "Alex" invited "Sam" to a network on ahto at ahto.example.com.
> Open this link to join. It works once, until 26 December 2026, 14:00 UTC:
> https://ahto.example.com/invite#...
> The sender will give you a 6-digit code separately.
> If you did not expect this, ignore this email.

The code line appears only when a code is required. The later sign-in email:

> Subject: Your sign-in code
>
> Your code is 000000. Type it on the page where you asked for it. It works once, for 10 minutes.
> If you did not ask, ignore this email. Nobody will ask you for this code.

## When sending fails

The invitation is created all the same. The answer says `sent`, or `not sent` with a class (limit, cannot connect,
TLS, sign-in refused, rejected), and still returns the link and code, so the admin passes them on by hand. The person
receives nothing and the admin sees why. A send takes 10 seconds at most, with one retry on a temporary (4xx) reply.
There is no queue: it would have to store the link. For a sign-in code the person sees the same answer either way and
can ask again within the limits; the admin sees the failure in the journal.

## Steps, one PR each

| Step | Holds | Tests, all against a receiver inside the test, no real mail |
| --- | --- | --- |
| 1 | `src/mail`, the settings, `.env.example`, locked and protected keys | STARTTLS, sign-in, refusal, timeout, header cases; off by default |
| 2 | `send_email`, templates, limits, journal, `docs/identity.md` | the table above; a gateway without the setting is unchanged and `send_email` is refused |
| 3 | checkbox in the UI (hidden when mail is off), CLI flag | running app against the local receiver |
| 4 | one real test mail, only after the owner allows it | SPF, DKIM and DMARC pass in the received headers |
| later | sign-in code, then the new device notice | the code rows of the table |

## What the operator does in Google

No agent creates, reads or copies the password.

1. Make the account for sending, and decide the no-reply address.
2. Turn on 2-Step Verification for it and [create an app password](https://support.google.com/accounts/answer/185833?hl=en).
3. Put the password in the file named in the settings, readable by the gateway's user only.
4. In the Admin console: Apps, Google Workspace, Gmail, Routing, SMTP relay service, with the rule above. It can take up to 24 hours.
5. [Set up DKIM](https://knowledge.workspace.google.com/admin/security/set-up-dkim?hl=en); at least 48 hours after SPF and DKIM work, [add DMARC](https://knowledge.workspace.google.com/admin/security/set-up-dmarc) starting with `p=none`.

## Hot paths

None. Parsing, indexing, queries and MCP are not touched; a send happens only on a person's action.

## Duplicates found

No second mail sender. `inviteThrottled` chooses between two limiters (public and not); the send limits should be one
helper used by both emails, not a third path. Codes reuse `newCode` and `matches`.

## Not proven

- Nothing was sent or tried. The limits above are Google's published numbers; the ahto limits are proposals.
- Google's pages say less secure password sign-in ended on 1 May 2025 and name app passwords as the exception on one
  page, not on the relay page. Step 4 shows whether the app password works for the relay.
- App passwords can be unavailable (security keys only, Advanced Protection, organisation policy) and are revoked
  when the account password changes. Then: the IP rule alone, or OAuth, which this RFC does not design.

## Open for the owner

1. Relay rule: allowed IP addresses and a password, or IP addresses alone (no password to hold, but any program on
   that host could send as the domain)? Recommended: both.
2. Should a sign-in code by email exist at all, given that it makes a mailbox a way in? Recommended: decide after the
   invitation email has been used; if yes, off by default and never for admins.
3. Should every mailed invitation need the separate 6-digit code? Recommended: required for roles above member,
   optional and offered for members.

## Status log

- 2026-12-23: written. Nothing built, nothing sent.
