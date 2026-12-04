// Agent tap: what coding agents send to models, tools and MCP through ahto's local gateway. Built from the
// Debugger's own parts (list tables, side list, waterfall, span inspector, tabs) over sample data.
import { cn } from "@inorbithr/ui/frame/cn";
import { useMemo, useState } from "react";
import { debuggerAt, turnAt, usOf, waterfall } from "../debug.ts";
import { bytesText, latencyText, num } from "../format.ts";
import { Kpi } from "../charts.tsx";
import { Snippet } from "../off.tsx";
import { Facts, InspectorHead, Note, Pill, Seg, TabNav, useHashQuery } from "../parts.tsx";
import {
  BYTES_PER_TOKEN, CAP_COLS, CAPS, CONNECT, KIND_FILTER, KIND_TEXT, OFFERS, PACKETS, RAW, SESSIONS, SUMMARY, SOURCES, SSE_SPANS, TOOL_CALLS, TURN, TURN_ID, TURN_SPANS,
  providerOf, tapStats, type Offer, type Quantiles, type TapPacket,
} from "../agent-tap-sample.ts";
import { Back, HEAD, LINK, Legend, ROW, SearchBox, SideList, SpanDetail, TABLE, Waterfall, type ListProps } from "./debugger.tsx";
import { CARD, plural } from "./lake.tsx";
import { Kv, LeftPanel, RightPanel, Sec } from "./workbench.tsx";

type Q = Pick<ListProps, "params" | "set">;
type View = "packets" | "sessions" | "efficiency";
const VIEWS: [View, string][] = [["packets", "Packets"], ["sessions", "Sessions"], ["efficiency", "Efficiency"]];
const NUM = "text-right font-mono tabular-nums whitespace-nowrap";
const TH = "px-3 py-2 font-medium";
const dash = (n: number) => (n ? num(n) : "-");
const hex = (seed: number, n: number) => Array.from({ length: n }, (_, i) => ((seed * 2654435761 + i * 40503) >>> 0).toString(16).slice(-1)).join("");
const kindMatch = (p: TapPacket, k: string) => !k || (k === "model" ? p.kind === "req" || p.kind === "res" : p.kind === k);

const lat = (ms: number | undefined) => (ms === undefined ? "-" : latencyText(ms));
const trio = (q: Quantiles) => (q ? [lat(q.p50), lat(q.p95), lat(q.p99)] : ["-", "-", "-"]);
const PHONE = "max-md:hidden";
/** Columns that go when the card is narrower than 56rem (the inspector takes a third of the page), the agent below 48rem and the direction below 42rem. */
const MID = "@max-4xl:hidden";
const MID2 = "@max-3xl:hidden";
const MID3 = "@max-2xl:hidden";

/** Headers as name and value. `stack` puts the name above the value (the narrow inspector); otherwise a 14rem name column (the Raw view). A comma list (anthropic-beta) takes one item per line; a value breaks only at spaces and hyphens, and anywhere only when one word is wider than the column. */
function Headers({ rows, empty, stack }: { rows: readonly { name: string; value: string }[] | undefined; empty: string; stack?: boolean }) {
  if (!rows?.length) return <p className="text-muted-foreground text-[12px] leading-[1.5]">{empty}</p>;
  return (
    <dl className={cn("text-[12.5px]", stack ? "space-y-2.5" : "grid grid-cols-[14rem_1fr] gap-x-4 gap-y-1.5")}>
      {rows.map((h) => (
        <div key={h.name} className={stack ? "" : "contents"}>
          <dt className="text-muted-foreground min-w-0 font-mono text-[11.5px] leading-[18px] break-words">{h.name}</dt>
          <dd className="min-w-0 font-mono text-[12px] leading-[18px] [overflow-wrap:anywhere]">
            {h.value.split(/,\s*/).map((v, i, all) => (
              <div key={i}>
                {v}
                {i < all.length - 1 ? "," : ""}
              </div>
            ))}
          </dd>
        </div>
      ))}
    </dl>
  );
}

