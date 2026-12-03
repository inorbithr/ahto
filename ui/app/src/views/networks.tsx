// The Networks page (issue 281; atlas/rfc/0034-networks-and-join.md): the networks this node is in, split into
// Personal (a list of peers, or open) and Organization (admitted by the CA-signed log), each with its peers,
// members and shares, and the two things the CLI does with an invite: `#/networks` lists them,
// `#/networks/<id>` shows one and mints an invite for it, and the Join card takes an invite and its
// fingerprint. Every number comes from the gateway's P2PService (networks.ts); nothing is invented.
//
// Secrets: the invite and the grant key are shown once in the card that minted them, with a copy button,
// and live only in that card's state. They are never put in the address, localStorage or a log, and the
// gateway keeps neither the arguments nor the answer of these two calls in its call log.
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowLeft, Network as NetworkIcon, Plus, UserPlus } from "lucide-react";
import { useState } from "react";
import { ApiError, useLoad } from "../api.ts";
import {
  addrsOf,
  admitMember,
  admitProblem,
  type Admitted,
  type Created,
  createInvite,
  createNetwork,
  createProblem,
  finishJoin,
  finishProblem,
  type Finished,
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
  type Peer,
  type Published,
  publishLog,
  memberState,
  type Network,
  networkFromRest,
  networkHash,
  type Self,
  shortPeer,
  ttlSeconds,
} from "../networks.ts";
import {
  Card,
  CopyButton,
  Dot,
  Facts,
  FIELD,
  Note,
  outlineButton,
  PageHead,
  Pill,
  primaryButton,
} from "../parts.tsx";

const errText = (e: unknown) =>
  e instanceof ApiError ? e.message : e instanceof Error ? e.message : "failed";

export function NetworksPage({ rest }: { rest: string }) {
  const id = networkFromRest(rest);
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-7 max-sm:px-4">
      {id ? <NetworkView id={id} /> : <NetworkList />}
    </div>
  );
}

function NetworkList() {
  const nets = useLoad((s) => listNetworks(s), "networks", 5000);
  return <NetworkListScreen nets={nets.data} error={nets.error} />;
}

/** The list screen, from the loaded networks (null while loading). Exported for test/networks-screens.test.ts. */
export function NetworkListScreen({ nets, error }: { nets: Network[] | null; error: string | null }) {
  const list = nets ?? [];
  // The banner would contradict the Created card below it, so it hides while that card is open.
  const [created, setCreated] = useState(false);
  const groups: ["personal" | "organization", string][] = [
    ["personal", "Personal"],
    ["organization", "Organization"],
  ];
  return (
    <>
      <PageHead
        eyebrow="Networks"
        title="Networks"
        lede="The networks this machine is in: your own, and the ones an organization admits you to. Open one to invite someone; join one with an invite."
      />
      {error ? <Note>The gateway did not answer: {error}</Note> : null}
      {nets && list.length === 0 && !created ? (
        <Card>
          <p className="text-muted-foreground text-[13px]">
            This machine is in no network yet. Create a Personal network below,
            or join one with an invite.
          </p>
        </Card>
      ) : null}
      {groups.map(([kind, label]) => {
        const rows = list.filter((n) => kindOf(n) === kind);
        if (!rows.length) return null;
        return (
          <section key={kind} className="flex flex-col gap-2">
            <h2 className="text-muted-foreground font-mono text-[11px] tracking-[0.14em] uppercase">
              {label}
            </h2>
            <div className="grid gap-3 sm:grid-cols-2">
              {rows.map((n) => (
                <NetworkCard key={n.id} n={n} />
              ))}
            </div>
          </section>
        );
      })}
      <CreateCard onShown={setCreated} />
      <JoinCard />
      <FinishCard />
    </>
  );
}

