// Settings: every ahto setting in one place, searchable. The layout (2026-11-23): the command-bar search through every pane, the "Needs attention" strip, the
// panes on the left (one scrolling row on a phone), rows of label, help and control, the Info panel per
// setting, the file view and one amber dot for a changed value. The class strings follow the SDK frame.
//
// What differs: the rows here only show. Each is a row of GET /v1/settings (value, default, source, live or restart,
// locked_reason) with the page's label and help (settings-data.ts); the amber dot marks one that differs from its
// default. The file view is the same list as YAML. A public server hides its listen address and lake directory. The one pane that writes is Agents and connections (views/agents-pane.tsx,
// RFC 0016), through the settings API (GET and POST /v1/settings, RFC 0011).
import { cn } from "@inorbithr/ui/frame/cn";
import { Bot, ChevronRight, CircleAlert, Cpu, FileCode, Globe, Info, Layers, ListChecks, Lock, Minus, Monitor, Plus, Search, Server as ServerIcon, Shield, X } from "lucide-react";
import { type ComponentType, type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import type { Gateway, Info as ApiInfo } from "../api.ts";
import { agentsOf, inCards, labelOf as agentName, listSettings, readOnlyReason, rowLock, saveSettings, serversOf, type Setting, unquote } from "../agents-settings.ts";
import { SIMPLE_MODE, setDevMode, useDevMode } from "../devmode.ts";
import { READ_ONLY, refusalReason, RPC, serverText, useLoad, writesNeedToken } from "../api.ts";
import { useWriteTokenHeld } from "../write-token.ts";
import { WriteTokenField } from "../write-token-ui.tsx";
import { bytesText, plural } from "../format.ts";
import { type SettingsList } from "../agents-settings.ts";
import { type RepoLake, totalsOf } from "../lake-data.ts";
import { useNow } from "../pages.tsx";
import { setSyncSchedule } from "../source.ts";
import { syncOf, untilText } from "../sync.ts";
import { NeedsYou } from "../needs-you.tsx";
import { type Need, useAllowed, useNotifications, usePublic } from "../notifications.tsx";
import { Card, Dot, FIELD, GLASS, KeyHint, PICKED, PageHead, Pill, ScrollStrip, Seg, Switch, outlineButton } from "../parts.tsx";
import { ALL, EXTRA, RESTART_HOW, savedText, waiting, waitingText, OLD_PANES, type Pane, type PaneId, type SettingRow, changed, changedRows, groupRows, isBool, known, matchesQuery, hiddenKeys, rowsFor, show, yamlOf } from "../settings-data.ts";
import { PICK_KEY } from "../agents.ts";
import { HOME_KEYS } from "../home-layout.ts";
import { PINS_KEY } from "../pins.ts";
import { THEME_KEY, setTheme, useTheme } from "../theme.ts";
import { CODE_KEY, CODE_THEMES, CODE_THEME_LABEL, LEADING_RANGE, SIZE_RANGE, codeBoxStyle, resetCodePrefs, setCodePrefs, useCodePrefs, type CodeTheme } from "../code-prefs.ts";
import { codeLines } from "../code-highlight.ts";
import { Pieces, useLanguage } from "../code.tsx";
import { AboutCard, AboutSystem } from "./about.tsx";
import { AgentsPane } from "./agents-pane.tsx";
import { type Edit, EditContext, ReadValue, ResetButton, SettingControl, useEdit } from "./setting-controls.tsx";
import { IntervalSelect, openAdd, TOOK_KEY, useLake } from "./lake.tsx";
import { shortName } from "./workbench.tsx";

/** What Reset layout clears: the keys devmode.ts, theme.ts, code-prefs.ts, pins.ts, home-layout.ts, agents.ts, views/workbench.tsx and the lake's preloader write. */
const KEYS = ["ahto.devmode", THEME_KEY, CODE_KEY, "ahto.workbench.inspector", TOOK_KEY, PINS_KEY, PICK_KEY, ...HOME_KEYS];
/** Keys the old sidebar wrote (removed 2026-11-24); Reset still clears them. */
const OLD_KEYS = ["ahto.nav.v1", "ahto.sidebar"];

const ICONS: Record<PaneId, ComponentType<{ className?: string }>> = {
  interface: Monitor,
  lake: Layers,
  memory: Cpu,
  agents: Bot,
  tasks: ListChecks,
  security: Shield,
  network: Globe,
  server: ServerIcon,
  about: FileCode,
};

const EYEBROW_NAV = "text-muted-foreground px-2.5 pt-1.5 pb-1 font-mono text-[10.5px] tracking-[0.12em] uppercase";

/** A pane id from the address: one of the nine, or an old pane's id (OLD_PANES), else null. */
const paneOf = (v: string | null | undefined): PaneId | null => (v ? ALL.find((p) => p.id === (OLD_PANES[v] ?? v))?.id ?? null : null);
/** The pane a need belongs to, for the warn dot in the pane list. */
const needPane = (_n: Need): PaneId => "server";

export function SettingsPage({ pane }: { pane: string }) {
  const [q, setQ] = useState("");
  const [onlyChanged, setOnlyChanged] = useState(false);
  const [open, setOpenState] = useState<PaneId>(() => paneOf(pane) ?? ALL[0].id);
  const setOpen = (id: PaneId) => {
    setOpenState(id);
    history.replaceState(null, "", `#/settings?pane=${id}`);
  };
  useEffect(() => {
    const id = paneOf(pane);
    if (id) setOpenState(id);
  }, [pane]);
  const [focus, setFocus] = useState<string | null>(null);
  const dev = useDevMode();
  const search = useRef<HTMLInputElement>(null);
  const { needs: bell, gateway } = useNotifications();
  const info = gateway.data?.info ?? null;

  // "/" opens the search from anywhere on the page.
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.key !== "/" || e.metaKey || e.ctrlKey) return;
      const t = e.target as HTMLElement;
      if (t.closest("input, textarea, select, [contenteditable]")) return;
      e.preventDefault();
      search.current?.focus();
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, []);

  const publicState = usePublic();
  const loaded = useLoad(listSettings, "settings-page");
  // After a save the gateway answers with every setting; that answer replaces the page's copy (no second read).
  const [kept, setKept] = useState<SettingsList | null>(null);
  const data = kept ?? loaded.data ?? null;
  const list = { ...loaded, data };
  const rows = useMemo(() => rowsFor(data, publicState), [data, publicState]);
  const takes = useAllowed(RPC.updateSettings);
  const [busy, setBusy] = useState(false);
  const [said, setSaid] = useState<{ ok: boolean; text: string } | null>(null);
  const [version, setVersion] = useState(0);
  const why = publicState === null ? "Asking the gateway…" : readOnlyReason(data, info) || (takes ? "" : READ_ONLY);
  const edit: Edit = {
    on: !why && !!data,
    why,
    denied: !takes,
    busy,
    list: data,
    version,
    save: async (values, unset = [], done) => {
      setBusy(true);
      try {
        const r = await saveSettings(values, unset);
        setKept(r.settings);
        setVersion((n) => n + 1);
        setSaid({ ok: true, text: `${done ? `${done} ` : ""}${savedText(r.applied ?? [], r.restart ?? [])}` });
        return true;
      } catch (e) {
        setSaid({ ok: false, text: refusalReason(e) || serverText(e) });
        return false;
      } finally {
        setBusy(false);
      }
    },
  };
  const holding = waiting(rows);
  const go = (key: string) => {
    const s = rows.find((x) => x.key === key);
    if (!s) return;
    setQ("");
    setOnlyChanged(false);
    setOpen(s.pane);
    setFocus(key);
    requestAnimationFrame(() => document.getElementById(`setting-${key}`)?.scrollIntoView({ block: "center", behavior: "smooth" }));
  };

  // The bell's needs, and one of Settings' own: remote calls over plain HTTP. A public server is open
  // and read-only on purpose, and its visitors cannot change its config, so it is not warned.
  const needs: Need[] = [
    ...bell,
    ...(info?.allow_remote && !info.tls && !info.public
      ? [
          {
            id: "gateway:remote-without-tls",
            page: "settings",
            level: "degraded" as const,
            title: "The gateway takes calls from other machines over plain HTTP",
            impact: "allow_remote is on and TLS is off, and the gateway has no sign-in: anyone who can reach the port can call every backend.",
            act: { label: "Show", onClick: () => go("protocol.allow_remote") },
          },
        ]
      : []),
  ];

  const cards = agentsOf(rows).concat(serversOf(rows));
  const needle = q.trim();
  const filtering = !!needle || onlyChanged;
  const paneRows = (p: Pane) => rows.filter((s) => s.pane === p.id);
  const hits = (p: Pane) => paneRows(p).filter((s) => (!needle || matchesQuery(s, needle)) && (!onlyChanged || changed(s)));
  const extraHit = (p: Pane) => !!needle && !onlyChanged && `${p.label} ${EXTRA[p.id] ?? ""}`.toLowerCase().includes(needle.toLowerCase());
  const shown = filtering
    ? ALL.map((p) => ({ pane: p, items: hits(p), extra: extraHit(p) })).filter((x) => x.items.length || x.extra)
    : ALL.filter((p) => p.id === open).map((p) => ({ pane: p, items: paneRows(p).filter((s) => !(p.id === "agents" && inCards(s.key, cards))), extra: true }));
  const live = rows.filter((s) => s.apply === "live").length;
  const nChanged = changedRows(rows).length;
  const found = shown.reduce((n, x) => n + x.items.length, 0);

  return (
    <EditContext.Provider value={edit}>
    <div className="mx-auto w-full max-w-6xl px-6 py-6">
      <PageHead
        eyebrow="System · settings"
        title="Settings"
        lede="Every setting the gateway lists, in nine panes, searchable. Each says what it does, its default, and whether a change applies at once or after a restart. Where you may change one, it has a control; where you may not, the reason shows. Set the rest in the config YAML or an AHTO_ variable, then restart the gateway."
        aside={
          <span className="text-muted-foreground flex items-center gap-2 font-mono text-[11.5px] tabular-nums">
            <Dot tone={gateway.error ? "warn" : "running"} className={cn(!gateway.error && "animate-pulse")} />
            {gateway.error && !info ? "not answering" : `${rows.length} settings · ${live} apply live · ${nChanged} changed · ${info?.environment ?? "…"}`}
          </span>
        }
      />

      <div className="mt-5">
        {/* Command bar: one search through every pane (Mac settings search, as a command bar), and the filter beside it. */}
        <div className="flex flex-col gap-2 sm:flex-row">
          <label className={cn(GLASS, "focus-within:ring-ring/40 flex h-11 min-w-0 items-center gap-3 rounded-xl border px-4 sm:flex-1 shadow-sm focus-within:ring-[3px]")}>
            <Search className="text-muted-foreground size-4 shrink-0" />
            <input
              ref={search}
              value={q}
              onChange={(e) => setQ(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Escape") setQ("");
                if (e.key === "Enter" && needle) {
                  const first = shown.find((x) => x.items.length)?.items[0];
                  if (first) go(first.key);
                }
              }}
              placeholder="Search settings and keys"
              aria-label="Search settings"
              className="placeholder:text-muted-foreground min-w-0 flex-1 self-stretch bg-transparent text-[13.5px] outline-none"
            />
            {q ? (
              <>
                <span className="text-muted-foreground font-mono text-[11px] whitespace-nowrap tabular-nums">{found} found</span>
                <button type="button" onClick={() => setQ("")} aria-label="Clear search" className="text-muted-foreground hover:text-foreground">
                  <X className="size-4" />
                </button>
              </>
            ) : (
              <KeyHint combo="/" />
            )}
          </label>
          <button
            type="button"
            aria-pressed={onlyChanged}
            onClick={() => setOnlyChanged(!onlyChanged)}
            className={cn(
              GLASS,
              "ring-ring/50 flex h-11 shrink-0 items-center gap-2.5 rounded-xl border px-4 text-[13px] shadow-sm outline-none focus-visible:ring-2",
              onlyChanged && "border-[var(--brand-amber)]/60 bg-[var(--brand-amber)]/10",
            )}
          >
            <span className="size-1.5 rounded-full bg-[var(--brand-amber)] shadow-[0_0_8px_var(--brand-amber)]" />
            Changed from default
            <span className="text-muted-foreground font-mono text-[11px] tabular-nums">{nChanged}</span>
          </button>
        </div>

        {gateway.error && !info && (
          <p className="text-muted-foreground mt-3 flex items-center gap-2 text-[12.5px]">
            <CircleAlert className="text-warning size-4" /> The gateway is not answering, so no row has a value. Start it with `ahto serve`, then reload the page.
          </p>
        )}

        {list.data && !list.data.writable && list.data.read_only_reason && (
          <p className="text-muted-foreground mt-3 flex items-center gap-2 text-[12.5px]">
            <Lock className="size-4 shrink-0" /> {list.data.read_only_reason.charAt(0).toUpperCase() + list.data.read_only_reason.slice(1)}. This browser's own preferences, under Appearance, still work.
          </p>
        )}

        {said && (
          <p role="status" className={cn("mt-3 text-[12.5px]", said.ok ? "text-muted-foreground" : "text-destructive")}>
            {said.text}
          </p>
        )}

        {holding.length > 0 && (
          <div role="status" aria-label="Waits for restart" className="mt-3 flex items-start gap-2.5 rounded-xl border border-[var(--brand-amber)]/40 bg-[var(--brand-amber)]/10 px-3.5 py-2.5 text-[12.5px]">
            <CircleAlert className="text-warning mt-0.5 size-4 shrink-0" />
            <div className="min-w-0 flex-1">
              <p>
                <span className="font-medium tabular-nums">{holding.length}</span> {holding.length === 1 ? "change waits" : "changes wait"} for a restart:{" "}
                {waitingText(rows).split(": ")[1]}
              </p>
              <p className="text-muted-foreground mt-0.5">{RESTART_HOW}</p>
            </div>
          </div>
        )}

        {needs.length > 0 && <NeedsYou compact className="mt-3" needs={needs} />}

        {/* Side by side from md up; on a phone the panes become one row that scrolls. */}
        <div className="mt-4 flex flex-col gap-4 md:flex-row md:items-start md:gap-5">
          <nav aria-label="Settings panes" className={cn(GLASS, "shrink-0 rounded-xl border p-1.5 shadow-xs md:sticky md:top-2 md:w-60")}>
            <ScrollStrip as="ul" keep='[aria-current="page"]' active={open} className="flex gap-0.5 md:flex-col">
              {ALL.map((p) => {
                const Icon = ICONS[p.id];
                const mine = paneRows(p);
                const n = filtering ? hits(p).length + (extraHit(p) && !mine.length ? 1 : 0) : mine.length;
                const active = !filtering && open === p.id;
                const flagged = needs.some((x) => needPane(x) === p.id);
                const edited = mine.some(changed);
                return (
                  <li key={p.id} className="shrink-0">
                    <button
                      type="button"
                      onClick={() => {
                        setQ("");
                        setOnlyChanged(false);
                        setFocus(null);
                        setOpen(p.id);
                      }}
                      aria-current={active ? "page" : undefined}
                      className={cn(
                        "ring-ring/50 flex h-8 w-full items-center gap-2.5 rounded-md border px-2.5 text-left text-[13px] whitespace-nowrap outline-none focus-visible:ring-2",
                        active ? cn(PICKED, "font-medium") : "hover:bg-muted border-transparent",
                        filtering && n === 0 && "pointer-events-none opacity-35",
                      )}
                    >
                      <Icon className="size-4 shrink-0" />
                      <span className="flex-1 truncate">{p.label}</span>
                      {n ? <span className="font-mono text-[11px] tabular-nums opacity-70">{n}</span> : null}
                      {flagged ? (
                        <Dot tone="warn" title="Needs attention" />
                      ) : edited ? (
                        <span title="Changed from the default" className="size-1.5 rounded-full bg-[var(--brand-amber)] shadow-[0_0_8px_var(--brand-amber)]" />
                      ) : null}
                    </button>
                  </li>
                );
              })}
            </ScrollStrip>
          </nav>

          <div className="min-w-0 flex-1 space-y-5">
            {shown.length ? (
              shown.map(({ pane: p, items }) => {
                const whole = !filtering || !items.length;
                return (
                  <section key={p.id} aria-label={p.label}>
                    <PaneTitle pane={p} count={filtering ? items.length : undefined} onOpen={filtering ? () => (setQ(""), setOnlyChanged(false), setOpen(p.id)) : undefined} />
                    {whole && <PaneLive id={p.id} g={gateway.data} error={gateway.error} />}
                    {whole && <PaneExtra id={p.id} dev={dev} list={list.data?.settings ?? []} pub={publicState} g={gateway.data} error={gateway.error} before />}
                    {items.length > 0 && <Rows pane={p.id} items={items} focus={focus} dev={dev} open={filtering} defaultAgent={rows.find((s) => s.key === "agents.default")?.value} />}
                    {whole && <PaneExtra id={p.id} dev={dev} list={list.data?.settings ?? []} pub={publicState} g={gateway.data} error={gateway.error} />}
                  </section>
                );
              })
            ) : (
              <p className="text-muted-foreground py-10 text-center text-[13px]">
                Nothing matches{needle ? ` “${q}”` : ""}
                {onlyChanged ? " among the settings changed from the default" : ""}.
              </p>
            )}
          </div>
        </div>
      </div>
    </div>
    </EditContext.Provider>
  );
}

