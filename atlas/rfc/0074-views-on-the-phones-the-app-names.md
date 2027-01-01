---
kind: rfc
number: 74
title: Views on the phones the app names
status: accepted
date: 2026-12-28
public: true
summary: "The owner wants to read discussions with agents, and later the tasks, on their own phone. The phone link gets one new thing, a view: the terminal app says what may be opened and by which phones, a named phone opens it and gets it in parts. It runs on the request table of the shared terminals (RFC 0052), with its own limits. A phone that is not named gets no list and the same answer as for a view that does not exist; no phones means nobody. The gateway checks sizes, forwards and keeps nothing."
---

# Views on the phones the app names

Diagram: art-67f36300a02a7fb15241 (artifacts/diagrams/phone-views-on-named-phones.json)

## Asked

The owner answered two questions on 2026-12-28: yes to discussions on the phone, and "on from the start for my own
phone". The phone lane drafted the whole feature; this RFC is ahto's part of it, the link. What a part
holds, how it is masked and who may write is the terminal app's and the phone's.

## What exists (read on main 733e71ab)

The phone link carries the items, an agents table, offers and shared terminals (RFC 0052). Each published value goes to
**every** paired phone of the network. A shared terminal has what a view needs: a request table, a sequence, a rate per
request, a small queue per phone, and one reason for each end.

What does not fit: a network may have phones of more than one person, and a discussion is for the person's own phone.

## Decided

1. **One value.** `PublishViews` takes the views and the peer ids of the phones they are for, and replaces both. There is
   no moment in which a new list meets old phones.
2. **Named phones only.** `PhoneViews` is sent to them and to nobody else. An empty list of phones means nobody. For any
   other phone a view does not exist: no list, and `UNSHARED` for an id that exists as for one that does not. The app is
   not told.
3. **Taken back at once.** A phone that is taken off gets an empty list, not only the end of its open requests, so no
   title stays on its screen. A phone that is unpaired leaves the list, also when it is paired again later.
4. **One request table.** An open view is a `termReq` like a terminal's, with a mark. Rate, queue, release and the reasons
   (`TerminalEnd`) are shared code. The limits and the queue count are the views' own, so output of a terminal does not
   end a discussion.
5. **Two request ids.** The phone gives its own, new each time, and reads it on every part. The app gets the hub's own, so
   one phone can never name another's request. An id used twice ends the open request with the refusal
   (`ALREADY_OPEN`): one id, one answer.
6. **The gateway reads sizes, not content.** `data` is the app's. A part is at most 16 KiB; each id and cursor 128 bytes.
   Nothing of a view is logged, and the call log keeps nothing of any call of this service. `PhoneView.project` is not
   judged by `never_share`, like the project of an item or an agent on the link: it is the person's own screen, sent by
   their own app to the phones it names. The owner decided on 2026-12-28 that their own phone shows discussions about
   private projects too; `docs/private-repositories.md` says so.
7. **The switch is an outer limit.** `p2p.phone.views`: on unless somebody turns it off, unlike the switches beside
   it. By itself it sends nothing. The app is often signed in as an ordinary member, who may not save a setting
   (`UpdateSettings` needs `network.admin`), so with off as the default "on from the start" would fail there. To take
   everything back the app publishes an empty list, which needs `phone.link` only.
8. **A rule for the app: only the person's own phones.** The app names only phones of the person it belongs to, and does
   not name a phone whose person it cannot tell. The gateway cannot check this for it. The membership log says who
   admitted a phone and not who carries it, and that is often an admin; a refusal by it would hit the right phones.

| Limit | Value |
| --- | --- |
| Views in the list, phones it is for | 128, 32 |
| Open requests | 3 a phone, 16 a network |
| One part | 16 KiB |
| Rate a request | 64 KiB a second, 16 over a relay |
| Waiting for one phone | 2 parts |

Field 10 of `PhoneView` is kept for `wake_ms`, the push for an answer, which nothing reads yet.

## Older and newer together

- A phone opens a view only after it got `PhoneViews` on this stream. A gateway from before this change resets the stream
  for a frame it does not know, and it never sends the list.
- An older phone skips the new frame, and an app that publishes nothing changes nothing.

## Not taken

- **Views for every paired phone, with the app refusing.** The list itself holds titles and last lines.
- **A frame per phone.** One list for all named phones is enough: what is switched off is off for all of them.
- **A second table beside the terminals'.** It would hold the same rules twice.

## Built