function NetworkCard({ n }: { n: Network }) {
  return (
    <a
      href={networkHash(n.id)}
      className="focus-visible:ring-ring/50 rounded-xl outline-none focus-visible:ring-[3px]"
    >
      <Card
        title={
          <span className="flex items-center gap-2">
            <Dot
              tone={n.connected > 0 ? "ok" : "idle"}
              title={n.connected > 0 ? "Peers connected" : "No peers connected"}
            />
            {n.id}
          </span>
        }
        aside={<Pill title="Who may connect">{n.admission || "open"}</Pill>}
      >
        <Facts
          rows={[
            ["Peers", `${n.connected} connected`],
            [
              "Members",
              n.admission === "members" ? String(n.members) : "not by log",
            ],
            [
              "Shares",
              n.shares.length
                ? n.shares.map((s) => `${s.repo} (${s.access})`).join(", ")
                : "nothing",
            ],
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
          <Field
            label="Bootstrap addresses the invitee dials (one per line, each ending /p2p/<peer id>; none uses the ones this network is set up with)"
            value={boot}
            onChange={setBoot}
            area
          />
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
export function CreateCard({ onShown }: { onShown?: (open: boolean) => void } = {}) {
  const [name, setName] = useState("");
  const [listen, setListen] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [done, setDone] = useState<Created | null>(null);
  const problem = createProblem(name);
  const send = async () => {
    setBusy(true);
    setErr("");
    try {
      setDone(await createNetwork(name, addrsOf(listen)));
      onShown?.(true);
      setName("");
      setListen("");
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Card
      title="Create a Personal network"
      description="A network of your own machines, admitted by a list of peers. It makes this machine's key and adds the network to its settings."
    >
      {done ? (
        <CreatedShown done={done} onDone={() => {
            setDone(null);
            onShown?.(false);
          }} />
      ) : (
        <form
          className="flex flex-col gap-3"
          autoComplete="off"
          onSubmit={(e) => {
            e.preventDefault();
            if (!problem) void send();
          }}
        >
          <Field label="Name" value={name} onChange={setName} />
          <Field
            label="Listen addresses (optional, one per line)"
            value={listen}
            onChange={setListen}
            area
          />
          <div className="flex flex-wrap items-center gap-3">
            <button
              type="submit"
              className={primaryButton}
              disabled={busy || !!problem}
            >
              <Plus className="size-3.5" /> {busy ? "Creating…" : "Create"}
            </button>
            {problem && name ? (
              <span className="text-muted-foreground text-[12.5px]">
                {problem}
              </span>
            ) : null}
            {err ? (
              <span className="text-destructive text-[12.5px]">{err}</span>
            ) : null}
          </div>
        </form>
      )}
    </Card>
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
export function JoinCard() {
  const [invite, setInvite] = useState("");
  const [fp, setFp] = useState("");
  const [listen, setListen] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [done, setDone] = useState<Joined | null>(null);
  const problem = joinProblem(invite, fp);
  const send = async () => {
    setBusy(true);
    setErr("");
    try {
      const r = await joinNetwork(invite, fp, addrsOf(listen));
      setDone(r);
      setInvite("");
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Card
      title="Join a network"
      description="Paste the invite and, from the admin's other message, its fingerprint. Joining writes this machine's settings; it does not connect yet."
    >
      {done ? (
        <JoinedShown done={done} onDone={() => setDone(null)} />
      ) : (
        <form
          className="flex flex-col gap-3"
          autoComplete="off"
          onSubmit={(e) => {
            e.preventDefault();
            if (!problem) void send();
          }}
        >
          <Field label="Invite" value={invite} onChange={setInvite} area />
          <Field label="Fingerprint" value={fp} onChange={setFp} />
          <Field
            label="Listen addresses (optional, one per line)"
            value={listen}
            onChange={setListen}
            area
          />
          <div className="flex flex-wrap items-center gap-3">
            <button
              type="submit"
              className={primaryButton}
              disabled={busy || !!problem}
            >
              {busy ? "Joining…" : "Join"}
            </button>
            {problem ? (
              <span className="text-muted-foreground text-[12.5px]">
                {problem}
              </span>
            ) : null}
            {err ? (
              <span className="text-destructive text-[12.5px]">{err}</span>
            ) : null}
          </div>
        </form>
      )}
    </Card>
  );
}

/** What a joined network shows: the peer ID to give the admin. */
export function JoinedShown({ done, onDone }: { done: Joined; onDone: () => void }) {
  return (
    <div className="flex flex-col gap-3 text-[13px]">
      <p>
        Joined <b>{done.network}</b>. Restart{" "}
        <code className="font-mono">ahto serve</code> to connect, and give the
        admin this peer ID to admit:
      </p>
      <Secret label="Peer ID" value={done.peer_id} />
      {done.grant_key ? (
        <>
          <p>
            This network has a pre-shared key. Give the admin this grant key
            with the peer ID. They admit you and send back a grant: paste it
            below to finish.
          </p>
          <Secret label="Grant key" value={done.grant_key} />
          <FinishForm />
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
 *  network's key file and asks for a restart. Also on the list page, for a joiner who closed the join card. */
export function FinishCard() {
  return (
    <Card
      title="Finish joining"
      description="For a network with a pre-shared key: paste the grant the admin sent back. It opens on this machine only."
    >
      <FinishForm />
    </Card>
  );
}

export function FinishForm() {
  const [grant, setGrant] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [done, setDone] = useState<Finished | null>(null);
  const problem = finishProblem(grant);
  const send = async () => {
    setBusy(true);
    setErr("");
    try {
      setDone(await finishJoin(grant));
      setGrant("");
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  if (done) return <FinishedShown done={done} onDone={() => setDone(null)} />;
  return (
    <form
      className="flex flex-col gap-3"
      autoComplete="off"
      onSubmit={(e) => {
        e.preventDefault();
        if (!problem) void send();
      }}
    >
      <Field label="Grant" value={grant} onChange={setGrant} area />
      <div className="flex flex-wrap items-center gap-3">
        <button type="submit" className={primaryButton} disabled={busy || !!problem}>
          {busy ? "Finishing…" : "Finish"}
        </button>
        {problem ? <span className="text-muted-foreground text-[12.5px]">{problem}</span> : null}
        {err ? <span className="text-destructive text-[12.5px]">{err}</span> : null}
      </div>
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
}: {
  label: string;
  value: string;
  onChange: (v: string) => void;
  area?: boolean;
  secret?: boolean;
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
        />
      ) : (
        <input
          className={cn(FIELD, "font-mono text-[12px]")}
          type={secret ? "password" : "text"}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          spellCheck={false}
          autoComplete="off"
        />
      )}
    </label>
  );
}