function PaneTitle({ pane, count, onOpen }: { pane: Pane; count?: number; onOpen?: () => void }) {
  const Icon = ICONS[pane.id];
  return (
    <div className="mb-2 flex items-center gap-2.5 px-1">
      <Icon className="text-muted-foreground size-5 shrink-0" />
      <div className="min-w-0">
        <h2 className="text-[17px] leading-tight font-semibold tracking-[-0.01em]">
          {onOpen ? (
            <button type="button" onClick={onOpen} className="hover:underline">
              {pane.label}
            </button>
          ) : (
            pane.label
          )}
          {count ? <span className="text-muted-foreground ml-1.5 font-mono text-[11px] font-normal tabular-nums">{count}</span> : null}
        </h2>
        <p className="text-muted-foreground text-[12.5px]">{pane.blurb}</p>
      </div>
    </div>
  );
}

/** The one row of the page, for a gateway setting and for a panel alike: a label with its marks, a help line, a line of
 *  key and variable, the control on the right, and anything below. `stack`: on a phone the control goes under the text
 *  instead of beside it (a control too wide for half the row). The Info button shows the key line when Developer mode
 *  is off. */
function Row({
  label,
  desc,
  marks,
  meta,
  below,
  children,
  stack,
  id,
  focus,
  dev = true,
}: {
  label: ReactNode;
  desc?: ReactNode;
  marks?: ReactNode;
  meta?: ReactNode;
  below?: ReactNode;
  children?: ReactNode;
  stack?: boolean;
  id?: string;
  focus?: boolean;
  dev?: boolean;
}) {
  const [info, setInfo] = useState(false);
  const shown = meta && (dev || info);
  return (
    <li id={id} className={cn("px-4 py-2.5 transition-shadow", focus && "ring-ring/40 rounded-lg ring-2")}>
      <div className={cn("flex gap-4", stack ? "flex-col items-start sm:flex-row sm:items-center" : "items-center")}>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13.5px] font-medium">
            {label}
            {marks}
          </div>
          {desc ? <div className="text-muted-foreground text-[12.5px] text-pretty">{desc}</div> : null}
          {shown ? <div className="text-muted-foreground mt-0.5 font-mono text-[11px] [overflow-wrap:anywhere]">{meta}</div> : null}
        </div>
        {children != null || (meta && !dev) ? (
          <div className={cn("flex shrink-0 items-center justify-end gap-2", stack ? "w-full sm:w-auto sm:max-w-[min(24rem,50%)]" : "max-w-[min(24rem,50%)]")}>
            {children}
            {meta && !dev ? (
              <button type="button" aria-label="About this setting" aria-expanded={!!info} onClick={() => setInfo(!info)} className={cn("text-muted-foreground hover:text-foreground rounded p-1", info && "text-foreground")}>
                <Info className="size-4" />
              </button>
            ) : null}
          </div>
        ) : null}
      </div>
      {below}
    </li>
  );
}