/** The count and the latency and first-token percentiles of the packets in view, as the packets give them. */
function StatStrip({ rows }: { rows: readonly TapPacket[] }) {
  const s = tapStats(rows, rows.length === PACKETS.length ? SUMMARY : undefined);
  const cells: [string, string][] = [
    ["Packets", num(s.n)],
    ...(["p50", "p95", "p99"] as const).map((k, i): [string, string] => [`Latency ${k}`, trio(s.latency)[i]]),
    ...(["p50", "p95", "p99"] as const).map((k, i): [string, string] => [`First token ${k}`, trio(s.ttft)[i]]),
  ];
  return (
    <section className={cn(CARD, "grid grid-cols-2 gap-px overflow-hidden sm:grid-cols-4 lg:grid-cols-7")} aria-label="Latency of the packets in view">
      {cells.map(([k, v]) => (
        <div key={k} className="bg-card px-3.5 py-2.5">
          <div className="text-muted-foreground text-[11px]">{k}</div>
          <div className="font-mono text-[15px] font-semibold tabular-nums">{v}</div>
        </div>
      ))}
    </section>
  );
}

/** The agent tap tab of the Debugger: the agents on the left, then Packets, Sessions or Efficiency. */
export function TapTab({ params, set }: Q) {
  const view = (VIEWS.find(([v]) => v === params.get("view"))?.[0] ?? "packets") as View;
  const agent = params.get("agent") ?? "";
  const href = (a: string) => debuggerAt("tap", { ...(view !== "packets" ? { view } : {}), ...(a ? { agent: a } : {}) });
  const agents = ["claude", "codex", "grok", "local"].map((a) => ({ key: a, text: a, tone: "ok" as const, aside: String(PACKETS.filter((p) => p.agent.startsWith(a)).length) })).filter((r) => r.aside !== "0");
  return (
    <>
      <LeftPanel>
        <SideList title="Agents" aside="agent" all="Every agent" current={agent} href={href} rows={agents} />
        <SideList
          title="Capture"
          aside="source"
          current=""
          href={() => debuggerAt("tap", { view: "sessions" })}
          rows={["Gateway", "Hooks", "OTel", "Transcript"].map((s) => ({ key: s, text: s, aside: String(SESSIONS.filter((x) => x.source === s).length) }))}
        />
      </LeftPanel>
      <div className="flex min-w-0 flex-1 flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Seg label="View" value={view} options={VIEWS} onChange={(v) => set({ view: v === "packets" ? null : v, packet: null })} />
          <span className="text-muted-foreground font-mono text-[11px]">local only · bodies off · 0 dropped</span>
        </div>
        {view === "packets" ? <Packets params={params} set={set} /> : view === "sessions" ? <Sessions /> : <Efficiency />}
      </div>
    </>
  );
}

