// Agent tap: what coding agents send to models, tools and MCP through ahto's local gateway. Built from the
// Debugger's own parts (list tables, side list, waterfall, span inspector, tabs) over the tap's rpcs: the packets
// (ListAgentTraffic then WatchAgentTraffic), one turn (GetAgentTurn) and the offered-versus-called table (GetAgentEfficiency).
import { cn } from "@inorbithr/ui/frame/cn";
import { useMemo, useState } from "react";
import { useLoad } from "../api.ts";
import { debuggerAt, turnAt, usOf, usText, waterfall } from "../debug.ts";
import { bytesText as bytesOf, num as numOf, plural } from "../format.ts";
import { Kpi } from "../charts.tsx";
import { Snippet } from "../off.tsx";
import { Facts, InspectorHead, Note, Pill, Seg, TabNav, useHashQuery } from "../parts.tsx";
import { useWatch } from "../watch.ts";
import type { AgentPacket } from "../gen/ahto/debug/v1/debug_pb.ts";
import {
  agentCounts, connectTraffic, foldTraffic, getEfficiency, getTurn, headerRows, isError, isModel, kindMatch, kindText, latencyRows, loadTraffic, offeredTools, packetStats, quantiles,
  sessionRows, splitTurn, tapError, timeOf, toolLabel, turnId, turnSpans, KIND_FILTER, type Quantiles, type TapState,
} from "../agent-tap.ts";
import { Back, HEAD, LINK, Legend, ROW, SearchBox, SideList, SpanDetail, TABLE, Waterfall, type ListProps } from "./debugger.tsx";
import { CARD } from "./lake.tsx";
import { Kv, LeftPanel, RightPanel, Sec } from "./workbench.tsx";

type Q = Pick<ListProps, "params" | "set">;
type View = "packets" | "sessions" | "efficiency";
const VIEWS: [View, string][] = [["packets", "Packets"], ["sessions", "Sessions"], ["efficiency", "Efficiency"]];
const NUM = "text-right font-mono tabular-nums whitespace-nowrap";
const TH = "px-3 py-2 font-medium";
type N = number | bigint;
const num = (n: N) => numOf(Number(n));
const bytesText = (n: N) => bytesOf(Number(n));
const dash = (v: N) => (v ? num(v) : "-");
/** A tool definition's bytes as tokens: the tap sees bytes, not tokens, so this is an estimate and is labelled so. */
export const BYTES_PER_TOKEN = 4;
const tok = (bytes: number) => Math.round(bytes / BYTES_PER_TOKEN);
const us = (v: number | undefined) => (v ? usText(v) : "-");
const trio = (q: Quantiles) => (q ? [us(q.p50), us(q.p95), us(q.p99)] : ["-", "-", "-"]);
const clock = (p: AgentPacket) => (Number.isNaN(timeOf(p)) ? "-" : new Date(timeOf(p)).toISOString().slice(11, 23));
const statusOf = (p: AgentPacket) => (p.error ? "error" : p.status ? String(p.status) : "ok");
const PHONE = "max-md:hidden";
/** Columns that go as the card narrows: Dir, Provider and Bytes below 64rem, Session and the token counts below 56rem, the agent below 48rem; the table fits its card at 1280 and 1440. */
const MID = "@max-4xl:hidden";
const MID2 = "@max-3xl:hidden";
const WIDE = "@max-5xl:hidden";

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

/** The count and the latency and first-token percentiles of the packets in view: the server's own figures when the rows are every packet, else computed from the rows. */
function StatStrip({ rows, tap }: { rows: readonly AgentPacket[]; tap: TapState }) {
  const s = packetStats(rows, tap.summary, rows.length === tap.packets.length);
  const cells: [string, string][] = [
    ["Packets", num(rows.length)],
    ["Replies", num(s.replies)],
    ...(["p50", "p95", "p99"] as const).map((k, i): [string, string] => [`Latency ${k}`, trio(s.latency)[i]]),
    ...(["p50", "p95", "p99"] as const).map((k, i): [string, string] => [`First token ${k}`, trio(s.ttft)[i]]),
  ];
  return (
    <section className={cn(CARD, "grid grid-cols-2 gap-px overflow-hidden sm:grid-cols-4 lg:grid-cols-8")} aria-label="Latency of the packets in view">
      {cells.map(([k, v]) => (
        <div key={k} className="bg-card px-3.5 py-2.5">
          <div className="text-muted-foreground text-[11px]">{k}</div>
          <div className="font-mono text-[15px] font-semibold tabular-nums">{v}</div>
        </div>
      ))}
    </section>
  );
}