const liveCard = (rows: ReactNode) => (
  <Card className={cn(GLASS, "mb-3")} bodyClass="p-0">
    <ul className="divide-y">{rows}</ul>
  </Card>
);

/** Security: the write token this browser tab holds (write-token-ui.tsx), next to the gateway's own `protocol.write_token`
 *  row, which shows only that key's fingerprint. Offered when the gateway says its writes need the token (`writesNeedToken`)
 *  or the tab already holds one; where the gateway gave this page its token, a line says so and there is no field. */
function WriteTokenRow({ info }: { info?: ApiInfo }) {
  const held = useWriteTokenHeld();
  if (!info || info.public || (!writesNeedToken(info) && !held)) return null;
  const given = !!(globalThis as { ahtoWriteToken?: string }).ahtoWriteToken;
  return liveCard(
    <Row stack label="Write token for this browser tab" desc={given ? "The gateway gave this page its token." : undefined}>
      {given ? null : <WriteTokenField />}
    </Row>,
  );
}

const Value = ({ children }: { children: ReactNode }) => <span className="text-muted-foreground truncate font-mono text-[12.5px]">{children}</span>;

/** Shown above a pane's rows: what the gateway says now. */
function PaneLive({ id, g, error }: { id: PaneId; g: Gateway | null; error: string | null }) {
  if (id !== "server") return null;
  const list = g?.services.backends ?? [];
  return liveCard(
    <>
      <Row stack label="Surfaces on" desc="The ways in the running gateway serves.">
        <Value>{g ? g.info.surfaces.map((s) => s.name).join(", ") || "none" : error ? "not answering" : "…"}</Value>
      </Row>
      {list.length ? (
        list.map((b) => (
          <Row key={b.name} label={b.name} desc={b.error || `${b.address || "built in"} · ${b.services.length} services`}>
            <Pill tone={b.ready ? "live" : "bad"}>{b.ready ? "ready" : "not ready"}</Pill>
          </Row>
        ))
      ) : (
        <Row label="Backends" desc={error ? "The gateway is not answering." : g ? "None configured under protocol.services." : "Asking…"} />
      )}
    </>,
  );
}