function Packets({ params, set }: Q) {
  const [follow, setFollow] = useState("follow");
  const q = (params.get("q") ?? "").toLowerCase();
  const kind = params.get("kind") ?? "";
  const agent = params.get("agent") ?? "";
  const pick = Number(params.get("packet") ?? 0);
  const rows = useMemo(
    () => PACKETS.filter((p) => kindMatch(p, kind) && (!agent || p.agent.startsWith(agent)) && (!q || [p.summary, p.session, p.model, p.agent].some((t) => t.toLowerCase().includes(q)))),
    [q, kind, agent],
  );
  const picked = PACKETS.find((p) => p.n === pick);
  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        <SearchBox params={params} set={set} placeholder="Filter by session, model or text" />
        <Seg label="Kind" value={kind} options={KIND_FILTER as [string, string][]} onChange={(v) => set({ kind: v || null })} />
        <Seg label="Stream" value={follow} options={[["follow", "Follow"], ["pause", "Pause"]]} onChange={setFollow} />
      </div>
      <StatStrip rows={rows} />
      <section className={cn(CARD, "@container relative overflow-x-auto")}>
        <table className={cn(TABLE, "min-w-0!")}>
          <thead className={HEAD}>
            <tr>
              <th className={cn(TH, PHONE)}>Time</th>
              <th className={cn(TH, PHONE, MID2)}>Agent</th>
              <th className={cn(TH, PHONE, MID)}>Session</th>
              <th className={cn(TH, PHONE, MID3)}>Dir</th>
              <th className={TH}>Kind</th>
              <th className={cn(TH, PHONE)}>Model</th>
              <th className={cn(TH, PHONE, MID, "text-right")}>In</th>
              <th className={cn(TH, PHONE, MID, "text-right")}>Out</th>
              <th className={cn(TH, "text-right")}>Latency</th>
              <th className={cn(TH, PHONE, MID, "text-right")}>Bytes</th>
              <th className={TH}>Status</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((p) => (
              <tr key={p.n} className={ROW} aria-selected={p.n === pick} onClick={() => set({ packet: p.n === pick ? null : String(p.n) })}>
                <td className={cn(PHONE, "text-muted-foreground font-mono whitespace-nowrap")}>{p.time}</td>
                <td className={cn(PHONE, MID2, "whitespace-nowrap")}>{p.agent}</td>
                <td className={cn(PHONE, MID, "font-mono whitespace-nowrap")}>{p.session}</td>
                <td className={cn(PHONE, MID3, "text-muted-foreground font-mono")}>{p.dir === "out" ? "→" : "←"}</td>
                <td className="max-md:max-w-[150px] md:min-w-[120px]">
                  <div className="whitespace-nowrap">{KIND_TEXT[p.kind]}</div>
                  <div className="text-muted-foreground truncate font-mono text-[11.5px] max-md:max-w-[150px] md:max-w-[130px] @3xl:max-w-[200px]">
                    <span className="@3xl:hidden">{p.agent} · </span>
                    {p.summary}
                  </div>
                </td>
                <td className={cn(PHONE, "font-mono whitespace-nowrap")}>{p.model || "-"}</td>
                <td className={cn(PHONE, MID, NUM)}>{dash(p.tokIn)}</td>
                <td className={cn(PHONE, MID, NUM)}>{dash(p.tokOut)}</td>
                <td className={NUM}>{p.ms ? lat(p.ms) : "-"}</td>
                <td className={cn(PHONE, MID, NUM)}>{bytesText(p.bytes)}</td>
                <td>
                  <Pill square tone={p.status === "error" || Number(p.status) >= 400 ? "bad" : "live"}>
                    {p.status}
                  </Pill>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {rows.length ? null : <Note>No packet matches. Clear the filter to see every agent again.</Note>}
      </section>
      <p className="text-muted-foreground font-mono text-[11px]">
        {plural(rows.length, "packet")} · {follow === "follow" ? "following the newest" : "paused, new packets wait"}
      </p>
      {picked ? (
        <RightPanel>
          <InspectorHead sentence title={`Packet ${picked.n} · ${KIND_TEXT[picked.kind]}`} onClose={() => set({ packet: null })} />
          <PacketDetail p={picked} />
        </RightPanel>
      ) : null}
    </>
  );
}

function PacketDetail({ p }: { p: TapPacket }) {
  const model = p.kind === "req" || p.kind === "res";
  const provider = providerOf(p);
  return (
    <>
      <Sec sentence title="Packet">
        <Kv
          rows={[
            ["Seq", String(p.n)],
            ["Time", p.time],
            ["Agent", p.agent],
            ["Provider", provider],
            ["Session", p.session],
            ["Turn", p.session === "cc-7f3a" ? TURN_ID : `${p.session}-1`],
            ["Direction", p.dir === "out" ? "out, to the model or tool" : "in, from the model"],
            ["Status", p.status],
          ]}
        />
      </Sec>
      <Sec sentence title="Cost">
        <Kv
          rows={[
            ["Model", p.model || "-"],
            ["Tokens in", dash(p.tokIn)],
            ["Tokens out", dash(p.tokOut)],
            ["Cache read", model && p.tokIn ? num(Math.round(p.tokIn * 0.8)) : "-"],
            ["Latency", p.ms ? `${num(p.ms)} ms` : "-"],
            ["First token", p.ttftMs ? `${num(p.ttftMs)} ms` : "-"],
            ["Bytes", num(p.bytes)],
          ]}
        />
      </Sec>
      <Sec sentence title={p.dir === "out" ? "Request headers" : "Response headers"} aside={<span className="text-muted-foreground font-mono text-[11px]">secrets masked</span>}>
        <Headers stack rows={p.headers} empty="None. A local tool or skill call has no HTTP headers." />
      </Sec>
      <Sec sentence title="Trace">
        <Kv rows={[["Source", "gateway"], ["Trace id", hex(p.n, 32).slice(0, 16) + "…"], ["Span id", hex(p.n + 90, 16)]]} />
      </Sec>
      <Sec sentence title="Body">
        <p className="text-muted-foreground text-[12px] leading-[1.5]">
          Off. The tap keeps sizes and names, never the text. Start it with <span className="text-foreground font-mono">--tap-bodies</span> to keep masked bodies, cut at 4 KiB.
        </p>
        <a href={turnAt(TURN_ID)} className={cn(LINK, "mt-3 inline-block text-[12.5px]")}>
          Open the turn
        </a>
      </Sec>
    </>
  );
}

function Sessions() {
  return (
    <>
      <section className={cn(CARD, "@container relative overflow-x-auto")}>
        <table className={cn(TABLE, "min-w-0!")}>
          <thead className={HEAD}>
            <tr>
              <th className={TH}>Session</th>
              <th className={TH}>Agent</th>
              <th className={cn(TH, "@max-7xl:hidden")}>Provider</th>
              <th className={TH}>Model</th>
              <th className={cn(TH, "@max-5xl:hidden")}>Started</th>
              <th className={cn(TH, "text-right")}>Turns</th>
              <th className={cn(TH, "text-right")}>Tokens in</th>
              <th className={cn(TH, "text-right")}>Tokens out</th>
              <th className={cn(TH, "text-right @max-6xl:hidden")}>Latency p50</th>
              <th className={cn(TH, "text-right @max-6xl:hidden")}>p95</th>
              <th className={cn(TH, "text-right @max-6xl:hidden")}>p99</th>
              <th className={cn(TH, "text-right @6xl:hidden")}>Latency p50 · p95 · p99</th>
              <th className={TH}>Capture</th>
              <th className={TH}>Bodies</th>
            </tr>
          </thead>
          <tbody>
            {SESSIONS.map((s) => {
              const q = trio(tapStats(PACKETS.filter((p) => p.session === s.id)).latency);
              return (
              <tr key={s.id} className={ROW}>
                <td className="font-mono whitespace-nowrap">{s.id}</td>
                <td>{s.agent}</td>
                <td className="@max-7xl:hidden">{s.provider}</td>
                <td className="font-mono whitespace-nowrap">{s.model}</td>
                <td className="text-muted-foreground font-mono @max-5xl:hidden">{s.started}</td>
                <td className={NUM}>{s.turns}</td>
                <td className={NUM}>{s.tokIn === null ? "n/a" : `${s.approx ? "~" : ""}${num(s.tokIn)}`}</td>
                <td className={NUM}>{s.tokOut === null ? "n/a" : `${s.approx ? "~" : ""}${num(s.tokOut)}`}</td>
                {q.map((v, i) => (
                  <td key={i} className={cn(NUM, "@max-6xl:hidden")}>
                    {v}
                  </td>
                ))}
                <td className={cn(NUM, "@6xl:hidden")}>{q.join(" · ")}</td>
                <td>
                  <Pill square tone={s.source === "Gateway" ? "live" : "info"}>
                    {s.source}
                  </Pill>
                </td>
                <td>
                  <Pill square tone={s.bodies === "off" ? "muted" : "warn"}>
                    {s.bodies === "off" ? "off" : "masked"}
                  </Pill>
                </td>
              </tr>
              );
            })}
          </tbody>
        </table>
      </section>
      <section className={cn(CARD, "overflow-hidden")}>
        <div className="border-b px-4 py-3">
          <h2 className="text-[13px] font-semibold">What each capture source can see</h2>
          <p className="text-muted-foreground mt-0.5 text-[12px]">The gateway sees the most. The others fill in when an agent cannot be pointed at it.</p>
        </div>
        <ul className="divide-y">
          {SOURCES.map((s) => (
            <li key={s.name} className="grid gap-x-6 gap-y-1 px-4 py-3 text-[12.5px] md:grid-cols-[110px_1fr_1fr_1fr]">
              <span className="font-semibold">{s.name}</span>
              <span className="text-muted-foreground">{s.how}</span>
              <span>
                <span className="text-muted-foreground">Sees </span>
                {s.sees}
              </span>
              <span>
                <span className="text-muted-foreground">Cannot see </span>
                {s.blind}
              </span>
            </li>
          ))}
        </ul>
        <div className="overflow-x-auto border-t">
          <table className={cn(TABLE, "min-w-[860px]")}>
            <thead className={HEAD}>
              <tr>
                <th className={TH}>Source</th>
                {CAP_COLS.map((c) => (
                  <th key={c} className={TH}>
                    {c}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {CAPS.map((r) => (
                <tr key={r.name} className="border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2 [&>td]:align-top">
                  <td className="font-medium">{r.name}</td>
                  {r.cells.map((c, i) => (
                    <td key={i} className={c.startsWith("No") ? "text-muted-foreground" : undefined}>
                      {c}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
      <section className={cn(CARD, "px-4 py-3.5")}>
        <h2 className="text-[13px] font-semibold">Point an agent at the tap</h2>
        <p className="text-muted-foreground mt-0.5 text-[12px]">Set the variable before you start the agent. Nothing else changes for it.</p>
        <Snippet lang="shell" text={CONNECT.map(([, env]) => `export ${env}`).join("\n")} />
      </section>
    </>
  );
}

type Row = { name: string; group: string; calls: number; p50: number; p95: number; p99: number; t50: number; t95: number; t99: number };
const GROUP_KINDS: Record<string, string> = { Model: "all", Tool: "tool", "MCP server": "tool", Skill: "skill" };
/** Latency per model, tool, MCP server and skill: the p50, p95 and p99 of its packets, the first token too for a model. Click a heading to sort. */
function LatencyTable({ kind }: { kind: string }) {
  const [sort, setSort] = useState<{ key: keyof Row; desc: boolean }>({ key: "p99", desc: true });
  const rows = useMemo(() => {
    const by = new Map<string, TapPacket[]>();
    for (const p of PACKETS) {
      const [group, name] = p.kind === "res" ? ["Model", p.model] : p.kind === "tool" ? ["Tool", p.tool] : p.kind === "mcp" ? ["MCP server", p.server] : p.kind === "skill" ? ["Skill", p.tool] : ["", ""];
      if (group && name) by.set(`${group}\n${name}`, [...(by.get(`${group}\n${name}`) ?? []), p]);
    }
    return [...by].map(([k, ps]): Row => {
      const [group, name] = k.split("\n");
      const s = tapStats(ps);
      const n = (x: number | undefined) => x ?? NaN;
      return { name, group, calls: s.calls, p50: n(s.latency?.p50), p95: n(s.latency?.p95), p99: n(s.latency?.p99), t50: n(s.ttft?.p50), t95: n(s.ttft?.p95), t99: n(s.ttft?.p99) };
    });
  }, []);
  const shown = rows
    .filter((r) => kind === "all" || GROUP_KINDS[r.group] === kind)
    .sort((a, b) => {
      const x = a[sort.key], y = b[sort.key];
      const c = typeof x === "string" ? x.localeCompare(y as string) : (Number.isNaN(x as number) ? -1 : (x as number)) - (Number.isNaN(y as number) ? -1 : (y as number));
      return sort.desc ? -c : c;
    });
  const head = (key: keyof Row, text: string, right = true) => (
    <th className={cn(TH, right && "text-right")} aria-sort={sort.key === key ? (sort.desc ? "descending" : "ascending") : "none"}>
      <button type="button" className="hover:text-foreground font-medium" onClick={() => setSort({ key, desc: sort.key === key ? !sort.desc : key !== "name" && key !== "group" })}>
        {text}
        {sort.key === key ? (sort.desc ? " ↓" : " ↑") : ""}
      </button>
    </th>
  );
  const cell = (v: number) => (Number.isNaN(v) ? "-" : latencyText(v));
  return (
    <section className={cn(CARD, "relative overflow-x-auto")}>
      <div className="border-b px-4 py-3">
        <h2 className="text-[13px] font-semibold">Latency by model, tool, MCP server and skill</h2>
        <p className="text-muted-foreground mt-0.5 text-[12px]">Percentiles by nearest rank over the packets that took time. First token is for streamed model responses.</p>
      </div>
      <table className={cn(TABLE, "min-w-[900px]")}>
        <thead className={HEAD}>
          <tr>
            {head("name", "Name", false)}
            {head("group", "Group", false)}
            {head("calls", "Calls")}
            {head("p50", "p50")}
            {head("p95", "p95")}
            {head("p99", "p99")}
            {head("t50", "First token p50")}
            {head("t95", "p95")}
            {head("t99", "p99")}
          </tr>
        </thead>
        <tbody>
          {shown.map((r) => (
            <tr key={r.group + r.name} className="border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2 [&>td:first-child]:pl-3.5">
              <td className="font-mono">{r.name}</td>
              <td className="text-muted-foreground">{r.group}</td>
              <td className={NUM}>{num(r.calls)}</td>
              {[r.p50, r.p95, r.p99, r.t50, r.t95, r.t99].map((v, i) => (
                <td key={i} className={NUM}>
                  {cell(v)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

const pct = (a: number, b: number) => (b ? `${((a / b) * 100).toFixed(1)}%` : "-");
function Efficiency() {
  const [kind, setKind] = useState("all");
  const [win, setWin] = useState("24h");
  const tools = OFFERS.filter((o) => o.kind === "tool");
  const rows = OFFERS.filter((o) => kind === "all" || (kind === "tool" ? o.kind === "tool" : o.kind === "skill"));
  const defBytes = tools.reduce((n, o) => n + o.defBytes, 0);
  const unused = tools.filter((o) => !o.called);
  const unusedBytes = unused.reduce((n, o) => n + o.defBytes, 0);
  const offered = tools.reduce((n, o) => n + o.offered, 0);
  const called = tools.reduce((n, o) => n + o.called, 0);
  const errored = tools.reduce((n, o) => n + o.errored, 0);
  const retries = tools.reduce((n, o) => n + o.retries, 0);
  const tok = (b: number) => Math.round(b / BYTES_PER_TOKEN);
  const skillBytes = OFFERS.filter((o) => o.kind === "skill").reduce((n, o) => n + o.defBytes, 0);
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Seg label="Kind" value={kind} options={[["all", "All"], ["tool", "MCP tools"], ["skill", "Skills"]]} onChange={setKind} />
        <Seg label="Window" value={win} options={[["1h", "Last hour"], ["24h", "Last 24 hours"], ["7d", "Last 7 days"]]} onChange={setWin} />
      </div>
      <div className="@container">
        <div className="grid gap-3 @lg:grid-cols-2 @lg:[&>:last-child]:col-span-2 @4xl:grid-cols-5 @4xl:[&>:last-child]:col-span-1">
          <Kpi label="Tool definitions" value={`~${num(tok(defBytes))} tokens`} sub={`estimate from ${bytesText(defBytes)} per turn, ${plural(tools.length, "tool")}, skill listings add ~${num(tok(skillBytes))}`} />
          <Kpi label="Never called" value={`${unused.length} of ${tools.length}`} sub={`${pct(unused.length, tools.length)} · ~${num(tok(unusedBytes))} of the tokens, estimate`} level="watch" />
          <Kpi label="Offers used" value={pct(called, offered)} sub={`${num(called)} of ${num(offered)} offers led to a call`} />
          <Kpi label="Call success" value={pct(called - errored, called)} sub={`${num(called - errored)} of ${num(called)}, ${num(errored)} errored`} />
          <Kpi label="Retries" value={num(retries)} sub={`${pct(retries, called)} of calls`} />
        </div>
      </div>
      <LatencyTable kind={kind} />
      <section className={cn(CARD, "relative overflow-x-auto")}>
        <table className={cn(TABLE, "min-w-[980px]")}>
          <thead className={HEAD}>
            <tr>
              <th className={TH}>Name</th>
              <th className={cn(TH, "text-right")} title="Bytes the definition adds to every turn; tokens are an estimate">
                Definition per turn
              </th>
              <th className={cn(TH, "text-right")}>Offered</th>
              <th className={cn(TH, "text-right")}>Loaded</th>
              <th className={cn(TH, "text-right")}>Called</th>
              <th className={cn(TH, "text-right")}>Success</th>
              <th className={cn(TH, "text-right")}>Retries</th>
              <th className={cn(TH, "text-right")}>Median tokens around a call</th>
              <th className={cn(TH, "text-right")}>Offered, unused</th>
              <th className={cn(TH, "text-right")}>Errored</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((o: Offer) => (
              <tr key={o.name} className="border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2 [&>td]:align-top [&>td:first-child]:pl-3.5">
                <td>
                  <span className="font-mono">{o.name}</span> {o.kind === "skill" ? <Pill square>Skill</Pill> : null}
                </td>
                <td className={NUM}>
                  {bytesText(o.defBytes)}
                  <div className="text-muted-foreground text-[11px]">~{num(tok(o.defBytes))} tokens est.</div>
                </td>
                <td className={NUM}>{num(o.offered)}</td>
                <td className={NUM}>{num(o.loaded)}</td>
                <td className={NUM}>{dash(o.called)}</td>
                <td className={NUM}>{o.called ? pct(o.called - o.errored, o.called) : "-"}</td>
                <td className={NUM}>{dash(o.retries)}</td>
                <td className={NUM}>{dash(o.median)}</td>
                <td className={cn(NUM, !o.called && "text-[var(--tone-amber,inherit)]")}>{num(o.offered - o.called)}</td>
                <td className={cn(NUM, o.errored ? "text-destructive" : "")}>{dash(o.errored)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </>
  );
}

const TURN_TABS = [["timeline", "Timeline"], ["tools", "Tool calls"], ["sse", "SSE events"], ["raw", "Raw"]] as const;

/** One agent turn: its model calls, tool calls and MCP calls on the Debugger's waterfall. */
export function TurnView({ id }: { id: string }) {
  const { params, set } = useHashQuery();
  const view = TURN_TABS.find(([v]) => v === params.get("view"))?.[0] ?? "timeline";
  const t = TURN;
  const stats: [string, string][] = [
    ["Provider", t.provider],
    ["Latency", `${num(t.latencyMs)} ms`],
    ["First token", `${t.ttftMs} ms`],
    ["Tokens", `${num(t.tokIn)} in, ${num(t.tokOut)} out`],
    ["Cache read", `${num(t.cacheRead)} (${t.cachePct})`],
    ["Tool definitions", `${t.toolDefBytes}, ~${num(7180)} tokens est.`],
    ["Packets", String(t.packets)],
    ["Tool latency, session", (([a, b, c]) => `p50 ${a} · p95 ${b} · p99 ${c}`)(trio(tapStats(PACKETS.filter((p) => p.session === t.session && p.kind === "tool")).latency))],
  ];
  return (
    <div className="flex w-full min-w-0 flex-col gap-4 px-4 py-4">
      <Back href={debuggerAt("tap")} text="Agent tap" />
      <header className="min-w-0">
        <h1 className="flex flex-wrap items-baseline gap-x-2 text-[18px] font-semibold tracking-[-0.01em]">
          <span className="font-mono">{id}</span>
          <span className="text-muted-foreground text-[14px] font-normal">
            {t.agent}, session {t.session}, {t.model}
          </span>
        </h1>
        <p className="text-muted-foreground mt-1 font-mono text-[11.5px]">
          started {t.started} · {t.capture} capture · bodies off
        </p>
      </header>
      <section className={cn(CARD, "px-4 py-3")}>
        <Facts rows={stats} />
      </section>
      <TabNav label="Turn views" current={view} tabs={TURN_TABS.map(([k, text]) => ({ key: k, href: turnAt(id, k), text }))} />
      {view === "timeline" ? <Spans spans={TURN_SPANS} length={t.latencyMs} pick0={1} note="Model calls are green, the tools the agent ran and the MCP calls under them are blue." /> : null}
      {view === "sse" ? <Spans spans={SSE_SPANS} length={2140} pick0={0} note={`First token after ${t.ttftMs} ms. Each event of the stream is on the root span.`} /> : null}
      {view === "tools" ? <ToolCalls /> : null}
      {view === "raw" ? <Raw masked={params.get("bodies") === "masked"} /> : null}
      {params.get("noop") ? <span onClick={() => set({})} /> : null}
    </div>
  );
}

function Spans({ spans, length, pick0, note }: { spans: typeof TURN_SPANS; length: number; pick0: number; note: string }) {
  const { params, set } = useHashQuery();
  const bars = useMemo(() => waterfall(spans), [spans]);
  const asked = params.get("span") ?? "";
  const pick = asked === "none" ? "" : bars.some((b) => b.span.span_id === asked) ? asked : (bars[pick0]?.span.span_id ?? "");
  const picked = bars.find((b) => b.span.span_id === pick)?.span;
  const t0 = Math.min(...spans.map((s) => usOf(s.start)));
  return (
    <>
      <section className={cn(CARD, "overflow-hidden")}>
        <div className="text-muted-foreground border-b px-3.5 py-2.5 text-[12px]">{note}</div>
        <div className="overflow-x-auto">
          <Waterfall bars={bars} length={length * 1000} pick={pick} onPick={(s) => set({ span: s === pick ? "none" : s })} />
        </div>
        <Legend bars={bars} />
      </section>
      {picked ? (
        <RightPanel>
          <InspectorHead sentence title={`Span · ${picked.name}`} onClose={() => set({ span: "none" })} />
          <SpanDetail span={picked} t0={t0} logs={[]} version="" />
        </RightPanel>
      ) : null}
    </>
  );
}

function ToolCalls() {
  return (
    <section className={cn(CARD, "relative overflow-x-auto")}>
      <table className={cn(TABLE, "min-w-[760px]")}>
        <thead className={HEAD}>
          <tr>
            <th className={TH}>Tool</th>
            <th className={TH}>Call id</th>
            <th className={TH}>Through</th>
            <th className={TH}>Arguments</th>
            <th className={TH}>Result</th>
            <th className={cn(TH, "text-right")}>Took</th>
            <th className={TH}>Status</th>
          </tr>
        </thead>
        <tbody>
          {TOOL_CALLS.map((c) => (
            <tr key={c.id} className="border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2 [&>td]:align-top [&>td:first-child]:pl-3.5">
              <td className="font-mono">{c.tool}</td>
              <td className="text-muted-foreground font-mono">{c.id}</td>
              <td>{c.source}</td>
              <td className="text-muted-foreground font-mono text-[11.5px]">{c.args}</td>
              <td>{c.result}</td>
              <td className={NUM}>{c.ms} ms</td>
              <td>
                <Pill square tone="live">
                  {c.status}
                </Pill>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

/** The first packet of the sample turn's session in one direction: the request or the response the Raw view shows headers of. */
const turnPacket = (dir: "out" | "in") => PACKETS.find((p) => p.session === TURN.session && p.kind === (dir === "out" ? "req" : "res"));
function Raw({ masked }: { masked: boolean }) {
  return (
    <>
      {[RAW[0], ...(["out", "in"] as const).map((d) => ({ head: d === "out" ? "Request headers" : "Response headers", headers: turnPacket(d)?.headers })), ...(masked ? RAW.slice(1) : [])].map((b) => (
        <section key={b.head} className={cn(CARD, "overflow-hidden")}>
          <div className="flex items-center justify-between gap-2 border-b px-4 py-2.5">
            <span className="font-mono text-[12px] font-semibold">{b.head}</span>
            {"headers" in b ? <span className="text-muted-foreground font-mono text-[11px]">secrets masked</span> : null}
          </div>
          <div className="px-4 py-3">
            {"headers" in b ? <Headers rows={b.headers} empty="No headers were kept for this turn." /> : <Facts keys rows={b.lines.map(([k, v]) => [k, <span key={k} className="font-mono text-[12px]">{v}</span>])} />}
          </div>
        </section>
      ))}
      {masked ? null : (
        <section className={cn(CARD, "overflow-hidden")}>
          <div className="flex items-center justify-between gap-2 border-b px-4 py-2.5">
            <span className="text-[12.5px] font-semibold">Request and response bodies</span>
            <Pill square>off</Pill>
          </div>
          <div className="px-4 py-3.5">
            <p className="text-muted-foreground max-w-[640px] text-[12.5px] leading-[1.55]">
              Bodies are not kept by default. The tap shows sizes, names and counts for this turn, and the headers above with the credentials left out. To keep the text of each request and
              response, masked and cut at 4 KiB, start the gateway with the flag below.
            </p>
            <Snippet lang="shell" text="ahto serve --tap-bodies" />
          </div>
        </section>
      )}
    </>
  );
}