/** How to start capturing: used when the tap holds no packet, and on the Sessions view as the connection card. */
function Start({ tap, mode }: { tap: TapState | null; mode: "empty" | "off" | "connect" }) {
  const off = mode === "off";
  const base = tap?.addr ? `http://${tap.addr}/tap/` : "";
  return (
    <section className={cn(CARD, "px-4 py-3.5")}>
      <h2 className="text-[13px] font-semibold">{off ? "The tap is off on this gateway" : mode === "connect" ? "Point an agent at the tap" : "Nothing has been captured yet"}</h2>
      <p className="text-muted-foreground mt-0.5 max-w-[640px] text-[12.5px] leading-[1.55]">
        {off
          ? "ahto serve runs the tap unless it was started with --tap-listen off. Start it without that flag, then point an agent at it."
          : `${mode === "empty" ? "The tap shows what an agent sends once the agent goes through it. " : ""}Point your agents at it with one command, or run a single agent through it.`}
      </p>
      <Snippet lang="shell" text={"ahto setup --tap\nahto agent tap -- claude"} />
      {tap?.routes.length && base ? (
        <p className="text-muted-foreground mt-3 text-[12px] leading-[1.6]">
          The routes this gateway serves:{" "}
          {tap.routes.map((r, i) => (
            <span key={r}>
              {i ? ", " : ""}
              <span className="text-foreground font-mono">{base + r}</span>
            </span>
          ))}
          .
        </p>
      ) : null}
      {tap?.otlpAddress ? (
        <p className="text-muted-foreground mt-1.5 text-[12px] leading-[1.6]">
          Claude Code's own events (OpenTelemetry) arrive at <span className="text-foreground font-mono">{tap.otlpAddress}</span>.
        </p>
      ) : null}
    </section>
  );
}

/** The agent tap tab of the Debugger: the agents on the left, then Packets, Sessions or Efficiency. */
export function TapTab({ params, set }: Q) {
  const view = (VIEWS.find(([v]) => v === params.get("view"))?.[0] ?? "packets") as View;
  const agent = params.get("agent") ?? "";
  const { data: tap, error, live } = useWatch(() => connectTraffic, foldTraffic, loadTraffic, "tap", 5000);
  const href = (a: string) => debuggerAt("tap", { ...(view !== "packets" ? { view } : {}), ...(a ? { agent: a } : {}) });
  const agents = useMemo(() => agentCounts(tap?.packets ?? []).map(([a, c]) => ({ key: a, text: a, tone: "ok" as const, aside: num(c) })), [tap?.packets]);
  const err = tapError(error);
  const body = () => {
    if (!tap) return err ? <Note>{err.refused ? "This gateway does not allow reading agent traffic." : `Agent traffic could not be read: ${err.text}`}</Note> : <Note>Reading the tap.</Note>;
    if (!tap.enabled) return <Start tap={tap} mode="off" />;
    if (!tap.packets.length) return <Start tap={tap} mode="empty" />;
    return view === "packets" ? <Packets params={params} set={set} tap={tap} /> : view === "sessions" ? <Sessions tap={tap} agent={agent} /> : <Efficiency tap={tap} agent={agent} />;
  };
  return (
    <>
      <LeftPanel>
        <SideList title="Agents" aside="packets" all="Every agent" current={agent} href={href} rows={agents} />
      </LeftPanel>
      <div className="flex min-w-0 flex-1 flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Seg label="View" value={view} options={VIEWS} onChange={(v) => set({ view: v === "packets" ? null : v, packet: null })} />
          <span className="text-muted-foreground font-mono text-[11px]">
            {tap?.enabled ? `tap on ${tap.addr}${tap.otlpAddress ? ` · events on ${tap.otlpAddress}` : ""} · ${live ? "live" : "polling"}${tap.dropped ? ` · ${num(tap.dropped)} missed` : ""}` : tap ? "tap off" : ""}
          </span>
        </div>
        {err && tap ? <Note>Reading the tap failed, showing the last answer: {err.text}</Note> : null}
        {body()}
      </div>
    </>
  );
}