/** What a pane shows apart from its rows: `before` is above them (the pane's editors and panels), else below
 *  (this browser's settings, the file as text, what ahto is). */
function PaneExtra({ id, dev, list, pub, g, error, before }: { id: PaneId; dev: boolean; list: Setting[]; pub: boolean | null; g: Gateway | null; error: string | null; before?: boolean }) {
  if (before) {
    if (id === "interface") return <InterfacePane dev={dev} />;
    if (id === "lake") return <LakePane />;
    if (id === "agents") return <AgentsPane />;
    if (id === "about") return <DeveloperPane list={list} pub={pub} />;
    if (id === "security") return <WriteTokenRow info={g?.info} />;
    return null;
  }
  if (id === "about")
    return (
      <>
        <AboutCard g={g} error={error} />
        <AboutSystem g={g} error={error} />
      </>
    );
  if (id === "server")
    return (
      <p className="text-muted-foreground mt-3 px-1 text-[12.5px]">
        DuckDB's Arrow results need a gateway built with <span className="font-mono text-[12px]">-tags=duckdb_arrow</span>. Schema migrations run with{" "}
        <span className="font-mono text-[12px]">ahto migrate up</span> unless migrations.auto is on.
      </p>
    );
  return null;
}

/** One repository's sync schedule (SetSyncSchedule), with when it next syncs. */
function ScheduleRow({ r }: { r: RepoLake }) {
  const [sync, setSync] = useState(r.sync);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const can = useAllowed(RPC.setSyncSchedule);
  const now = useNow();
  const change = (seconds: number) => {
    setBusy(true);
    setError(null);
    setSyncSchedule(sync?.id || r.repo, seconds)
      .then((x) => setSync(syncOf(x)))
      .catch((e: unknown) => setError(serverText(e)))
      .finally(() => setBusy(false));
  };
  // Since 185baa6 a repository with no interval of its own lists the lake default (5 minutes), so 0 here
  // is an explicit off set through SetSyncSchedule.
  const interval = sync?.interval ?? 0;
  const desc = error ?? (!can ? READ_ONLY : !interval ? "Sync is off for this repository; it is read only when asked." : sync?.next ? `Next sync ${untilText(sync.next, now)}.` : "Next sync after the current one.");
  return (
    <Row label={shortName(r.repo)} desc={error ? <span className="text-destructive">{error}</span> : desc}>
      <IntervalSelect label={`How often ${shortName(r.repo)} syncs`} value={interval} onChange={change} disabled={!can || busy || !sync} />
    </Row>
  );
}

