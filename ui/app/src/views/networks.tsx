// The Networks page (issue 281; atlas/rfc/0034-organizations-on-a-node.md): the networks this node is in come first,
// each a card with its kind (Personal or Organization), peers and state; `#/networks/<id>` shows one and mints an
// invite for it. Create and Join are the two things the CLI does with a network, and each opens in a dialog
// only when asked for, with the listen addresses behind "Advanced". Finish joining shows only for a join that
// waits for a grant (the Join answer carried a grant key), as a step after Join and as a row on the list. A
// gateway that refuses networks (a public one; GetInfo's denied_rpcs) gets the Debugger's explainer instead
// (off.tsx) and makes no call; one that lacks them (an older build) gets one calm sentence and no actions. Every number comes from the
// gateway's P2PService (networks.ts); nothing is invented.
//
// Secrets: the invite and the grant key are shown once in the card that minted them, with a copy button,
// and live only in that card's state. They are never put in the address, localStorage or a log, and the
// gateway keeps neither the arguments nor the answer of these two calls in its call log.
import { localStore, type Store } from "../local.ts";
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowLeft, Network as NetworkIcon, Plus, TriangleAlert, UserPlus } from "lucide-react";
import { useState, type ReactNode } from "react";
import { ApiError, useLoad } from "../api.ts";
import { useNotifications } from "../notifications.tsx";
import { Code, Preview, RunHere } from "../off.tsx";
import {
  addrsOf,
  admitMember,
  admitProblem,
  type Admitted,
  type Created,
  createInvite,
  createNetwork,
  createProblem,
  clearWaiting,
  finishJoin,
  finishProblem,
  type Finished,
  gatewayLacksNetworks,
  getSelf,
  type Invite,
  type Joined,
  type Member,
  joinNetwork,
  joinProblem,
  kindOf,
  listMembers,
  listNetworks,
  listPeers,
  networksOff,
  markWaiting,
  needsGrant,
  type Peer,
  peersText,
  type Published,
  publishLog,
  memberState,
  type Network,
  networkFromRest,
  networkHash,
  type Self,
  shortPeer,
  stateOf,
  ttlSeconds,
  waitingForGrant,
} from "../networks.ts";
import {
  Card,
  CopyButton,
  Dialog,
  Dot,
  Facts,
  FIELD,
  outlineButton,
  Note,
  PageHead,
  Pill,
  primaryButton,
  ReadFailed,
} from "../parts.tsx";

const errText = (e: unknown) =>
  e instanceof ApiError ? e.message : e instanceof Error ? e.message : "failed";

export function NetworksPage({ rest }: { rest: string }) {
  const g = useNotifications().gateway;
  const info = g.data?.info;
  const id = networkFromRest(rest);
  // GetInfo says first whether the gateway refuses networks, so a refusing one is asked nothing.
  const off = info ? networksOff(info) : null;
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-7 max-sm:px-4">
      {!info ? (
        g.error ? <ReadFailed title="The gateway is not answering" error={g.error} retry={g.reload} /> : <Note>Loading…</Note>
      ) : off ? (
        <NetworksOffScreen off={off} />
      ) : id ? (
        <NetworkView id={id} />
      ) : (
        <NetworkList />
      )}
    </div>
  );
}

const LEDE = "The networks this machine is in: your own, and the ones an organization admits you to. Open one to invite someone.";

/** Why networks are off here. A public gateway or one open to other machines has no sign-in, so nothing says who
 *  may read a network's peer IDs, addresses and members (cli/settings.go, where the service is refused). */
const OFF_WHY = {
  public: "Off on this public gateway, because a network lists this machine's peer IDs, addresses and members, and a public gateway has no sign-in to say who may read them.",
  remote: "Off on this gateway: it takes clients from other machines, and without sign-in nothing says who may read a network's peer IDs, addresses and members.",
  refused: "Off on this gateway: it refuses the networks service.",
};

/** The Networks page on a gateway that refuses it: the Debugger's card (what they are, the two lines that run
 *  them on your own machine, why they are off here) and small drawn examples of what the page then shows. No
 *  call is made and there are no actions. Exported for test/networks-screens.test.ts. */