function Packets({ params, set, tap }: Q & { tap: TapState }) {
  const [follow, setFollow] = useState("follow");
  const [held, setHeld] = useState<AgentPacket[]>([]);
  const q = (params.get("q") ?? "").toLowerCase();
  const kind = params.get("kind") ?? "";
  const agent = params.get("agent") ?? "";
  const pick = params.get("packet") ?? "";
  const all = follow === "follow" ? tap.packets : held;
  const rows = useMemo(
    () => all.filter((p) => kindMatch(p, kind) && (!agent || p.agent === agent) && (!q || [p.name, p.mcpServer, p.session, p.model, p.agent, p.provider, p.error].some((t) => t.toLowerCase().includes(q)))),
    [all, q, kind, agent],
  );
  const picked = tap.packets.find((p) => String(p.seq) === pick);
  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        <SearchBox params={params} set={set} placeholder="Filter by session, model, tool or error" />
        <Seg label="Kind" value={kind} options={KIND_FILTER} onChange={(v) => set({ kind: v || null })} />
        <Seg
          label="Stream"
          value={follow}
          options={[["follow", "Follow"], ["pause", "Pause"]]}
          onChange={(v) => {
            setHeld(tap.packets);
            setFollow(v);
          }}
        />
      </div>
      <StatStrip rows={rows} tap={tap} />
      <section className={cn(CARD, "@container relative overflow-x-auto")}>
        <table className={cn(TABLE, "min-w-0!")}>
          <thead className={HEAD}>
            <tr>
              <th className={cn(TH, PHONE)}>Time</th>
              <th className={cn(TH, PHONE, MID2)}>Agent</th>
              <th className={cn(TH, PHONE, MID)}>Session</th>
              <th className={cn(TH, PHONE, WIDE)}>Dir</th>
              <th className={TH}>Kind</th>
              <th className={cn(TH, PHONE, WIDE)}>Provider</th>
              <th className={cn(TH, PHONE)}>Model</th>
              <th className={cn(TH, PHONE, MID, "text-right")}>In</th>
              <th className={cn(TH, PHONE, MID, "text-right")}>Out</th>
              <th className={cn(TH, "text-right")}>Latency</th>
              <th className={cn(TH, PHONE, WIDE, "text-right")}>Bytes</th>
              <th className={TH}>Status</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((p) => {
              const s = String(p.seq);
              return (
                <tr key={s} className={ROW} aria-selected={s === pick} onClick={() => set({ packet: s === pick ? null : s })}>
                  <td className={cn(PHONE, "text-muted-foreground font-mono whitespace-nowrap")}>{clock(p)}</td>
                  <td className={cn(PHONE, MID2, "whitespace-nowrap")}>{p.agent}</td>
                  <td className={cn(PHONE, MID, "max-w-[9rem] truncate font-mono whitespace-nowrap")} title={p.session}>{p.session || "-"}</td>
                  <td className={cn(PHONE, WIDE, "text-muted-foreground font-mono")}>{p.dir === "out" ? "→" : "←"}</td>
                  <td className="max-md:max-w-[150px] md:min-w-[120px]">
                    <div className="whitespace-nowrap">{kindText(p.kind)}</div>
                    <div className="text-muted-foreground truncate font-mono text-[11.5px] max-md:max-w-[150px] md:max-w-[130px] @3xl:max-w-[140px]">
                      <span className="@3xl:hidden">{p.agent} · </span>
                      {toolLabel(p.mcpServer, p.name) || p.error || "-"}
                    </div>
                  </td>
                  <td className={cn(PHONE, WIDE, "text-muted-foreground font-mono whitespace-nowrap")}>{p.provider || "-"}</td>
                  <td className={cn(PHONE, "font-mono whitespace-nowrap")}>{p.model || "-"}</td>
                  <td className={cn(PHONE, MID, NUM)}>{dash(p.inputTokens)}</td>
                  <td className={cn(PHONE, MID, NUM)}>{dash(p.outputTokens)}</td>
                  <td className={NUM}>{us(Number(p.latencyUs))}</td>
                  <td className={cn(PHONE, WIDE, NUM)}>{p.bytes ? bytesText(p.bytes) : "-"}</td>
                  <td>
                    <Pill square tone={isError(p) ? "bad" : "live"} title={p.error || undefined}>
                      {statusOf(p)}
                    </Pill>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
        {rows.length ? null : <Note>No packet matches. Clear the filter to see every agent again.</Note>}
      </section>
      <p className="text-muted-foreground font-mono text-[11px]">
        {plural(rows.length, "packet")} · {follow === "follow" ? "following the newest" : "paused, new packets wait"}
      </p>
      {picked ? (
        <RightPanel>
          <InspectorHead sentence title={`Packet ${picked.seq} · ${kindText(picked.kind)}`} onClose={() => set({ packet: null })} />
          <PacketDetail p={picked} tap={tap} />
        </RightPanel>
      ) : null}
    </>
  );
}

function PacketDetail({ p, tap }: { p: AgentPacket; tap: TapState }) {
  const model = isModel(p);
  const offered = offeredTools(p, tap.toolSets);
  return (
    <>
      <Sec sentence title="Packet">
        <Kv
          rows={[
            ["Seq", String(p.seq)],
            ["Time", Number.isNaN(timeOf(p)) ? "-" : new Date(timeOf(p)).toISOString()],
            ["Agent", p.agent],
            ["Provider", p.provider || "-"],
            ["Session", p.session || "-"],
            ["Turn", p.turn ? String(p.turn) : "-"],
            ["Direction", p.dir === "out" ? "out, to the model or tool" : "in, from the model or tool"],
            ["Status", statusOf(p)],
          ]}
        />
      </Sec>
      {model ? (
        <Sec sentence title="Cost">
          <Kv
            rows={[
              ["Model", p.model || "-"],
              ["Tokens in", dash(p.inputTokens)],
              ["Tokens out", dash(p.outputTokens)],
              ["Cache read", dash(p.cacheReadTokens)],
              ["Cache write", dash(p.cacheWriteTokens)],
              ["Latency", us(Number(p.latencyUs))],
              ["First token", us(Number(p.ttftUs))],
              ["Bytes", p.bytes ? bytesText(p.bytes) : "-"],
              ["System prompt", p.systemBytes ? bytesText(p.systemBytes) : "-"],
              ["Messages", p.messageBytes ? bytesText(p.messageBytes) : "-"],
              ["Tools offered", offered.length ? `${num(offered.length)}, ${bytesText(offered.reduce((n, t) => n + Number(t.bytes), 0))}` : "-"],
            ]}
          />
        </Sec>
      ) : (
        <Sec sentence title={kindText(p.kind)}>
          <Kv
            rows={[
              ["Name", p.name || "-"],
              ["MCP server", p.mcpServer || "-"],
              ["Took", us(Number(p.latencyUs))],
              ["Bytes", p.bytes ? bytesText(p.bytes) : "-"],
              ["Error", p.error || "-"],
            ]}
          />
        </Sec>
      )}
      <Sec sentence title={p.dir === "out" ? "Request headers" : "Response headers"} aside={<span className="text-muted-foreground font-mono text-[11px]">secrets masked</span>}>
        <Headers stack rows={headerRows(p)} empty="None. A local tool, skill or hook has no HTTP headers." />
      </Sec>
      <Sec sentence title="Body">
        {p.body.length ? (
          <p className="text-muted-foreground text-[12px] leading-[1.5]">
            Kept, masked: {bytesText(p.body.length)}
            {p.bodyCut ? ", cut at 4 KiB" : ""}. The text is in the packet; this view does not print it.
          </p>
        ) : (
          <p className="text-muted-foreground text-[12px] leading-[1.5]">
            Off. The tap keeps sizes and names, never the text. Start it with <span className="text-foreground font-mono">--tap-bodies</span> to keep masked bodies, cut at 4 KiB.
          </p>
        )}
        {p.session && p.turn ? (
          <a href={turnAt(turnId(p.session, Number(p.turn)))} className={cn(LINK, "mt-3 inline-block text-[12.5px]")}>
            Open the turn
          </a>
        ) : null}
      </Sec>
    </>
  );
}

function Sessions({ tap, agent }: { tap: TapState; agent: string }) {
  const rows = useMemo(() => sessionRows(tap.packets.filter((p) => !agent || p.agent === agent)), [tap.packets, agent]);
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
              <th className={cn(TH, "@max-5xl:hidden")}>Last packet</th>
              <th className={cn(TH, "text-right")}>Turns</th>
              <th className={cn(TH, "text-right")}>Tokens in</th>
              <th className={cn(TH, "text-right")}>Tokens out</th>
              <th className={cn(TH, "text-right @max-6xl:hidden")}>Tool calls</th>
              <th className={cn(TH, "text-right @max-6xl:hidden")}>Errors</th>
              <th className={cn(TH, "text-right @max-6xl:hidden")}>Latency p50</th>
              <th className={cn(TH, "text-right @max-6xl:hidden")}>p95</th>
              <th className={cn(TH, "text-right @max-6xl:hidden")}>p99</th>
              <th className={cn(TH, "text-right @6xl:hidden")}>Latency p50 · p95 · p99</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((s) => {
              const q = trio(s.latency);
              return (
                <tr key={`${s.agent}\n${s.session}`} className="border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2 [&>td]:align-top [&>td:first-child]:pl-3.5">
                  <td className="max-w-[10rem] truncate font-mono whitespace-nowrap" title={s.session}>
                    {s.session && s.turns ? (
                      <a href={turnAt(turnId(s.session, s.turns))} className={LINK} title="The latest turn">
                        {s.session}
                      </a>
                    ) : (
                      s.session || "-"
                    )}
                  </td>
                  <td>{s.agent}</td>
                  <td className="@max-7xl:hidden">{s.provider || "-"}</td>
                  <td className="font-mono whitespace-nowrap">{s.model || "-"}</td>
                  <td className="text-muted-foreground font-mono whitespace-nowrap @max-5xl:hidden">{Number.isFinite(s.last) ? new Date(s.last).toISOString().slice(11, 19) : "-"}</td>
                  <td className={NUM}>{dash(s.turns)}</td>
                  <td className={NUM}>{dash(s.inTokens)}</td>
                  <td className={NUM}>{dash(s.outTokens)}</td>
                  <td className={cn(NUM, "@max-6xl:hidden")}>{dash(s.toolCalls)}</td>
                  <td className={cn(NUM, "@max-6xl:hidden", s.errors > 0 && "text-destructive")}>{dash(s.errors)}</td>
                  {q.map((v, i) => (
                    <td key={i} className={cn(NUM, "@max-6xl:hidden")}>
                      {v}
                    </td>
                  ))}
                  <td className={cn(NUM, "@6xl:hidden")}>{q.join(" · ")}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
        {rows.length ? null : <Note>No session for this agent in the packets held.</Note>}
      </section>
      <p className="text-muted-foreground font-mono text-[11px]">
        {plural(rows.length, "session")} from the last {plural(tap.packets.length, "packet")} held. The tap keeps no session list, so a session is the packets that share one session id. Latency is of its model replies.
      </p>
      <Start tap={tap} mode="connect" />
    </>
  );
}

type Row = { name: string; group: string; calls: number; errors: number; p50: number; p95: number; p99: number; t50: number; t95: number; t99: number };
const GROUP_KINDS: Record<string, string> = { Model: "all", Tool: "tool", "MCP server": "tool", Skill: "skill", Hook: "all" };
const nan = (v: number | undefined) => v ?? NaN;
/** Latency per model, tool, MCP server, skill and hook: the p50, p95 and p99 of its packets that took time, the first token too for a model. Click a heading to sort. */
function LatencyTable({ kind, packets }: { kind: string; packets: readonly AgentPacket[] }) {
  const [sort, setSort] = useState<{ key: keyof Row; desc: boolean }>({ key: "p99", desc: true });
  const rows = useMemo(
    () => latencyRows(packets).map((r): Row => ({ name: r.name, group: r.group, calls: r.calls, errors: r.errors, p50: nan(r.latency?.p50), p95: nan(r.latency?.p95), p99: nan(r.latency?.p99), t50: nan(r.ttft?.p50), t95: nan(r.ttft?.p95), t99: nan(r.ttft?.p99) })),
    [packets],
  );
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
  const cell = (v: number) => (Number.isNaN(v) ? "-" : usText(v));
  return (
    <section className={cn(CARD, "relative overflow-x-auto")}>
      <div className="border-b px-4 py-3">
        <h2 className="text-[13px] font-semibold">Latency by model, tool, MCP server, skill and hook</h2>
        <p className="text-muted-foreground mt-0.5 text-[12px]">
          Worked out here, by nearest rank, from the packets held and only those that took time; the efficiency rpc has no per-tool latency. A dash means none took time. First token is for streamed model responses.
        </p>
      </div>
      <table className={cn(TABLE, "min-w-[900px]")}>
        <thead className={HEAD}>
          <tr>
            {head("name", "Name", false)}
            {head("group", "Group", false)}
            {head("calls", "Calls")}
            {head("errors", "Errors")}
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
              <td className={cn(NUM, r.errors > 0 && "text-destructive")}>{dash(r.errors)}</td>
              {[r.p50, r.p95, r.p99, r.t50, r.t95, r.t99].map((v, i) => (
                <td key={i} className={NUM}>
                  {cell(v)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
      {shown.length ? null : <Note>Nothing of this kind in the packets held.</Note>}
    </section>
  );
}

const pct = (a: number, b: number) => (b ? `${((a / b) * 100).toFixed(1)}%` : "-");
/** Offered against called, from GetAgentEfficiency, then the latency table and each model's own percentiles. */
function Efficiency({ tap, agent }: { tap: TapState; agent: string }) {
  const [kind, setKind] = useState("all");
  const eff = useLoad((signal) => getEfficiency(agent, signal), `eff:${agent}`, 10000);
  const packets = useMemo(() => tap.packets.filter((p) => !agent || p.agent === agent), [tap.packets, agent]);
  const e = eff.data;
  const err = tapError(eff.error);
  const tools = (e?.tools ?? []).filter((t) => t.kind !== "skill_load");
  const skills = (e?.tools ?? []).filter((t) => t.kind === "skill_load");
  const rows = (e?.tools ?? []).filter((t) => kind === "all" || (kind === "skill" ? t.kind === "skill_load" : t.kind !== "skill_load"));
  const sum = (xs: typeof tools, f: (t: (typeof tools)[number]) => bigint) => xs.reduce((a, t) => a + Number(f(t)), 0);
  const offeredRows = tools.filter((t) => t.offered > 0n);
  const unused = offeredRows.filter((t) => t.called === 0n);
  const offers = sum(offeredRows, (t) => t.offered);
  const used = offers - sum(offeredRows, (t) => t.offeredUnused);
  const defBytes = sum(offeredRows, (t) => t.definitionBytes);
  const results = packets.filter((p) => p.kind === "tool_result");
  const failed = results.filter(isError).length;
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Seg label="Kind" value={kind} options={[["all", "All"], ["tool", "Tools and MCP"], ["skill", "Skills"]]} onChange={setKind} />
        {e ? <span className="text-muted-foreground font-mono text-[11px]">{plural(Number(e.toSeq - e.fromSeq) + 1, "packet")} read{e.rowsCut ? " · rows cut" : ""}</span> : null}
      </div>
      {err ? <Note>{err.refused ? "This gateway does not allow reading agent efficiency." : `Efficiency could not be read: ${err.text}`}</Note> : null}
      {e && !e.tools.length && !e.models.length ? <Note>No request has been seen yet that offered tools, so there is nothing to compare. It fills in as an agent works through the tap.</Note> : null}
      {e ? (
        <div className="@container">
          <div className="grid gap-3 @lg:grid-cols-2 @lg:[&>:last-child]:col-span-2 @4xl:grid-cols-4 @4xl:[&>:last-child]:col-span-1">
            <Kpi label="Tool definitions" value={`~${num(tok(defBytes))} tokens`} sub={`estimate from ${bytesText(defBytes)} the largest requests offered, ${plural(offeredRows.length, "tool")}, ${plural(skills.length, "skill tool")} apart`} />
            <Kpi label="Never called" value={`${unused.length} of ${offeredRows.length}`} sub={`${pct(unused.length, offeredRows.length)} · ~${num(tok(sum(unused, (t) => t.definitionBytes)))} of the tokens, estimate`} level={unused.length ? "watch" : undefined} />
            <Kpi label="Offers used" value={pct(used, offers)} sub={`${num(used)} of ${num(offers)} replies that could call a tool did`} />
            <Kpi label="Call success" value={pct(results.length - failed, results.length)} sub={results.length ? `${num(results.length - failed)} of ${num(results.length)} tool results held, ${num(failed)} errored` : "no tool result held yet"} />
          </div>
        </div>
      ) : null}
      <LatencyTable kind={kind} packets={packets} />
      {e?.models.length ? (
        <section className={cn(CARD, "relative overflow-x-auto")}>
          <div className="border-b px-4 py-3">
            <h2 className="text-[13px] font-semibold">Models</h2>
            <p className="text-muted-foreground mt-0.5 text-[12px]">The gateway's own figures over each model's last replies.</p>
          </div>
          <table className={cn(TABLE, "min-w-[760px]")}>
            <thead className={HEAD}>
              <tr>
                <th className={TH}>Model</th>
                <th className={cn(TH, "text-right")}>Replies</th>
                <th className={cn(TH, "text-right")}>Errors</th>
                <th className={cn(TH, "text-right")}>Tokens in</th>
                <th className={cn(TH, "text-right")}>Tokens out</th>
                <th className={cn(TH, "text-right")}>Latency p50</th>
                <th className={cn(TH, "text-right")}>p95</th>
                <th className={cn(TH, "text-right")}>p99</th>
              </tr>
            </thead>
            <tbody>
              {e.models.map((m) => {
                const s = m.summary;
                const q = trio(s ? { p50: Number(s.latencyP50Us), p95: Number(s.latencyP95Us), p99: Number(s.latencyP99Us) } : null);
                return (
                  <tr key={m.model} className="border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2 [&>td:first-child]:pl-3.5">
                    <td className="font-mono">{m.model || "-"}</td>
                    <td className={NUM}>{dash(Number(s?.replies ?? 0n))}</td>
                    <td className={NUM}>{dash(Number(s?.errors ?? 0n))}</td>
                    <td className={NUM}>{dash(Number(s?.inputTokens ?? 0n))}</td>
                    <td className={NUM}>{dash(Number(s?.outputTokens ?? 0n))}</td>
                    {q.map((v, i) => (
                      <td key={i} className={NUM}>
                        {v}
                      </td>
                    ))}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </section>
      ) : null}
      {rows.length ? (
        <section className={cn(CARD, "relative overflow-x-auto")}>
          <table className={cn(TABLE, "min-w-[860px]")}>
            <thead className={HEAD}>
              <tr>
                <th className={TH}>Name</th>
                <th className={cn(TH, "text-right")} title="Bytes the definition adds to every request that offers it; tokens are an estimate">
                  Definition per turn
                </th>
                <th className={cn(TH, "text-right")}>Offered</th>
                <th className={cn(TH, "text-right")}>Called</th>
                <th className={cn(TH, "text-right")}>Offered, unused</th>
                <th className={cn(TH, "text-right")} title="Median input and output tokens of the reply that asked for the call and the next reply">
                  Median tokens around a call
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((t) => (
                <tr key={`${t.kind}\n${t.mcpServer}\n${t.name}`} className="border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2 [&>td]:align-top [&>td:first-child]:pl-3.5">
                  <td>
                    <span className="font-mono">{toolLabel(t.mcpServer, t.name) || "-"}</span> {t.kind === "skill_load" ? <Pill square>Skill</Pill> : t.kind === "mcp_call" ? <Pill square>MCP</Pill> : null}
                    {t.name ? null : <div className="text-muted-foreground text-[11px]">the whole server, connected by the provider</div>}
                  </td>
                  <td className={NUM}>
                    {t.definitionBytes ? bytesText(t.definitionBytes) : "-"}
                    {t.definitionBytes ? <div className="text-muted-foreground text-[11px]">~{num(tok(Number(t.definitionBytes)))} tokens est.</div> : null}
                  </td>
                  <td className={NUM}>{dash(Number(t.offered))}</td>
                  <td className={NUM}>{dash(Number(t.called))}</td>
                  <td className={cn(NUM, t.offered > 0n && t.called === 0n && "text-amber-600")}>{dash(Number(t.offeredUnused))}</td>
                  <td className={NUM}>{dash(Number(t.tokensAroundP50))}</td>
                </tr>
              ))}
            </tbody>
          </table>
          {e && e.cutRequests > 0n ? <Note>{plural(Number(e.cutRequests), "reply")} offered 256 tools or more; the tap keeps the first 256, so later tools are missing from Offered.</Note> : null}
        </section>
      ) : null}
    </>
  );
}

const TURN_TABS = [["timeline", "Timeline"], ["tools", "Tool calls"], ["raw", "Raw"]] as const;

/** One agent turn of a session: its model calls, tool calls and MCP calls on the Debugger's waterfall. `id` is "<session>~<turn>". */
export function TurnView({ id }: { id: string }) {
  const { params } = useHashQuery();
  const view = TURN_TABS.find(([v]) => v === params.get("view"))?.[0] ?? "timeline";
  const turn = useLoad((signal) => getTurn(id, signal), `turn:${id}`);
  const t = turn.data;
  const err = tapError(turn.error);
  const spans = useMemo(() => (t ? turnSpans(t) : []), [t]);
  const req = t?.packets.find((p) => p.kind === "model_request");
  const res = t?.packets.find((p) => p.kind === "model_response");
  const others = (t?.packets ?? []).filter((p) => !isModel(p));
  const toolLat = quantiles(others.map((p) => Number(p.latencyUs)).filter((v) => v > 0));
  const defBytes = req?.toolSet ? Number(t?.toolSets.find((s) => s.id === req.toolSet)?.bytes ?? 0n) : 0;
  const stats: [string, string][] = t
    ? [
        ["Provider", res?.provider || req?.provider || "-"],
        ["Latency", us(Number(res?.latencyUs ?? 0n))],
        ["First token", us(Number(res?.ttftUs ?? 0n))],
        ["Tokens", res ? `${num(res.inputTokens)} in, ${num(res.outputTokens)} out` : "-"],
        ["Cache read", res ? num(res.cacheReadTokens) : "-"],
        ["Tool definitions", defBytes ? `${bytesText(defBytes)}, ~${num(tok(defBytes))} tokens est.` : "-"],
        ["Packets", String(t.packets.length)],
        ["Tool latency, this turn", toolLat ? `p50 ${us(toolLat.p50)} · p95 ${us(toolLat.p95)} · p99 ${us(toolLat.p99)}` : "-"],
      ]
    : [];
  const { session, turn: n } = splitId(id);
  return (
    <div className="flex w-full min-w-0 flex-col gap-4 px-4 py-4">
      <Back href={debuggerAt("tap")} text="Agent tap" />
      <header className="min-w-0">
        <h1 className="flex flex-wrap items-baseline gap-x-2 text-[18px] font-semibold tracking-[-0.01em]">
          <span className="font-mono">Turn {n}</span>
          <span className="text-muted-foreground text-[14px] font-normal">
            {[req?.agent ?? res?.agent, session && `session ${session}`, res?.model || req?.model].filter(Boolean).join(", ")}
          </span>
        </h1>
        <p className="text-muted-foreground mt-1 font-mono text-[11.5px]">{t?.packets[0] && !Number.isNaN(timeOf(t.packets[0])) ? `started ${new Date(timeOf(t.packets[0])).toISOString()} · ` : ""}bodies off unless the tap keeps them</p>
      </header>
      {err ? <Note>{err.refused ? "This gateway does not allow reading agent traffic." : `This turn could not be read: ${err.text}`}</Note> : null}
      {!t && !err ? <Note>Reading the turn.</Note> : null}
      {t ? (
        <section className={cn(CARD, "px-4 py-3")}>
          <Facts rows={stats} />
        </section>
      ) : null}
      {t ? <TabNav label="Turn views" current={view} tabs={TURN_TABS.map(([k, text]) => ({ key: k, href: turnAt(id, k), text }))} /> : null}
      {t && view === "timeline" ? <Spans spans={spans} note="Model calls are green, the tools the agent ran and the MCP calls under them are blue. The first byte and each result are events on the model call." /> : null}
      {t && view === "tools" ? <ToolCalls rows={others} /> : null}
      {t && view === "raw" ? <Raw req={req} res={res} /> : null}
    </div>
  );
}
const splitId = (id: string) => splitTurn(id);

function Spans({ spans, note }: { spans: ReturnType<typeof turnSpans>; note: string }) {
  const { params, set } = useHashQuery();
  const bars = useMemo(() => waterfall(spans), [spans]);
  const asked = params.get("span") ?? "";
  const pick = asked === "none" ? "" : bars.some((b) => b.span.span_id === asked) ? asked : (bars[0]?.span.span_id ?? "");
  const picked = bars.find((b) => b.span.span_id === pick)?.span;
  const starts = spans.map((s) => usOf(s.start)).filter(Number.isFinite);
  const t0 = starts.length ? Math.min(...starts) : 0;
  const length = Math.max(1, ...spans.map((s) => (Number.isFinite(usOf(s.start)) ? usOf(s.start) - t0 : 0) + Number(s.duration_us)));
  return (
    <>
      <section className={cn(CARD, "overflow-hidden")}>
        <div className="text-muted-foreground border-b px-3.5 py-2.5 text-[12px]">{note}</div>
        <div className="overflow-x-auto">
          <Waterfall bars={bars} length={length} pick={pick} onPick={(s) => set({ span: s === pick ? "none" : s })} />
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

function ToolCalls({ rows }: { rows: readonly AgentPacket[] }) {
  return (
    <section className={cn(CARD, "relative overflow-x-auto")}>
      <table className={cn(TABLE, "min-w-[720px]")}>
        <thead className={HEAD}>
          <tr>
            <th className={TH}>Kind</th>
            <th className={TH}>Name</th>
            <th className={TH}>Through</th>
            <th className={cn(TH, "text-right")}>Bytes</th>
            <th className={cn(TH, "text-right")}>Took</th>
            <th className={TH}>Status</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((p) => (
            <tr key={String(p.seq)} className="border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2 [&>td]:align-top [&>td:first-child]:pl-3.5">
              <td className="whitespace-nowrap">{kindText(p.kind)}</td>
              <td className="font-mono">{p.name || "-"}</td>
              <td>{p.mcpServer || p.provider || "-"}</td>
              <td className={NUM}>{p.bytes ? bytesText(p.bytes) : "-"}</td>
              <td className={NUM}>{us(Number(p.latencyUs))}</td>
              <td>
                <Pill square tone={isError(p) ? "bad" : "live"} title={p.error || undefined}>
                  {statusOf(p)}
                </Pill>
                {p.error ? <div className="text-muted-foreground mt-1 max-w-[260px] text-[11.5px] break-words">{p.error}</div> : null}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {rows.length ? null : <Note>This turn ran no tool, MCP call, skill or hook that the tap saw.</Note>}
    </section>
  );
}

/** The request and response headers of the turn's model call, secrets masked, and where the bodies are. */
function Raw({ req, res }: { req: AgentPacket | undefined; res: AgentPacket | undefined }) {
  return (
    <>
      {([["Request headers", req], ["Response headers", res]] as const).map(([head, p]) => (
        <section key={head} className={cn(CARD, "overflow-hidden")}>
          <div className="flex items-center justify-between gap-2 border-b px-4 py-2.5">
            <span className="font-mono text-[12px] font-semibold">{head}</span>
            <span className="text-muted-foreground font-mono text-[11px]">secrets masked</span>
          </div>
          <div className="px-4 py-3">
            <Headers rows={p ? headerRows(p) : undefined} empty="No headers were kept for this turn." />
          </div>
        </section>
      ))}
      <section className={cn(CARD, "overflow-hidden")}>
        <div className="flex items-center justify-between gap-2 border-b px-4 py-2.5">
          <span className="text-[12.5px] font-semibold">Request and response bodies</span>
          <Pill square>{req?.body.length || res?.body.length ? "kept" : "off"}</Pill>
        </div>
        <div className="px-4 py-3.5">
          <p className="text-muted-foreground max-w-[640px] text-[12.5px] leading-[1.55]">
            Bodies are not kept by default. The tap shows sizes, names and counts, and the headers above with the credentials left out. To keep the text of each request and response, masked and
            cut at 4 KiB, start the gateway with the flag below.
          </p>
          <Snippet lang="shell" text="ahto serve --tap-bodies" />
        </div>
      </section>
    </>
  );
}