/** Lake and repositories: the lake's own numbers, where it is kept, and each repository's sync schedule. */
function LakePane() {
  const lake = useLake();
  const t = lake.data ? totalsOf(lake.data) : null;
  return (
    <>
      {liveCard(
        <>
          <Row label="Name" desc="What the lake is called.">
            <Value>Local lake</Value>
          </Row>
          <Row label="Holds" desc="Counted from the lake as it is now.">
            <Value>
              {lake.error
                ? "not answering"
                : t
                  ? `${plural(t.repos, "repository", "repositories")} · ${plural(t.changes, "change")} · ${bytesText(t.size)}`
                  : "…"}
            </Value>
          </Row>
        </>,
      )}
      <Card
        className={cn(GLASS, "mb-3")}
        title="Keeping repositories current"
        description="Each repository has its own schedule, kept in the lake's sync.json; the server fetches it that often while it runs. How much history and which branches are chosen when a repository is added."
        bodyClass="p-0"
      >
        <ul className="divide-y border-t">
          {lake.error ? (
            <Row label="Repositories" desc="The lake is not answering." />
          ) : !lake.data ? (
            <Row label="Repositories" desc="Reading the lake…" />
          ) : !lake.data.length ? (
            <Row label="No repositories yet" desc="Add one to give it a schedule.">
              <button type="button" onClick={() => openAdd()} className={outlineButton}>
                Add a repository
              </button>
            </Row>
          ) : (
            lake.data.map((r) => <ScheduleRow key={r.repo} r={r} />)
          )}
        </ul>
      </Card>
      <p className="text-muted-foreground px-1 text-[12.5px]">
        Settings the config file sets are read only here: change them in the YAML or with AHTO_ variables, then restart.
      </p>
    </>
  );
}

