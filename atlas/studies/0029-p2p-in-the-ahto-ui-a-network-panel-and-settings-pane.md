---
kind: study
number: 29
title: "P2P in the ahto UI: a Network panel and settings pane"
status: running
date: 2026-11-30
public: false
summary: "A design study for P2P in ahto's web UI: a Network button and panel in the top bar, a Settings › Network pane with three sections (this server, peers, invite and join) and a join dialog, drawn in the real ahto shell; it records what was kept and cut, what exists in src/p2p, what RFC 0008 plans, and the gaps (invite, join, remove, accept peers) the gateway must fill first."
---

## The question

How should P2P show in ahto's web UI, so that a person can see who this server is peered with,
what crosses, and add or remove a peer without the command line?

The first draft of the canvas was turned down on two counts:

- The pages did not follow the real ahto UI: the shell, the settings layout and the parts were
  made up.
- The Network page listed every option the code has (listen addresses, NAT, relay, roles, CA
  fingerprint), which is not what a person peering two servers needs.

An older sign-in frame also showed Built and Planned chips and code paths inside the product
frame. The current files have none: provenance lives only on the Research board.

The design canvas: https://claude.ai/artifact/Jg312x3YgvYUC16ZdyecJp (private). The redesigned
files are ready locally, with 4 boards: the shell with the Network panel open, Settings ›
Network, the join dialog (dark theme), and Research. Publishing the new version was held by an
automated leak check in this session; every name, ID and code in the files is a placeholder
(`build-box`, `ci-runner`, `12D3KooW…Abcd`, `XXXX-XXXX-XXXX`, "This Mac · localhost:8080"). The
published version is still the first draft until the owner publishes or allows it.

## What we believed

- The pane would need most of the settings in `src/p2p/settings.go`.
- The UI could call something today to read peers.
- Invite and join were planned somewhere.

All three were wrong. A person needs 6 things; the UI has no P2P call at all; and invite and join
are not in any document.

## Method

ahto's code and documents were read on `main` at de0a0f4 on 2026-11-30. The shell was copied
from `ui/app/src/views/workbench.tsx` and `views/settings.tsx`, not drawn from memory.

| Place | What it shows |
| --- | --- |
| `src/p2p/node.go:65-76` `Status`, `:465` `Self()` | Peer ID, network, mode, listen and told addresses, reachability, bootstrap, peer count, CA fingerprint, log length. No name for the server itself |
| `src/p2p/node.go:79-83` `PeerInfo`, `:493` `Peers()` | ID, name and addresses of connected peers only; no time field |
| `src/p2p/node.go:510` `SetPeers` | Applies a new peer list live |
| `src/p2p/settings.go:21-24, :27-35, :43, :90, :100` | Mode server or client; admission by list or by members; off by default |
| `src/p2p/settings.go:62-72, :77, :79` | Port mapping, reachability, hole punching, relay; most peers 200, 8 per address |
| `src/p2p/settings.go:107-115` `Peer.Enabled` | False refuses the peer and closes its connections |
| `src/p2p/settings.go:249-250` | One network per server |
| `src/p2p/sync.go:20-23, :54` | The membership log is the only thing that crosses today |
| `src/p2p/members.go:33-42, :98, :109` | Members with roles, expiry and revocation |
| `cli/p2p_members.go:29-103`, `cli/p2p.go:46, :69-88, :104, :113` | ca, admit, revoke, network, publish, psk, init, id; SIGHUP reloads the peer list |
| `atlas/rfc/0008-p2p-networks-per-organization.md:299-308` (accepted 2026-11-24) | A read-only `ahto.p2p.v1.P2PService`: `GetSelf`, `ListPeers`, `WatchPeers`, `ListMembers`, `GetNetwork`; admit and revoke stay in the CLI because they need the CA key; `ahto p2p status` |
| `atlas/adr/0014-tasks-are-native-one-store-per-node-merged-per-field.md:28` (accepted 2026-11-29), `atlas/rfc/0020-native-task-tree.md:113` | Tasks merged between members, chunk 4 |
| `atlas/rfc/0013-one-content-addressed-store-and-peer-fetch.md` | A build cache over peers, proposed only |
| `ui/app/src` | No P2P or peer view, and `settings-data.ts` has no p2p keys |

## Result

### What the pages show

- **Network button in the top bar,** after the gateway pill. It opens a panel: this server, the
  Accept peers state, peers (for example 2 of 3 online), and Invite, Join and Network settings.
- **Settings › Network,** in the settings layout, with three sections:
  - *This server:* the peer ID with Copy, and one Accept peers switch.
  - *Peers:* each with its status, what it shares (Members today, Tasks next) and Remove.
  - *Invite and join:* a one-use invite code.
- **Join a network:** a dialog that joins by invite code or by peer ID, with the same command for a
  terminal under it (`ahto p2p join <code>`).

### Kept and cut