`src/p2p/phoneviews.go`, the mark in `src/p2p/phoneterminals.go`, the frame gate in `src/p2p/phonestream.go`,
`PhoneSession.OpenView` and `CloseView`, the setting and its capability `p2p.phone.views`.

Proof: `src/p2p/phoneviews_test.go`, over the hub and over a real stream between two hosts. Among them: a phone of
somebody else that asks for a known id, a phone taken off while it reads, one that is paired again, one phone in two
networks, the end of the app and of the switch, each limit, and an error that repeats nothing it was given.

Speed, Apple M4 Pro, `go test -bench` with 250 ms a run, three runs each before (f1dd24b2) and after, 1 KiB a frame, from
the push to the phone's write:

| Path | Before | After |
| --- | --- | --- |
| `BenchmarkPhoneTerminalFrame` | 1.00, 1.04, 1.41 us, 1 allocation | 1.16, 1.16, 1.52 us, 1 allocation |
| `BenchmarkPhoneViewPart` | | 1.29, 1.57, 1.61 us, 2 allocations |

The runs spread more than they differ. The terminals' path now asks each frame which count it belongs to.

Not proven live: a real phone and the terminal app.

## Addition (2026-12-28): only the person's own phones get the lists

Diagram: art-e19ffa944fde21ee33f3 (artifacts/diagrams/phone-lists-for-own-phones.json)

Asked: a network may have phones of more than one person. Every paired phone still got the questions, the agents, the
status, the shared terminals and the offers. The owner wants them on the person's own phones only.

Found (main 133ecf99): the six values are one table a network, `Attach` gives them to each paired phone, and a push goes
to each paired phone that is away. Until this change the app can only leave another person's phone out of `paired_peers`,
and then it cannot open a view either.

Decided:
1. **One place, not five.** `PublishItems` takes `own_phones` beside `paired_peers`. The owner's rule is one group for all
   lists, and one value cannot be half new. What a single other person may see goes through the views, which name their
   phones themselves.
2. **Set and unset differ.** Unset is an app that does not say, and every paired phone is served as before. Set with no
   phones means nobody. Once a call had it, a call without it is refused until the gateway restarts, because read as
   "every phone" it would hand one person's lists to another. This holds for another app too: somebody who goes back to an
   older app gets the refusal, with the reason in it, and restarts the gateway; then every paired phone is served as before.
   When another app takes over, its first `PublishItems` replaces the whole table, also when it is not a snapshot: the rows
   before were for the phones the other app had named. Known limit: a call does not say whose it is, so one of the first
   app that was on its way at the take-over counts as the second app's first call, and its rows stay until the second app
   sends a whole list. The terminal app begins with a whole list.
3. **Never wider by a mistake.** An own phone that is not paired, or one named twice, refuses the whole call, and
   nothing changes. After a restart no phone is served until the first publish, as today.
4. **Checked when it arrives.** An answer, a detail, a request and the opening of a terminal ask for the group at that
   moment, not when the phone connected. The refusal is `not_own_phone`, for a terminal
   `TERMINAL_END_NOT_OWN_PHONE`.
5. **Moved out at once.** The phone gets the word, an empty one of each list, the end of its open terminals and a refusal
   for what the app had not settled. A push that waits in the queue is not sent. An empty list is sent, not silence: an
   app keeps the last list it got.
6. **Moved in at once.** Every list follows on the same stream.
7. **Three words.** `PhoneHello.own`, and `PhoneFrame.own` on a change: `YES`, `NO` or `UNDECIDED`. The last is for a phone
   the app has not asked its person about. It is served like `NO`; only the word differs, so that the phone can say what to
   do. Unset is an older gateway or an app that does not say.
8. **What stays for everybody:** the hello, the relay addresses, and the views a phone is named in.

The capability is `p2p.phone.own_phones`. An app that does not find it keeps other people's phones out of `paired_peers`. An older phone
skips the new field and the new frame, and gets the empty lists.

Built: `src/p2p/phoneown.go`, and its check in `Attach`, `publishLocked`, `set`, `awayPeers`, `answer`, `detailGet`, `request`,
`refuseOpen` and the push sender. Proof: `src/p2p/phoneown_test.go`.

Speed, Apple M4 Pro, 400 ms a run, three runs each before (133ecf99) and after: an update to 16 phones 1.27, 1.67, 1.79 us and
1.44, 1.46, 1.69 us, 5 allocations both; a phone that connects 1.11, 1.14, 2.05 us and 1.08, 1.22, 1.80 us, 19 allocations
both.

Not proven live: a real phone and the terminal app. Two streams of one phone are served alike; the group is by phone.