const PREVIEW = `// Fetch one repository and report what changed.
func (l *Lake) Sync(ctx context.Context, name string) (*Result, error) {
	repo, err := l.open(name)
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", name, err)
	}
	budget := 3 * time.Second // a long line that shows how wrapping works: the fetch is retried with a longer budget each time
	for attempt := 0; attempt < 5; attempt++ {
		if res, err := repo.Fetch(ctx, budget); err == nil {
			return res, nil
		}
	}
	return nil, ErrGaveUp
}`;

/** Code as the file view draws it: the same highlighter (codeLines, Pieces) and the same size, line height, wrap and
 *  numbers (code-prefs.ts), so the preview is what the file view will show. */
function CodePreview() {
  const cp = useCodePrefs();
  const ready = useLanguage("go");
  const lines = useMemo(() => codeLines(PREVIEW, "go"), [ready]);
  const width = `${String(lines.length).length + 1}ch`;
  return (
    <pre aria-label="Code preview" className={cn("bg-background/70 overflow-x-auto py-2.5 font-mono", cp.wrap ? "w-full" : "min-w-0")} style={codeBoxStyle(cp)}>
      {lines.map((line, i) => (
        <div key={i} className="flex">
          {cp.numbers && (
            <span aria-hidden className="text-muted-foreground/55 shrink-0 pr-4 pl-4 text-right select-none" style={{ minWidth: `calc(${width} + 2rem)` }}>
              {i + 1}
            </span>
          )}
          <span className={cn("pr-6", cp.wrap ? "min-w-0 flex-1 whitespace-pre-wrap [overflow-wrap:anywhere]" : "whitespace-pre", !cp.numbers && "pl-4")}>
            <Pieces line={line} />
            {line.length ? null : " "}
          </span>
        </div>
      ))}
    </pre>
  );
}

/** A number with a minus and a plus, held to its range. */
function Stepper({ value, label, text, range, onChange }: { value: number; label: string; text: string; range: { min: number; max: number; step: number }; onChange: (n: number) => void }) {
  const step = (d: number) => onChange(Math.round((Math.min(range.max, Math.max(range.min, value + d * range.step))) * 100) / 100);
  const btn = "text-muted-foreground hover:text-foreground flex size-7 items-center justify-center rounded disabled:opacity-35";
  return (
    <div role="group" aria-label={label} className="bg-background/70 inline-flex h-8 items-center rounded-md border px-0.5">
      <button type="button" aria-label={`Smaller ${label}`} className={btn} disabled={value <= range.min} onClick={() => step(-1)}>
        <Minus className="size-3.5" />
      </button>
      <span className="min-w-12 text-center font-mono text-[12.5px] tabular-nums">{text}</span>
      <button type="button" aria-label={`Larger ${label}`} className={btn} disabled={value >= range.max} onClick={() => step(1)}>
        <Plus className="size-3.5" />
      </button>
    </div>
  );
}

const Eyebrow = ({ children }: { children: ReactNode }) => <p className={cn(EYEBROW_NAV, "mt-4 mb-1.5 px-1 first:mt-0")}>{children}</p>;

/** Appearance: the theme, how code reads, and Developer mode, kept in this browser only (browser preferences, not rows of
 *  GET /v1/settings, so "Changed from default" never counts them). */