export function NetworksOffScreen({ off }: { off: "public" | "remote" | "refused" }) {
  return (
    <>
      <PageHead eyebrow="Networks" title="Networks" lede={LEDE} />
      <div className="grid gap-4">
        <RunHere
          text={
            <>
              A network connects your machines, and an organization&apos;s, to each other. <Code>ahto serve</Code> opens this page on{" "}
              <Code>127.0.0.1:8080</Code>: create a network, invite another machine with a signed invite, or join one an admin invited you to.
              A network shares only the repositories you list for it.
            </>
          }
          why={OFF_WHY[off]}
        />
        <div className="grid gap-4 md:grid-cols-3">
          <Preview title="Your networks, as cards" text="Each network with its kind and who is connected; open one for what it admits and shares.">
            <PreviewCards />
          </Preview>
          <Preview title="Invite a machine" text="Make an invite for a network and send its fingerprint by another route; it shows once.">
            <PreviewInvite />
          </Preview>
          <Preview title="Who is connected" text="A network's members, each connected, offline or revoked.">
            <PreviewMembers />
          </Preview>
        </div>
      </div>
    </>
  );
}

const MINI = "bg-card rounded-md border px-2.5 py-1.5 text-[10.5px]";

const PreviewCards = () => (
  <div className="grid gap-2">
    {(
      [
        ["home", "Personal", "2 connected", "muted"],
        ["studio", "Organization", "3 connected of 5 members", "info"],
      ] as const
    ).map(([name, kind, peers, tone]) => (
      <div key={name} className={MINI}>
        <div className="flex items-center justify-between gap-2 text-[11.5px] font-semibold">
          <span className="flex items-center gap-1.5">
            <Dot tone="ok" />
            {name}
          </span>
          <Pill tone={tone}>{kind}</Pill>
        </div>
        <div className="text-muted-foreground mt-1 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3">
          <span>Peers</span>
          <span className="text-foreground truncate">{peers}</span>
        </div>
      </div>
    ))}
  </div>
);

const PreviewInvite = () => (
  <div className="grid gap-2 text-[10.5px]">
    <div>
      <div className="text-muted-foreground mb-1">Invite</div>
      <div className="bg-muted/60 grid gap-1 rounded-md border px-2 py-1.5">
        <span className="bg-muted-foreground/30 h-1.5 w-full rounded" />
        <span className="bg-muted-foreground/30 h-1.5 w-4/5 rounded" />
      </div>
    </div>
    <div>
      <div className="text-muted-foreground mb-1">Fingerprint, sent apart</div>
      <div className="bg-muted/60 rounded-md border px-2 py-1.5">
        <span className="bg-muted-foreground/30 block h-1.5 w-2/3 rounded" />
      </div>
    </div>
    <div className="flex gap-2">
      <span className="rounded-md border px-2 py-0.5 font-medium">Copy</span>
      <span className="text-muted-foreground py-0.5">Shown once</span>
    </div>
  </div>
);

const PreviewMembers = () => (
  <div className="grid gap-1.5">
    {(
      [
        ["laptop", "connected", "ok", "live"],
        ["workstation", "offline", "idle", "muted"],
        ["spare", "revoked", "bad", "bad"],
      ] as const
    ).map(([name, state, dot, tone]) => (
      <div key={name} className={cn(MINI, "flex items-center justify-between gap-2 py-1")}>
        <span className="flex items-center gap-1.5 font-medium">
          <Dot tone={dot} />
          {name}
        </span>
        <Pill tone={tone}>{state}</Pill>
      </div>
    ))}
  </div>
);

/** The browser's store, or nothing when there is none (the server render in the tests). */

type Open = null | "create" | "join" | { finish: string };

function NetworkList() {
  const nets = useLoad((s) => listNetworks(s), "networks", 5000);
  return <NetworkListScreen nets={nets.data} error={nets.error} reload={nets.reload} />;
}

/** The list screen, from the loaded networks (null while loading). Exported for test/networks-screens.test.ts.
 *  `open` starts a dialog open (the tests; the page starts with none) and `store` holds the joins waiting for a grant. */
