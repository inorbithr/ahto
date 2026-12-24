---
kind: adr
number: 97
title: Mail goes over one SMTP server, with TLS only, and is off by default
status: accepted
date: 2026-12-24
public: true
summary: "Step 1 of RFC 0072: src/mail sends one message through the server the operator names, with Go's net/smtp, never without TLS. The password is an adapters.Secret that no child program inherits, and no settings surface can set a mail key. Nothing in the gateway sends a mail yet."
---

Diagram: art-a99cc7c3ce3a9ae211c2 (artifacts/diagrams/ahto-mail-sender.json)

## Context

RFC 0072 plans invitation and sign-in mail through one generic SMTP setting. This is its first step:
the sender and its settings. `send_email`, invitations, templates, passkeys and UI are not part of it.

Found on 2026-12-24: the repository had no SMTP client, no mail helper and no address check.
`adapters.Secret` (a variable, a file or a command) is how a secret setting is held. The rules of
`src/egress` guard addresses that a repository or a caller names.

## Decision

- **A new package, `src/mail`, on the standard library.** `net/smtp` is frozen, which means it gets
  no new features; it does what is needed here (EHLO, STARTTLS, PLAIN, one recipient) and adds no
  dependency. Its `PlainAuth` would send a password without TLS to a server on the same machine, so
  the sender checks the connection is TLS before it signs in.
- **TLS only.** `starttls` (port 587) or `implicit` (port 465), TLS 1.2 or newer, the certificate
  checked against the configured host. There is no plain mode and no setting to skip the check.
- **The password is an `adapters.Secret`** and is read for each send. `childenv` now withholds the
  variable it names from every program the gateway starts, also where an agent list names it. Commands a person
  runs by hand, such as `ahto setup`, start their programs as before. The withholding is for the whole process and lasts until a restart. The variable is not
  removed from the gateway's own environment, so a restart still finds it.
- **Errors carry no text from the server**, only the step, the reply code, and what is wrong with a
  certificate in ahto's own words: a server can repeat what it was sent, and Go's certificate error
  repeats the names in the certificate. The package logs nothing and counts nothing.
- **Three results:** sent, not sent (cannot connect, TLS, sign-in refused, rejected) and not known.
  One more try happens only before the message is written, after a lost connection, a timeout or a
  4xx reply. A lost answer to the message is never tried again. A send takes at most 10 seconds.
- **One plain address.** ASCII, no display name, no line break, one recipient; a subject of at most
  200 bytes without control characters or an encoded word (`=?`); at most 64 KiB of text and HTML.
- **No egress rules for the configured host.** The operator writes it, and it is often a relay on a
  private network. No repository and no caller can choose it, and the certificate must match it.
- **Only the operator sets mail.** Every `mail.*` key is locked in the settings UI and API, and the
  password file is a protected file of the sandbox.
- **`mail.link_origin`** must be an https origin that is also in `protocol.origins`.

## Consequences

- A gateway without `mail.smtp.host` sends nothing. Its settings list and `ahto config` show the
  `mail` section.
- Step 2 calls the sender. It should not cancel a send when the client leaves
  (`context.WithoutCancel`), and it writes the journal entry, with the address masked, and the limit
  on sends.
- Not proven live: no real mail server was tried. The tests use a server inside the test process.