function InterfacePane({ dev }: { dev: boolean }) {
  const theme = useTheme();
  const cp = useCodePrefs();
  const reset = () => {
    resetCodePrefs();
    try {
      [...KEYS, ...OLD_KEYS].forEach((k) => (localStorage.removeItem(k), localStorage.removeItem(`${k}.prev`)));
    } catch {
      /* no storage: nothing was kept */
    }
    location.reload();
  };
  return (
    <>
      <Eyebrow>Theme</Eyebrow>
      {liveCard(
        <Row stack label="Theme" desc="Light, dark, or as this Mac is set.">
          <Seg value={theme} options={[["light", "Light"], ["dark", "Dark"], ["system", "System"]]} onChange={setTheme} label="Theme" />
        </Row>,
      )}
      <Eyebrow>Code view</Eyebrow>
      {liveCard(
        <>
          <Row label="Syntax highlighting" desc="The colours of code in the file view.">
            <select
              aria-label="Syntax highlighting"
              value={cp.theme}
              onChange={(e) => setCodePrefs({ theme: e.target.value as CodeTheme })}
              className={cn(FIELD, "w-52 font-sans text-[12.5px]")}
            >
              {CODE_THEMES.map((t) => (
                <option key={t} value={t}>
                  {CODE_THEME_LABEL[t]}
                </option>
              ))}
            </select>
          </Row>
          <Row label="Code font size" desc="In pixels.">
            <Stepper value={cp.size} label="code font size" text={`${cp.size}px`} range={SIZE_RANGE} onChange={(size) => setCodePrefs({ size })} />
          </Row>
          <Row label="Code line height" desc="Space between lines.">
            <Stepper value={cp.leading} label="code line height" text={cp.leading.toFixed(1)} range={LEADING_RANGE} onChange={(leading) => setCodePrefs({ leading })} />
          </Row>
          <Row label="Wrap long lines" desc="Off scrolls sideways. A file of over 3,000 lines always scrolls sideways.">
            <Switch on={cp.wrap} label="Wrap long lines" onChange={(wrap) => setCodePrefs({ wrap })} />
          </Row>
          <Row label="Line numbers" desc="Show them beside code. Without them a line is picked from the address.">
            <Switch on={cp.numbers} label="Line numbers" onChange={(numbers) => setCodePrefs({ numbers })} />
          </Row>
        </>,
      )}
      <Eyebrow>Developer</Eyebrow>
      {liveCard(
        <Row
          label="Developer mode"
          desc={
            SIMPLE_MODE
              ? "Shows every setting's key and Info panel, and the Gateway, Backends and Config file pages. Off for everyday use."
              : "Shows every setting's key and Info panel, and the Gateway, Backends and Config file pages. Always on for now: Simple mode is parked."
          }
        >
          <Switch on={dev} label="Developer mode" onChange={SIMPLE_MODE ? setDevMode : undefined} />
        </Row>,
      )}
      <Eyebrow>Preview</Eyebrow>
      <Card className={cn(GLASS, "mb-3")} bodyClass="p-0">
        <div className="text-muted-foreground flex items-center justify-between gap-3 border-b px-4 py-2 text-[12.5px]">
          <span>Code as it will read in the file view</span>
          <span className="shrink-0 font-mono text-[11.5px] whitespace-nowrap">
            {cp.size}px · {cp.leading.toFixed(1)}
          </span>
        </div>
        <CodePreview />
      </Card>
      <Card className={GLASS} bodyClass="p-0">
        <div className="flex items-center gap-4 px-4 py-3">
          <div className="min-w-0 flex-1">
            <p className="text-[13.5px] font-medium">Reset the layout</p>
            <p className="text-muted-foreground text-[12.5px]">
              Puts the theme, the code view, Developer mode and the workbench's inspector (⌘J) back to how they start, and forgets how long the lake took to read.
            </p>
            <p className="text-muted-foreground mt-1 font-mono text-[11px] break-all">{KEYS.join(", ")}</p>
          </div>
          <button type="button" className={outlineButton} onClick={reset}>
            Reset
          </button>
        </div>
      </Card>
    </>
  );
}

function DeveloperPane({ list, pub }: { list: Setting[]; pub: boolean | null }) {
  const [asText, setAsText] = useState(true);
  const file = useMemo(() => yamlOf(list, hiddenKeys(list, pub)), [list, pub]);
  return (
    <>
      <Card className={GLASS} bodyClass="p-0">
        <div className="flex items-center gap-4 px-4 py-3">
          <div className="min-w-0 flex-1">
            <p className="text-[13.5px] font-medium">The file as text</p>
            <p className="text-muted-foreground text-[12.5px]">
              Every key the gateway lists (GET /v1/settings) as a config YAML, for <span className="font-mono">--config</span> or AHTO_CONFIG, with the value in
              effect; keys nothing sets are marked default. <span className="font-mono">ahto config</span> prints the same.
            </p>
          </div>
          <button type="button" className={outlineButton} onClick={() => setAsText(!asText)}>
            {asText ? "Close" : "Open"}
          </button>
        </div>
      </Card>
      {asText && (
        <Card className={cn(GLASS, "mt-3")} title={<span className="font-mono text-[13px]">ahto config (YAML)</span>} description="Read only. Copy it into a file to start one.">
          <textarea
            value={file}
            readOnly
            spellCheck={false}
            aria-label="ahto config (YAML)"
            className="bg-background/70 focus-visible:ring-ring/50 h-[18rem] w-full resize-none rounded-lg border px-3 py-2.5 font-mono text-[12px] leading-relaxed outline-none focus-visible:ring-[3px]"
          />
        </Card>
      )}
    </>
  );
}