export function NetworkListScreen({
  nets,
  error,
  reload,
  open: start = null,
  store = localStore(),
}: {
  nets: Network[] | null;
  error: string | null;
  reload?: () => void;
  open?: Open;
  store?: Store | null;
}) {
  const list = nets ?? [];
  const [open, setOpen] = useState<Open>(start);
  const [waiting, setWaiting] = useState(() => waitingForGrant(store));
  const lacks = gatewayLacksNetworks(error);
  // A network already in the list is not waiting any more: its key is in place.
  const pending = waiting.filter((w) => !list.some((n) => n.id === w));
  const empty = !!nets && list.length === 0 && pending.length === 0;
  const actions = (
    <>
      <button type="button" className={primaryButton} onClick={() => setOpen("create")}>
        <Plus /> Create a network
      </button>
      <button type="button" className={outlineButton} onClick={() => setOpen("join")}>
        <UserPlus /> Join with an invite
      </button>
    </>
  );
  return (
    <>
      <PageHead
        eyebrow="Networks"
        title="Networks"
        lede={LEDE}
        aside={!lacks && !empty && nets ? actions : undefined}
      />
      {lacks ? (
        <Card>
          <p role="status" className="text-muted-foreground flex items-center gap-2.5 text-[13px]">
            <TriangleAlert className="size-4 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden />
            This gateway is an older build and does not have networks; update ahto to use them.
          </p>
        </Card>
      ) : error ? (
        <ReadFailed title="The networks did not load" error={error} retry={reload} />
      ) : null}
      {!lacks && !nets && !error ? <Note>Loading…</Note> : null}
      {!lacks && empty ? (
        <Card>
          <div className="flex flex-col items-center gap-3 px-2 py-8 text-center">
            <span className="bg-muted text-muted-foreground flex size-10 items-center justify-center rounded-full">
              <NetworkIcon className="size-5" />
            </span>
            <div>
              <h2 className="text-[15px] font-semibold">This machine is in no network yet</h2>
              <p className="text-muted-foreground mx-auto mt-1 max-w-md text-[13px] text-pretty">
                Create one of your own to connect your machines, or join one with the invite and fingerprint an admin sent you.
              </p>
            </div>
            <div className="flex flex-wrap justify-center gap-2">{actions}</div>
          </div>
        </Card>
      ) : null}
      {!lacks && pending.length ? (
        <section className="flex flex-col gap-2" aria-label="Waiting for a grant">
          <h2 className="text-muted-foreground font-mono text-[11px] tracking-[0.14em] uppercase">Waiting for a grant</h2>
          <div className="grid gap-3 sm:grid-cols-2">
            {pending.map((id) => (
              <Card
                key={id}
                title={
                  <span className="flex items-center gap-2">
                    <Dot tone="warn" title="Join not finished" />
                    {id}
                  </span>
                }
                aside={<Pill tone="warn">Waiting for grant</Pill>}
              >
                <p className="text-muted-foreground text-[13px]">The admin admits you and sends a grant back. Paste it to finish joining.</p>
                <div className="mt-3">
                  <button type="button" className={primaryButton} onClick={() => setOpen({ finish: id })}>
                    Finish joining
                  </button>
                </div>
              </Card>
            ))}
          </div>
        </section>
      ) : null}
      {!lacks && list.length ? (
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {list.map((n) => (
            <NetworkCard key={n.id} n={n} />
          ))}
        </div>
      ) : null}
      {!lacks && open === "create" ? <CreateDialog onClose={() => setOpen(null)} onChanged={reload} /> : null}
      {!lacks && open === "join" ? (
        <JoinDialog
          onClose={() => setOpen(null)}
          onJoined={(j) => {
            if (needsGrant(j)) setWaiting(markWaiting(store, j.network));
            reload?.();
          }}
          onFinished={(f) => setWaiting(clearWaiting(store, f.network))}
        />
      ) : null}
      {!lacks && open && typeof open === "object" ? (
        <FinishDialog
          network={open.finish}
          onClose={() => setOpen(null)}
          onFinished={(f) => {
            setWaiting(clearWaiting(store, f.network));
            reload?.();
          }}
        />
      ) : null}
    </>
  );
}

function NetworkCard({ n }: { n: Network }) {
  const org = kindOf(n) === "organization";
  return (
    <a href={networkHash(n.id)} className="focus-visible:ring-ring/50 min-w-0 rounded-xl outline-none focus-visible:ring-[3px]">
      <Card
        className="hover:bg-accent/30 h-full transition-colors"
        title={
          <span className="flex min-w-0 items-center gap-2">
            <Dot tone={n.connected > 0 ? "ok" : "idle"} title={stateOf(n)} />
            <span className="truncate">{n.id}</span>
          </span>
        }
        aside={
          <Pill tone={org ? "info" : "muted"} title={org ? "Admitted by the CA-signed log" : "A list of peers, or open"}>
            {org ? "Organization" : "Personal"}
          </Pill>
        }
      >
        <Facts
          rows={[
            ["State", stateOf(n)],
            ["Peers", peersText(n)],
            ["Admits", n.admission || "open"],
            ["Shares", n.shares.length ? n.shares.map((s) => `${s.repo} (${s.access})`).join(", ") : "nothing"],
            ["Fingerprint", n.fingerprint || "none"],
          ]}
        />
      </Card>
    </a>
  );
}