| Item | Kept | Why |
| --- | --- | --- |
| Peer ID with Copy | Kept | A peer needs it to add this server |
| Accept peers switch | Kept | Mode and admission fold into one choice |
| Peers with status | Kept | Who is connected is the point of the pane |
| What each peer shares | Kept | A person must see what leaves the server |
| Invite, Join | Kept | Replaces five CLI steps |
| Remove a peer | Kept | A person must be able to stop sharing |
| Mode as its own row | Cut | Folded into Accept peers |
| Listen addresses | Cut | Internals, and they would put addresses on screen |
| CA fingerprint, log length, bootstrap, admission | Cut | Network internals |
| Port mapping, relay, hole punching, peer limits | Cut | Tuning for the config file |
| Roles, expiry, relay and bootstrap members | Cut | Membership internals |
| Build cache, lake calls | Cut | Only proposed (RFC 0013), or later and out of plan (RFC 0008:310-318, :646) |
| Last seen on an offline peer | Cut | `PeerInfo` has no time field. Since 2026-12-22 `Member.last_seen` holds it (RFC 0051); the page does not show it yet |
| Admit and revoke commands to copy | Cut | Invite and join replace them |
| A name for this server | Cut | `Status` has none; the panel says "This Mac" as the footer does |
| Network switcher | Cut | One network per server |

### Gaps the gateway must fill

| Gap | Why |
| --- | --- |
| The read-only P2P service itself | Planned in RFC 0008 chunk 3, not built |
| Offline peers in the list | `Peers()` lists connected nodes only; offline ones come from the config peer list or `ListMembers` |
| Accept peers from the app | Mode is config only; the planned service is read-only |
| Remove a peer from the app | `Peer.Enabled` and `SetPeers` exist, but the planned service is read-only (RFC 0008:306-307) |
| Invite code | Not defined anywhere. It must not need the CA key on the gateway: the CA holder signs it off the gateway, or the network admits by list (`settings.go:27-35`) |
| Join, and `ahto p2p join` | Joining today is init, id, admit, publish and a config edit |

The proposed calls, beyond RFC 0008: `SetAcceptPeers`, `RemovePeer` (sets `Peer.Enabled` false),
`CreateInvite` and `RedeemInvite`. `AdmitNode` and `RevokeNode` are not to be built: the CA key
stays off the gateway.

### Parts reused

| Part | From |
| --- | --- |
| Network button | `app.tsx:223-233` top-bar end slot, the Help and Docs icon-button classes |
| Network panel | `notifications.tsx:121-170` bell panel, `parts.tsx:55` `useDismiss` |
| Network pane | `settings-data.ts:13-22`, `views/settings.tsx:51` groups, `:254` `PaneTitle`, `:275` `LiveRow` |
| Accept peers, status, Copy | `parts.tsx` `Switch`, `Pill`, `:320` `CopyButton` |
| Join dialog | `views/lake.tsx:774` Add repository dialog, `parts.tsx:604` `Seg` |
| Shell | `views/workbench.tsx:556` `Shell`, `:702` `TopBar`, `:2491` `StatusFooter` |

The Gateway pane already uses the Network icon (`views/settings.tsx:42`), so P2P takes Waypoints.

### Duplicates found on the way

UI (mine to fold):

- Two card components, `Card` and `Panel` in `parts.tsx`.
- Icon-button classes written out in `app.tsx`, `notifications.tsx`, `views/city.tsx:201`,
  `views/folders.tsx:24`, `views/function-designer.tsx:87`, `selection-bar.tsx:92` and
  `parts.tsx:135`.
- Two status pills with the same classes: `app.tsx` `GatewayStatus` and `views/code.tsx:115`
  `LakeLive`.
- The eyebrow style four ways: `parts.tsx:133`, `views/settings.tsx:48`, `notifications.tsx:143`,
  `views/city.tsx:182`.
- Three ways to draw a settings row in `views/settings.tsx`.
- The top-bar end controls listed twice in `app.tsx`.
- Two `go()` functions with different meanings: `nav.ts` and `views/settings.tsx`.
- Button classes re-made in `views/lake.tsx:154-155` and `views/code-file.tsx:128`.

Gateway (sent to the ahto session, which owns `cli/` and `src/`):

- The node key is loaded three times (`cli/p2p.go:155`, `cli/settings.go`, `p2p.New`).
- The `Network("")` lookup is repeated (`cli/p2p.go:133`).
- Member state is computed outside package p2p (`cli/p2p_members.go:222` beside `members.go:109`).
- The membership log is opened twice (`cli/p2p_members.go:366`, `node.go:330`).

## What it means

- **Nothing is built.** The UI cannot show P2P until the gateway serves the read-only service
  from RFC 0008.
- **Invite and join need a design first,** on the gateway side, that keeps the CA key off the
  server. Until then the pane can show the peer list and the ID, read-only.
- **Remove and Accept peers** need write calls that RFC 0008 leaves out on purpose; that choice
  is the gateway's to make.
- **Not verified:** the peer names, IDs, invite code and counts on the canvas are placeholders.