// ------------------------------------------------------------------ rows of GET /v1/settings

/** A pane's rows under their headings. Each built-in agent's keys are one fold (open while a search or the filter is on,
 *  or for the default agent), as in the mock; every other heading is a card. */
function Rows({ pane, items, focus, dev, open, defaultAgent }: { pane: PaneId; items: SettingRow[]; focus: string | null; dev: boolean; open: boolean; defaultAgent?: string }) {
  return (
    <>
      {groupRows(pane, items).map(({ group, rows }) => {
        const list = (
          <ul className="divide-y">
            {rows.map((s) => (
              <SettingLine key={s.key} s={s} focus={focus === s.key} dev={dev} />
            ))}
          </ul>
        );
        if (group.startsWith("agent:")) {
          const name = group.slice("agent:".length);
          const isDefault = unquote(defaultAgent) === name;
          return (
            <details key={group} open={open || isDefault || rows.some((s) => s.key === focus) || undefined} className={cn(GLASS, "group mb-3 rounded-xl border shadow-xs")}>
              <summary className="flex cursor-pointer list-none items-center gap-2 px-4 py-2.5 text-[13.5px] font-medium [&::-webkit-details-marker]:hidden">
                <ChevronRight className="text-muted-foreground size-4 transition-transform group-open:rotate-90" />
                {agentName(name)}
                {isDefault && <Tag className="text-muted-foreground">default</Tag>}
                <span className="text-muted-foreground ml-auto font-mono text-[11px] font-normal tabular-nums">{rows.length}</span>
              </summary>
              <div className="border-t">{list}</div>
            </details>
          );
        }
        return (
          <div key={group || "all"}>
            {group && <Eyebrow>{group}</Eyebrow>}
            <Card className={cn(GLASS, "mb-3")} bodyClass="p-0">
              {list}
            </Card>
          </div>
        );
      })}
    </>
  );
}

/** A gateway setting as a Row: its label with the marks the API gives (where it was set, live or restart, locked), the
 *  value read only, and in Developer mode its key and variable. */
function SettingLine({ s, focus, dev }: { s: SettingRow; focus: boolean; dev: boolean }) {
  const edit = useEdit();
  const moved = changed(s);
  const lock = rowLock(s);
  const locked = !s.hidden && !!lock;
  return (
    <Row
      id={`setting-${s.key}`}
      focus={focus}
      dev={dev}
      stack={!isBool(s) || s.hidden}
      label={s.label}
      desc={s.help || undefined}
      meta={
        <>
          {s.key}
          {s.env ? ` · ${s.env}` : ""}
        </>
      }
      marks={
        <>
          {s.hidden ? (
            !s.wait && <Tag className="text-muted-foreground">hidden</Tag>
          ) : (
            known(s) && (
              <>
                <Tag title={moved ? `Set by ${s.source}. The default is ${show(s.default_value)}.` : "Nothing sets it: the default applies."} className={cn(!moved && "text-muted-foreground")}>
                  {moved && <span aria-label="Changed from the default" className="mr-1 inline-block size-1.5 rounded-full bg-[var(--brand-amber)] align-middle" />}
                  {s.source}
                </Tag>
                <Tag title={s.apply === "live" ? "A change applies at once." : "A change needs a restart."} className={s.apply === "live" ? "text-success" : "text-muted-foreground"}>
                  {s.apply === "live" ? "live" : "restart"}
                </Tag>
              </>
            )
          )}
          {s.pending && !s.hidden && <Tag title="Saved. It takes effect when the gateway restarts." className="border-[var(--brand-amber)]/50 text-[var(--brand-amber)]">waits for restart</Tag>}
          {s.secret && <Tag className="text-muted-foreground">secret</Tag>}
          {locked && (
            <Tag title={lock} className="text-muted-foreground">
              <Lock className="mr-0.5 inline size-2.5 align-[-1px]" />
              locked
            </Tag>
          )}
        </>
      }
      below={
        locked ? <p className="text-muted-foreground mt-1 text-[12px]">{lock.charAt(0).toUpperCase() + lock.slice(1).replace(/\.$/, "")}.</p> : undefined
      }
    >
      <div className="flex w-full items-center justify-end gap-1 sm:w-auto">
        <div className={cn(!isBool(s) && "min-w-0 flex-1 sm:w-64 sm:flex-none", isBool(s) && "ml-auto")}>
          {s.hidden || locked ? <ReadValue s={s} hidden={s.hidden} /> : <SettingControl s={s} label={s.label} />}
        </div>
        {edit.on && !s.hidden && !locked ? <ResetButton s={s} label={s.label} /> : null}
      </div>
    </Row>
  );
}

const Tag = ({ children, className, title }: { children: ReactNode; className?: string; title?: string }) => (
  <span title={title} className={cn("rounded border px-1 font-mono text-[10.5px] leading-4 font-normal", className)}>
    {children}
  </span>
);