function NetworkView({ id }: { id: string }) {
  const self = useLoad((s) => getSelf(id, s), `self:${id}`, 5000);
  const peers = useLoad((s) => listPeers(id, s), `peers:${id}`, 5000);
  const members = useLoad((s) => listMembers(id, s), `members:${id}`, 5000);
  const nets = useLoad((s) => listNetworks(s), "networks", 5000);
  return (
    <>
      <NetworkDetail
        id={id}
        net={nets.data?.find((n) => n.id === id)}
        self={self.data}
        selfError={self.error}
        peers={peers.data}
        peersLoading={peers.loading}
        members={members.data}
        membersLoading={members.loading}
      />
      <InviteCard id={id} />
      {nets.data?.find((n) => n.id === id)?.admission === "members" ? <AdmitCard id={id} /> : null}
    </>
  );
}

/** The detail screen, from what the gateway answered. Exported for test/networks-screens.test.ts. */
export function NetworkDetail({
  id,
  net,
  self,
  selfError,
  peers,
  peersLoading,
  members,
  membersLoading,
}: {
  id: string;
  net?: Network;
  self: Self | null;
  selfError: string | null;
  peers: Peer[] | null;
  peersLoading: boolean;
  members: Member[] | null;
  membersLoading: boolean;
}) {
  return (
    <>
      <PageHead
        eyebrow={
          net
            ? kindOf(net) === "organization"
              ? "Organization network"
              : "Personal network"
            : "Network"
        }
        title={
          <>
            <NetworkIcon className="size-5" />
            {id}
          </>
        }
        lede="Who is connected, who the log admits, and what this machine shares. Mint an invite to bring a machine in."
        aside={
          <a href="#/networks" className={outlineButton}>
            <ArrowLeft /> All networks
          </a>
        }
      />
      {selfError ? <Note>{selfError}</Note> : null}
      <div className="grid gap-4 lg:grid-cols-2">
        <Card title="This machine">
          {self ? (
            <Facts
              wrap
              rows={[
                ["Peer ID", self.peer_id],
                ["Mode", self.mode],
                ["Reachability", self.reachability],
                ["Listens on", self.listen.join(", ") || "nothing"],
                ["Log entries", self.log_entries],
              ]}
            />
          ) : (
            <p className="text-muted-foreground text-[13px]">Loading…</p>
          )}
        </Card>
        <Card
          title="Shares"
          description="What this machine lets the network read."
        >
          {net?.shares.length ? (
            <ul className="text-[13px]">
              {net.shares.map((s) => (
                <li key={s.repo} className="flex justify-between gap-3 py-0.5">
                  <span className="font-mono">{s.repo}</span>
                  <Pill>{s.access}</Pill>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-muted-foreground text-[13px]">
              Nothing is shared.
            </p>
          )}
        </Card>
      </div>
      <Card
        title="Peers connected now"
        description="Refreshed every five seconds."
      >
        {peers?.length ? (
          <ul className="divide-y text-[13px]">
            {peers.map((p) => (
              <li
                key={p.peer_id}
                className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 py-1.5"
              >
                <span className="min-w-0">
                  <span className="font-medium">{p.name || "unnamed"}</span>{" "}
                  <span
                    className="text-muted-foreground font-mono text-[12px]"
                    title={p.peer_id}
                  >
                    {shortPeer(p.peer_id)}
                  </span>
                </span>
                <span className="text-muted-foreground flex gap-2 text-[12px]">
                  <Pill>{p.direction}</Pill>
                  {p.latency_ms ? <span>{p.latency_ms} ms</span> : null}
                </span>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground text-[13px]">
            {peersLoading ? "Loading…" : "No peer is connected."}
          </p>
        )}
      </Card>
      {net?.admission === "members" ? (
        <Card
          title="Members"
          description="Everyone the network's log names, revoked and expired too."
        >
          {members?.length ? (
            <ul className="divide-y text-[13px]">
              {members.map((m) => {
                const st = memberState(m);
                return (
                  <li
                    key={m.peer_id}
                    className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 py-1.5"
                  >
                    <span className="min-w-0">
                      <span className="font-medium">{m.name || "unnamed"}</span>{" "}
                      <span
                        className="text-muted-foreground font-mono text-[12px]"
                        title={m.peer_id}
                      >
                        {shortPeer(m.peer_id)}
                      </span>
                    </span>
                    <span className="flex items-center gap-2 text-[12px]">
                      {m.roles.map((r) => (
                        <Pill key={r}>{r}</Pill>
                      ))}
                      <Pill
                        tone={
                          st === "connected"
                            ? "live"
                            : st === "offline"
                              ? "muted"
                              : "warn"
                        }
                      >
                        {st}
                      </Pill>
                      {m.expires ? (
                        <span className="text-muted-foreground">
                          until {new Date(m.expires).toLocaleDateString()}
                        </span>
                      ) : null}
                    </span>
                  </li>
                );
              })}
            </ul>
          ) : (
            <p className="text-muted-foreground text-[13px]">
              {membersLoading ? "Loading…" : "The log names no member yet."}
            </p>
          )}
        </Card>
      ) : null}
    </>
  );
}

/** Mints an invite and shows it once. Leaving the page or pressing Done drops it from memory. */
export function InviteCard({ id }: { id: string }) {
  const [hours, setHours] = useState("");
  const [boot, setBoot] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [made, setMade] = useState<Invite | null>(null);
  const secs = ttlSeconds(hours);
  const send = async () => {
    if (secs === null) return;
    setBusy(true);
    setErr("");
    try {
      setMade(await createInvite(id, secs, addrsOf(boot)));
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Card
      title="Invite a machine"
      description="The invite is signed by this network's CA. Send the fingerprint to the person on another channel than the invite."
    >
      {made ? (
        <InviteShown made={made} onDone={() => setMade(null)} />
      ) : (
        <div className="flex flex-col gap-3">
          <Advanced>
            <Field
              label="Bootstrap addresses the invitee dials (one per line, each ending /p2p/<peer id>; none uses the ones this network is set up with)"
              value={boot}
              onChange={setBoot}
              area
            />
          </Advanced>
          <div className="flex flex-wrap items-end gap-3">
            <label className="flex flex-col gap-1 text-[12.5px]">
              Valid for (hours, up to 168)
              <input
                className={cn(FIELD, "w-44")}
                inputMode="numeric"
                placeholder="default"
                value={hours}
                onChange={(e) => setHours(e.target.value)}
              />
            </label>
            <button
              type="button"
              className={primaryButton}
              disabled={busy || secs === null}
              onClick={() => void send()}
            >
              <UserPlus className="size-3.5" />{" "}
              {busy ? "Making…" : "Make invite"}
            </button>
            {secs === null ? (
              <span className="text-destructive text-[12.5px]">
                Whole hours, 1 to 168.
              </span>
            ) : null}
            {err ? (
              <span className="text-destructive text-[12.5px]">{err}</span>
            ) : null}
          </div>
        </div>
      )}
    </Card>
  );
}

/** What a minted invite shows: once, with a copy button each. A psk network's invite adds a note: the joiner
 *  sends back a grant key, and the admin admits with it. */
export function InviteShown({ made, onDone }: { made: Invite; onDone: () => void }) {
  return (
    <div className="flex flex-col gap-3">
      <p className="text-warning text-[12.5px]">
        Shown once. Copy it now: it is not kept anywhere, and closing this
        hides it for good.
      </p>
      <Secret label="Invite" value={made.invite} />
      <Secret label="Fingerprint" value={made.fingerprint} />
      {made.needs_psk ? (
        <p className="text-muted-foreground text-[12.5px]">
          This network has a pre-shared key. The joiner sends back their peer ID
          and a grant key: paste both into Admit a joiner below, and send back
          the grant it makes.
        </p>
      ) : null}
      {made.expires ? (
        <p className="text-muted-foreground text-[12.5px]">
          Valid until {new Date(made.expires).toLocaleString()}.
        </p>
      ) : null}
      <div>
        <button type="button" className={outlineButton} onClick={onDone}>
          Done
        </button>
      </div>
    </div>
  );
}

function Secret({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex flex-col gap-1">
      <span className="text-muted-foreground text-[12px]">{label}</span>
      <div className="flex items-start gap-2">
        <code className="bg-muted/50 min-w-0 flex-1 rounded-md border px-2 py-1.5 font-mono text-[12px] break-all select-all">
          {value}
        </code>
        <CopyButton text={value} />
      </div>
    </div>
  );
}

/** The CLI's `ahto p2p init --save`: names a Personal network, makes its key and adds it to the settings. It
 *  starts on the next `ahto serve`. */
export function CreateDialog({ onClose, onChanged }: { onClose: () => void; onChanged?: () => void }) {
  const [done, setDone] = useState<Created | null>(null);
  return (
    <Dialog title={done ? "Network created" : "Create a network"} onClose={onClose}>
      <div className="px-5 py-5">
        {done ? <CreatedShown done={done} onDone={onClose} /> : <CreateForm onClose={onClose} onCreated={(c) => (setDone(c), onChanged?.())} />}
      </div>
    </Dialog>
  );
}

export function CreateForm({ onClose, onCreated }: { onClose: () => void; onCreated: (c: Created) => void }) {
  const [name, setName] = useState("");
  const [listen, setListen] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [tried, setTried] = useState(false);
  const problem = createProblem(name);
  const send = async () => {
    setTried(true);
    if (problem) return;
    setBusy(true);
    setErr("");
    try {
      onCreated(await createNetwork(name, addrsOf(listen)));
    } catch (e) {
      setErr(errText(e));
      setBusy(false);
    }
  };
  return (
    <form
      className="flex flex-col gap-4"
      autoComplete="off"
      onSubmit={(e) => {
        e.preventDefault();
        void send();
      }}
    >
      <p className="text-muted-foreground text-[13px]">
        A network of your own machines, admitted by a list of peers. It makes this machine's key and adds the network to its settings.
      </p>
      <Field label="Name" value={name} onChange={setName} autoFocus />
      <Advanced>
        <Field label="Listen addresses (optional, one per line)" value={listen} onChange={setListen} area />
      </Advanced>
      <FormFoot onClose={onClose} busy={busy} submit="Create" busyText="Creating…" problem={tried ? problem : ""} err={err} icon={<Plus />} />
    </form>
  );
}

/** What a created network shows: its peer ID, and that it starts on the next restart. */
export function CreatedShown({ done, onDone }: { done: Created; onDone: () => void }) {
  return (
    <div className="flex flex-col gap-3 text-[13px]">
      <p>
        Created <b>{done.network}</b>.
        {done.restart_required ? (
          <>
            {" "}
            Restart <code className="font-mono">ahto serve</code> to start it.
          </>
        ) : null}{" "}
        This machine's peer ID:
      </p>
      <Secret label="Peer ID" value={done.peer_id} />
      <div>
        <button type="button" className={outlineButton} onClick={onDone}>
          Done
        </button>
      </div>
    </div>
  );
}

/** The CLI's `ahto p2p join`: an invite and the fingerprint the admin sent apart from it. */
export function JoinDialog({
  onClose,
  onJoined,
  onFinished,
}: {
  onClose: () => void;
  onJoined?: (j: Joined) => void;
  onFinished?: (f: Finished) => void;
}) {
  const [done, setDone] = useState<Joined | null>(null);
  return (
    <Dialog title={done ? "Joined" : "Join with an invite"} onClose={onClose}>
      <div className="px-5 py-5">
        {done ? (
          <JoinedShown done={done} onDone={onClose} onFinished={onFinished} />
        ) : (
          <JoinForm onClose={onClose} onJoined={(j) => (setDone(j), onJoined?.(j))} />
        )}
      </div>
    </Dialog>
  );
}

export function JoinForm({ onClose, onJoined }: { onClose: () => void; onJoined: (j: Joined) => void }) {
  const [invite, setInvite] = useState("");
  const [fp, setFp] = useState("");
  const [listen, setListen] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [tried, setTried] = useState(false);
  const problem = joinProblem(invite, fp);
  const send = async () => {
    setTried(true);
    if (problem) return;
    setBusy(true);
    setErr("");
    try {
      onJoined(await joinNetwork(invite, fp, addrsOf(listen)));
    } catch (e) {
      setErr(errText(e));
      setBusy(false);
    }
  };
  return (
    <form
      className="flex flex-col gap-4"
      autoComplete="off"
      onSubmit={(e) => {
        e.preventDefault();
        void send();
      }}
    >
      <p className="text-muted-foreground text-[13px]">
        Paste the invite and, from the admin's other message, its fingerprint. Joining writes this machine's settings; it does not connect yet.
      </p>
      <Field label="Invite" value={invite} onChange={setInvite} area autoFocus />
      <Field label="Fingerprint" value={fp} onChange={setFp} />
      <Advanced>
        <Field label="Listen addresses (optional, one per line)" value={listen} onChange={setListen} area />
      </Advanced>
      <FormFoot onClose={onClose} busy={busy} submit="Join" busyText="Joining…" problem={tried ? problem : ""} err={err} />
    </form>
  );
}

/** What a joined network shows: the peer ID to give the admin. */
export function JoinedShown({ done, onDone, onFinished }: { done: Joined; onDone: () => void; onFinished?: (f: Finished) => void }) {
  return (
    <div className="flex flex-col gap-3 text-[13px]">
      <p>
        Joined <b>{done.network}</b>. Restart{" "}
        <code className="font-mono">ahto serve</code> to connect, and give the
        admin this peer ID to admit:
      </p>
      <Secret label="Peer ID" value={done.peer_id} />
      {needsGrant(done) ? (
        <>
          <p>
            This network has a pre-shared key. Give the admin this grant key
            with the peer ID. They admit you and send back a grant: paste it
            below to finish.
          </p>
          <Secret label="Grant key" value={done.grant_key} />
          <FinishForm onFinished={onFinished} />
        </>
      ) : null}
      <div>
        <button type="button" className={outlineButton} onClick={onDone}>
          Done
        </button>
      </div>
    </div>
  );
}

/** The admin's half of a join: admits a pending joiner by peer ID (with the joiner's grant key when the network
 *  has a pre-shared key, which answers the grant to send back) and publishes the log so the joiner can see it. */
export function AdmitCard({ id }: { id: string }) {
  const [peer, setPeer] = useState("");
  const [name, setName] = useState("");
  const [invite, setInvite] = useState("");
  const [key, setKey] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [done, setDone] = useState<Admitted | null>(null);
  const problem = admitProblem(peer);
  const send = async () => {
    setBusy(true);
    setErr("");
    try {
      setDone(await admitMember(id, peer, name, invite, key));
      setKey("");
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Card
      title="Admit a joiner"
      description="The joiner sends back their peer ID after joining. A network with a pre-shared key also gets their grant key, and this makes the grant to send back."
    >
      {done ? (
        <AdmittedShown id={id} done={done} onDone={() => setDone(null)} />
      ) : (
        <form
          className="flex flex-col gap-3"
          autoComplete="off"
          onSubmit={(e) => {
            e.preventDefault();
            if (!problem) void send();
          }}
        >
          <Field label="Peer ID" value={peer} onChange={setPeer} />
          <Field label="Name (optional)" value={name} onChange={setName} />
          <Field label="Invite ID (optional; spends that invite)" value={invite} onChange={setInvite} />
          <Field label="Grant key (only for a pre-shared key network)" value={key} onChange={setKey} />
          <div className="flex flex-wrap items-center gap-3">
            <button type="submit" className={primaryButton} disabled={busy || !!problem}>
              <UserPlus className="size-3.5" /> {busy ? "Admitting…" : "Admit"}
            </button>
            {problem ? <span className="text-muted-foreground text-[12.5px]">{problem}</span> : null}
            {err ? <span className="text-destructive text-[12.5px]">{err}</span> : null}
          </div>
        </form>
      )}
    </Card>
  );
}

/** What an admit shows: the grant once (a psk network only), and a Publish button that sends the log on. */
export function AdmittedShown({ id, done, onDone }: { id: string; done: Admitted; onDone: () => void }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [pub, setPub] = useState<Published | null>(null);
  const publish = async () => {
    setBusy(true);
    setErr("");
    try {
      setPub(await publishLog(id));
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="flex flex-col gap-3 text-[13px]">
      <p>
        Admitted <b>{shortPeer(done.peer_id)}</b> to <b>{done.network}</b> (log entry {done.entry_index}).
      </p>
      {done.grant ? (
        <>
          <p className="text-warning text-[12.5px]">
            Shown once. Send this grant to the joiner on a channel apart from the invite; it opens on their machine
            only{done.grant_expires ? `, until ${new Date(done.grant_expires).toLocaleString()}` : ""}.
          </p>
          <Secret label="Grant" value={done.grant} />
        </>
      ) : null}
      <p className="text-muted-foreground text-[12.5px]">
        Publish the log so the other peers learn of the new member.
      </p>
      {pub ? (
        <ul className="text-[12.5px]">
          {pub.targets.map((t) => (
            <li key={t.peer_id} className="flex justify-between gap-3 py-0.5">
              <span className="font-mono" title={t.peer_id}>{shortPeer(t.peer_id)}</span>
              <Pill tone={t.ok ? "live" : "warn"}>{t.ok ? "received" : t.error || "failed"}</Pill>
            </li>
          ))}
        </ul>
      ) : null}
      <div className="flex flex-wrap items-center gap-3">
        <button type="button" className={primaryButton} disabled={busy} onClick={() => void publish()}>
          {busy ? "Publishing…" : pub ? "Publish again" : "Publish the log"}
        </button>
        <button type="button" className={outlineButton} onClick={onDone}>
          Done
        </button>
        {err ? <span className="text-destructive text-[12.5px]">{err}</span> : null}
      </div>
    </div>
  );
}

/** The joiner's last step on a pre-shared key network: the grant the admin sent back opens here, writes the
 *  network's key file and asks for a restart. It is offered only for a join that waits: after Join, and on the
 *  list as a row of that network. */
export function FinishDialog({ network, onClose, onFinished }: { network: string; onClose: () => void; onFinished?: (f: Finished) => void }) {
  return (
    <Dialog title={`Finish joining ${network}`} onClose={onClose}>
      <div className="flex flex-col gap-4 px-5 py-5">
        <p className="text-muted-foreground text-[13px]">Paste the grant the admin sent back. It opens on this machine only.</p>
        <FinishForm onFinished={onFinished} onClose={onClose} />
      </div>
    </Dialog>
  );
}

export function FinishForm({ onFinished, onClose }: { onFinished?: (f: Finished) => void; onClose?: () => void }) {
  const [grant, setGrant] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [tried, setTried] = useState(false);
  const [done, setDone] = useState<Finished | null>(null);
  const problem = finishProblem(grant);
  const send = async () => {
    setTried(true);
    if (problem) return;
    setBusy(true);
    setErr("");
    try {
      const f = await finishJoin(grant);
      setDone(f);
      setGrant("");
      onFinished?.(f);
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  if (done) return <FinishedShown done={done} onDone={onClose ?? (() => setDone(null))} />;
  return (
    <form
      className="flex flex-col gap-4"
      autoComplete="off"
      onSubmit={(e) => {
        e.preventDefault();
        void send();
      }}
    >
      <Field label="Grant" value={grant} onChange={setGrant} area />
      <FormFoot onClose={onClose} busy={busy} submit="Finish" busyText="Finishing…" problem={tried ? problem : ""} err={err} />
    </form>
  );
}

export function FinishedShown({ done, onDone }: { done: Finished; onDone: () => void }) {
  return (
    <div className="flex flex-col gap-3 text-[13px]">
      <p>
        Finished joining <b>{done.network}</b>. The key is saved to{" "}
        <code className="font-mono break-all">{done.psk_file}</code>.
        {done.restart_required ? (
          <>
            {" "}Restart <code className="font-mono">ahto serve</code> to connect.
          </>
        ) : null}
      </p>
      <div>
        <button type="button" className={outlineButton} onClick={onDone}>
          Done
        </button>
      </div>
    </div>
  );
}

function Field({
  label,
  value,
  onChange,
  area,
  secret,
  autoFocus,
}: {
  label: string;
  value: string;
  onChange: (v: string) => void;
  area?: boolean;
  secret?: boolean;
  autoFocus?: boolean;
}) {
  return (
    <label className="flex flex-col gap-1 text-[12.5px]">
      {label}
      {area ? (
        <textarea
          className={cn(FIELD, "h-auto min-h-16 py-1.5 font-mono text-[12px]")}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          spellCheck={false}
          autoFocus={autoFocus}
        />
      ) : (
        <input
          className={cn(FIELD, "font-mono text-[12px]")}
          type={secret ? "password" : "text"}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          spellCheck={false}
          autoComplete="off"
          autoFocus={autoFocus}
        />
      )}
    </label>
  );
}

/** The fields most people never touch, closed until asked for. */
function Advanced({ children }: { children: ReactNode }) {
  return (
    <details className="group">
      <summary className="text-muted-foreground hover:text-foreground w-fit cursor-pointer text-[12.5px] select-none">Advanced</summary>
      <div className="mt-3 flex flex-col gap-3">{children}</div>
    </details>
  );
}

/** A form's last row: Cancel (when there is a dialog to close), the primary button, and what is wrong. The
 *  button is only disabled while the request runs; an incomplete form says what is missing when it is sent. */
function FormFoot({
  onClose,
  busy,
  submit,
  busyText,
  problem,
  err,
  icon,
}: {
  onClose?: () => void;
  busy: boolean;
  submit: string;
  busyText: string;
  problem: string;
  err: string;
  icon?: ReactNode;
}) {
  return (
    <div className="flex flex-wrap items-center gap-3">
      <button type="submit" className={primaryButton} disabled={busy}>
        {icon} {busy ? busyText : submit}
      </button>
      {onClose ? (
        <button type="button" className={outlineButton} onClick={onClose} disabled={busy}>
          Cancel
        </button>
      ) : null}
      {problem ? <span className="text-muted-foreground text-[12.5px]">{problem}</span> : null}
      {err ? <span className="text-destructive text-[12.5px]">{err}</span> : null}
    </div>
  );
}
